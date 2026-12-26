package qodercn

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/eomecon/silphium/internal/driver"
)

var errTimeout = errors.New("qodercn run timeout")

// Driver runs the Qoder CN CLI in headless stream-json mode.
type Driver struct {
	binary string
}

func New(binary string) *Driver {
	return &Driver{binary: strings.TrimSpace(binary)}
}

func (d *Driver) Name() string { return "qodercn" }

func (d *Driver) Capabilities() driver.Capabilities {
	return driver.Capabilities{
		Streaming:  true,
		Resume:     true,
		ToolEvents: true,
		Sessions:   true,
		Models:     true,
	}
}

func (d *Driver) resolveBinary() (string, error) {
	if d.binary != "" {
		return d.binary, nil
	}
	if env := strings.TrimSpace(os.Getenv("SILPHIUM_QODERCLI_BIN")); env != "" {
		return env, nil
	}
	if found, err := exec.LookPath("qoderclicn"); err == nil {
		return found, nil
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(home, ".local", "bin", "qoderclicn"),
		filepath.Join(home, ".qoder-cn", "bin", "qoderclicn", "qoderclicn"),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("未找到 qoderclicn，可通过 SILPHIUM_QODERCLI_BIN 指定路径")
}

func (d *Driver) Run(ctx context.Context, req driver.Request) (<-chan driver.Event, error) {
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, fmt.Errorf("prompt 不能为空")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	binary, err := d.resolveBinary()
	if err != nil {
		return nil, err
	}

	runCtx := ctx
	cancel := func() {}
	if req.Timeout > 0 {
		runCtx, cancel = context.WithTimeoutCause(ctx, req.Timeout, errTimeout)
	}

	cmd := exec.CommandContext(runCtx, binary, buildArgs(req)...)
	if req.Cwd != "" {
		cmd.Dir = req.Cwd
	}
	cmd.Env = buildEnv(req.Env)
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	configureProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = 2 * time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("获取 qoderclicn stdout 失败: %w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("启动 qoderclicn 失败: %w", err)
	}

	ch := make(chan driver.Event, 64)
	go d.runLoop(runCtx, cmd, stdout, &stderr, ch, cancel)
	return ch, nil
}

func buildArgs(req driver.Request) []string {
	mode := strings.TrimSpace(req.PermissionMode)
	if mode == "" {
		mode = "accept_edits"
	}
	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--permission-mode", mode,
	}
	if strings.TrimSpace(req.Model) != "" {
		args = append(args, "-m", strings.TrimSpace(req.Model))
	}
	if strings.TrimSpace(req.Cwd) != "" {
		args = append(args, "-w", strings.TrimSpace(req.Cwd))
	}
	if strings.TrimSpace(req.SessionID) != "" {
		args = append(args, "--resume", strings.TrimSpace(req.SessionID))
	}
	for _, tool := range req.AllowedTools {
		tool = strings.TrimSpace(tool)
		if tool != "" {
			args = append(args, "--allowed-tools", tool)
		}
	}
	args = append(args, req.Prompt)
	return args
}

func buildEnv(extra map[string]string) []string {
	values := map[string]string{}
	for _, item := range os.Environ() {
		key, value, ok := strings.Cut(item, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "QODER") || strings.HasPrefix(upper, "SILPHIUM") {
			continue
		}
		values[key] = value
	}
	for key, value := range extra {
		values[key] = value
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, key := range keys {
		env = append(env, key+"="+values[key])
	}
	return env
}

func (d *Driver) runLoop(ctx context.Context, cmd *exec.Cmd, stdout io.Reader, stderr *limitedBuffer, ch chan<- driver.Event, cancel context.CancelFunc) {
	defer close(ch)
	defer cancel()

	sessionID := ""
	if !sendEvent(ctx, ch, driver.Event{Type: driver.EventRunStarted}) {
		_ = cmd.Wait()
		return
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)

	finalStatus := driver.RunStatus("")
	finalError := ""
	lastRaw := ""

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg streamLine
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			if strings.HasPrefix(line, "{") {
				sendEvent(ctx, ch, driver.Event{
					Type:  driver.EventError,
					Error: truncate("解析 qoderclicn stream-json 失败: "+err.Error(), 400),
				})
			} else {
				lastRaw = line
			}
			continue
		}
		if msg.SessionID != "" && msg.SessionID != sessionID {
			sessionID = msg.SessionID
			sendEvent(ctx, ch, driver.Event{Type: driver.EventSession, SessionID: sessionID})
		}

		contents := streamContents(msg.Message)
		switch msg.Type {
		case "system":
			if msg.Subtype == "permission_denied" {
				text := firstNonEmpty(msg.Error, msg.Result, "权限被拒绝")
				sendEvent(ctx, ch, driver.Event{Type: driver.EventError, Error: text})
			}
		case "assistant":
			for _, content := range contents {
				switch content.Type {
				case "thinking":
					if strings.TrimSpace(content.Thinking) != "" {
						sendEvent(ctx, ch, driver.Event{Type: driver.EventThinking, Text: content.Thinking})
					}
				case "text":
					if content.Text != "" {
						sendEvent(ctx, ch, driver.Event{Type: driver.EventText, Text: content.Text})
					}
				case "tool_use":
					sendEvent(ctx, ch, driver.Event{
						Type:      driver.EventToolCall,
						ToolUseID: content.ID,
						ToolName:  content.Name,
						Input:     content.Input,
					})
				}
			}
		case "user":
			for _, content := range contents {
				if content.Type != "tool_result" {
					continue
				}
				ev := driver.Event{
					Type:      driver.EventToolResult,
					ToolUseID: content.ToolUseID,
					Output:    toolContentString(content.Content),
				}
				if content.IsError {
					ev.Error = "tool_result_error"
				}
				sendEvent(ctx, ch, ev)
			}
		case "result":
			status := driver.RunCompleted
			errText := ""
			if msg.IsError || (msg.Subtype != "" && msg.Subtype != "success") {
				status = driver.RunFailed
				errText = firstNonEmpty(msg.Error, msg.Result, msg.Subtype, "agent 返回错误")
			}
			finalStatus = status
			finalError = errText
			sendEvent(ctx, ch, driver.Event{
				Type:      driver.EventResult,
				Text:      msg.Result,
				SessionID: sessionID,
				Status:    status,
				Error:     errText,
				Usage:     msg.Usage,
			})
		case "error":
			finalStatus = driver.RunFailed
			finalError = firstNonEmpty(msg.Error, msg.Result, "qoderclicn 报告错误")
			sendEvent(ctx, ch, driver.Event{Type: driver.EventError, Error: finalError})
		}
	}

	scanErr := scanner.Err()
	waitErr := cmd.Wait()
	cause := context.Cause(ctx)

	switch {
	case errors.Is(cause, errTimeout):
		finalStatus = driver.RunTimeout
		finalError = "Agent 运行超时"
	case ctx.Err() != nil:
		finalStatus = driver.RunCanceled
		if cause != nil {
			finalError = cause.Error()
		} else {
			finalError = ctx.Err().Error()
		}
	case finalStatus == "":
		finalStatus = driver.RunFailed
		switch {
		case scanErr != nil:
			finalError = "读取 qoderclicn 输出失败: " + scanErr.Error()
		case waitErr != nil:
			finalError = firstNonEmpty(stderr.String(), lastRaw, waitErr.Error())
		default:
			finalError = "qoderclicn 未返回 result 事件"
		}
	case finalStatus == driver.RunFailed && strings.TrimSpace(finalError) == "":
		finalError = firstNonEmpty(stderr.String(), waitErrErrorMessage(waitErr), lastRaw, "qoderclicn 运行失败")
	}

	ch <- driver.Event{
		Type:      driver.EventRunFinished,
		SessionID: sessionID,
		Status:    finalStatus,
		Error:     strings.TrimSpace(finalError),
	}
}

func waitErrErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func sendEvent(ctx context.Context, ch chan<- driver.Event, ev driver.Event) bool {
	select {
	case ch <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func truncate(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return text[:max] + "..."
}

func toolContentString(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	default:
		data, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprint(typed)
		}
		return string(data)
	}
}

type streamLine struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	SessionID string          `json:"session_id"`
	IsError   bool            `json:"is_error"`
	Result    string          `json:"result"`
	Error     string          `json:"error"`
	Usage     map[string]any  `json:"usage"`
	Message   json.RawMessage `json:"message"`
}

type streamMessage struct {
	Content []streamContent `json:"content"`
}

// streamContents tolerates user/system lines whose message is a plain string
// instead of an object with a content array.
func streamContents(raw json.RawMessage) []streamContent {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var message streamMessage
	if err := json.Unmarshal(raw, &message); err != nil {
		return nil
	}
	return message.Content
}

type streamContent struct {
	Type      string         `json:"type"`
	Text      string         `json:"text"`
	Thinking  string         `json:"thinking"`
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Input     map[string]any `json:"input"`
	ToolUseID string         `json:"tool_use_id"`
	Content   any            `json:"content"`
	IsError   bool           `json:"is_error"`
}

type limitedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit == 0 {
		b.limit = 16 * 1024
	}
	remaining := b.limit - b.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			b.buf.Write(p[:remaining])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
