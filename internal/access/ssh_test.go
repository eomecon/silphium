package access

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type fakeHostKeyLookup struct {
	keys []HostKey
	err  error
}

func (f fakeHostKeyLookup) TrustedHostKeys(_ context.Context, address string) ([]HostKey, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []HostKey
	for _, hk := range f.keys {
		if hk.Address == address {
			out = append(out, hk)
		}
	}
	return out, nil
}

type testSSHServer struct {
	host      string
	port      int
	password  string
	signer    ssh.Signer
	listener  net.Listener
	wg        sync.WaitGroup
	sftpMu    sync.Mutex
	sftpFiles map[string][]byte
	sftpDirs  map[string]bool
}

func startTestSSHServer(t *testing.T, password string) *testSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == password {
				return nil, nil
			}
			return nil, errors.New("invalid password")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	s := &testSSHServer{
		host: host, port: port, password: password, signer: signer, listener: ln,
		sftpFiles: map[string][]byte{
			"/hello.txt": []byte("hello sftp"),
			"/big.txt":   bytes.Repeat([]byte("a"), 64),
		},
		sftpDirs: map[string]bool{"/": true, "/tmp": true},
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.handleConn(t, conn, cfg)
			}()
		}
	}()
	t.Cleanup(s.Close)
	return s
}

func (s *testSSHServer) Close() {
	_ = s.listener.Close()
	s.wg.Wait()
}

func (s *testSSHServer) handleConn(t *testing.T, netConn net.Conn, cfg *ssh.ServerConfig) {
	defer func() { _ = netConn.Close() }()
	conn, chans, reqs, err := ssh.NewServerConn(netConn, cfg)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		switch newChan.ChannelType() {
		case "session":
			ch, requests, err := newChan.Accept()
			if err != nil {
				continue
			}
			go s.handleSession(ch, requests)
		case "direct-tcpip":
			go s.handleDirectTCPIP(newChan)
		default:
			_ = newChan.Reject(ssh.UnknownChannelType, "unknown channel type")
		}
	}
}

func (s *testSSHServer) handleDirectTCPIP(newChan ssh.NewChannel) {
	var payload struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(newChan.ExtraData(), &payload); err != nil {
		_ = newChan.Reject(ssh.Prohibited, "bad payload")
		return
	}
	target, err := net.DialTimeout("tcp", net.JoinHostPort(payload.Host, strconv.Itoa(int(payload.Port))), time.Second)
	if err != nil {
		_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := newChan.Accept()
	if err != nil {
		_ = target.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	go func() {
		defer func() { _ = ch.Close() }()
		defer func() { _ = target.Close() }()
		done := make(chan struct{}, 2)
		go func() {
			_, _ = io.Copy(target, ch)
			done <- struct{}{}
		}()
		go func() {
			_, _ = io.Copy(ch, target)
			done <- struct{}{}
		}()
		<-done
	}()
}

func (s *testSSHServer) handleSession(ch ssh.Channel, requests <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()
	pty := false
	for req := range requests {
		switch req.Type {
		case "pty-req":
			pty = true
			_ = req.Reply(true, nil)
		case "env":
			_ = req.Reply(true, nil)
		case "shell":
			_ = req.Reply(true, nil)
			s.handleTestShell(ch, pty)
			return
		case "subsystem":
			if len(req.Payload) < 4 {
				_ = req.Reply(false, nil)
				return
			}
			n := binary.BigEndian.Uint32(req.Payload[:4])
			if int(n) > len(req.Payload)-4 || string(req.Payload[4:4+n]) != "sftp" {
				_ = req.Reply(false, nil)
				continue
			}
			_ = req.Reply(true, nil)
			s.handleTestSFTP(ch)
			return
		case "exec":
			if len(req.Payload) < 4 {
				_ = req.Reply(false, nil)
				return
			}
			n := binary.BigEndian.Uint32(req.Payload[:4])
			if int(n) > len(req.Payload)-4 {
				_ = req.Reply(false, nil)
				return
			}
			cmd := string(req.Payload[4 : 4+n])
			_ = req.Reply(true, nil)
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				for range requests {
				}
				cancel()
			}()
			c := exec.CommandContext(ctx, "sh", "-c", cmd)
			c.Env = os.Environ()
			var stdout, stderr bytes.Buffer
			c.Stdout = &stdout
			c.Stderr = &stderr
			runErr := c.Run()
			cancel()
			if stdout.Len() > 0 {
				_, _ = ch.Write(stdout.Bytes())
			}
			if stderr.Len() > 0 {
				_, _ = ch.Stderr().Write(stderr.Bytes())
			}
			code := 0
			if runErr != nil {
				var exitErr *exec.ExitError
				if errors.As(runErr, &exitErr) {
					code = exitErr.ExitCode()
				} else {
					code = 127
				}
			}
			sendExitStatus(ch, code)
			return
		default:
			_ = req.Reply(false, nil)
		}
	}
}

func (s *testSSHServer) handleTestShell(ch ssh.Channel, pty bool) {
	c := exec.Command("sh")
	c.Stdin = ch
	c.Stdout = ch
	if pty {
		c.Stderr = ch
	} else {
		c.Stderr = ch.Stderr()
	}
	err := c.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = 127
		}
	}
	sendExitStatus(ch, code)
}

func sendExitStatus(ch ssh.Channel, code int) {
	payload := make([]byte, 4)
	binary.BigEndian.PutUint32(payload, uint32(code))
	_, _ = ch.SendRequest("exit-status", false, payload)
}

func testTarget(server *testSSHServer) Target {
	return Target{Key: "test", Kind: TargetKindSSH, Address: server.host, Port: server.port, Enabled: true}
}

func testAccount() Account {
	return Account{Key: "tester", TargetKey: "test", AuthType: AuthPassword, Username: "tester", SecretRef: "env://TEST", Enabled: true}
}

func TestDialSSHStrictHostKeyAndExec(t *testing.T) {
	server := startTestSSHServer(t, "pw")
	target := testTarget(server)
	account := testAccount()
	material := SecretMaterial{Password: "pw"}
	address := targetAddress(target)
	fingerprint := ssh.FingerprintSHA256(server.signer.PublicKey())

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	verifier := newHostKeyVerifier(ctx, fakeHostKeyLookup{}, address)
	if _, _, err := dialSSH(ctx, target, account, material, verifier, 2*time.Second); !errors.Is(err, ErrHostKeyUntrusted) {
		t.Fatalf("untrusted dial err = %v, want ErrHostKeyUntrusted", err)
	}
	if hkErr := verifier.failure(); hkErr == nil || hkErr.Fingerprint != fingerprint {
		t.Fatalf("verifier failure = %+v, want fingerprint %s", hkErr, fingerprint)
	}

	trusted := fakeHostKeyLookup{keys: []HostKey{{Address: address, Fingerprint: fingerprint, Status: HostKeyTrusted}}}
	verifier = newHostKeyVerifier(ctx, trusted, address)
	client, seen, err := dialSSH(ctx, target, account, material, verifier, 2*time.Second)
	if err != nil {
		t.Fatalf("trusted dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	if seen != fingerprint {
		t.Fatalf("seen fingerprint = %q, want %q", seen, fingerprint)
	}
	out := runSSHCommand(ctx, client, []string{"sh", "-c", "printf out; printf err >&2; exit 7"}, 1024)
	if out.Err != nil {
		t.Fatalf("run err = %v", out.Err)
	}
	if string(out.Stdout) != "out" || string(out.Stderr) != "err" || out.ExitCode != 7 {
		t.Fatalf("outcome = %+v", out)
	}
}

func TestDialSSHHostKeyMismatchAndBadPassword(t *testing.T) {
	server := startTestSSHServer(t, "pw")
	target := testTarget(server)
	account := testAccount()
	address := targetAddress(target)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	mismatch := fakeHostKeyLookup{keys: []HostKey{{Address: address, Fingerprint: "SHA256:wrong", Status: HostKeyTrusted}}}
	verifier := newHostKeyVerifier(ctx, mismatch, address)
	if _, _, err := dialSSH(ctx, target, account, SecretMaterial{Password: "pw"}, verifier, 2*time.Second); !errors.Is(err, ErrHostKeyMismatch) {
		t.Fatalf("mismatch dial err = %v, want ErrHostKeyMismatch", err)
	}

	trusted := fakeHostKeyLookup{keys: []HostKey{{Address: address, Fingerprint: ssh.FingerprintSHA256(server.signer.PublicKey()), Status: HostKeyTrusted}}}
	verifier = newHostKeyVerifier(ctx, trusted, address)
	if _, _, err := dialSSH(ctx, target, account, SecretMaterial{Password: "wrong"}, verifier, 2*time.Second); !errors.Is(err, ErrConnectFailed) {
		t.Fatalf("bad password err = %v, want ErrConnectFailed", err)
	}
}

func TestRunSSHCommandRecordingLimitAndTimeout(t *testing.T) {
	server := startTestSSHServer(t, "pw")
	target := testTarget(server)
	account := testAccount()
	address := targetAddress(target)
	trusted := fakeHostKeyLookup{keys: []HostKey{{Address: address, Fingerprint: ssh.FingerprintSHA256(server.signer.PublicKey()), Status: HostKeyTrusted}}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	verifier := newHostKeyVerifier(ctx, trusted, address)
	client, _, err := dialSSH(ctx, target, account, SecretMaterial{Password: "pw"}, verifier, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	out := runSSHCommand(ctx, client, []string{"sh", "-c", "printf 12345678901234567890"}, 8)
	if !errors.Is(out.Err, ErrRecordingLimit) {
		t.Fatalf("limit err = %v, want ErrRecordingLimit", out.Err)
	}
	if !out.RecordingTruncated || len(out.Stdout) > 8 || out.StdoutBytes != 20 {
		t.Fatalf("limit outcome = %+v", out)
	}

	verifier = newHostKeyVerifier(ctx, trusted, address)
	client, _, err = dialSSH(ctx, target, account, SecretMaterial{Password: "pw"}, verifier, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	timeoutCtx, timeoutCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer timeoutCancel()
	start := time.Now()
	out = runSSHCommand(timeoutCtx, client, []string{"sleep", "2"}, 1024)
	if !errors.Is(out.Err, context.DeadlineExceeded) {
		t.Fatalf("timeout err = %v, want deadline exceeded", out.Err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("timeout took %s", time.Since(start))
	}
}

func TestSSHAuthMethodsPrivateKey(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	methods, err := sshAuthMethods(AuthSSHKey, SecretMaterial{PrivateKey: pemBytes})
	if err != nil {
		t.Fatal(err)
	}
	if len(methods) != 1 {
		t.Fatalf("methods = %d", len(methods))
	}
	if _, err := sshAuthMethods(AuthSSHKey, SecretMaterial{PrivateKey: []byte("not-a-key")}); !errors.Is(err, ErrSecretUnavailable) {
		t.Fatalf("bad key err = %v", err)
	}
}

func TestShellJoinQuotesEveryArgument(t *testing.T) {
	got := shellJoin([]string{"echo", "a b", "it's", ""})
	want := "'echo' 'a b' 'it'\"'\"'s' ''"
	if got != want {
		t.Fatalf("shellJoin = %s, want %s", got, want)
	}
}
