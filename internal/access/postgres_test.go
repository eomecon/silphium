package access

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
)

func pgTestWrite(t *testing.T, w io.Writer, typ byte, body []byte) {
	t.Helper()
	var header [5]byte
	header[0] = typ
	binary.BigEndian.PutUint32(header[1:], uint32(len(body)+4))
	if _, err := w.Write(header[:]); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatalf("write body: %v", err)
	}
}

func pgTestRead(t *testing.T, r *bufio.Reader) (byte, []byte) {
	t.Helper()
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		t.Fatalf("read header: %v", err)
	}
	length := int(binary.BigEndian.Uint32(header[1:]))
	body := make([]byte, length-4)
	if _, err := io.ReadFull(r, body); err != nil {
		t.Fatalf("read body: %v", err)
	}
	return header[0], body
}

func pgTestReadStartup(t *testing.T, r io.Reader) []byte {
	t.Helper()
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		t.Fatalf("read startup len: %v", err)
	}
	length := int(binary.BigEndian.Uint32(lenBuf[:]))
	body := make([]byte, length-4)
	if _, err := io.ReadFull(r, body); err != nil {
		t.Fatalf("read startup body: %v", err)
	}
	if len(body) < 4 || binary.BigEndian.Uint32(body[:4]) != 196608 {
		t.Fatalf("unexpected startup body: %q", body)
	}
	return body
}

func pgTestRowDescription(names ...string) []byte {
	body := make([]byte, 0, 2+len(names)*32)
	body = binary.BigEndian.AppendUint16(body, uint16(len(names)))
	for _, name := range names {
		body = append(body, name...)
		body = append(body, 0)
		body = append(body, make([]byte, 18)...)
	}
	return body
}

func pgTestDataRow(values ...string) []byte {
	body := make([]byte, 0, 2+len(values)*8)
	body = binary.BigEndian.AppendUint16(body, uint16(len(values)))
	for _, value := range values {
		body = binary.BigEndian.AppendUint32(body, uint32(len(value)))
		body = append(body, value...)
	}
	return body
}

func TestPostgresSessionMD5Query(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	serverErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer func() { _ = conn.Close() }()
		r := bufio.NewReader(conn)
		startup := pgTestReadStartup(t, r)
		if !bytes.Contains(startup, []byte("user\x00appuser\x00")) ||
			!bytes.Contains(startup, []byte("database\x00appdb\x00")) {
			serverErr <- fmt.Errorf("startup missing user/database: %q", startup)
			return
		}
		salt := []byte{1, 2, 3, 4}
		pgTestWrite(t, conn, 'R', []byte{0, 0, 0, 5, salt[0], salt[1], salt[2], salt[3]})
		typ, payload := pgTestRead(t, r)
		if typ != 'p' || string(payload) != pgMD5Password("pw", "appuser", salt)+"\x00" {
			serverErr <- fmt.Errorf("password message = %q %q", typ, payload)
			return
		}
		pgTestWrite(t, conn, 'R', []byte{0, 0, 0, 0})
		pgTestWrite(t, conn, 'Z', []byte{'I'})
		typ, payload = pgTestRead(t, r)
		if typ != 'Q' || string(payload) != "SELECT id, name FROM users\x00" {
			serverErr <- fmt.Errorf("query message = %q %q", typ, payload)
			return
		}
		pgTestWrite(t, conn, 'T', pgTestRowDescription("id", "name"))
		pgTestWrite(t, conn, 'D', pgTestDataRow("1", "alice"))
		pgTestWrite(t, conn, 'C', []byte("SELECT 1\x00"))
		pgTestWrite(t, conn, 'Z', []byte{'I'})
		serverErr <- nil
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	sess, err := newPostgresSession(conn, "appuser", "pw", "appdb", "127.0.0.1", false)
	if err != nil {
		t.Fatalf("newPostgresSession: %v", err)
	}
	defer func() { _ = sess.Close() }()
	res, err := sess.Query("SELECT id, name FROM users", dbResultLimits{MaxRows: 10, MaxCellBytes: 1024})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
	if len(res.Columns) != 2 || res.Columns[0] != "id" || res.Columns[1] != "name" {
		t.Fatalf("columns = %v", res.Columns)
	}
	if res.RowCount != 1 || len(res.Rows) != 1 || res.Rows[0][0] != "1" || res.Rows[0][1] != "alice" {
		t.Fatalf("rows = %#v", res.Rows)
	}
	if res.CommandTag != "SELECT 1" || res.AffectedRows != 1 || res.Truncated {
		t.Fatalf("result = %+v", res)
	}
}

func TestPostgresSessionSCRAM(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	const password = "scram-secret"
	serverErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer func() { _ = conn.Close() }()
		r := bufio.NewReader(conn)
		pgTestReadStartup(t, r)
		pgTestWrite(t, conn, 'R', []byte{0, 0, 0, 10, 'S', 'C', 'R', 'A', 'M', '-', 'S', 'H', 'A', '-', '2', '5', '6', 0, 0})
		typ, payload := pgTestRead(t, r)
		if typ != 'p' {
			serverErr <- fmt.Errorf("initial response type = %q", typ)
			return
		}
		rest := payload[len("SCRAM-SHA-256\x00"):]
		if len(rest) < 4 {
			serverErr <- fmt.Errorf("initial response too short")
			return
		}
		initLen := int(binary.BigEndian.Uint32(rest[:4]))
		clientFirst := string(rest[4 : 4+initLen])
		if !strings.HasPrefix(clientFirst, "n,,") {
			serverErr <- fmt.Errorf("client first = %q", clientFirst)
			return
		}
		clientFirstBare := clientFirst[3:]
		clientNonce := ""
		for _, part := range strings.Split(clientFirstBare, ",") {
			if strings.HasPrefix(part, "r=") {
				clientNonce = part[2:]
			}
		}
		if clientNonce == "" {
			serverErr <- fmt.Errorf("client nonce missing")
			return
		}
		salt := make([]byte, 16)
		if _, err := rand.Read(salt); err != nil {
			serverErr <- err
			return
		}
		const iterations = 4096
		serverFirst := fmt.Sprintf("r=%sserver,s=%s,i=%d", clientNonce, base64.StdEncoding.EncodeToString(salt), iterations)
		body := []byte{0, 0, 0, 11}
		body = append(body, serverFirst...)
		pgTestWrite(t, conn, 'R', body)
		typ, payload = pgTestRead(t, r)
		if typ != 'p' {
			serverErr <- fmt.Errorf("final response type = %q", typ)
			return
		}
		clientFinal := string(payload)
		idx := strings.LastIndex(clientFinal, ",p=")
		if idx < 0 {
			serverErr <- fmt.Errorf("client final missing proof: %q", clientFinal)
			return
		}
		clientFinalWithoutProof := clientFinal[:idx]
		gotProof, err := base64.StdEncoding.DecodeString(clientFinal[idx+3:])
		if err != nil {
			serverErr <- err
			return
		}
		salted, err := pbkdf2.Key(sha256.New, password, salt, iterations, 32)
		if err != nil {
			serverErr <- err
			return
		}
		clientKey := pgHMACSHA256(salted, []byte("Client Key"))
		storedKey := sha256.Sum256(clientKey)
		authMessage := clientFirstBare + "," + serverFirst + "," + clientFinalWithoutProof
		sig := pgHMACSHA256(storedKey[:], []byte(authMessage))
		wantProof := make([]byte, len(clientKey))
		for i := range clientKey {
			wantProof[i] = clientKey[i] ^ sig[i]
		}
		if !hmac.Equal(gotProof, wantProof) {
			serverErr <- fmt.Errorf("client proof mismatch")
			return
		}
		serverKey := pgHMACSHA256(salted, []byte("Server Key"))
		serverSig := pgHMACSHA256(serverKey, []byte(authMessage))
		finalBody := []byte{0, 0, 0, 12}
		finalBody = append(finalBody, "v="+base64.StdEncoding.EncodeToString(serverSig)...)
		pgTestWrite(t, conn, 'R', finalBody)
		pgTestWrite(t, conn, 'R', []byte{0, 0, 0, 0})
		pgTestWrite(t, conn, 'Z', []byte{'I'})
		serverErr <- nil
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	sess, err := newPostgresSession(conn, "appuser", password, "appdb", "127.0.0.1", false)
	if err != nil {
		t.Fatalf("newPostgresSession SCRAM: %v", err)
	}
	_ = sess.Close()
	if err := <-serverErr; err != nil {
		t.Fatal(err)
	}
}
