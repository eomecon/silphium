# Silphium 服务管理设计

## 概述

Silphium 提供两个服务的管理命令：
- `silphium gateway` - API 网关服务（压缩工具输出）
- `silphium db` - SurrealDB 数据库服务

两个服务都支持 `start/stop/status/restart/reload` 生命周期管理。

```
┌─────────────┐
│  silphium   │
│    chat     │
└──────┬──────┘
       │
       ▼
┌─────────────┐      ┌──────────────────────┐
│  silphium   │─────▶│ configured providers │
│  gateway    │      │ (OpenAI / Anthropic) │
│  :20188     │      └──────────────────────┘
└─────────────┘
       ▲
       │
┌──────┴──────┐
│   其他客户端  │
│ (Claude等)   │
└─────────────┘
```

## 使用方式

### Gateway 服务管理

```bash
# 启动（后台运行）
silphium gateway start

# 停止
silphium gateway stop

# 查看状态
silphium gateway status

# 重启
silphium gateway restart

# 重新加载配置（不中断服务）
silphium gateway reload
```

### DB 服务管理

```bash
# 启动 SurrealDB（后台运行）
silphium db start

# 停止
silphium db stop

# 查看状态
silphium db status

# 重启
silphium db restart

# 应用 schema
silphium db schema

# 查看 schema 版本
silphium db schema --version
```

### 默认配置

**Gateway**:
- **端口**: 20188
- **上游**: 在 `~/.silphium/config.toml` 的 `[[gateway.providers]]` 中显式配置（无默认上游）
- **虚拟模型**: `silphium setup` 写入的所有 agent（Claude Code / Codex / opencode / Qoder CN / Hermes / dsh / omp）统一使用 `silphium`（`SILPHIUM_MODEL` 可显式覆盖模型 id），Gateway 默认将其映射到 `gateway.default_model`（精确模型名或 `<provider>/<model>`；未设置时 `silphium` 不可用）；开启 `gateway.auto_route` 时改为按意图、可用性、延迟与计费类型（仅 `coding_plan` / `postpaid`）自动选路，coding plan 完全不可用时才降级到 postpaid，不回退 `default_model`（无可用候选返回 503）
- **压缩**: 启用
- **数据目录**: ~/.silphium/gateway/
  - PID 文件: ~/.silphium/gateway/gateway.pid
  - 日志文件: ~/.silphium/gateway/gateway.log

**DB**:
- **端口**: 20180
- **绑定**: 127.0.0.1:20180
- **用户**: root
- **密码**: root
- **命名空间**: silphium
- **数据库**: main
- **数据目录**: ~/.silphium/db/
  - PID 文件: ~/.silphium/db/db.pid
  - 日志文件: ~/.silphium/db/db.log
  - 数据文件: ~/.silphium/db/data/
  - 配置文件: ~/.silphium/db/config.toml

### 客户端连接

```bash
# silphium chat 自动检测 gateway
silphium chat  # 自动连接 http://127.0.0.1:20188/v1

# 或手动指定
SILPHIUM_BASE_URL=http://127.0.0.1:20188/v1 silphium chat

# 其他 OpenAI 兼容客户端
OPENAI_BASE_URL=http://127.0.0.1:20188/v1 your-client
```

### 配置文件

`~/.silphium/config.toml`:

```toml
[gateway]
port = 20188
host = "127.0.0.1"
default_model = "deepseek/deepseek-chat"  # 可选：虚拟模型 silphium 的目标模型（自动路由关闭时使用）
auto_route = false                        # 开启后对 model == "silphium" 自动选路
doc_inject = true                         # 对话自动注入知识库文档片段（与记忆共享预算）；false 关闭
compress = true
compress_min = 1500
compress_keep = 4
log_file = "~/.silphium/gateway/gateway.log"

[[gateway.providers]]
name = "deepseek"
base_url = "https://api.deepseek.com/v1"
api_key = "sk-..."
api_type = "openai"        # openai（默认）或 anthropic
models = ["deepseek-chat"]
```

`vendor` 可选 `auto`（默认，按 Base URL 识别）、`bailian`、`deepseek`、`volcengine`、`minimax`、`moonshot`、`gemini`、`zhipu`、`openai`、`anthropic`、`generic`；也可用 `model_vendors` 为单个模型覆盖厂商，适合统一透明代理网关。显式 `generic` 会关闭厂商适配。火山引擎方舟的 OpenAI 兼容地址为 `https://ark.cn-beijing.volces.com/api/v3`，Anthropic Messages 兼容地址为 `https://ark.cn-beijing.volces.com/api/compatible`；MiniMax 的 OpenAI 兼容地址为 `https://api.minimax.cn/v1`，Anthropic Messages 兼容地址为 `https://api.minimax.cn/anthropic`。Kimi / Moonshot 的 OpenAI 兼容地址为 `https://api.moonshot.cn/v1`（国际 `https://api.moonshot.ai/v1`），Kimi Code 为 `https://api.kimi.ai/coding/`，Anthropic Messages 兼容地址为 `https://api.moonshot.cn/anthropic`；Anthropic 协议使用 Bearer 鉴权。Google Gemini 的 OpenAI 兼容地址为 `https://generativelanguage.googleapis.com/v1beta/openai/`，网关会把 `/v1/chat/completions`、`/v1/models` 等路径规范到 `/v1beta/openai` 下（Base URL 写到 `/v1beta/openai`、`/v1beta` 或裸域名均可）。Kimi K3 始终开启推理，按协议使用 `reasoning_effort`、`reasoning.effort` 或 `output_config.effort`（`low|high|max`，默认 `max`），K2.6 支持 `thinking.type` 与 `thinking.keep`，K2.7 code 仅支持开启；隐式缓存通过 `prompt_cache_options` 或顶层 `cache_control` 表达。Gemini 3/4 将 `reasoning_effort` 映射为 `thinking_level`（`minimal|low|medium|high|xhigh`，按模型限制取值且无法关闭思考，`none` 回落到最低档），Gemini 2.5 映射为思考预算并支持 `none` 关闭；显式 `google.thinking_config`（含 `extra_body.google.thinking_config`）优先于通用 effort 字段并同步规范化，缓存标记与 developer 角色也会清理。适配层会规范路径、深度思考与 effort、工具选择、developer 角色及上下文缓存标记。

百炼 Token Plan / Coding Plan 的用量查询凭据由 `[gateway] bailian_usage_secret_ref`（网关默认）或厂商级 `usage_secret_ref`（优先，多账户各用各的）指定为 `cmdb://<ci-key>/<name>`；配置步骤见 README 的「百炼 Token Plan / Coding Plan 用量配置」，Web 厂商弹窗也会提示。

### 命令行参数（覆盖配置文件）

```bash
# 自定义端口
silphium gateway start --port 9000

# 配置转发厂商
silphium gateway providers set deepseek \
  --base-url https://api.deepseek.com/v1 --api-key sk-... --models deepseek-chat

# 查看 / 删除厂商
silphium gateway providers list
silphium gateway providers remove deepseek
silphium gateway reload
```

Gateway 启动后也可以在浏览器打开 `http://<gateway-host>:20188/ui` 管理厂商和默认模型；页面通过 `/api/providers` 与 `/api/default-model` 读写 `~/.silphium/config.toml`，保存后热生效。

## 架构

### 模块结构

```
cmd/silphium/
├── main.go              # 添加 gateway 子命令
└── gateway.go           # gateway 启动逻辑

internal/gateway/
├── server.go            # HTTP 服务器
├── handler.go           # 请求处理器
├── compressor.go        # 压缩逻辑（复用 internal/compress）
├── stream.go            # SSE 流处理
├── config.go            # 配置
└── server_test.go       # 测试

internal/compress/       # 压缩算法（与之前方案相同）
├── compress.go
├── detect.go
├── lines.go
├── json.go
├── code.go
├── prose.go
└── important.go
```

### 核心流程

```
客户端请求 POST /v1/chat/completions
    ↓
Gateway 接收请求
    ↓
解析 JSON body
    ↓
遍历 messages，找到 tool role 的消息
    ↓
对每个工具输出：
  - 检测内容类型（lines/json/code/prose）
  - 应用对应压缩策略
  - 保留重要信息（错误、警告、查询匹配）
  - 添加引用标记
    ↓
重新序列化请求
    ↓
转发给上游 API
    ↓
流式返回响应给客户端
```

## API 接口

### 支持的端点

```
POST /v1/chat/completions    # 聊天完成（压缩工具输出）
POST /v1/completions         # 文本完成（透传）
POST /v1/embeddings          # 嵌入（透传）
GET  /v1/models              # 可路由的虚拟模型 silphium、目标模型与已配置模型列表

GET  /gateway/health         # 健康检查
GET  /gateway/stats          # 压缩统计
GET  /gateway/config         # 当前配置
```

### 压缩标记

压缩后的工具输出会添加标记：

```json
{
  "role": "tool",
  "content": "[silphium:lines compressed, 145062 → 1159 chars, 99% saved]\n[前 15 行]\n...\n[错误行 + 上下文]\n...\n[后 15 行]\n\n[silphium ref=abc123 | 原始内容可通过 search_turns 检索]"
}
```

## 实现细节

### 1. 请求处理

```go
// internal/gateway/handler.go

func (g *Gateway) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
    // 读取请求体
    body, _ := io.ReadAll(r.Body)
    
    // 解析 JSON
    var req ChatRequest
    json.Unmarshal(body, &req)
    
    // 压缩工具输出
    if g.config.Compress {
        g.compressToolOutputs(&req)
    }
    
    // 重新序列化
    newBody, _ := json.Marshal(req)
    
    // 转发给上游
    upstreamReq, _ := http.NewRequest(r.Method, g.upstreamURL, bytes.NewReader(newBody))
    upstreamReq.Header = r.Header
    
    resp, _ := g.client.Do(upstreamReq)
    defer resp.Body.Close()
    
    // 流式返回
    if req.Stream {
        g.streamResponse(w, resp)
    } else {
        io.Copy(w, resp.Body)
    }
}
```

### 2. 压缩逻辑

```go
// internal/gateway/compressor.go

func (g *Gateway) compressToolOutputs(req *ChatRequest) {
    // 提取用户查询词
    terms := g.extractQueryTerms(req.Messages)
    
    // 保护最近 N 个工具结果
    keepRecent := g.config.CompressKeep
    
    // 从后往前数，保护最近的
    toolCount := 0
    for i := len(req.Messages) - 1; i >= 0; i-- {
        msg := &req.Messages[i]
        if msg.Role == "tool" {
            toolCount++
            if toolCount <= keepRecent {
                continue // 保护
            }
            
            // 压缩
            result := compress.Output(msg.Content, compress.Options{
                MinRunes:   g.config.CompressMin,
                QueryTerms: terms,
            })
            
            if result.Saved > 0 {
                msg.Content = result.Compressed
                g.stats.RecordCompression(result)
            }
        }
    }
}
```

### 3. SSE 流处理

```go
// internal/gateway/stream.go

func (g *Gateway) streamResponse(w http.ResponseWriter, resp *http.Response) {
    // 设置 SSE 头
    w.Header().Set("Content-Type", "text/event-stream")
    w.Header().Set("Cache-Control", "no-cache")
    w.Header().Set("Connection", "keep-alive")
    
    // 逐行读取上游响应
    scanner := bufio.NewScanner(resp.Body)
    for scanner.Scan() {
        line := scanner.Text()
        
        // 直接转发（不修改响应）
        fmt.Fprintf(w, "%s\n", line)
        if f, ok := w.(http.Flusher); ok {
            f.Flush()
        }
        
        // 解析 usage 信息（如果有）
        if strings.HasPrefix(line, "data: ") {
            g.parseUsage(line)
        }
    }
}
```

### 4. 统计和监控

```go
// internal/gateway/stats.go

type Stats struct {
    mu                sync.Mutex
    RequestsTotal     int64
    RequestsCompressed int64
    CharsBefore       int64
    CharsAfter        int64
    ByKind            map[string]int64 // lines/json/code/prose
}

func (s *Stats) RecordCompression(result compress.Result) {
    s.mu.Lock()
    defer s.mu.Unlock()
    
    s.RequestsCompressed++
    s.CharsBefore += int64(len(result.Original))
    s.CharsAfter += int64(len(result.Compressed))
    s.ByKind[result.Kind]++
}

func (g *Gateway) handleStats(w http.ResponseWriter, r *http.Request) {
    json.NewEncoder(w).Encode(g.stats)
}
```

## 启动命令

### Gateway 命令实现

```go
// cmd/silphium/gateway.go

func runGateway(args []string) error {
    if len(args) == 0 {
        return fmt.Errorf("usage: silphium gateway <start|stop|status|restart|reload>")
    }
    
    cmd := args[0]
    switch cmd {
    case "start":
        return startGateway(args[1:])
    case "stop":
        return stopGateway()
    case "status":
        return showGatewayStatus()
    case "restart":
        if err := stopGateway(); err != nil {
            log.Printf("stop failed: %v", err)
        }
        return startGateway(args[1:])
    case "reload":
        return reloadGateway()
    default:
        return fmt.Errorf("unknown command: %s", cmd)
    }
}

func startGateway(args []string) error {
    // 检查是否已在运行
    if pid, err := readPID(); err == nil {
        if isRunning(pid) {
            return fmt.Errorf("gateway already running (PID %d)", pid)
        }
    }
    
    // 检查 DB 是否运行，没有则自动启动
    if err := ensureDBRunning(); err != nil {
        return fmt.Errorf("failed to start DB: %w", err)
    }
    
    // 加载配置
    cfg := loadConfig(args)
    
    // 创建数据目录
    os.MkdirAll(cfg.DataDir, 0755)
    
    // 后台运行
    if !cfg.Debug {
        return daemonize(cfg)
    }
    
    // 前台运行（调试模式）
    return runServer(cfg)
}

// ensureDBRunning 检查 DB 是否运行，没有则自动启动
func ensureDBRunning() error {
    // 检查 DB 是否已在运行
    if dbRunning() {
        return nil
    }
    
    fmt.Println("DB not running, starting SurrealDB...")
    
    // 启动 DB
    if err := startDB(nil); err != nil {
        return err
    }
    
    // 等待 DB 就绪
    return waitForDB(10 * time.Second)
}

// dbRunning 检查 DB 进程是否在运行
func dbRunning() bool {
    pid, err := readDBPID()
    if err != nil {
        return false
    }
    return isRunning(pid)
}

// waitForDB 等待 DB 就绪（通过 WebSocket 连接测试）
func waitForDB(timeout time.Duration) error {
    deadline := time.Now().Add(timeout)
    endpoint := fmt.Sprintf("ws://%s", dbBind())
    
    for time.Now().Before(deadline) {
        // 尝试连接 SurrealDB WebSocket
        conn, _, err := websocket.DefaultDialer.Dial(endpoint, nil)
        if err == nil {
            conn.Close()
            fmt.Println("DB is ready")
            return nil
        }
        time.Sleep(200 * time.Millisecond)
    }
    
    return fmt.Errorf("DB did not become ready within %v", timeout)
}
```

**注意**：完整的实现代码（包括 daemonize、runServer、stopGateway、showGatewayStatus、reloadGateway、PID 管理等）请参考 `docs/service-management-plan.md`。本文档仅展示核心流程，避免重复。

func daemonize(cfg *Config) error {
    // 重新执行自己，带 --daemon 标志
    cmd := exec.Command(os.Args[0], "gateway", "start", "--daemon")
    cmd.Env = append(os.Environ(), "SILPHIUM_GATEWAY_DAEMON=1")
    
    // 重定向输出到日志文件
    logFile, _ := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
    cmd.Stdout = logFile
    cmd.Stderr = logFile
    
    if err := cmd.Start(); err != nil {
        return err
    }
    
    // 写入 PID 文件
    writePID(cmd.Process.Pid)
    
    fmt.Printf("Gateway started (PID %d)\n", cmd.Process.Pid)
    fmt.Printf("  Port: %d\n", cfg.Port)
    fmt.Printf("  Upstream: %s\n", cfg.Upstream)
    fmt.Printf("  Log: %s\n", cfg.LogFile)
    
    return nil
}

func runServer(cfg *Config) error {
    gw, err := gateway.New(cfg)
    if err != nil {
        return err
    }
    
    // 写入 PID 文件
    writePID(os.Getpid())
    defer removePID()
    
    // 处理信号
    sigCh := make(chan os.Signal, 1)
    signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
    
    go func() {
        for sig := range sigCh {
            switch sig {
            case syscall.SIGHUP:
                log.Println("reloading configuration...")
                gw.Reload()
            case syscall.SIGTERM, syscall.SIGINT:
                log.Println("shutting down...")
                gw.Shutdown()
                os.Exit(0)
            }
        }
    }()
    
    fmt.Printf("Silphium Gateway listening on :%d\n", cfg.Port)
    fmt.Printf("Upstream: %s\n", cfg.Upstream)
    fmt.Printf("Compression: %v (min %d chars, keep recent %d)\n",
        cfg.Compress, cfg.CompressMin, cfg.CompressKeep)
    
    return gw.Serve()
}

func stopGateway() error {
    pid, err := readPID()
    if err != nil {
        return fmt.Errorf("gateway not running (no PID file)")
    }
    
    if !isRunning(pid) {
        removePID()
        return fmt.Errorf("gateway not running (stale PID file)")
    }
    
    // 发送 SIGTERM
    proc, _ := os.FindProcess(pid)
    if err := proc.Signal(syscall.SIGTERM); err != nil {
        return err
    }
    
    // 等待进程退出
    for i := 0; i < 10; i++ {
        time.Sleep(100 * time.Millisecond)
        if !isRunning(pid) {
            removePID()
            fmt.Printf("Gateway stopped (PID %d)\n", pid)
            return nil
        }
    }
    
    // 强制杀死
    proc.Kill()
    removePID()
    fmt.Printf("Gateway killed (PID %d)\n", pid)
    return nil
}

func showStatus() error {
    pid, err := readPID()
    if err != nil {
        fmt.Println("Gateway: not running")
        return nil
    }
    
    if !isRunning(pid) {
        fmt.Printf("Gateway: not running (stale PID file: %d)\n", pid)
        return nil
    }
    
    // 检查健康状态
    resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/gateway/health", defaultPort))
    if err != nil {
        fmt.Printf("Gateway: running (PID %d) but not responding\n", pid)
        return nil
    }
    defer resp.Body.Close()
    
    var status struct {
        Status    string `json:"status"`
        Uptime    string `json:"uptime"`
        Requests  int64  `json:"requests"`
        Compressed int64 `json:"compressed"`
    }
    json.NewDecoder(resp.Body).Decode(&status)
    
    fmt.Printf("Gateway: running (PID %d)\n", pid)
    fmt.Printf("  Port: %d\n", defaultPort)
    fmt.Printf("  Uptime: %s\n", status.Uptime)
    fmt.Printf("  Requests: %d\n", status.Requests)
    fmt.Printf("  Compressed: %d\n", status.Compressed)
    
    return nil
}

func reloadGateway() error {
    pid, err := readPID()
    if err != nil {
        return fmt.Errorf("gateway not running")
    }
    
    if !isRunning(pid) {
        return fmt.Errorf("gateway not running (stale PID file)")
    }
    
    // 发送 SIGHUP
    proc, _ := os.FindProcess(pid)
    if err := proc.Signal(syscall.SIGHUP); err != nil {
        return err
    }
    
    fmt.Printf("Gateway reloaded (PID %d)\n", pid)
    return nil
}

// PID 文件管理
func pidFile() string {
    return filepath.Join(dataDir(), "gateway.pid")
}

func writePID(pid int) error {
    return os.WriteFile(pidFile(), []byte(strconv.Itoa(pid)), 0644)
}

func readPID() (int, error) {
    data, err := os.ReadFile(pidFile())
    if err != nil {
        return 0, err
    }
    return strconv.Atoi(strings.TrimSpace(string(data)))
}

func removePID() {
    os.Remove(pidFile())
}

func isRunning(pid int) bool {
    proc, err := os.FindProcess(pid)
    if err != nil {
        return false
    }
    // 发送信号 0 检查进程是否存在
    return proc.Signal(syscall.Signal(0)) == nil
}
```

### DB 命令实现

```go
// cmd/silphium/db.go

func runDB(args []string) error {
    if len(args) == 0 {
        return fmt.Errorf("usage: silphium db <start|stop|status|restart|reload|schema>")
    }

    cmd := args[0]
    switch cmd {
    case "start":
        return startDB(args[1:])
    case "stop":
        return stopDB()
    case "status":
        return showDBStatus()
    case "restart":
        if err := stopDB(); err != nil {
            log.Printf("stop failed: %v", err)
        }
        return startDB(args[1:])
    case "reload":
        return reloadDB()
    case "schema":
        return applySchema(args[1:])
    default:
        return fmt.Errorf("unknown command: %s", cmd)
    }
}

func startDB(args []string) error {
    // 检查是否已在运行
    if pid, err := readDBPID(); err == nil {
        if isRunning(pid) {
            return fmt.Errorf("DB already running (PID %d)", pid)
        }
    }

    cfg := loadDBConfig(args)

    // 确保 surreal 二进制存在
    bin, err := ensureSurrealBin(cfg)
    if err != nil {
        return fmt.Errorf("surreal not found: %w", err)
    }

    // 创建数据目录
    os.MkdirAll(cfg.DataDir, 0755)

    // 构建启动命令
    dbPath := filepath.Join(cfg.DataDir, "data")
    cmd := exec.Command(bin, "start",
        "--user", cfg.User,
        "--pass", cfg.Pass,
        "--bind", cfg.Bind,
        "surrealkv://"+dbPath,
    )

    // 日志文件
    logFile, _ := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
    cmd.Stdout = logFile
    cmd.Stderr = logFile

    if err := cmd.Start(); err != nil {
        return err
    }

    // 写入 PID
    writeDBPID(cmd.Process.Pid)

    fmt.Printf("DB started (PID %d)\n", cmd.Process.Pid)
    fmt.Printf("  Bind: %s\n", cfg.Bind)
    fmt.Printf("  Data: %s\n", dbPath)
    fmt.Printf("  Log: %s\n", cfg.LogFile)

    return nil
}

func stopDB() error {
    pid, err := readDBPID()
    if err != nil {
        return fmt.Errorf("DB not running (no PID file)")
    }

    if !isRunning(pid) {
        removeDBPID()
        return fmt.Errorf("DB not running (stale PID file)")
    }

    proc, _ := os.FindProcess(pid)
    proc.Signal(syscall.SIGTERM)

    for i := 0; i < 10; i++ {
        time.Sleep(100 * time.Millisecond)
        if !isRunning(pid) {
            removeDBPID()
            fmt.Printf("DB stopped (PID %d)\n", pid)
            return nil
        }
    }

    proc.Kill()
    removeDBPID()
    fmt.Printf("DB killed (PID %d)\n", pid)
    return nil
}

func showDBStatus() error {
    pid, err := readDBPID()
    if err != nil {
        fmt.Println("DB: not running")
        return nil
    }

    if !isRunning(pid) {
        fmt.Printf("DB: not running (stale PID file: %d)\n", pid)
        return nil
    }

    // 检查连通性
    cfg := loadDBConfig(nil)
    endpoint := fmt.Sprintf("ws://%s", cfg.Bind)
    conn, _, err := websocket.DefaultDialer.Dial(endpoint, nil)
    if err != nil {
        fmt.Printf("DB: running (PID %d) but not responding\n", pid)
        return nil
    }
    conn.Close()

    fmt.Printf("DB: running (PID %d)\n", pid)
    fmt.Printf("  Bind: %s\n", cfg.Bind)
    fmt.Printf("  Endpoint: %s\n", endpoint)
    fmt.Printf("  Namespace: %s\n", cfg.NS)
    fmt.Printf("  Database: %s\n", cfg.DBName)

    return nil
}

func reloadDB() error {
    pid, err := readDBPID()
    if err != nil {
        return fmt.Errorf("DB not running")
    }
    if !isRunning(pid) {
        return fmt.Errorf("DB not running (stale PID file)")
    }

    proc, _ := os.FindProcess(pid)
    proc.Signal(syscall.SIGHUP)

    fmt.Printf("DB reloaded (PID %d)\n", pid)
    return nil
}

func applySchema(args []string) error {
    cfg := loadDBConfig(nil)

    // 检查 DB 是否运行
    if !dbRunning() {
        return fmt.Errorf("DB not running, start it first: silphium db start")
    }

    // 找到 surreal 二进制
    bin, err := findSurrealBin()
    if err != nil {
        return err
    }

    endpoint := fmt.Sprintf("ws://%s", cfg.Bind)

    // 按文件名顺序应用 schema/*.surql
    files, _ := filepath.Glob("schema/*.surql")
    sort.Strings(files)

    applied := 0
    for _, f := range files {
        fmt.Printf("应用 %s\n", f)

        content, _ := os.ReadFile(f)
        cmd := exec.Command(bin, "sql",
            "-e", endpoint,
            "-u", cfg.User,
            "-p", cfg.Pass,
            "--ns", cfg.NS,
            "--db", cfg.DBName,
        )
        cmd.Stdin = bytes.NewReader(content)
        cmd.Stdout = os.Stdout
        cmd.Stderr = os.Stderr

        if err := cmd.Run(); err != nil {
            return fmt.Errorf("apply %s failed: %w", f, err)
        }
        applied++
    }

    fmt.Printf("已应用 %d 个 schema 文件\n", applied)
    return nil
}

// DB 配置
type DBConfig struct {
    Bind    string // 127.0.0.1:20180
    User    string // root
    Pass    string // root
    NS      string // silphium
    DBName  string // main
    DataDir string // ~/.silphium/db/
    LogFile string // ~/.silphium/db/db.log
}

// homeDir 返回用户主目录
func homeDir() string {
    home, _ := os.UserHomeDir()
    return home
}

func loadDBConfig(args []string) *DBConfig {
    cfg := &DBConfig{
        Bind:    "127.0.0.1:20180",
        User:    "root",
        Pass:    "root",
        NS:      "silphium",
        DBName:  "main",
        DataDir: filepath.Join(homeDir(), ".silphium", "db"),
        LogFile: filepath.Join(homeDir(), ".silphium", "db", "db.log"),
    }

    // 从配置文件加载
    configPath := filepath.Join(cfg.DataDir, "config.toml")
    if data, err := os.ReadFile(configPath); err == nil {
        // 解析 toml 覆盖默认值
        parseDBConfig(data, cfg)
    }

    // 从环境变量加载
    if v := os.Getenv("SILPHIUM_DB_BIND"); v != "" { cfg.Bind = v }
    if v := os.Getenv("SILPHIUM_DB_USER"); v != "" { cfg.User = v }
    if v := os.Getenv("SILPHIUM_DB_PASS"); v != "" { cfg.Pass = v }
    if v := os.Getenv("SILPHIUM_DB_NS"); v != ""   { cfg.NS = v }
    if v := os.Getenv("SILPHIUM_DB_NAME"); v != ""  { cfg.DBName = v }

    // 从命令行参数加载
    for i := 0; i < len(args)-1; i++ {
        switch args[i] {
        case "--bind": cfg.Bind = args[i+1]
        case "--user": cfg.User = args[i+1]
        case "--pass": cfg.Pass = args[i+1]
        }
    }

    return cfg
}

// PID 文件管理（DB）
func dbPIDFile() string {
    return filepath.Join(homeDir(), ".silphium", "db", "db.pid")
}

func writeDBPID(pid int) error {
    os.MkdirAll(filepath.Dir(dbPIDFile()), 0755)
    return os.WriteFile(dbPIDFile(), []byte(strconv.Itoa(pid)), 0644)
}

func readDBPID() (int, error) {
    data, err := os.ReadFile(dbPIDFile())
    if err != nil {
        return 0, err
    }
    return strconv.Atoi(strings.TrimSpace(string(data)))
}

func removeDBPID() {
    os.Remove(dbPIDFile())
}
```

## 与 silphium chat 的集成

### 方式 1：手动指定

```bash
# 启动 gateway
silphium gateway &

# chat 连接 gateway
SILPHIUM_BASE_URL=http://127.0.0.1:20188/v1 silphium chat
```

### 方式 2：自动检测（推荐）

```go
// cmd/silphium/main.go

func detectGateway() string {
    // 检查环境变量
    if url := os.Getenv("SILPHIUM_BASE_URL"); url != "" {
        return url
    }
    
    // 检查 gateway 是否在运行
    resp, err := http.Get("http://127.0.0.1:20188/gateway/health")
    if err == nil && resp.StatusCode == 200 {
        fmt.Println("检测到 Silphium Gateway，自动连接")
        return "http://127.0.0.1:20188/v1"
    }
    
    // 默认使用本机 Gateway 地址
    return "http://127.0.0.1:20188/v1"
}
```

## 配置示例

### 开发环境

```bash
# 启动 gateway，启用压缩
silphium gateway --compress --compress-min 1000

# chat 使用 gateway
SILPHIUM_BASE_URL=http://127.0.0.1:20188/v1 silphium chat
```

### 生产环境

```bash
# 后台运行 gateway
silphium gateway --daemon --compress

# 或者使用 systemd/supervisor 管理
```

### Docker

```dockerfile
FROM golang:1.27 AS builder
WORKDIR /app
COPY . .
RUN make build

FROM debian:bookworm-slim
COPY --from=builder /app/bin/silphium /usr/local/bin/
EXPOSE 20188
CMD ["silphium", "gateway", "--compress"]
```

## 实现计划

### Phase 1: 基础 Gateway（1 周）

1. 创建 `internal/gateway/` 包
2. 实现 HTTP 服务器和路由
3. 实现请求转发（不压缩）
4. 实现 SSE 流处理
5. 添加 `silphium gateway` 子命令
6. 基础测试

### Phase 2: 压缩集成（1-2 周）

1. 创建 `internal/compress/` 包
2. 实现内容检测
3. 实现日志压缩（最常用）
4. 集成到 gateway
5. 压缩测试

### Phase 3: 其他压缩器（1-2 周）

1. JSON 压缩
2. 代码压缩
3. 散文压缩
4. 重要信息识别优化

### Phase 4: 完善（1 周）

1. 统计和监控
2. 配置热加载
3. 自动检测
4. 文档和示例

## 优势

1. **统一入口**：所有客户端通过 gateway，统一管理
2. **灵活部署**：可以本地运行，也可以远程部署
3. **不侵入**：不修改 silphium chat 代码
4. **可扩展**：可以添加更多功能（缓存、限流、审计等）
5. **兼容性好**：OpenAI 兼容接口，支持各种客户端

## 与内部集成的对比

| 特性 | Gateway | 内部集成 |
|------|---------|----------|
| 部署复杂度 | 需要额外进程 | 无额外进程 |
| 灵活性 | 高，可服务多客户端 | 低，只服务 silphium |
| 性能 | 略低（网络开销） | 略高（无网络） |
| 可维护性 | 独立模块，易测试 | 与核心耦合 |
| 扩展性 | 可添加更多功能 | 受限于 silphium 架构 |

**推荐**：先实现 Gateway，后续可以考虑将压缩逻辑提取为共享库，供两种方式复用。
