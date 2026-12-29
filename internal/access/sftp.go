package access

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	sftpFXPInit     = 1
	sftpFXPOpen     = 3
	sftpFXPClose    = 4
	sftpFXPRead     = 5
	sftpFXPWrite    = 6
	sftpFXPOpenDir  = 11
	sftpFXPReadDir  = 12
	sftpFXPRemove   = 13
	sftpFXPMkdir    = 14
	sftpFXPStat     = 17
	sftpFXPRename   = 18
	sftpFXPStatus   = 101
	sftpFXPHandle   = 102
	sftpFXPData     = 103
	sftpFXPName     = 104
	sftpFXPAttrs    = 105
	sftpFXPVersion  = 2
	sftpMaxEntries  = 2000
	sftpReadChunk   = 32 * 1024
	sftpMaxPacket   = 16 << 20
	sftpFlagRead    = 0x1
	sftpFlagWrite   = 0x2
	sftpFlagCreate  = 0x8
	sftpFlagTrunc   = 0x10
	sftpStatusEOF   = 1
	sftpStatusNoEnt = 2
)

type sftpWire struct {
	r *bufio.Reader
	w *bufio.Writer
}

func runSFTPOperation(ctx context.Context, client *ssh.Client, req ExecRequest, maxBytes int) (SFTPResult, int, int, bool, error) {
	if maxBytes <= 0 {
		maxBytes = 8 * 1024 * 1024
	}
	sess, err := client.NewSession()
	if err != nil {
		return SFTPResult{}, 0, 0, false, fmt.Errorf("%w: %v", ErrExecFailed, err)
	}
	defer func() { _ = sess.Close() }()
	stdin, err := sess.StdinPipe()
	if err != nil {
		return SFTPResult{}, 0, 0, false, fmt.Errorf("%w: %v", ErrExecFailed, err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return SFTPResult{}, 0, 0, false, fmt.Errorf("%w: %v", ErrExecFailed, err)
	}
	stop := context.AfterFunc(ctx, func() {
		_ = sess.Close()
		_ = client.Close()
	})
	defer stop()
	if err := sess.RequestSubsystem("sftp"); err != nil {
		return SFTPResult{}, 0, 0, false, fmt.Errorf("%w: 启动 SFTP 失败: %v", ErrExecFailed, err)
	}
	wire := &sftpWire{r: bufio.NewReader(stdout), w: bufio.NewWriter(stdin)}
	if err := wire.handshake(ctx); err != nil {
		return SFTPResult{}, 0, 0, false, sftpPacketError(err)
	}
	result, in, out, truncated, err := wire.execute(ctx, req, maxBytes)
	if ctxErr := ctx.Err(); ctxErr != nil && err != nil {
		return result, in, out, truncated, ctxErr
	}
	return result, in, out, truncated, sftpPacketError(err)
}

func (w *sftpWire) handshake(ctx context.Context) error {
	var body bytes.Buffer
	_ = binary.Write(&body, binary.BigEndian, uint32(3))
	if err := w.send(ctx, sftpFXPInit, body.Bytes()); err != nil {
		return err
	}
	typ, payload, err := w.recv(ctx)
	if err != nil {
		return err
	}
	if typ != sftpFXPVersion || len(payload) < 4 {
		return fmt.Errorf("%w: SFTP 版本协商失败", ErrExecFailed)
	}
	version := binary.BigEndian.Uint32(payload[:4])
	if version < 3 {
		return fmt.Errorf("%w: SFTP 服务端版本过低 (%d)", ErrExecFailed, version)
	}
	return nil
}

func (w *sftpWire) send(ctx context.Context, typ byte, body []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var header [5]byte
	binary.BigEndian.PutUint32(header[:4], uint32(len(body)+1))
	header[4] = typ
	if _, err := w.w.Write(header[:]); err != nil {
		return err
	}
	if _, err := w.w.Write(body); err != nil {
		return err
	}
	return w.w.Flush()
}

func (w *sftpWire) recv(ctx context.Context) (byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	var header [4]byte
	if _, err := io.ReadFull(w.r, header[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 || length > sftpMaxPacket {
		return 0, nil, fmt.Errorf("SFTP 报文长度无效: %d", length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(w.r, payload); err != nil {
		return 0, nil, err
	}
	return payload[0], payload[1:], nil
}

func putSFTPString(buf *bytes.Buffer, s string) {
	_ = binary.Write(buf, binary.BigEndian, uint32(len(s)))
	_, _ = buf.WriteString(s)
}

func getSFTPString(data []byte) (string, []byte, error) {
	if len(data) < 4 {
		return "", nil, fmt.Errorf("SFTP 字符串截断")
	}
	n := binary.BigEndian.Uint32(data[:4])
	if n > uint32(len(data)-4) {
		return "", nil, fmt.Errorf("SFTP 字符串长度越界")
	}
	return string(data[4 : 4+n]), data[4+n:], nil
}

func putSFTPAttrsEmpty(buf *bytes.Buffer) {
	_ = binary.Write(buf, binary.BigEndian, uint32(0))
}

func parseSFTPStatus(body []byte) (uint32, string, error) {
	if len(body) < 4 {
		return 0, "", fmt.Errorf("SFTP status 截断")
	}
	code := binary.BigEndian.Uint32(body[:4])
	rest := body[4:]
	msg, _, err := getSFTPString(rest)
	if err != nil {
		msg = ""
	}
	return code, msg, nil
}

func sftpStatusError(code uint32, msg string) error {
	if code == 0 {
		return nil
	}
	if msg == "" {
		msg = fmt.Sprintf("status %d", code)
	}
	if code == sftpStatusNoEnt {
		return fmt.Errorf("%w: %s", ErrNotFound, msg)
	}
	return fmt.Errorf("%w: SFTP %s", ErrExecFailed, msg)
}

func parseSFTPAttrs(data []byte) (SFTPEntry, []byte, error) {
	var entry SFTPEntry
	if len(data) < 4 {
		return entry, nil, fmt.Errorf("SFTP attrs 截断")
	}
	flags := binary.BigEndian.Uint32(data[:4])
	data = data[4:]
	readU32 := func() (uint32, error) {
		if len(data) < 4 {
			return 0, fmt.Errorf("SFTP attrs 截断")
		}
		v := binary.BigEndian.Uint32(data[:4])
		data = data[4:]
		return v, nil
	}
	readU64 := func() (uint64, error) {
		if len(data) < 8 {
			return 0, fmt.Errorf("SFTP attrs 截断")
		}
		v := binary.BigEndian.Uint64(data[:8])
		data = data[8:]
		return v, nil
	}
	if flags&0x1 != 0 {
		size, err := readU64()
		if err != nil {
			return entry, nil, err
		}
		entry.Size = size
	}
	if flags&0x2 != 0 {
		if _, err := readU32(); err != nil {
			return entry, nil, err
		}
		if _, err := readU32(); err != nil {
			return entry, nil, err
		}
	}
	if flags&0x4 != 0 {
		mode, err := readU32()
		if err != nil {
			return entry, nil, err
		}
		entry.Mode = mode & 07777
		entry.Directory = mode&0170000 == 0040000
		entry.Symlink = mode&0170000 == 0120000
	}
	if flags&0x8 != 0 {
		atime, err := readU32()
		if err != nil {
			return entry, nil, err
		}
		mtime, err := readU32()
		if err != nil {
			return entry, nil, err
		}
		_ = atime
		entry.ModTime = time.Unix(int64(mtime), 0).UTC()
	}
	if flags&0x80000000 != 0 {
		extCount, err := readU32()
		if err != nil {
			return entry, nil, err
		}
		if extCount > 1024 {
			return entry, nil, fmt.Errorf("SFTP attrs 扩展字段过多")
		}
		for range extCount {
			key, rest, err := getSFTPString(data)
			if err != nil {
				return entry, nil, err
			}
			_, rest, err = getSFTPString(rest)
			if err != nil {
				return entry, nil, err
			}
			data = rest
			_ = key
		}
	}
	return entry, data, nil
}

func (w *sftpWire) open(ctx context.Context, path string, flags uint32) (string, error) {
	var body bytes.Buffer
	putSFTPString(&body, path)
	_ = binary.Write(&body, binary.BigEndian, flags)
	putSFTPAttrsEmpty(&body)
	if err := w.send(ctx, sftpFXPOpen, body.Bytes()); err != nil {
		return "", err
	}
	typ, payload, err := w.recv(ctx)
	if err != nil {
		return "", err
	}
	switch typ {
	case sftpFXPHandle:
		handle, _, err := getSFTPString(payload)
		return handle, err
	case sftpFXPStatus:
		code, msg, _ := parseSFTPStatus(payload)
		return "", sftpStatusError(code, msg)
	default:
		return "", fmt.Errorf("%w: SFTP 打开文件响应无效", ErrExecFailed)
	}
}

func (w *sftpWire) closeHandle(ctx context.Context, handle string) error {
	var body bytes.Buffer
	putSFTPString(&body, handle)
	if err := w.send(ctx, sftpFXPClose, body.Bytes()); err != nil {
		return err
	}
	typ, payload, err := w.recv(ctx)
	if err != nil {
		return err
	}
	if typ != sftpFXPStatus {
		return fmt.Errorf("%w: SFTP 关闭句柄响应无效", ErrExecFailed)
	}
	code, msg, _ := parseSFTPStatus(payload)
	return sftpStatusError(code, msg)
}

func (w *sftpWire) readAll(ctx context.Context, handle string, sizeHint int, maxBytes int) ([]byte, error) {
	if sizeHint > maxBytes {
		return nil, fmt.Errorf("%w: 文件超过 SFTP 传输上限", ErrRecordingLimit)
	}
	var out bytes.Buffer
	var offset uint64
	for {
		var body bytes.Buffer
		putSFTPString(&body, handle)
		_ = binary.Write(&body, binary.BigEndian, offset)
		chunk := uint32(sftpReadChunk)
		checkEOF := false
		if remaining := maxBytes - out.Len(); remaining <= 0 {
			chunk = 1
			checkEOF = true
		} else if remaining < sftpReadChunk {
			chunk = uint32(remaining)
		}
		_ = binary.Write(&body, binary.BigEndian, chunk)
		if err := w.send(ctx, sftpFXPRead, body.Bytes()); err != nil {
			return nil, err
		}
		typ, payload, err := w.recv(ctx)
		if err != nil {
			return nil, err
		}
		switch typ {
		case sftpFXPData:
			data, _, err := getSFTPString(payload)
			if err != nil {
				return nil, err
			}
			if len(data) == 0 {
				return out.Bytes(), nil
			}
			if checkEOF {
				return nil, fmt.Errorf("%w: 文件超过 SFTP 传输上限", ErrRecordingLimit)
			}
			if out.Len()+len(data) > maxBytes {
				return nil, fmt.Errorf("%w: 文件超过 SFTP 传输上限", ErrRecordingLimit)
			}
			_, _ = out.WriteString(data)
			offset += uint64(len(data))
		case sftpFXPStatus:
			code, msg, _ := parseSFTPStatus(payload)
			if code == sftpStatusEOF {
				return out.Bytes(), nil
			}
			return nil, sftpStatusError(code, msg)
		default:
			return nil, fmt.Errorf("%w: SFTP 读取响应无效", ErrExecFailed)
		}
	}
}

func (w *sftpWire) writeAll(ctx context.Context, handle string, content []byte) error {
	var offset uint64
	for len(content) > 0 {
		n := min(len(content), sftpReadChunk)
		var body bytes.Buffer
		putSFTPString(&body, handle)
		_ = binary.Write(&body, binary.BigEndian, offset)
		putSFTPString(&body, string(content[:n]))
		if err := w.send(ctx, sftpFXPWrite, body.Bytes()); err != nil {
			return err
		}
		typ, payload, err := w.recv(ctx)
		if err != nil {
			return err
		}
		if typ != sftpFXPStatus {
			return fmt.Errorf("%w: SFTP 写入响应无效", ErrExecFailed)
		}
		code, msg, _ := parseSFTPStatus(payload)
		if err := sftpStatusError(code, msg); err != nil {
			return err
		}
		offset += uint64(n)
		content = content[n:]
	}
	return nil
}

func (w *sftpWire) stat(ctx context.Context, remotePath string) (SFTPEntry, error) {
	var body bytes.Buffer
	putSFTPString(&body, remotePath)
	if err := w.send(ctx, sftpFXPStat, body.Bytes()); err != nil {
		return SFTPEntry{}, err
	}
	typ, payload, err := w.recv(ctx)
	if err != nil {
		return SFTPEntry{}, err
	}
	switch typ {
	case sftpFXPAttrs:
		entry, _, err := parseSFTPAttrs(payload)
		if err != nil {
			return SFTPEntry{}, err
		}
		entry.Name = path.Base(remotePath)
		entry.Path = remotePath
		return entry, nil
	case sftpFXPStatus:
		code, msg, _ := parseSFTPStatus(payload)
		return SFTPEntry{}, sftpStatusError(code, msg)
	default:
		return SFTPEntry{}, fmt.Errorf("%w: SFTP stat 响应无效", ErrExecFailed)
	}
}

func (w *sftpWire) openDir(ctx context.Context, remotePath string) (string, error) {
	var body bytes.Buffer
	putSFTPString(&body, remotePath)
	if err := w.send(ctx, sftpFXPOpenDir, body.Bytes()); err != nil {
		return "", err
	}
	typ, payload, err := w.recv(ctx)
	if err != nil {
		return "", err
	}
	switch typ {
	case sftpFXPHandle:
		handle, _, err := getSFTPString(payload)
		return handle, err
	case sftpFXPStatus:
		code, msg, _ := parseSFTPStatus(payload)
		return "", sftpStatusError(code, msg)
	default:
		return "", fmt.Errorf("%w: SFTP 打开目录响应无效", ErrExecFailed)
	}
}

func (w *sftpWire) readDir(ctx context.Context, handle, basePath string) ([]SFTPEntry, bool, error) {
	entries := make([]SFTPEntry, 0, 32)
	truncated := false
	for {
		var body bytes.Buffer
		putSFTPString(&body, handle)
		if err := w.send(ctx, sftpFXPReadDir, body.Bytes()); err != nil {
			return nil, truncated, err
		}
		typ, payload, err := w.recv(ctx)
		if err != nil {
			return nil, truncated, err
		}
		switch typ {
		case sftpFXPName:
			if len(payload) < 4 {
				return nil, truncated, fmt.Errorf("SFTP 目录响应截断")
			}
			count := binary.BigEndian.Uint32(payload[:4])
			rest := payload[4:]
			if count > sftpMaxEntries {
				count = sftpMaxEntries
				truncated = true
			}
			for range count {
				name, next, err := getSFTPString(rest)
				if err != nil {
					return nil, truncated, err
				}
				_, next, err = getSFTPString(next)
				if err != nil {
					return nil, truncated, err
				}
				entry, next, err := parseSFTPAttrs(next)
				if err != nil {
					return nil, truncated, err
				}
				rest = next
				entry.Name = name
				if name != "." && name != ".." {
					entry.Path = path.Join(basePath, name)
					entries = append(entries, entry)
					if len(entries) >= sftpMaxEntries {
						truncated = true
						return entries, truncated, nil
					}
				}
			}
		case sftpFXPStatus:
			code, msg, _ := parseSFTPStatus(payload)
			if code == sftpStatusEOF {
				return entries, truncated, nil
			}
			return nil, truncated, sftpStatusError(code, msg)
		default:
			return nil, truncated, fmt.Errorf("%w: SFTP 目录响应无效", ErrExecFailed)
		}
	}
}

func (w *sftpWire) simpleStatus(ctx context.Context, typ byte, body []byte) error {
	if err := w.send(ctx, typ, body); err != nil {
		return err
	}
	respType, payload, err := w.recv(ctx)
	if err != nil {
		return err
	}
	if respType != sftpFXPStatus {
		return fmt.Errorf("%w: SFTP 操作响应无效", ErrExecFailed)
	}
	code, msg, _ := parseSFTPStatus(payload)
	return sftpStatusError(code, msg)
}

func (w *sftpWire) execute(ctx context.Context, req ExecRequest, maxBytes int) (SFTPResult, int, int, bool, error) {
	op := strings.ToLower(strings.TrimSpace(req.SFTPOp))
	remotePath := req.RemotePath
	result := SFTPResult{Operation: op, Path: remotePath}
	switch op {
	case "list":
		handle, err := w.openDir(ctx, remotePath)
		if err != nil {
			return result, 0, 0, false, err
		}
		defer func() { _ = w.closeHandle(ctx, handle) }()
		entries, truncated, err := w.readDir(ctx, handle, remotePath)
		if err != nil {
			return result, 0, 0, false, err
		}
		result.Entries = entries
		result.Truncated = truncated
		return result, 0, 0, truncated, nil
	case "stat":
		entry, err := w.stat(ctx, remotePath)
		if err != nil {
			return result, 0, 0, false, err
		}
		result.Entry = &entry
		result.Size = int(entry.Size)
		return result, 0, 0, false, nil
	case "download":
		entry, err := w.stat(ctx, remotePath)
		if err != nil {
			return result, 0, 0, false, err
		}
		if entry.Size > uint64(maxBytes) {
			return result, 0, 0, false, fmt.Errorf("%w: 文件超过 SFTP 传输上限", ErrRecordingLimit)
		}
		handle, err := w.open(ctx, remotePath, sftpFlagRead)
		if err != nil {
			return result, 0, 0, false, err
		}
		content, readErr := w.readAll(ctx, handle, int(entry.Size), maxBytes)
		closeErr := w.closeHandle(ctx, handle)
		if readErr != nil {
			return result, 0, 0, false, readErr
		}
		if closeErr != nil {
			return result, 0, 0, false, closeErr
		}
		sum := sha256.Sum256(content)
		result.Content = content
		result.Size = len(content)
		result.SHA256 = hex.EncodeToString(sum[:])
		return result, 0, len(content), false, nil
	case "upload":
		content := req.Content
		if len(content) > maxBytes {
			return result, 0, 0, false, fmt.Errorf("%w: 文件超过 SFTP 传输上限", ErrRecordingLimit)
		}
		handle, err := w.open(ctx, remotePath, sftpFlagWrite|sftpFlagCreate|sftpFlagTrunc)
		if err != nil {
			return result, 0, 0, false, err
		}
		writeErr := w.writeAll(ctx, handle, content)
		closeErr := w.closeHandle(ctx, handle)
		if writeErr != nil {
			return result, 0, 0, false, writeErr
		}
		if closeErr != nil {
			return result, 0, 0, false, closeErr
		}
		sum := sha256.Sum256(content)
		result.Size = len(content)
		result.SHA256 = hex.EncodeToString(sum[:])
		return result, len(content), 0, false, nil
	case "mkdir":
		var body bytes.Buffer
		putSFTPString(&body, remotePath)
		putSFTPAttrsEmpty(&body)
		if err := w.simpleStatus(ctx, sftpFXPMkdir, body.Bytes()); err != nil {
			return result, 0, 0, false, err
		}
		return result, 0, 0, false, nil
	case "remove":
		var body bytes.Buffer
		putSFTPString(&body, remotePath)
		if err := w.simpleStatus(ctx, sftpFXPRemove, body.Bytes()); err != nil {
			return result, 0, 0, false, err
		}
		return result, 0, 0, false, nil
	case "rename":
		result.PathTo = req.RemotePathTo
		var body bytes.Buffer
		putSFTPString(&body, remotePath)
		putSFTPString(&body, req.RemotePathTo)
		if err := w.simpleStatus(ctx, sftpFXPRename, body.Bytes()); err != nil {
			return result, 0, 0, false, err
		}
		return result, 0, 0, false, nil
	default:
		return result, 0, 0, false, fmt.Errorf("%w: 不支持的 SFTP 操作", ErrUnsupportedProtocol)
	}
}

func redactSFTPResult(res *SFTPResult, r *Redactor) {
	if res == nil || r == nil {
		return
	}
	res.Operation = r.Redact(res.Operation)
	res.Path = r.Redact(res.Path)
	res.PathTo = r.Redact(res.PathTo)
	if res.Entry != nil {
		res.Entry.Name = r.Redact(res.Entry.Name)
		res.Entry.Path = r.Redact(res.Entry.Path)
	}
	for i := range res.Entries {
		res.Entries[i].Name = r.Redact(res.Entries[i].Name)
		res.Entries[i].Path = r.Redact(res.Entries[i].Path)
	}
	if len(res.Content) == 0 {
		return
	}
	redacted := r.RedactBytes(res.Content)
	if bytes.Equal(redacted, res.Content) {
		return
	}
	res.Content = redacted
	sum := sha256.Sum256(redacted)
	res.SHA256 = hex.EncodeToString(sum[:])
	res.Size = len(redacted)
}

func sftpPacketError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrNotFound) || errors.Is(err, ErrExecFailed) ||
		errors.Is(err, ErrRecordingLimit) || errors.Is(err, ErrUnsupportedProtocol) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrExecFailed, err)
}
