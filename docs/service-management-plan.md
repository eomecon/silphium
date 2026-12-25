# Silphium 服务管理实现计划

## 概述

实现 `silphium gateway` 和 `silphium db` 的服务管理命令，支持后台运行、生命周期管理和自动依赖启动。

## 实现范围

### 1. DB 服务管理
- `silphium db start` - 启动 SurrealDB（后台）
- `silphium db stop` - 停止 DB
- `silphium db status` - 查看状态
- `silphium db restart` - 重启
- `silphium db reload` - 重新加载配置
- `silphium db schema` - 应用数据库 schema

### 2. Gateway 服务管理
- `silphium gateway start` - 启动 Gateway（自动检查并启动 DB）
- `silphium gateway stop` - 停止 Gateway
- `silphium gateway status` - 查看状态
- `silphium gateway restart` - 重启
- `silphium gateway reload` - 重新加载配置

### 3. 自动依赖
- `gateway start` 检查 DB 是否运行
- 如果 DB 未运行，自动启动 DB
- 等待 DB 就绪后再启动 Gateway

## 文件结构

```
cmd/silphium/
├── main.go              # 注册 gateway 和 db 子命令
├── gateway.go           # gateway 命令实现
└── db.go                # db 命令实现

internal/service/
├── service.go           # 通用服务管理接口
├── pid.go               # PID 文件管理
├── process.go           # 进程检查和信号发送
├── daemon.go            # 后台运行（daemonize）
└── config.go            # 配置加载

internal/gateway/
├── server.go            # HTTP 服务器（已有）
├── handler.go           # 请求处理（已有）
└── config.go            # Gateway 配置
```

## 实现步骤

### Phase 1: 基础设施（internal/service/）

#### 1.1 PID 文件管理 (`internal/service/pid.go`)

```go
package service

import (
    "fmt"
    "os"
    "path/filepath"
    "strconv"
    "strings"
)

// PIDFile manages a PID file for a service
type PIDFile struct {
    path string
}

// NewPIDFile creates a PID file manager
func NewPIDFile(dir, name string) *PIDFile {
    return &PIDFile{
        path: filepath.Join(dir, name+".pid"),
    }
}

// Write writes the PID to file
func (p *PIDFile) Write(pid int) error {
    if err := os.MkdirAll(filepath.Dir(p.path), 0755); err != nil {
        return err
    }
    return os.WriteFile(p.path, []byte(strconv.Itoa(pid)), 0644)
}

// Read reads the PID from file
func (p *PIDFile) Read() (int, error) {
    data, err := os.ReadFile(p.path)
    if err != nil {
        return 0, err
    }
    return strconv.Atoi(strings.TrimSpace(string(data)))
}

// Remove removes the PID file
func (p *PIDFile) Remove() error {
    return os.Remove(p.path)
}

// Path returns the PID file path
func (p *PIDFile) Path() string {
    return p.path
}
```

#### 1.2 进程管理 (`internal/service/process.go`)

```go
package service

import (
    "os"
    "syscall"
)

// IsRunning checks if a process is running
func IsRunning(pid int) bool {
    proc, err := os.FindProcess(pid)
    if err != nil {
        return false
    }
    // Send signal 0 to check if process exists
    return proc.Signal(syscall.Signal(0)) == nil
}

// SendSignal sends a signal to a process
func SendSignal(pid int, sig syscall.Signal) error {
    proc, err := os.FindProcess(pid)
    if err != nil {
        return err
    }
    return proc.Signal(sig)
}

// StopProcess stops a process gracefully, then forcefully if needed
func StopProcess(pid int, waitMs int) error {
    if !IsRunning(pid) {
        return nil
    }

    // Send SIGTERM
    if err := SendSignal(pid, syscall.SIGTERM); err != nil {
        return err
    }

    // Wait for process to exit
    for i := 0; i < waitMs/100; i++ {
        if !IsRunning(pid) {
            return nil
        }
        sleep(100)
    }

    // Force kill
    return SendSignal(pid, syscall.SIGKILL)
}

func sleep(ms int) {
    // Use time.Sleep in actual implementation
}
```

#### 1.3 后台运行 (`internal/service/daemon.go`)

```go
package service

import (
    "fmt"
    "os"
    "os/exec"
    "path/filepath"
)

// Daemonize restarts the current process in the background
func Daemonize(args []string, logFile string) error {
    cmd := exec.Command(os.Args[0], args...)
    cmd.Env = append(os.Environ(), "SILPHIUM_DAEMON=1")

    // Open log file
    if err := os.MkdirAll(filepath.Dir(logFile), 0755); err != nil {
        return err
    }

    f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
    if err != nil {
        return err
    }

    cmd.Stdout = f
    cmd.Stderr = f

    if err := cmd.Start(); err != nil {
        f.Close()
        return err
    }

    // Don't wait for the process
    go cmd.Wait()

    fmt.Printf("Started in background (PID %d)\n", cmd.Process.Pid)
    fmt.Printf("Log: %s\n", logFile)

    return nil
}

// IsDaemon checks if running as daemon
func IsDaemon() bool {
    return os.Getenv("SILPHIUM_DAEMON") == "1"
}
```

#### 1.4 配置加载 (`internal/service/config.go`)

```go
package service

import (
    "os"
    "path/filepath"

    "github.com/BurntSushi/toml"
)

// HomeDir returns the silphium home directory
func HomeDir() string {
    home, _ := os.UserHomeDir()
    return filepath.Join(home, ".silphium")
}

// LoadConfig loads a TOML config file
func LoadConfig(path string, v interface{}) error {
    _, err := toml.DecodeFile(path, v)
    return err
}

// SaveConfig saves a TOML config file
func SaveConfig(path string, v interface{}) error {
    if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
        return err
    }
    f, err := os.Create(path)
    if err != nil {
        return err
    }
    defer f.Close()
    return toml.NewEncoder(f).Encode(v)
}
```

### Phase 2: DB 服务管理

#### 2.1 DB 配置 (`internal/service/db_config.go`)

```go
package service

// DBConfig holds DB configuration
type DBConfig struct {
    Bind    string `toml:"bind"`
    User    string `toml:"user"`
    Pass    string `toml:"pass"`
    NS      string `toml:"namespace"`
    DB      string `toml:"database"`
    DataDir string `toml:"data_dir"`
    LogFile string `toml:"log_file"`
}

// DefaultDBConfig returns default DB configuration
func DefaultDBConfig() *DBConfig {
    home := HomeDir()
    return &DBConfig{
        Bind:    "127.0.0.1:20180",
        User:    "root",
        Pass:    "root",
        NS:      "silphium",
        DB:      "main",
        DataDir: filepath.Join(home, "db"),
        LogFile: filepath.Join(home, "db", "db.log"),
    }
}

// LoadDBConfig loads DB config from file, env, and flags
func LoadDBConfig(args []string) *DBConfig {
    cfg := DefaultDBConfig()

    // Load from config file
    configPath := filepath.Join(cfg.DataDir, "config.toml")
    LoadConfig(configPath, cfg)

    // Override from environment
    if v := os.Getenv("SILPHIUM_DB_BIND"); v != "" {
        cfg.Bind = v
    }
    if v := os.Getenv("SILPHIUM_DB_USER"); v != "" {
        cfg.User = v
    }
    if v := os.Getenv("SILPHIUM_DB_PASS"); v != "" {
        cfg.Pass = v
    }
    if v := os.Getenv("SILPHIUM_DB_NS"); v != "" {
        cfg.NS = v
    }
    if v := os.Getenv("SILPHIUM_DB_NAME"); v != "" {
        cfg.DB = v
    }

    // Override from command line
    for i := 0; i < len(args)-1; i++ {
        switch args[i] {
        case "--bind":
            cfg.Bind = args[i+1]
        case "--user":
            cfg.User = args[i+1]
        case "--pass":
            cfg.Pass = args[i+1]
        }
    }

    return cfg
}
```

#### 2.2 DB 命令实现 (`cmd/silphium/db.go`)

```go
package main

import (
    "bytes"
    "fmt"
    "os"
    "os/exec"
    "path/filepath"
    "sort"
    "syscall"
    "time"

    "silphium/internal/service"

    "github.com/gorilla/websocket"
)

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
        stopDB()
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
    cfg := service.LoadDBConfig(args)
    pidFile := service.NewPIDFile(cfg.DataDir, "db")

    // Check if already running
    if pid, err := pidFile.Read(); err == nil {
        if service.IsRunning(pid) {
            return fmt.Errorf("DB already running (PID %d)", pid)
        }
        pidFile.Remove()
    }

    // Find surreal binary
    bin, err := findSurrealBin()
    if err != nil {
        return err
    }

    // Create data directory
    if err := os.MkdirAll(cfg.DataDir, 0755); err != nil {
        return err
    }

    // Build command
    dbPath := filepath.Join(cfg.DataDir, "data")
    cmdArgs := []string{
        "start",
        "--user", cfg.User,
        "--pass", cfg.Pass,
        "--bind", cfg.Bind,
        "surrealkv://" + dbPath,
    }

    // Daemonize or run in foreground
    if !service.IsDaemon() {
        return service.Daemonize(append([]string{"db", "start"}, args...), cfg.LogFile)
    }

    // Start process
    cmd := exec.Command(bin, cmdArgs...)
    logFile, _ := os.OpenFile(cfg.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
    cmd.Stdout = logFile
    cmd.Stderr = logFile

    if err := cmd.Start(); err != nil {
        return err
    }

    // Write PID
    if err := pidFile.Write(cmd.Process.Pid); err != nil {
        return err
    }

    // Handle signals
    go func() {
        sigCh := make(chan os.Signal, 1)
        signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
        for sig := range sigCh {
            switch sig {
            case syscall.SIGHUP:
                // Reload config (if supported)
            case syscall.SIGTERM, syscall.SIGINT:
                pidFile.Remove()
                os.Exit(0)
            }
        }
    }()

    fmt.Printf("DB started (PID %d)\n", cmd.Process.Pid)
    fmt.Printf("  Bind: %s\n", cfg.Bind)
    fmt.Printf("  Data: %s\n", dbPath)
    fmt.Printf("  Log: %s\n", cfg.LogFile)

    return cmd.Wait()
}

func stopDB() error {
    cfg := service.LoadDBConfig(nil)
    pidFile := service.NewPIDFile(cfg.DataDir, "db")

    pid, err := pidFile.Read()
    if err != nil {
        return fmt.Errorf("DB not running (no PID file)")
    }

    if !service.IsRunning(pid) {
        pidFile.Remove()
        return fmt.Errorf("DB not running (stale PID file)")
    }

    if err := service.StopProcess(pid, 1000); err != nil {
        return err
    }

    pidFile.Remove()
    fmt.Printf("DB stopped (PID %d)\n", pid)
    return nil
}

func showDBStatus() error {
    cfg := service.LoadDBConfig(nil)
    pidFile := service.NewPIDFile(cfg.DataDir, "db")

    pid, err := pidFile.Read()
    if err != nil {
        fmt.Println("DB: not running")
        return nil
    }

    if !service.IsRunning(pid) {
        fmt.Printf("DB: not running (stale PID file: %d)\n", pid)
        return nil
    }

    // Check connectivity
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
    fmt.Printf("  Database: %s\n", cfg.DB)

    return nil
}

func reloadDB() error {
    cfg := service.LoadDBConfig(nil)
    pidFile := service.NewPIDFile(cfg.DataDir, "db")

    pid, err := pidFile.Read()
    if err != nil {
        return fmt.Errorf("DB not running")
    }

    if !service.IsRunning(pid) {
        return fmt.Errorf("DB not running (stale PID file)")
    }

    if err := service.SendSignal(pid, syscall.SIGHUP); err != nil {
        return err
    }

    fmt.Printf("DB reloaded (PID %d)\n", pid)
    return nil
}

func applySchema(args []string) error {
    cfg := service.LoadDBConfig(nil)

    // Check if DB is running
    if !isDBRunning() {
        return fmt.Errorf("DB not running, start it first: silphium db start")
    }

    // Find surreal binary
    bin, err := findSurrealBin()
    if err != nil {
        return err
    }

    endpoint := fmt.Sprintf("ws://%s", cfg.Bind)

    // Find schema files
    files, err := filepath.Glob("schema/*.surql")
    if err != nil {
        return err
    }
    sort.Strings(files)

    if len(files) == 0 {
        return fmt.Errorf("no schema files found in schema/")
    }

    // Apply each schema file
    for _, f := range files {
        fmt.Printf("应用 %s\n", f)

        content, err := os.ReadFile(f)
        if err != nil {
            return err
        }

        cmd := exec.Command(bin, "sql",
            "-e", endpoint,
            "-u", cfg.User,
            "-p", cfg.Pass,
            "--ns", cfg.NS,
            "--db", cfg.DB,
        )
        cmd.Stdin = bytes.NewReader(content)
        cmd.Stdout = os.Stdout
        cmd.Stderr = os.Stderr

        if err := cmd.Run(); err != nil {
            return fmt.Errorf("apply %s failed: %w", f, err)
        }
    }

    fmt.Printf("已应用 %d 个 schema 文件\n", len(files))
    return nil
}

// isDBRunning checks if DB is running
func isDBRunning() bool {
    cfg := service.LoadDBConfig(nil)
    pidFile := service.NewPIDFile(cfg.DataDir, "db")

    pid, err := pidFile.Read()
    if err != nil {
        return false
    }

    return service.IsRunning(pid)
}

// ensureDBRunning checks if DB is running, starts it if not
func ensureDBRunning() error {
    if isDBRunning() {
        return nil
    }

    fmt.Println("DB not running, starting SurrealDB...")

    if err := startDB(nil); err != nil {
        return err
    }

    // Wait for DB to be ready
    return waitForDB(10 * time.Second)
}

// waitForDB waits for DB to be ready
func waitForDB(timeout time.Duration) error {
    cfg := service.LoadDBConfig(nil)
    endpoint := fmt.Sprintf("ws://%s", cfg.Bind)

    deadline := time.Now().Add(timeout)
    for time.Now().Before(deadline) {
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

// findSurrealBin finds the surreal binary
func findSurrealBin() (string, error) {
    // Check common locations
    paths := []string{
        "surreal",
        filepath.Join(os.Getenv("HOME"), ".local", "bin", "surreal"),
        "/usr/local/bin/surreal",
    }

    for _, p := range paths {
        if path, err := exec.LookPath(p); err == nil {
            return path, nil
        }
    }

    return "", fmt.Errorf("surreal binary not found, install it first")
}
```

### Phase 3: Gateway 服务管理

#### 3.1 Gateway 配置 (`internal/service/gateway_config.go`)

```go
package service

// GatewayConfig holds Gateway configuration
type GatewayConfig struct {
    Port         int    `toml:"port"`
    Upstream     string `toml:"upstream"`
    Host         string `toml:"host"`
    Compress     bool   `toml:"compress"`
    CompressMin  int    `toml:"compress_min"`
    CompressKeep int    `toml:"compress_keep"`
    LogFile      string `toml:"log_file"`
}

// DefaultGatewayConfig returns default Gateway configuration
func DefaultGatewayConfig() *GatewayConfig {
    home := HomeDir()
    return &GatewayConfig{
        Port:         20188,
        Providers: []ProviderConfig{{
            Name:    "deepseek",
            BaseURL: "https://api.deepseek.com/v1",
            APIType: "openai",
        }},
        Host:         "127.0.0.1",
        Compress:     true,
        CompressMin:  1500,
        CompressKeep: 4,
        LogFile:      filepath.Join(home, "gateway", "gateway.log"),
    }
}

// LoadGatewayConfig loads Gateway config from file, env, and flags
func LoadGatewayConfig(args []string) *GatewayConfig {
    cfg := DefaultGatewayConfig()

    // Load from config file
    home := HomeDir()
    configPath := filepath.Join(home, "gateway", "config.toml")
    LoadConfig(configPath, cfg)

    // Override from environment
    if v := os.Getenv("SILPHIUM_GATEWAY_PORT"); v != "" {
        // parse int
    }
    if v := os.Getenv("SILPHIUM_GATEWAY_UPSTREAM"); v != "" {
        cfg.Upstream = v
    }
    if v := os.Getenv("SILPHIUM_GATEWAY_COMPRESS"); v == "false" {
        cfg.Compress = false
    }

    // Override from command line
    for i := 0; i < len(args)-1; i++ {
        switch args[i] {
        case "--port":
            // parse int
        case "--upstream":
            cfg.Upstream = args[i+1]
        case "--no-compress":
            cfg.Compress = false
        }
    }

    return cfg
}
```

#### 3.2 Gateway 命令实现 (`cmd/silphium/gateway.go`)

```go
package main

import (
    "encoding/json"
    "fmt"
    "net/http"
    "os"
    "syscall"

    "silphium/internal/gateway"
    "silphium/internal/service"
)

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
        stopGateway()
        return startGateway(args[1:])
    case "reload":
        return reloadGateway()
    default:
        return fmt.Errorf("unknown command: %s", cmd)
    }
}

func startGateway(args []string) error {
    cfg := service.LoadGatewayConfig(args)
    home := service.HomeDir()
    pidFile := service.NewPIDFile(filepath.Join(home, "gateway"), "gateway")

    // Check if already running
    if pid, err := pidFile.Read(); err == nil {
        if service.IsRunning(pid) {
            return fmt.Errorf("Gateway already running (PID %d)", pid)
        }
        pidFile.Remove()
    }

    // Ensure DB is running
    if err := ensureDBRunning(); err != nil {
        return fmt.Errorf("failed to start DB: %w", err)
    }

    // Create data directory
    dataDir := filepath.Join(home, "gateway")
    if err := os.MkdirAll(dataDir, 0755); err != nil {
        return err
    }

    // Daemonize or run in foreground
    if !service.IsDaemon() {
        return service.Daemonize(append([]string{"gateway", "start"}, args...), cfg.LogFile)
    }

    // Start server
    gw, err := gateway.New(gateway.Config{
        Port:         cfg.Port,
        Upstream:     cfg.Upstream,
        Host:         cfg.Host,
        Compress:     cfg.Compress,
        CompressMin:  cfg.CompressMin,
        CompressKeep: cfg.CompressKeep,
    })
    if err != nil {
        return err
    }

    // Write PID
    if err := pidFile.Write(os.Getpid()); err != nil {
        return err
    }

    // Handle signals
    go func() {
        sigCh := make(chan os.Signal, 1)
        signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
        for sig := range sigCh {
            switch sig {
            case syscall.SIGHUP:
                gw.Reload()
            case syscall.SIGTERM, syscall.SIGINT:
                pidFile.Remove()
                gw.Shutdown()
                os.Exit(0)
            }
        }
    }()

    fmt.Printf("Gateway started (PID %d)\n", os.Getpid())
    fmt.Printf("  Port: %d\n", cfg.Port)
    fmt.Printf("  Upstream: %s\n", cfg.Upstream)
    fmt.Printf("  Compress: %v\n", cfg.Compress)
    fmt.Printf("  Log: %s\n", cfg.LogFile)

    return gw.Serve()
}

func stopGateway() error {
    home := service.HomeDir()
    pidFile := service.NewPIDFile(filepath.Join(home, "gateway"), "gateway")

    pid, err := pidFile.Read()
    if err != nil {
        return fmt.Errorf("Gateway not running (no PID file)")
    }

    if !service.IsRunning(pid) {
        pidFile.Remove()
        return fmt.Errorf("Gateway not running (stale PID file)")
    }

    if err := service.StopProcess(pid, 1000); err != nil {
        return err
    }

    pidFile.Remove()
    fmt.Printf("Gateway stopped (PID %d)\n", pid)
    return nil
}

func showGatewayStatus() error {
    home := service.HomeDir()
    pidFile := service.NewPIDFile(filepath.Join(home, "gateway"), "gateway")

    pid, err := pidFile.Read()
    if err != nil {
        fmt.Println("Gateway: not running")
        return nil
    }

    if !service.IsRunning(pid) {
        fmt.Printf("Gateway: not running (stale PID file: %d)\n", pid)
        return nil
    }

    // Check health
    cfg := service.LoadGatewayConfig(nil)
    resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/gateway/health", cfg.Port))
    if err != nil {
        fmt.Printf("Gateway: running (PID %d) but not responding\n", pid)
        return nil
    }
    defer resp.Body.Close()

    var status struct {
        Status     string `json:"status"`
        Uptime     string `json:"uptime"`
        Requests   int64  `json:"requests"`
        Compressed int64  `json:"compressed"`
    }
    json.NewDecoder(resp.Body).Decode(&status)

    fmt.Printf("Gateway: running (PID %d)\n", pid)
    fmt.Printf("  Port: %d\n", cfg.Port)
    fmt.Printf("  Uptime: %s\n", status.Uptime)
    fmt.Printf("  Requests: %d\n", status.Requests)
    fmt.Printf("  Compressed: %d\n", status.Compressed)

    return nil
}

func reloadGateway() error {
    home := service.HomeDir()
    pidFile := service.NewPIDFile(filepath.Join(home, "gateway"), "gateway")

    pid, err := pidFile.Read()
    if err != nil {
        return fmt.Errorf("Gateway not running")
    }

    if !service.IsRunning(pid) {
        return fmt.Errorf("Gateway not running (stale PID file)")
    }

    if err := service.SendSignal(pid, syscall.SIGHUP); err != nil {
        return err
    }

    fmt.Printf("Gateway reloaded (PID %d)\n", pid)
    return nil
}
```

### Phase 4: 集成到 main.go

#### 4.1 注册子命令 (`cmd/silphium/main.go`)

```go
func main() {
    // ... existing code ...

    if len(os.Args) < 2 {
        fmt.Println("usage: silphium <command> [args]")
        fmt.Println("commands: chat, gateway, db, doctor, ...")
        os.Exit(1)
    }

    switch os.Args[1] {
    case "chat":
        // existing chat command
    case "gateway":
        if err := runGateway(os.Args[2:]); err != nil {
            fmt.Fprintf(os.Stderr, "Error: %v\n", err)
            os.Exit(1)
        }
    case "db":
        if err := runDB(os.Args[2:]); err != nil {
            fmt.Fprintf(os.Stderr, "Error: %v\n", err)
            os.Exit(1)
        }
    case "doctor":
        // existing doctor command
    default:
        fmt.Fprintf(os.Stderr, "Unknown command: %s\n", os.Args[1])
        os.Exit(1)
    }
}
```

### Phase 5: 自动检测 Gateway

#### 5.1 Chat 自动连接 (`cmd/silphium/main.go`)

```go
func detectModelURL() string {
    // Check environment variable
    if url := os.Getenv("SILPHIUM_BASE_URL"); url != "" {
        return url
    }

    // Check if Gateway is running
    cfg := service.LoadGatewayConfig(nil)
    resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/gateway/health", cfg.Port))
    if err == nil && resp.StatusCode == 200 {
        resp.Body.Close()
        fmt.Printf("检测到 Silphium Gateway，自动连接 (port %d)\n", cfg.Port)
        return fmt.Sprintf("http://127.0.0.1:%d/v1", cfg.Port)
    }

    // Default
    return "http://127.0.0.1:20188/v1"
}
```

## 测试计划

### 单元测试

1. **PID 文件管理**
   - 写入/读取/删除 PID 文件
   - 处理不存在的文件

2. **进程检查**
   - 检查运行中的进程
   - 检查已停止的进程
   - 发送信号

3. **配置加载**
   - 从文件加载
   - 从环境变量加载
   - 从命令行加载
   - 优先级测试

### 集成测试

1. **DB 服务**
   - `silphium db start` - 启动 DB
   - `silphium db status` - 查看状态
   - `silphium db schema` - 应用 schema
   - `silphium db stop` - 停止 DB

2. **Gateway 服务**
   - `silphium gateway start` - 启动 Gateway（自动启动 DB）
   - `silphium gateway status` - 查看状态
   - `silphium gateway stop` - 停止 Gateway

3. **自动依赖**
   - 停止 DB 和 Gateway
   - 运行 `silphium gateway start`
   - 验证 DB 和 Gateway 都启动

## 文档更新

1. **README.md**
   - 添加服务管理章节
   - 更新快速开始指南

2. **docs/service-management.md**
   - 详细的服务管理文档
   - 配置选项说明
   - 故障排查指南

## 时间估算

- Phase 1: 基础设施 - 2 天
- Phase 2: DB 服务 - 2 天
- Phase 3: Gateway 服务 - 2 天
- Phase 4: 集成 - 1 天
- Phase 5: 自动检测 - 1 天
- 测试 - 2 天
- 文档 - 1 天

**总计：11 天**

## 风险

1. **跨平台兼容性**
   - Windows 不支持 SIGTERM/SIGKILL
   - 需要 Windows 特定的进程管理

2. **PID 文件冲突**
   - 多个实例可能冲突
   - 需要文件锁机制

3. **后台运行**
   - 不同系统的 daemonize 行为不同
   - 可能需要使用 systemd/launchd

## 后续优化

1. **systemd/launchd 集成**
   - 生成服务文件
   - 开机自启动

2. **日志轮转**
   - 自动轮转日志文件
   - 压缩旧日志

3. **健康检查**
   - 定期检查服务状态
   - 自动重启失败的服务

4. **Web UI**
   - 服务管理界面
   - 实时监控
