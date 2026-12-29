package access

import (
	"bufio"
	"crypto/hmac"
	"crypto/md5"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

type pgConn struct {
	conn   net.Conn
	r      *bufio.Reader
	w      *bufio.Writer
	useTLS bool
}

func newPostgresSession(conn net.Conn, username, password, database, serverName string, useTLS bool) (dbSession, error) {
	if useTLS {
		if err := pgSendSSLRequest(conn); err != nil {
			return nil, err
		}
		var reply [1]byte
		if _, err := io.ReadFull(conn, reply[:]); err != nil {
			return nil, err
		}
		if reply[0] != 'S' {
			return nil, errors.New("目标 PostgreSQL 不支持 TLS")
		}
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName: serverName,
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.Handshake(); err != nil {
			return nil, fmt.Errorf("PostgreSQL TLS 握手失败: %w", err)
		}
		conn = tlsConn
	}
	c := &pgConn{conn: conn, r: bufio.NewReader(conn), w: bufio.NewWriter(conn), useTLS: useTLS}
	if err := c.startup(username, password, database); err != nil {
		return nil, err
	}
	return c, nil
}

func pgSendSSLRequest(conn net.Conn) error {
	var buf [8]byte
	binary.BigEndian.PutUint32(buf[0:4], 8)
	binary.BigEndian.PutUint32(buf[4:8], 80877103)
	_, err := conn.Write(buf[:])
	return err
}

func (c *pgConn) startup(username, password, database string) error {
	var body []byte
	body = binary.BigEndian.AppendUint32(body, 196608)
	body = appendPGParam(body, "user", username)
	if database != "" {
		body = appendPGParam(body, "database", database)
	}
	body = appendPGParam(body, "client_encoding", "UTF8")
	body = appendPGParam(body, "application_name", "silphium-access-broker")
	body = append(body, 0)
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(body)+4))
	if _, err := c.conn.Write(header[:]); err != nil {
		return err
	}
	if _, err := c.conn.Write(body); err != nil {
		return err
	}
	var scram *pgScram
	for {
		typ, payload, err := c.readMessage()
		if err != nil {
			return err
		}
		switch typ {
		case 'R':
			if len(payload) < 4 {
				return errors.New("PostgreSQL 认证消息不完整")
			}
			code := binary.BigEndian.Uint32(payload[:4])
			switch code {
			case 0:
			case 3:
				if !c.useTLS {
					return errors.New("PostgreSQL 明文密码认证需要启用 TLS")
				}
				if err := c.writeMessage('p', append([]byte(password), 0)); err != nil {
					return err
				}
			case 5:
				if len(payload) < 8 {
					return errors.New("PostgreSQL MD5 认证缺少 salt")
				}
				if err := c.writeMessage('p', append([]byte(pgMD5Password(password, username, payload[4:8])), 0)); err != nil {
					return err
				}
			case 10:
				mechs := parsePGCStringList(payload[4:])
				if !containsString(mechs, "SCRAM-SHA-256") {
					return errors.New("PostgreSQL 不支持所列 SASL 认证方式")
				}
				scram, err = newPGScram(password)
				if err != nil {
					return err
				}
				initial := scram.clientFirst()
				var msg []byte
				msg = append(msg, "SCRAM-SHA-256\x00"...)
				msg = binary.BigEndian.AppendUint32(msg, uint32(len(initial)))
				msg = append(msg, initial...)
				if err := c.writeMessage('p', msg); err != nil {
					return err
				}
			case 11:
				if scram == nil {
					return errors.New("PostgreSQL 未预期的 SASL 继续消息")
				}
				final, err := scram.handleServerFirst(string(payload[4:]))
				if err != nil {
					return err
				}
				if err := c.writeMessage('p', []byte(final)); err != nil {
					return err
				}
			case 12:
				if scram == nil {
					return errors.New("PostgreSQL 未预期的 SASL 结束消息")
				}
				if err := scram.verifyServerFinal(string(payload[4:])); err != nil {
					return err
				}
			default:
				return fmt.Errorf("PostgreSQL 认证方式 %d 不受支持", code)
			}
		case 'E':
			return pgErrorFromPayload(payload)
		case 'Z':
			return nil
		case 'S', 'K', 'N':
		default:
			return fmt.Errorf("PostgreSQL 启动阶段收到未预期消息 %q", typ)
		}
	}
}

func appendPGParam(body []byte, key, value string) []byte {
	body = append(body, key...)
	body = append(body, 0)
	body = append(body, value...)
	body = append(body, 0)
	return body
}

func parsePGCStringList(raw []byte) []string {
	parts := strings.Split(string(raw), "\x00")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func containsString(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func pgMD5Password(password, username string, salt []byte) string {
	first := md5.Sum([]byte(password + username))
	firstHex := hex.EncodeToString(first[:])
	second := md5.Sum(append([]byte(firstHex), salt...))
	return "md5" + hex.EncodeToString(second[:])
}

type pgScram struct {
	password          string
	clientNonce       string
	clientFirstBare   string
	expectedServerSig []byte
}

func newPGScram(password string) (*pgScram, error) {
	nonceBytes, err := randomBytes(18)
	if err != nil {
		return nil, err
	}
	nonce := base64.RawStdEncoding.EncodeToString(nonceBytes)
	return &pgScram{password: password, clientNonce: nonce, clientFirstBare: "n=,r=" + nonce}, nil
}

func (s *pgScram) clientFirst() []byte {
	return []byte("n,," + s.clientFirstBare)
}

func (s *pgScram) handleServerFirst(serverFirst string) (string, error) {
	var nonce, saltB64, iterRaw string
	for _, part := range strings.Split(serverFirst, ",") {
		if strings.HasPrefix(part, "r=") {
			nonce = part[2:]
		} else if strings.HasPrefix(part, "s=") {
			saltB64 = part[2:]
		} else if strings.HasPrefix(part, "i=") {
			iterRaw = part[2:]
		}
	}
	if !strings.HasPrefix(nonce, s.clientNonce) {
		return "", errors.New("PostgreSQL SCRAM nonce 不匹配")
	}
	salt, err := base64.StdEncoding.DecodeString(saltB64)
	if err != nil || len(salt) == 0 {
		return "", errors.New("PostgreSQL SCRAM salt 无效")
	}
	iter, err := strconv.Atoi(iterRaw)
	if err != nil || iter < 1 || iter > 1_000_000 {
		return "", errors.New("PostgreSQL SCRAM 迭代次数无效")
	}
	salted, err := pbkdf2.Key(sha256.New, s.password, salt, iter, 32)
	if err != nil {
		return "", err
	}
	clientKey := pgHMACSHA256(salted, []byte("Client Key"))
	storedKey := sha256.Sum256(clientKey)
	clientFinalWithoutProof := "c=biws,r=" + nonce
	authMessage := s.clientFirstBare + "," + serverFirst + "," + clientFinalWithoutProof
	clientSig := pgHMACSHA256(storedKey[:], []byte(authMessage))
	proof := make([]byte, len(clientKey))
	for i := range clientKey {
		proof[i] = clientKey[i] ^ clientSig[i]
	}
	serverKey := pgHMACSHA256(salted, []byte("Server Key"))
	s.expectedServerSig = pgHMACSHA256(serverKey, []byte(authMessage))
	return clientFinalWithoutProof + ",p=" + base64.StdEncoding.EncodeToString(proof), nil
}

func (s *pgScram) verifyServerFinal(serverFinal string) error {
	for _, part := range strings.Split(serverFinal, ",") {
		if !strings.HasPrefix(part, "v=") {
			continue
		}
		got, err := base64.StdEncoding.DecodeString(part[2:])
		if err != nil || !hmac.Equal(got, s.expectedServerSig) {
			return errors.New("PostgreSQL SCRAM 服务端签名校验失败")
		}
		return nil
	}
	return errors.New("PostgreSQL SCRAM 缺少服务端签名")
}

func pgHMACSHA256(key, msg []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(msg)
	return mac.Sum(nil)
}

func (c *pgConn) SetDeadline(t time.Time) error {
	return c.conn.SetDeadline(t)
}

func (c *pgConn) Close() error {
	return c.conn.Close()
}

func (c *pgConn) readMessage() (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(c.r, header[:]); err != nil {
		return 0, nil, err
	}
	length := int(binary.BigEndian.Uint32(header[1:5]))
	if length < 4 || length > 64<<20 {
		return 0, nil, errors.New("PostgreSQL 消息长度无效")
	}
	body := make([]byte, length-4)
	if _, err := io.ReadFull(c.r, body); err != nil {
		return 0, nil, err
	}
	return header[0], body, nil
}

func (c *pgConn) writeMessage(typ byte, body []byte) error {
	var header [5]byte
	header[0] = typ
	binary.BigEndian.PutUint32(header[1:5], uint32(len(body)+4))
	if _, err := c.w.Write(header[:]); err != nil {
		return err
	}
	if _, err := c.w.Write(body); err != nil {
		return err
	}
	return c.w.Flush()
}

func (c *pgConn) Query(query string, limits dbResultLimits) (DBResult, error) {
	res := DBResult{Engine: EnginePostgres}
	if err := c.writeMessage('Q', append([]byte(query), 0)); err != nil {
		return res, err
	}
	totalBytes := 0
	for {
		typ, payload, err := c.readMessage()
		if err != nil {
			return res, err
		}
		switch typ {
		case 'T':
			cols, err := parsePGRowDescription(payload)
			if err != nil {
				return res, err
			}
			res.Columns = cols
		case 'D':
			if len(res.Columns) == 0 {
				return res, errors.New("PostgreSQL 数据行缺少列描述")
			}
			row, rowBytes, err := parsePGDataRow(payload, len(res.Columns), limits.MaxCellBytes)
			if err != nil {
				return res, err
			}
			if limits.MaxRows > 0 && len(res.Rows) >= limits.MaxRows ||
				limits.MaxBytes > 0 && totalBytes+rowBytes > limits.MaxBytes {
				res.Truncated = true
				res.RowCount = len(res.Rows)
				_ = c.Close()
				return res, nil
			}
			res.Rows = append(res.Rows, row)
			totalBytes += rowBytes
		case 'C':
			tag := strings.TrimRight(string(payload), "\x00")
			res.CommandTag = tag
			res.AffectedRows = parseCommandRows(tag)
		case 'E':
			return res, pgErrorFromPayload(payload)
		case 'I':
		case 'Z':
			res.RowCount = len(res.Rows)
			return res, nil
		case 'N', 'S', 'A', 'K':
		default:
			return res, fmt.Errorf("PostgreSQL 查询阶段收到未预期消息 %q", typ)
		}
	}
}

func parsePGRowDescription(payload []byte) ([]string, error) {
	if len(payload) < 2 {
		return nil, errors.New("PostgreSQL RowDescription 不完整")
	}
	count := int(binary.BigEndian.Uint16(payload[:2]))
	off := 2
	cols := make([]string, 0, count)
	for range count {
		end := -1
		for i := off; i < len(payload); i++ {
			if payload[i] == 0 {
				end = i
				break
			}
		}
		if end < 0 {
			return nil, errors.New("PostgreSQL 列名未终止")
		}
		cols = append(cols, string(payload[off:end]))
		off = end + 1
		if off+18 > len(payload) {
			return nil, errors.New("PostgreSQL 列描述不完整")
		}
		off += 18
	}
	return cols, nil
}

func parsePGDataRow(payload []byte, colCount, maxCellBytes int) ([]any, int, error) {
	if len(payload) < 2 {
		return nil, 0, errors.New("PostgreSQL DataRow 不完整")
	}
	count := int(binary.BigEndian.Uint16(payload[:2]))
	if count != colCount {
		return nil, 0, errors.New("PostgreSQL 列数与数据行不一致")
	}
	off := 2
	row := make([]any, count)
	total := 0
	for i := range count {
		if off+4 > len(payload) {
			return nil, 0, errors.New("PostgreSQL 数据列长度缺失")
		}
		length := int(int32(binary.BigEndian.Uint32(payload[off : off+4])))
		off += 4
		if length == -1 {
			row[i] = nil
			continue
		}
		if length < 0 || off+length > len(payload) {
			return nil, 0, errors.New("PostgreSQL 数据列长度无效")
		}
		if maxCellBytes > 0 && length > maxCellBytes {
			return nil, 0, errors.New("PostgreSQL 单字段超过上限")
		}
		row[i] = string(payload[off : off+length])
		off += length
		total += length
	}
	return row, total, nil
}

func pgErrorFromPayload(payload []byte) error {
	var code, message string
	off := 0
	for off < len(payload) && payload[off] != 0 {
		fieldType := payload[off]
		off++
		end := -1
		for i := off; i < len(payload); i++ {
			if payload[i] == 0 {
				end = i
				break
			}
		}
		if end < 0 {
			break
		}
		value := string(payload[off:end])
		off = end + 1
		switch fieldType {
		case 'C':
			code = value
		case 'M':
			message = value
		}
	}
	if message == "" {
		message = "PostgreSQL 返回未知错误"
	}
	if code != "" {
		return fmt.Errorf("PostgreSQL 错误 (%s): %s", code, message)
	}
	return fmt.Errorf("PostgreSQL 错误: %s", message)
}

func parseCommandRows(tag string) int64 {
	fields := strings.Fields(tag)
	if len(fields) == 0 {
		return 0
	}
	last := fields[len(fields)-1]
	n, err := strconv.ParseInt(last, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
