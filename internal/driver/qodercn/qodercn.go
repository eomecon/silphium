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
	binary  string
	stageMu sync.Mutex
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

	configDir, err := d.stageConfig(req)
	if err != nil {
		cancel()
		return nil, err
	}
	cmd := exec.CommandContext(runCtx, binary, buildArgs(req, configDir)...)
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

func buildArgs(req driver.Request, configDir string) []string {
	mode := strings.TrimSpace(req.PermissionMode)
	if mode == "" {
		mode = "accept_edits"
	}
	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--permission-mode", mode,
	}
	if dir := strings.TrimSpace(configDir); dir != "" {
		args = append(args, "--config-dir", dir)
		if len(req.MCP) > 0 {
			args = append(args, "--mcp-config", filepath.Join(dir, "mcp.json"))
		}
	}
	if strings.TrimSpace(req.Model) != "" {
		args = append(args, "-m", strings.TrimSpace(req.Model))
	}
	if thinking := strings.TrimSpace(req.Thinking); thinking != "" {
		args = append(args, "--thinking", thinking)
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

// stageConfig builds a per-bot Qoder config directory that mirrors the user's
// real config and exposes only the bound skills. QODER_CONFIG_DIR does not make
// qoderclicn discover staged skills, so the directory is passed via --config-dir.
func (d *Driver) stageConfig(req driver.Request) (string, error) {
	if len(req.Skills) == 0 && len(req.MCP) == 0 {
		return "", nil
	}
	d.stageMu.Lock()
	defer d.stageMu.Unlock()

	for _, sk := range req.Skills {
		key := strings.TrimSpace(sk.Key)
		dir := strings.TrimSpace(sk.Dir)
		if !validSkillName(key) {
			return "", fmt.Errorf("技能 key %q 无效", sk.Key)
		}
		if dir == "" {
			return "", fmt.Errorf("技能 %q 目录为空", key)
		}
		if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
			return "", fmt.Errorf("技能 %q 不可用: %w", key, err)
		}
	}
	for _, server := range req.MCP {
		key := strings.TrimSpace(server.Key)
		if !validSkillName(key) {
			return "", fmt.Errorf("MCP 服务 key %q 无效", server.Key)
		}
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("获取用户目录失败: %w", err)
	}
	base := strings.TrimSpace(os.Getenv("QODER_CONFIG_DIR"))
	if base == "" {
		base = filepath.Join(home, ".qoder-cn")
	}
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	stage := filepath.Join(home, ".silphium", "sdlc", "qoder", stageScope(req.ConfigScope))
	if err := os.MkdirAll(stage, 0o700); err != nil {
		return "", fmt.Errorf("创建 Qoder 配置目录失败: %w", err)
	}

	entries, err := os.ReadDir(base)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("读取 Qoder 配置目录失败: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "skills" || name == "mcp.json" {
			continue
		}
		dst := filepath.Join(stage, name)
		if _, err := os.Lstat(dst); err == nil {
			continue
		}
		if err := os.Symlink(filepath.Join(base, name), dst); err != nil {
			return "", fmt.Errorf("同步 Qoder 配置 %q 失败: %w", name, err)
		}
	}
	if err := syncSkillLinks(filepath.Join(stage, "skills"), req.Skills); err != nil {
		return "", err
	}
	if err := syncMCPConfig(filepath.Join(stage, "mcp.json"), req.MCP, req.Actor); err != nil {
		return "", err
	}
	return stage, nil
}

type mcpConfigFile struct {
	MCPServers map[string]mcpConfigServer `json:"mcpServers"`
}

type mcpConfigServer struct {
	Type    string            `json:"type,omitempty"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	URL     string            `json:"url,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

func syncMCPConfig(path string, servers []driver.MCP, actor driver.Actor) error {
	if len(servers) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("清理 MCP 配置失败: %w", err)
		}
		return nil
	}
	cfg := mcpConfigFile{MCPServers: make(map[string]mcpConfigServer, len(servers))}
	for _, server := range servers {
		key := strings.TrimSpace(server.Key)
		if !validSkillName(key) {
			return fmt.Errorf("MCP 服务 key %q 无效", server.Key)
		}
		env := copyEnv(server.Env)
		if key == driver.SilphiumKBServerKey {
			delete(env, driver.ActorEnv)
			if value := actor.EnvValue(); value != "" {
				if env == nil {
					env = map[string]string{}
				}
				env[driver.ActorEnv] = value
			}
		}
		if len(env) == 0 {
			env = nil
		}
		cfg.MCPServers[key] = mcpConfigServer{
			Type: strings.TrimSpace(server.Transport), Command: strings.TrimSpace(server.Command),
			Args: server.Args, URL: strings.TrimSpace(server.URL),
			Env: env, Headers: server.Headers,
		}
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("编码 MCP 配置失败: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".mcp-*.json")
	if err != nil {
		return fmt.Errorf("创建 MCP 配置失败: %w", err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("设置 MCP 配置权限失败: %w", err)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("写入 MCP 配置失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("写入 MCP 配置失败: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("替换 MCP 配置失败: %w", err)
	}
	return nil
}

func copyEnv(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func stageScope(value string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(value) {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

func validSkillName(value string) bool {
	if value == "" || value == "." || value == ".." || len(value) > 64 {
		return false
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' {
			if i == 0 && (c == '-' || c == '_') {
				return false
			}
			continue
		}
		return false
	}
	return true
}

func syncSkillLinks(skillsDir string, skills []driver.Skill) error {
	desired := make(map[string]string, len(skills))
	for _, sk := range skills {
		desired[strings.TrimSpace(sk.Key)] = strings.TrimSpace(sk.Dir)
	}
	if err := os.MkdirAll(skillsDir, 0o700); err != nil {
		return fmt.Errorf("创建技能目录失败: %w", err)
	}
	entries, err := os.ReadDir(skillsDir)
	if err != nil {
		return fmt.Errorf("读取技能目录失败: %w", err)
	}
	for _, entry := range entries {
		if _, ok := desired[entry.Name()]; ok {
			continue
		}
		if err := os.RemoveAll(filepath.Join(skillsDir, entry.Name())); err != nil {
			return fmt.Errorf("清理技能链接 %q 失败: %w", entry.Name(), err)
		}
	}
	for key, dir := range desired {
		link := filepath.Join(skillsDir, key)
		if info, err := os.Lstat(link); err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				if target, readErr := os.Readlink(link); readErr == nil && target == dir {
					continue
				}
			}
			if err := os.RemoveAll(link); err != nil {
				return fmt.Errorf("替换技能链接 %q 失败: %w", key, err)
			}
		}
		if err := os.Symlink(dir, link); err != nil {
			return fmt.Errorf("创建技能链接 %q 失败: %w", key, err)
		}
	}
	return nil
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
