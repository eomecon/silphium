package access

import (
	"bufio"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const (
	mysqlClientLongPassword       = 0x00000001
	mysqlClientLongFlag           = 0x00000004
	mysqlClientConnectWithDB      = 0x00000008
	mysqlClientProtocol41         = 0x00000200
	mysqlClientTransactions       = 0x00002000
	mysqlClientSecureConnection   = 0x00008000
	mysqlClientPluginAuth         = 0x00080000
	mysqlMaxPacketPayload         = 0xffffff
	mysqlAuthPluginNativePassword = "mysql_native_password"
	mysqlAuthPluginCachingSHA2    = "caching_sha2_password"
	mysqlAuthPluginSHA256         = "sha256_password"
)

type mysqlConn struct {
	conn     net.Conn
	r        *bufio.Reader
	w        *bufio.Writer
	seq      byte
	plugin   string
	password string
	useTLS   bool
}

type mysqlHandshake struct {
	caps     uint32
	charset  byte
	scramble []byte
	plugin   string
}

func newMySQLSession(conn net.Conn, username, password, database, serverName string, useTLS bool) (dbSession, error) {
	c := &mysqlConn{
		conn: conn, r: bufio.NewReader(conn), w: bufio.NewWriter(conn),
		password: password, useTLS: useTLS,
	}
	hsPkt, err := c.readPacket()
	if err != nil {
		return nil, err
	}
	hs, err := parseMySQLHandshake(hsPkt)
	if err != nil {
		return nil, err
	}
	if hs.caps&mysqlClientProtocol41 == 0 || hs.caps&mysqlClientSecureConnection == 0 {
		return nil, errors.New("目标 MySQL 服务器版本过旧，缺少安全认证能力")
	}
	clientCaps := uint32(mysqlClientLongPassword | mysqlClientProtocol41 |
		mysqlClientLongFlag | mysqlClientTransactions | mysqlClientSecureConnection)
	if hs.caps&mysqlClientPluginAuth != 0 {
		clientCaps |= mysqlClientPluginAuth
	}
	if database != "" {
		if hs.caps&mysqlClientConnectWithDB == 0 {
			return nil, errors.New("目标 MySQL 服务器不支持指定 database")
		}
		clientCaps |= mysqlClientConnectWithDB
	}
	if useTLS {
		if hs.caps&clientSSLFlag() == 0 {
			return nil, errors.New("目标 MySQL 不支持 TLS")
		}
		if c.r.Buffered() != 0 {
			return nil, errors.New("MySQL 握手缓冲异常")
		}
		clientCaps |= clientSSLFlag()
		sslReq := make([]byte, 32)
		binary.LittleEndian.PutUint32(sslReq[0:4], clientCaps)
		binary.LittleEndian.PutUint32(sslReq[4:8], 1<<24)
		sslReq[8] = 45
		if err := c.writePacket(sslReq); err != nil {
			return nil, err
		}
		tlsConn := tls.Client(c.conn, &tls.Config{
			ServerName: serverName,
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.Handshake(); err != nil {
			return nil, fmt.Errorf("MySQL TLS 握手失败: %w", err)
		}
		c.conn = tlsConn
		c.r = bufio.NewReader(tlsConn)
		c.w = bufio.NewWriter(tlsConn)
	}
	plugin := hs.plugin
	if plugin == "" {
		plugin = mysqlAuthPluginNativePassword
	}
	c.plugin = plugin
	authResp, err := mysqlAuthResponse(plugin, password, hs.scramble, useTLS)
	if err != nil {
		return nil, err
	}
	resp := make([]byte, 0, 64+len(username)+len(database)+len(plugin))
	resp = binary.LittleEndian.AppendUint32(resp, clientCaps)
	resp = binary.LittleEndian.AppendUint32(resp, 1<<24)
	resp = append(resp, 45)
	resp = append(resp, make([]byte, 23)...)
	resp = appendMySQLCString(resp, username)
	resp = appendMySQLLenEncString(resp, authResp)
	if clientCaps&mysqlClientConnectWithDB != 0 {
		resp = appendMySQLCString(resp, database)
	}
	if clientCaps&mysqlClientPluginAuth != 0 {
		resp = appendMySQLCString(resp, plugin)
	}
	if err := c.writePacket(resp); err != nil {
		return nil, err
	}
	if err := c.authenticate(); err != nil {
		return nil, err
	}
	return c, nil
}

func clientSSLFlag() uint32 { return 0x00000800 }

func parseMySQLHandshake(pkt []byte) (mysqlHandshake, error) {
	if len(pkt) < 1 {
		return mysqlHandshake{}, errors.New("MySQL 握手包为空")
	}
	if pkt[0] == 0xff {
		return mysqlHandshake{}, parseMySQLError(pkt)
	}
	if pkt[0] != 0x0a && pkt[0] != 0x09 {
		return mysqlHandshake{}, fmt.Errorf("MySQL 协议版本不受支持: %d", pkt[0])
	}
	var hs mysqlHandshake
	off := 1
	if _, ok := readMySQLCString(pkt, &off); !ok {
		return hs, errors.New("MySQL 握手 server version 缺失")
	}
	if off+4+8+1+2 > len(pkt) {
		return hs, errors.New("MySQL 握手包不完整")
	}
	off += 4
	part1 := append([]byte(nil), pkt[off:off+8]...)
	off += 8
	off++ // filler
	lower := uint32(binary.LittleEndian.Uint16(pkt[off : off+2]))
	off += 2
	hs.caps = lower
	hs.charset = 45
	hs.plugin = mysqlAuthPluginNativePassword
	if off >= len(pkt) {
		hs.scramble = part1
		return hs, nil
	}
	if off+1+2+2+1+10 > len(pkt) {
		return hs, errors.New("MySQL 握手扩展字段不完整")
	}
	hs.charset = pkt[off]
	off++
	off += 2 // status
	upper := uint32(binary.LittleEndian.Uint16(pkt[off : off+2]))
	off += 2
	hs.caps |= upper << 16
	authDataLen := int(pkt[off])
	off++
	off += 10
	var part2 []byte
	if hs.caps&mysqlClientSecureConnection != 0 {
		secondLen := 13
		if authDataLen > 8 {
			secondLen = authDataLen - 8
		}
		if secondLen < 13 {
			secondLen = 13
		}
		if off+secondLen > len(pkt) {
			secondLen = len(pkt) - off
		}
		if secondLen > 0 {
			part2 = pkt[off : off+secondLen]
			off += secondLen
		}
	}
	if hs.caps&mysqlClientPluginAuth != 0 && off < len(pkt) {
		if name, ok := readMySQLCString(pkt, &off); ok && name != "" {
			hs.plugin = name
		}
	}
	scramble := append(append([]byte(nil), part1...), part2...)
	scramble = trimTrailingNUL(scramble)
	if len(scramble) > 20 {
		scramble = scramble[:20]
	}
	hs.scramble = scramble
	return hs, nil
}

func trimTrailingNUL(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	return b
}

func mysqlAuthResponse(plugin, password string, scramble []byte, useTLS bool) ([]byte, error) {
	if password == "" {
		return nil, nil
	}
	switch plugin {
	case mysqlAuthPluginNativePassword:
		stage1 := sha1.Sum([]byte(password))
		stage2 := sha1.Sum(stage1[:])
		h := sha1.New()
		h.Write(scramble)
		h.Write(stage2[:])
		scrambled := h.Sum(nil)
		out := make([]byte, len(stage1))
		for i := range stage1 {
			out[i] = stage1[i] ^ scrambled[i]
		}
		return out, nil
	case mysqlAuthPluginCachingSHA2:
		stage1 := sha256.Sum256([]byte(password))
		stage2 := sha256.Sum256(stage1[:])
		h := sha256.New()
		h.Write(stage2[:])
		h.Write(scramble)
		scrambled := h.Sum(nil)
		out := make([]byte, len(stage1))
		for i := range stage1 {
			out[i] = stage1[i] ^ scrambled[i]
		}
		return out, nil
	case mysqlAuthPluginSHA256:
		if !useTLS {
			return nil, errors.New("MySQL sha256_password 认证需要启用 TLS")
		}
		return append([]byte(password), 0), nil
	default:
		return nil, fmt.Errorf("MySQL 认证插件 %s 不受支持", plugin)
	}
}

func (c *mysqlConn) authenticate() error {
	for {
		pkt, err := c.readPacket()
		if err != nil {
			return err
		}
		if len(pkt) == 0 {
			return errors.New("MySQL 认证响应为空")
		}
		switch pkt[0] {
		case 0x00:
			return nil
		case 0xff:
			return parseMySQLError(pkt)
		case 0xfe:
			if len(pkt) < 2 {
				return errors.New("MySQL 认证切换消息无效")
			}
			off := 1
			plugin, ok := readMySQLCString(pkt, &off)
			if !ok || plugin == "" {
				return errors.New("MySQL 认证切换缺少插件名")
			}
			scramble := trimTrailingNUL(pkt[off:])
			if len(scramble) > 20 {
				scramble = scramble[:20]
			}
			c.plugin = plugin
			resp, err := mysqlAuthResponse(plugin, c.password, scramble, c.useTLS)
			if err != nil {
				return err
			}
			if err := c.writePacket(resp); err != nil {
				return err
			}
		case 0x01:
			data := pkt[1:]
			if c.plugin == mysqlAuthPluginCachingSHA2 {
				if len(data) == 1 && data[0] == 0x03 {
					continue
				}
				if len(data) == 1 && data[0] == 0x04 {
					if !c.useTLS {
						return errors.New("MySQL caching_sha2_password 完整认证需要启用 TLS")
					}
					if err := c.writePacket(append([]byte(c.password), 0)); err != nil {
						return err
					}
					continue
				}
			}
			if c.plugin == mysqlAuthPluginSHA256 {
				return errors.New("MySQL sha256_password 服务端交换不受支持")
			}
			return errors.New("MySQL 返回未支持的身份认证数据")
		default:
			return fmt.Errorf("MySQL 认证阶段收到未预期包 0x%02x", pkt[0])
		}
	}
}

func (c *mysqlConn) SetDeadline(t time.Time) error {
	return c.conn.SetDeadline(t)
}

func (c *mysqlConn) Close() error {
	return c.conn.Close()
}

func (c *mysqlConn) readPacket() ([]byte, error) {
	var full []byte
	var lastSeq byte
	for {
		var header [4]byte
		if _, err := io.ReadFull(c.r, header[:]); err != nil {
			return nil, err
		}
		length := int(header[0]) | int(header[1])<<8 | int(header[2])<<16
		lastSeq = header[3]
		if length > 64<<20 {
			return nil, errors.New("MySQL 包长度无效")
		}
		chunk := make([]byte, length)
		if length > 0 {
			if _, err := io.ReadFull(c.r, chunk); err != nil {
				return nil, err
			}
		}
		full = append(full, chunk...)
		if length < mysqlMaxPacketPayload {
			break
		}
	}
	c.seq = lastSeq + 1
	return full, nil
}

func (c *mysqlConn) writePacket(payload []byte) error {
	for {
		chunk := payload
		if len(chunk) > mysqlMaxPacketPayload {
			chunk = chunk[:mysqlMaxPacketPayload]
		}
		var header [4]byte
		header[0] = byte(len(chunk))
		header[1] = byte(len(chunk) >> 8)
		header[2] = byte(len(chunk) >> 16)
		header[3] = c.seq
		c.seq++
		if _, err := c.w.Write(header[:]); err != nil {
			return err
		}
		if len(chunk) > 0 {
			if _, err := c.w.Write(chunk); err != nil {
				return err
			}
		}
		payload = payload[len(chunk):]
		if len(payload) == 0 {
			return c.w.Flush()
		}
	}
}

func (c *mysqlConn) Query(query string, limits dbResultLimits) (DBResult, error) {
	res := DBResult{Engine: EngineMySQL}
	c.seq = 0
	if err := c.writePacket(append([]byte{0x03}, []byte(query)...)); err != nil {
		return res, err
	}
	pkt, err := c.readPacket()
	if err != nil {
		return res, err
	}
	if len(pkt) == 0 {
		return res, errors.New("MySQL 查询响应为空")
	}
	switch pkt[0] {
	case 0x00:
		if err := parseMySQLOK(pkt, &res); err != nil {
			return res, err
		}
		return res, nil
	case 0xff:
		return res, parseMySQLError(pkt)
	case 0xfb:
		return res, errors.New("不支持 MySQL LOCAL INFILE")
	}
	colCount, _, ok := readMySQLLenEncInt(pkt)
	if !ok || colCount <= 0 || colCount > 4096 {
		return res, errors.New("MySQL 列数无效")
	}
	columns := int(colCount)
	res.Columns = make([]string, columns)
	for i := range columns {
		colPkt, err := c.readPacket()
		if err != nil {
			return res, err
		}
		if len(colPkt) > 0 && colPkt[0] == 0xff {
			return res, parseMySQLError(colPkt)
		}
		res.Columns[i] = parseMySQLColumnName(colPkt)
	}
	// Column definitions are terminated by an EOF packet (or OK when
	// CLIENT_DEPRECATE_EOF is negotiated).
	term, err := c.readPacket()
	if err != nil {
		return res, err
	}
	if len(term) > 0 && term[0] == 0xff {
		return res, parseMySQLError(term)
	}
	if !isMySQLEOF(term) && (len(term) == 0 || term[0] != 0x00) {
		return res, errors.New("MySQL 列定义结束包无效")
	}
	totalBytes := 0
	for {
		rowPkt, err := c.readPacket()
		if err != nil {
			return res, err
		}
		if len(rowPkt) == 0 {
			return res, errors.New("MySQL 数据行包为空")
		}
		if rowPkt[0] == 0xff {
			return res, parseMySQLError(rowPkt)
		}
		if isMySQLEOF(rowPkt) {
			res.RowCount = len(res.Rows)
			return res, nil
		}
		row, rowBytes, err := parseMySQLTextRow(rowPkt, columns, limits.MaxCellBytes)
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
	}
}

func isMySQLEOF(pkt []byte) bool {
	return len(pkt) > 0 && pkt[0] == 0xfe && len(pkt) < 9
}

func parseMySQLOK(pkt []byte, res *DBResult) error {
	off := 1
	affected, n, ok := readMySQLLenEncInt(pkt[off:])
	if !ok {
		return errors.New("MySQL OK 包不完整")
	}
	off += n
	if _, _, ok = readMySQLLenEncInt(pkt[off:]); !ok {
		return errors.New("MySQL OK 包不完整")
	}
	res.AffectedRows = int64(affected)
	res.CommandTag = "OK"
	res.RowCount = 0
	return nil
}

func parseMySQLColumnName(pkt []byte) string {
	off := 0
	var name string
	for i := 0; i < 6; i++ {
		val, next, ok := readMySQLLenEncBytesAt(pkt, off)
		if !ok {
			return ""
		}
		off = next
		if i == 4 {
			name = string(val)
		}
	}
	return name
}

func parseMySQLTextRow(pkt []byte, colCount, maxCellBytes int) ([]any, int, error) {
	off := 0
	row := make([]any, colCount)
	total := 0
	for i := range colCount {
		if off >= len(pkt) {
			return nil, 0, errors.New("MySQL 数据行列数不足")
		}
		if pkt[off] == 0xfb {
			row[i] = nil
			off++
			continue
		}
		val, next, ok := readMySQLLenEncBytesAt(pkt, off)
		if !ok {
			return nil, 0, errors.New("MySQL 数据列长度无效")
		}
		off = next
		if maxCellBytes > 0 && len(val) > maxCellBytes {
			return nil, 0, errors.New("MySQL 单字段超过上限")
		}
		row[i] = string(val)
		total += len(val)
	}
	return row, total, nil
}

func parseMySQLError(pkt []byte) error {
	if len(pkt) < 3 || pkt[0] != 0xff {
		return errors.New("MySQL 错误包无效")
	}
	code := binary.LittleEndian.Uint16(pkt[1:3])
	msg := ""
	if len(pkt) >= 9 && pkt[3] == '#' {
		msg = string(pkt[9:])
	} else if len(pkt) > 3 {
		msg = string(pkt[3:])
	}
	if msg == "" {
		msg = "未知错误"
	}
	return fmt.Errorf("MySQL 错误 (%d): %s", code, msg)
}

func readMySQLLenEncInt(b []byte) (uint64, int, bool) {
	if len(b) == 0 {
		return 0, 0, false
	}
	switch b[0] {
	case 0xfc:
		if len(b) < 3 {
			return 0, 0, false
		}
		return uint64(binary.LittleEndian.Uint16(b[1:3])), 3, true
	case 0xfd:
		if len(b) < 4 {
			return 0, 0, false
		}
		return uint64(b[1]) | uint64(b[2])<<8 | uint64(b[3])<<16, 4, true
	case 0xfe:
		if len(b) < 9 {
			return 0, 0, false
		}
		return binary.LittleEndian.Uint64(b[1:9]), 9, true
	case 0xfb, 0xff:
		return 0, 0, false
	default:
		return uint64(b[0]), 1, true
	}
}

func readMySQLLenEncBytesAt(b []byte, off int) ([]byte, int, bool) {
	if off < 0 || off >= len(b) {
		return nil, off, false
	}
	if b[off] == 0xfb {
		return nil, off + 1, false
	}
	length, n, ok := readMySQLLenEncInt(b[off:])
	if !ok {
		return nil, off, false
	}
	start := off + n
	end := start + int(length)
	if end < start || end > len(b) {
		return nil, off, false
	}
	return b[start:end], end, true
}

func appendMySQLLenEncString(dst, s []byte) []byte {
	n := len(s)
	switch {
	case n < 0xfb:
		dst = append(dst, byte(n))
	case n <= 0xffff:
		dst = append(dst, 0xfc, byte(n), byte(n>>8))
	case n <= 0xffffff:
		dst = append(dst, 0xfd, byte(n), byte(n>>8), byte(n>>16))
	default:
		var buf [8]byte
		binary.LittleEndian.PutUint64(buf[:], uint64(n))
		dst = append(dst, 0xfe)
		dst = append(dst, buf[:]...)
	}
	return append(dst, s...)
}

func appendMySQLCString(dst []byte, s string) []byte {
	dst = append(dst, s...)
	return append(dst, 0)
}

func readMySQLCString(b []byte, off *int) (string, bool) {
	if *off < 0 || *off >= len(b) {
		return "", false
	}
	start := *off
	for i := start; i < len(b); i++ {
		if b[i] == 0 {
			*off = i + 1
			return string(b[start:i]), true
		}
	}
	return "", false
}
