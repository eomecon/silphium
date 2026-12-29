package access

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

type hostKeyLookup interface {
	TrustedHostKeys(ctx context.Context, address string) ([]HostKey, error)
}

type hostKeyVerifier struct {
	lookup  hostKeyLookup
	ctx     context.Context
	address string

	mu          sync.Mutex
	fingerprint string
	err         *HostKeyError
}

func newHostKeyVerifier(ctx context.Context, lookup hostKeyLookup, address string) *hostKeyVerifier {
	return &hostKeyVerifier{lookup: lookup, ctx: ctx, address: address}
}

func (v *hostKeyVerifier) callback(_ string, _ net.Addr, key ssh.PublicKey) error {
	fingerprint := ssh.FingerprintSHA256(key)
	trusted, err := v.lookup.TrustedHostKeys(v.ctx, v.address)
	if err != nil {
		return err
	}
	for _, hk := range trusted {
		if hk.Fingerprint == fingerprint {
			v.mu.Lock()
			v.fingerprint = fingerprint
			v.mu.Unlock()
			return nil
		}
	}
	hkErr := &HostKeyError{
		Address: v.address, Algorithm: key.Type(), Fingerprint: fingerprint,
	}
	if len(trusted) > 0 {
		hkErr.Err = ErrHostKeyMismatch
		hkErr.TrustedFingerprint = trusted[0].Fingerprint
	} else {
		hkErr.Err = ErrHostKeyUntrusted
	}
	v.mu.Lock()
	v.fingerprint = fingerprint
	v.err = hkErr
	v.mu.Unlock()
	return hkErr
}

func (v *hostKeyVerifier) failure() *HostKeyError {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.err
}

func (v *hostKeyVerifier) seenFingerprint() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.fingerprint
}

func sshAuthMethods(authType string, material SecretMaterial) ([]ssh.AuthMethod, error) {
	switch authType {
	case AuthPassword:
		if material.Password == "" {
			return nil, fmt.Errorf("%w: 缺少 SSH 密码", ErrSecretUnavailable)
		}
		return []ssh.AuthMethod{ssh.Password(material.Password)}, nil
	case AuthSSHKey:
		key := material.PrivateKey
		if len(key) == 0 {
			key = []byte(material.Password)
		}
		if len(key) == 0 {
			return nil, fmt.Errorf("%w: 缺少 SSH 私钥", ErrSecretUnavailable)
		}
		var (
			signer ssh.Signer
			err    error
		)
		if material.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(material.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey(key)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: SSH 私钥无法解析", ErrSecretUnavailable)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	default:
		return nil, fmt.Errorf("%w: SSH 账号认证方式不支持", ErrUnsupportedProtocol)
	}
}

func dialSSHTCP(ctx context.Context, address string, timeout time.Duration) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: %v", ErrConnectFailed, err)
	}
	return conn, nil
}

func dialSSHConn(ctx context.Context, address string, conn net.Conn, username string, auth []ssh.AuthMethod, verifier *hostKeyVerifier, timeout time.Duration) (*ssh.Client, string, error) {
	_ = conn.SetDeadline(time.Now().Add(timeout))
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
	})
	cfg := &ssh.ClientConfig{
		User:            username,
		Auth:            auth,
		HostKeyCallback: verifier.callback,
		Timeout:         timeout,
		ClientVersion:   "SSH-2.0-SilphiumAccessBroker",
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, address, cfg)
	stop()
	if err != nil {
		_ = conn.Close()
		if hkErr := verifier.failure(); hkErr != nil {
			return nil, "", hkErr
		}
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", fmt.Errorf("%w: %v", ErrConnectFailed, err)
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(c, chans, reqs), verifier.seenFingerprint(), nil
}

func dialSSH(ctx context.Context, target Target, account Account, material SecretMaterial, verifier *hostKeyVerifier, timeout time.Duration) (*ssh.Client, string, error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	auth, err := sshAuthMethods(account.AuthType, material)
	if err != nil {
		return nil, "", err
	}
	address := net.JoinHostPort(target.Address, strconv.Itoa(target.Port))
	conn, err := dialSSHTCP(ctx, address, timeout)
	if err != nil {
		return nil, "", err
	}
	return dialSSHConn(ctx, address, conn, account.Username, auth, verifier, timeout)
}

func dialSSHThroughGateway(ctx context.Context, gateway Gateway, gatewayMaterial SecretMaterial, target Target, account Account, material SecretMaterial, gatewayVerifier, targetVerifier *hostKeyVerifier, timeout time.Duration) (*ssh.Client, string, func(), error) {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	gatewayAuth, err := sshAuthMethods(gateway.AuthType, gatewayMaterial)
	if err != nil {
		return nil, "", nil, err
	}
	targetAuth, err := sshAuthMethods(account.AuthType, material)
	if err != nil {
		return nil, "", nil, err
	}
	gatewayAddress := net.JoinHostPort(gateway.Address, strconv.Itoa(gateway.Port))
	gwConn, err := dialSSHTCP(ctx, gatewayAddress, timeout)
	if err != nil {
		return nil, "", nil, err
	}
	gwClient, _, err := dialSSHConn(ctx, gatewayAddress, gwConn, gateway.Username, gatewayAuth, gatewayVerifier, timeout)
	if err != nil {
		return nil, "", nil, err
	}
	cleanup := func() { _ = gwClient.Close() }

	targetAddress := net.JoinHostPort(target.Address, strconv.Itoa(target.Port))
	type dialOutcome struct {
		conn net.Conn
		err  error
	}
	dialCh := make(chan dialOutcome, 1)
	go func() {
		conn, dialErr := gwClient.Dial("tcp", targetAddress)
		dialCh <- dialOutcome{conn: conn, err: dialErr}
	}()
	var tunnelConn net.Conn
	select {
	case <-ctx.Done():
		_ = gwClient.Close()
		return nil, "", nil, ctx.Err()
	case out := <-dialCh:
		if out.err != nil {
			cleanup()
			if ctx.Err() != nil {
				return nil, "", nil, ctx.Err()
			}
			return nil, "", nil, fmt.Errorf("%w: 经跳板机连接目标失败: %v", ErrConnectFailed, out.err)
		}
		tunnelConn = out.conn
	}
	client, fingerprint, err := dialSSHConn(ctx, targetAddress, tunnelConn, account.Username, targetAuth, targetVerifier, timeout)
	if err != nil {
		_ = tunnelConn.Close()
		cleanup()
		return nil, "", nil, err
	}
	return client, fingerprint, func() {
		_ = client.Close()
		cleanup()
	}, nil
}

type sshCommandOutcome struct {
	Stdout             []byte
	Stderr             []byte
	StdoutBytes        int
	StderrBytes        int
	RecordingTruncated bool
	ExitCode           int
	Err                error
}

type outputBudget struct {
	mu        sync.Mutex
	remaining int
	truncated bool
}

func newOutputBudget(limit int) *outputBudget {
	return &outputBudget{remaining: limit}
}

func (b *outputBudget) add(n int) (allowed int, exceededNow bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if n <= 0 {
		return 0, false
	}
	if b.remaining > 0 {
		allowed = n
		if allowed > b.remaining {
			allowed = b.remaining
		}
		b.remaining -= allowed
	}
	if allowed < n && !b.truncated {
		b.truncated = true
		exceededNow = true
	}
	return allowed, exceededNow
}

func (b *outputBudget) wasTruncated() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.truncated
}

type captureWriter struct {
	buf     *bytes.Buffer
	budget  *outputBudget
	total   int
	onLimit func()
}

func (w *captureWriter) Write(p []byte) (int, error) {
	w.total += len(p)
	allowed, exceededNow := w.budget.add(len(p))
	if allowed > 0 {
		_, _ = w.buf.Write(p[:allowed])
	}
	if exceededNow && w.onLimit != nil {
		w.onLimit()
	}
	return len(p), nil
}

type sshRunOptions struct {
	argv  []string
	shell bool
	pty   bool
	input []byte
}

func runSSHCommand(ctx context.Context, client *ssh.Client, argv []string, recordingLimit int) sshCommandOutcome {
	return runSSHCommandWithOptions(ctx, client, sshRunOptions{argv: argv}, recordingLimit)
}

func runSSHCommandWithOptions(ctx context.Context, client *ssh.Client, opts sshRunOptions, recordingLimit int) sshCommandOutcome {
	var out sshCommandOutcome
	sess, err := client.NewSession()
	if err != nil {
		out.Err = fmt.Errorf("%w: %v", ErrExecFailed, err)
		return out
	}
	defer func() { _ = sess.Close() }()

	budget := newOutputBudget(recordingLimit)
	var stdoutBuf, stderrBuf bytes.Buffer
	stdoutW := &captureWriter{buf: &stdoutBuf, budget: budget}
	stderrW := &captureWriter{buf: &stderrBuf, budget: budget}
	limitHit := func() {
		_ = sess.Close()
		_ = client.Close()
	}
	stdoutW.onLimit = limitHit
	stderrW.onLimit = limitHit
	sess.Stdout = stdoutW
	sess.Stderr = stderrW

	if opts.pty {
		modes := ssh.TerminalModes{
			ssh.ECHO:          1,
			ssh.TTY_OP_ISPEED: 14400,
			ssh.TTY_OP_OSPEED: 14400,
		}
		if err := sess.RequestPty("xterm-256color", 40, 120, modes); err != nil {
			out.Err = fmt.Errorf("%w: 分配 PTY 失败: %v", ErrExecFailed, err)
			return out
		}
	}

	if opts.shell || len(opts.input) > 0 {
		stdin, err := sess.StdinPipe()
		if err != nil {
			out.Err = fmt.Errorf("%w: %v", ErrExecFailed, err)
			return out
		}
		if opts.shell {
			if err := sess.Shell(); err != nil {
				out.Err = fmt.Errorf("%w: 启动 shell 失败: %v", ErrExecFailed, err)
				return out
			}
		} else if err := sess.Start(shellJoin(opts.argv)); err != nil {
			out.Err = fmt.Errorf("%w: %v", ErrExecFailed, err)
			return out
		}
		go func() {
			if len(opts.input) > 0 {
				_, _ = stdin.Write(opts.input)
			}
			_ = stdin.Close()
		}()
	} else if err := sess.Start(shellJoin(opts.argv)); err != nil {
		out.Err = fmt.Errorf("%w: %v", ErrExecFailed, err)
		return out
	}
	stop := context.AfterFunc(ctx, func() {
		_ = sess.Close()
		_ = client.Close()
	})
	waitErr := sess.Wait()
	stop()

	out.Stdout = stdoutBuf.Bytes()
	out.Stderr = stderrBuf.Bytes()
	out.StdoutBytes = stdoutW.total
	out.StderrBytes = stderrW.total
	out.RecordingTruncated = budget.wasTruncated()
	if out.RecordingTruncated {
		out.Err = ErrRecordingLimit
		return out
	}
	if ctx.Err() != nil {
		out.Err = ctx.Err()
		return out
	}
	if waitErr != nil {
		var exitErr *ssh.ExitError
		if errors.As(waitErr, &exitErr) {
			out.ExitCode = exitErr.ExitStatus()
			return out
		}
		out.Err = fmt.Errorf("%w: %v", ErrExecFailed, waitErr)
		return out
	}
	return out
}

func shellJoin(argv []string) string {
	parts := make([]string, len(argv))
	for i, arg := range argv {
		parts[i] = "'" + strings.ReplaceAll(arg, "'", `'"'"'`) + "'"
	}
	return strings.Join(parts, " ")
}
