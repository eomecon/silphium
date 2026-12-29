package access

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"path"
	"strconv"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type testSFTPHandle struct {
	path string
	dir  bool
	sent bool
}

func (s *testSSHServer) handleTestSFTP(ch interface {
	io.Reader
	io.Writer
	Close() error
}) {
	handles := map[string]*testSFTPHandle{}
	nextHandle := 0
	writePacket := func(typ byte, body []byte) error {
		var header [5]byte
		binary.BigEndian.PutUint32(header[:4], uint32(len(body)+1))
		header[4] = typ
		if _, err := ch.Write(header[:]); err != nil {
			return err
		}
		_, err := ch.Write(body)
		return err
	}
	writeStatus := func(code uint32, msg string) error {
		var body bytes.Buffer
		_ = binary.Write(&body, binary.BigEndian, code)
		putSFTPString(&body, msg)
		putSFTPString(&body, "")
		return writePacket(sftpFXPStatus, body.Bytes())
	}
	writeAttrs := func(buf *bytes.Buffer, size uint64, mode uint32) {
		_ = binary.Write(buf, binary.BigEndian, uint32(0x1|0x4|0x8))
		_ = binary.Write(buf, binary.BigEndian, size)
		_ = binary.Write(buf, binary.BigEndian, mode)
		now := uint32(time.Now().Unix())
		_ = binary.Write(buf, binary.BigEndian, now)
		_ = binary.Write(buf, binary.BigEndian, now)
	}
	for {
		var header [4]byte
		if _, err := io.ReadFull(ch, header[:]); err != nil {
			return
		}
		length := binary.BigEndian.Uint32(header[:])
		if length == 0 || length > sftpMaxPacket {
			return
		}
		payload := make([]byte, length)
		if _, err := io.ReadFull(ch, payload); err != nil {
			return
		}
		typ := payload[0]
		body := payload[1:]
		switch typ {
		case sftpFXPInit:
			var out bytes.Buffer
			_ = binary.Write(&out, binary.BigEndian, uint32(3))
			if err := writePacket(sftpFXPVersion, out.Bytes()); err != nil {
				return
			}
		case sftpFXPOpen:
			remotePath, rest, err := getSFTPString(body)
			if err != nil || len(rest) < 4 {
				_ = writeStatus(4, "bad open")
				continue
			}
			flags := binary.BigEndian.Uint32(rest[:4])
			s.sftpMu.Lock()
			if _, ok := s.sftpFiles[remotePath]; !ok {
				if flags&sftpFlagRead != 0 && flags&(sftpFlagWrite|sftpFlagCreate) == 0 {
					s.sftpMu.Unlock()
					_ = writeStatus(sftpStatusNoEnt, "no such file")
					continue
				}
				if flags&(sftpFlagWrite|sftpFlagCreate) != 0 {
					s.sftpFiles[remotePath] = []byte{}
				}
			}
			if flags&sftpFlagTrunc != 0 {
				s.sftpFiles[remotePath] = []byte{}
			}
			s.sftpMu.Unlock()
			id := "h" + string(rune('0'+nextHandle))
			nextHandle++
			handles[id] = &testSFTPHandle{path: remotePath}
			var out bytes.Buffer
			putSFTPString(&out, id)
			if err := writePacket(sftpFXPHandle, out.Bytes()); err != nil {
				return
			}
		case sftpFXPClose:
			id, _, _ := getSFTPString(body)
			delete(handles, id)
			_ = writeStatus(0, "ok")
		case sftpFXPRead:
			id, rest, err := getSFTPString(body)
			if err != nil || len(rest) < 12 {
				_ = writeStatus(4, "bad read")
				continue
			}
			offset := binary.BigEndian.Uint64(rest[:8])
			want := binary.BigEndian.Uint32(rest[8:12])
			h := handles[id]
			if h == nil {
				_ = writeStatus(4, "bad handle")
				continue
			}
			s.sftpMu.Lock()
			data := s.sftpFiles[h.path]
			s.sftpMu.Unlock()
			if offset >= uint64(len(data)) {
				_ = writeStatus(sftpStatusEOF, "eof")
				continue
			}
			n := min(uint64(want), uint64(len(data))-offset)
			var out bytes.Buffer
			putSFTPString(&out, string(data[offset:offset+n]))
			if err := writePacket(sftpFXPData, out.Bytes()); err != nil {
				return
			}
		case sftpFXPWrite:
			id, rest, err := getSFTPString(body)
			if err != nil || len(rest) < 8 {
				_ = writeStatus(4, "bad write")
				continue
			}
			offset := binary.BigEndian.Uint64(rest[:8])
			data, _, err := getSFTPString(rest[8:])
			if err != nil {
				_ = writeStatus(4, "bad write")
				continue
			}
			h := handles[id]
			if h == nil {
				_ = writeStatus(4, "bad handle")
				continue
			}
			s.sftpMu.Lock()
			cur := append([]byte(nil), s.sftpFiles[h.path]...)
			end := int(offset) + len(data)
			if end > len(cur) {
				cur = append(cur, make([]byte, end-len(cur))...)
			}
			copy(cur[offset:], data)
			s.sftpFiles[h.path] = cur
			s.sftpMu.Unlock()
			_ = writeStatus(0, "ok")
		case sftpFXPOpenDir:
			dirPath, _, _ := getSFTPString(body)
			s.sftpMu.Lock()
			_, hasFile := s.sftpFiles[dirPath]
			s.sftpMu.Unlock()
			if hasFile {
				_ = writeStatus(4, "not a directory")
				continue
			}
			id := "h" + string(rune('0'+nextHandle))
			nextHandle++
			handles[id] = &testSFTPHandle{path: dirPath, dir: true}
			var out bytes.Buffer
			putSFTPString(&out, id)
			_ = writePacket(sftpFXPHandle, out.Bytes())
		case sftpFXPReadDir:
			id, _, _ := getSFTPString(body)
			h := handles[id]
			if h == nil || !h.dir {
				_ = writeStatus(4, "bad handle")
				continue
			}
			if h.sent {
				_ = writeStatus(sftpStatusEOF, "eof")
				continue
			}
			h.sent = true
			type entry struct {
				name string
				dir  bool
				size uint64
			}
			entries := []entry{{name: ".", dir: true}, {name: "..", dir: true}}
			s.sftpMu.Lock()
			for name := range s.sftpFiles {
				if path.Dir(name) == h.path {
					entries = append(entries, entry{name: path.Base(name), size: uint64(len(s.sftpFiles[name]))})
				}
			}
			for dir := range s.sftpDirs {
				if dir != h.path && path.Dir(dir) == h.path {
					entries = append(entries, entry{name: path.Base(dir), dir: true})
				}
			}
			s.sftpMu.Unlock()
			var out bytes.Buffer
			_ = binary.Write(&out, binary.BigEndian, uint32(len(entries)))
			for _, e := range entries {
				putSFTPString(&out, e.name)
				putSFTPString(&out, e.name)
				if e.dir {
					writeAttrs(&out, 0, 040755)
				} else {
					writeAttrs(&out, e.size, 0100644)
				}
			}
			if err := writePacket(sftpFXPName, out.Bytes()); err != nil {
				return
			}
		case sftpFXPStat:
			remotePath, _, _ := getSFTPString(body)
			s.sftpMu.Lock()
			data, fileOK := s.sftpFiles[remotePath]
			dirOK := s.sftpDirs[remotePath]
			s.sftpMu.Unlock()
			switch {
			case fileOK:
				var out bytes.Buffer
				writeAttrs(&out, uint64(len(data)), 0100644)
				_ = writePacket(sftpFXPAttrs, out.Bytes())
			case dirOK:
				var out bytes.Buffer
				writeAttrs(&out, 0, 040755)
				_ = writePacket(sftpFXPAttrs, out.Bytes())
			default:
				_ = writeStatus(sftpStatusNoEnt, "no such file")
			}
		case sftpFXPMkdir:
			remotePath, _, _ := getSFTPString(body)
			s.sftpMu.Lock()
			if _, exists := s.sftpFiles[remotePath]; exists {
				s.sftpMu.Unlock()
				_ = writeStatus(4, "exists")
				continue
			}
			s.sftpDirs[remotePath] = true
			s.sftpMu.Unlock()
			_ = writeStatus(0, "ok")
		case sftpFXPRemove:
			remotePath, _, _ := getSFTPString(body)
			s.sftpMu.Lock()
			if _, exists := s.sftpFiles[remotePath]; !exists {
				s.sftpMu.Unlock()
				_ = writeStatus(sftpStatusNoEnt, "no such file")
				continue
			}
			delete(s.sftpFiles, remotePath)
			s.sftpMu.Unlock()
			_ = writeStatus(0, "ok")
		case sftpFXPRename:
			from, rest, err := getSFTPString(body)
			if err != nil {
				_ = writeStatus(4, "bad rename")
				continue
			}
			to, _, err := getSFTPString(rest)
			if err != nil {
				_ = writeStatus(4, "bad rename")
				continue
			}
			s.sftpMu.Lock()
			data, exists := s.sftpFiles[from]
			if !exists {
				s.sftpMu.Unlock()
				_ = writeStatus(sftpStatusNoEnt, "no such file")
				continue
			}
			delete(s.sftpFiles, from)
			s.sftpFiles[to] = data
			s.sftpMu.Unlock()
			_ = writeStatus(0, "ok")
		default:
			_ = writeStatus(8, "unsupported")
		}
	}
}

func dialTrustedTestServer(t *testing.T, server *testSSHServer) *ssh.Client {
	t.Helper()
	target := testTarget(server)
	address := targetAddress(target)
	fingerprint := ssh.FingerprintSHA256(server.signer.PublicKey())
	trusted := fakeHostKeyLookup{keys: []HostKey{{Address: address, Fingerprint: fingerprint, Status: HostKeyTrusted}}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	verifier := newHostKeyVerifier(ctx, trusted, address)
	client, _, err := dialSSH(ctx, target, testAccount(), SecretMaterial{Password: "pw"}, verifier, 2*time.Second)
	if err != nil {
		t.Fatalf("dial test server: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestRunSFTPOperations(t *testing.T) {
	server := startTestSSHServer(t, "pw")
	client := dialTrustedTestServer(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, in, out, truncated, err := runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "download", RemotePath: "/hello.txt",
	}, 1024)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if string(res.Content) != "hello sftp" || out != 10 || in != 0 || truncated {
		t.Fatalf("download result = %+v in=%d out=%d truncated=%t", res, in, out, truncated)
	}

	res, in, _, _, err = runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "upload", RemotePath: "/uploaded.txt", Content: []byte("new content"),
	}, 1024)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	if res.Size != len("new content") || in != len("new content") || res.SHA256 == "" {
		t.Fatalf("upload result = %+v in=%d", res, in)
	}

	res, _, _, _, err = runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "download", RemotePath: "/uploaded.txt",
	}, 1024)
	if err != nil || string(res.Content) != "new content" {
		t.Fatalf("download uploaded = %+v err=%v", res, err)
	}

	res, _, _, _, err = runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "list", RemotePath: "/",
	}, 1024)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	names := map[string]bool{}
	for _, e := range res.Entries {
		names[e.Name] = true
	}
	if !names["hello.txt"] || !names["uploaded.txt"] || !names["tmp"] {
		t.Fatalf("list entries = %+v", res.Entries)
	}

	res, _, _, _, err = runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "stat", RemotePath: "/",
	}, 1024)
	if err != nil || res.Entry == nil || !res.Entry.Directory {
		t.Fatalf("stat dir = %+v err=%v", res, err)
	}

	if _, _, _, _, err := runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "mkdir", RemotePath: "/newdir",
	}, 1024); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if _, _, _, _, err := runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "rename", RemotePath: "/uploaded.txt", RemotePathTo: "/renamed.txt",
	}, 1024); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if _, _, _, _, err := runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "remove", RemotePath: "/renamed.txt",
	}, 1024); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, _, _, _, err := runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "stat", RemotePath: "/renamed.txt",
	}, 1024); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stat removed err = %v, want ErrNotFound", err)
	}

	if _, _, _, _, err := runSFTPOperation(ctx, client, ExecRequest{
		SFTP: true, SFTPOp: "download", RemotePath: "/big.txt",
	}, 16); !errors.Is(err, ErrRecordingLimit) {
		t.Fatalf("oversized download err = %v, want ErrRecordingLimit", err)
	}
}

func TestRunSSHPTYShellAndInteractiveExec(t *testing.T) {
	server := startTestSSHServer(t, "pw")
	client := dialTrustedTestServer(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	outcome := runSSHCommandWithOptions(ctx, client, sshRunOptions{
		shell: true, pty: true, input: []byte("echo shell-ok\nexit\n"),
	}, 64*1024)
	if outcome.Err != nil || outcome.ExitCode != 0 {
		t.Fatalf("shell outcome err=%v exit=%d stdout=%q stderr=%q", outcome.Err, outcome.ExitCode, outcome.Stdout, outcome.Stderr)
	}
	if !bytes.Contains(outcome.Stdout, []byte("shell-ok")) {
		t.Fatalf("shell stdout = %q", outcome.Stdout)
	}

	client = dialTrustedTestServer(t, server)
	outcome = runSSHCommandWithOptions(ctx, client, sshRunOptions{
		argv: []string{"sh", "-c", "echo pty-ok"}, pty: true,
	}, 64*1024)
	if outcome.Err != nil || outcome.ExitCode != 0 || !bytes.Contains(outcome.Stdout, []byte("pty-ok")) {
		t.Fatalf("pty exec outcome = %+v", outcome)
	}
}

func TestDialSSHThroughGateway(t *testing.T) {
	gatewayServer := startTestSSHServer(t, "gw")
	targetServer := startTestSSHServer(t, "pw")
	target := testTarget(targetServer)
	targetAddr := targetAddress(target)
	gatewayAddr := net.JoinHostPort(gatewayServer.host, strconv.Itoa(gatewayServer.port))
	trusted := fakeHostKeyLookup{keys: []HostKey{
		{Address: gatewayAddr, Fingerprint: ssh.FingerprintSHA256(gatewayServer.signer.PublicKey()), Status: HostKeyTrusted},
		{Address: targetAddr, Fingerprint: ssh.FingerprintSHA256(targetServer.signer.PublicKey()), Status: HostKeyTrusted},
	}}
	gateway := Gateway{
		Key: "gw", Address: gatewayServer.host, Port: gatewayServer.port,
		Username: "tester", AuthType: AuthPassword, SecretRef: "env://GW", Enabled: true,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, fingerprint, cleanup, err := dialSSHThroughGateway(ctx, gateway, SecretMaterial{Password: "gw"},
		target, testAccount(), SecretMaterial{Password: "pw"},
		newHostKeyVerifier(ctx, trusted, gatewayAddr),
		newHostKeyVerifier(ctx, trusted, targetAddr), 3*time.Second)
	if err != nil {
		t.Fatalf("dial through gateway: %v", err)
	}
	defer cleanup()
	if fingerprint != ssh.FingerprintSHA256(targetServer.signer.PublicKey()) {
		t.Fatalf("fingerprint = %s", fingerprint)
	}
	outcome := runSSHCommand(ctx, client, []string{"sh", "-c", "echo via-gateway"}, 4096)
	if outcome.Err != nil || outcome.ExitCode != 0 || string(outcome.Stdout) != "via-gateway\n" {
		t.Fatalf("gateway exec outcome = %+v stdout=%q", outcome, outcome.Stdout)
	}
}
