package access

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"testing"
)

func mysqlTestWrite(t *testing.T, w io.Writer, seq byte, payload []byte) {
	t.Helper()
	var header [4]byte
	header[0] = byte(len(payload))
	header[1] = byte(len(payload) >> 8)
	header[2] = byte(len(payload) >> 16)
	header[3] = seq
	if _, err := w.Write(header[:]); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if _, err := w.Write(payload); err != nil {
		t.Fatalf("write payload: %v", err)
	}
}

func mysqlTestRead(t *testing.T, r io.Reader) ([]byte, byte) {
	t.Helper()
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		t.Fatalf("read header: %v", err)
	}
	length := int(header[0]) | int(header[1])<<8 | int(header[2])<<16
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			t.Fatalf("read payload: %v", err)
		}
	}
	return payload, header[3]
}

func mysqlTestHandshake() []byte {
	part1 := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	part2 := []byte{9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 0}
	payload := []byte{0x0a}
	payload = appendMySQLCString(payload, "8.0.0-test")
	payload = binary.LittleEndian.AppendUint32(payload, 1)
	payload = append(payload, part1...)
	payload = append(payload, 0)
	lower := uint16(mysqlClientLongPassword | mysqlClientLongFlag | mysqlClientConnectWithDB |
		mysqlClientProtocol41 | mysqlClientTransactions | mysqlClientSecureConnection)
	payload = binary.LittleEndian.AppendUint16(payload, lower)
	payload = append(payload, 45)
	payload = binary.LittleEndian.AppendUint16(payload, 2)
	payload = binary.LittleEndian.AppendUint16(payload, uint16(mysqlClientPluginAuth>>16))
	payload = append(payload, 21)
	payload = append(payload, make([]byte, 10)...)
	payload = append(payload, part2...)
	payload = appendMySQLCString(payload, mysqlAuthPluginNativePassword)
	return payload
}

func mysqlTestColumnDef(name string) []byte {
	payload := make([]byte, 0, 64)
	for _, s := range []string{"def", "", "users", "users", name, name} {
		payload = appendMySQLLenEncString(payload, []byte(s))
	}
	payload = append(payload, 0x0c)
	payload = binary.LittleEndian.AppendUint16(payload, 45)
	payload = binary.LittleEndian.AppendUint32(payload, 255)
	payload = append(payload, 0xfd)
	payload = binary.LittleEndian.AppendUint16(payload, 0)
	payload = append(payload, 0, 0, 0)
	return payload
}

func TestMySQLSessionNativePasswordQuery(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	const password = "mysql-secret"
	scramble := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
	serverErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer func() { _ = conn.Close() }()
		mysqlTestWrite(t, conn, 0, mysqlTestHandshake())
		resp, seq := mysqlTestRead(t, conn)
		if seq != 1 {
			serverErr <- fmt.Errorf("handshake response seq = %d", seq)
			return
		}
		if len(resp) < 32 {
			serverErr <- fmt.Errorf("handshake response too short")
			return
		}
		off := 32
		username, ok := readMySQLCString(resp, &off)
		if !ok || username != "appuser" {
			serverErr <- fmt.Errorf("username = %q", username)
			return
		}
		authLen, n, ok := readMySQLLenEncInt(resp[off:])
		if !ok || off+n+int(authLen) > len(resp) {
			serverErr <- fmt.Errorf("auth response length invalid")
			return
		}
		off += n
		gotAuth := resp[off : off+int(authLen)]
		off += int(authLen)
		database, ok := readMySQLCString(resp, &off)
		if !ok || database != "appdb" {
			serverErr <- fmt.Errorf("database = %q", database)
			return
		}
		plugin, ok := readMySQLCString(resp, &off)
		if !ok || plugin != mysqlAuthPluginNativePassword {
			serverErr <- fmt.Errorf("plugin = %q", plugin)
			return
		}
		wantAuth, err := mysqlAuthResponse(mysqlAuthPluginNativePassword, password, scramble, false)
		if err != nil {
			serverErr <- err
			return
		}
		if !bytes.Equal(gotAuth, wantAuth) {
			serverErr <- fmt.Errorf("native password token mismatch")
			return
		}
		mysqlTestWrite(t, conn, 2, []byte{0x00, 0x00, 0x00, 0x02, 0x00, 0x00, 0x00})
		queryPkt, seq := mysqlTestRead(t, conn)
		if seq != 0 || len(queryPkt) == 0 || queryPkt[0] != 0x03 ||
			string(queryPkt[1:]) != "SELECT id, name FROM users" {
			serverErr <- fmt.Errorf("query packet = seq %d %q", seq, queryPkt)
			return
		}
		mysqlTestWrite(t, conn, 1, []byte{0x02})
		mysqlTestWrite(t, conn, 2, mysqlTestColumnDef("id"))
		mysqlTestWrite(t, conn, 3, mysqlTestColumnDef("name"))
		mysqlTestWrite(t, conn, 4, []byte{0xfe, 0x00, 0x00, 0x02, 0x00})
		row := appendMySQLLenEncString(nil, []byte("1"))
		row = appendMySQLLenEncString(row, []byte("alice"))
		mysqlTestWrite(t, conn, 5, row)
		mysqlTestWrite(t, conn, 6, []byte{0xfe, 0x00, 0x00, 0x02, 0x00})
		serverErr <- nil
	}()
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	sess, err := newMySQLSession(conn, "appuser", password, "appdb", "127.0.0.1", false)
	if err != nil {
		t.Fatalf("newMySQLSession: %v", err)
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
}

func TestMySQLAuthResponseVectors(t *testing.T) {
	scramble := []byte("0123456789abcdefghij")
	native, err := mysqlAuthResponse(mysqlAuthPluginNativePassword, "secret", scramble, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(native) != sha1.Size {
		t.Fatalf("native token len = %d", len(native))
	}
	caching, err := mysqlAuthResponse(mysqlAuthPluginCachingSHA2, "secret", scramble, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(caching) != 32 {
		t.Fatalf("caching_sha2 token len = %d", len(caching))
	}
	if _, err := mysqlAuthResponse("unknown_plugin", "secret", scramble, false); err == nil {
		t.Fatal("unknown plugin should fail")
	}
	if _, err := mysqlAuthResponse(mysqlAuthPluginSHA256, "secret", scramble, false); err == nil {
		t.Fatal("sha256_password without TLS should fail")
	}
	token, err := mysqlAuthResponse(mysqlAuthPluginSHA256, "secret", scramble, true)
	if err != nil || string(token) != "secret\x00" {
		t.Fatalf("sha256_password TLS token = %q, err = %v", token, err)
	}
}
