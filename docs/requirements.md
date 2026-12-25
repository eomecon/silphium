# Silphium 服务管理需求文档

## 1. 概述

为 Silphium 添加服务管理功能，支持 `gateway` 和 `db` 两个服务的生命周期管理。

## 2. 功能需求

### 2.1 DB 服务管理

**命令**：`silphium db <subcommand>`

**子命令**：
- `start` - 启动 SurrealDB（后台运行）
- `stop` - 停止 DB
- `status` - 查看状态（PID、端口、连通性）
- `restart` - 重启
- `reload` - 重新加载配置
- `schema` - 应用数据库 schema

**配置**：
- 默认端口：20180
- 默认绑定：127.0.0.1:20180
- 数据目录：~/.silphium/db/
- PID 文件：~/.silphium/db/db.pid
- 日志文件：~/.silphium/db/db.log
- 数据文件：~/.silphium/db/data/

**环境变量**：
- `SILPHIUM_DB_BIND` - 绑定地址
- `SILPHIUM_DB_USER` - 用户名
- `SILPHIUM_DB_PASS` - 密码
- `SILPHIUM_DB_NS` - 命名空间
- `SILPHIUM_DB_NAME` - 数据库名

### 2.2 Gateway 服务管理

**命令**：`silphium gateway <subcommand>`

**子命令**：
- `start` - 启动 Gateway（自动检查并启动 DB）
- `stop` - 停止 Gateway
- `status` - 查看状态（PID、端口、压缩统计）
- `restart` - 重启
- `reload` - 重新加载配置
- `providers` - 配置转发厂商（`list` / `set` / `remove`）

**配置**：
- 默认端口：20188
- 上游：在 `~/.silphium/config.toml` 的 `[[gateway.providers]]` 中显式配置（无默认上游）
- 数据目录：~/.silphium/gateway/
- PID 文件：~/.silphium/gateway/gateway.pid
- 日志文件：~/.silphium/gateway/gateway.log

**环境变量**：
- `SILPHIUM_GATEWAY_PORT` - 监听端口
- `SILPHIUM_MODEL` / `gateway.default_model` - 模型名（未设置时 chat 报错；`setup` 写入各 agent 的模型默认使用虚拟模型 `silphium`，不受 `gateway.default_model` 影响，`SILPHIUM_MODEL` 则作为覆盖项）
- `SILPHIUM_GATEWAY_COMPRESS` - 是否启用压缩
- `SILPHIUM_GATEWAY_COMPRESS_MIN` - 最小压缩阈值（字符）
- `SILPHIUM_GATEWAY_COMPRESS_KEEP` - 保护最近 N 个工具结果

### 2.3 自动依赖

**规则**：
- `gateway start` 检查 DB 是否运行
- 如果 DB 未运行，自动启动 DB
- 等待 DB 就绪（WebSocket 连接测试）后再启动 Gateway
- 超时时间：10 秒

### 2.4 工具输出压缩

**功能**：
- Gateway 拦截 `/v1/chat/completions` 请求
- 遍历 messages，找到 `role: "tool"` 的消息
- 按内容类型压缩（日志/JSON/代码/散文）
- 保留重要信息（错误、警告、匹配查询词的内容）
- 转发给上游，流式返回响应

**压缩策略**：
- 日志：保留头尾行、错误/警告行、匹配查询词的行
- JSON：保留数组头尾、匹配项、异常值
- 代码：保留签名、类定义、文档字符串，折叠函数体
- 散文：提取式摘要，按重要性评分保留句子

**配置**：
- 最小压缩阈值：1500 字符
- 保护最近 N 个工具结果：4

**与现有 compact/ 的关系**：
- `internal/compact/` 在 silphium chat 内部工作，基于 token 预算触发，使用模型摘要
- `internal/compress/` 在 gateway 层工作，实时处理每个请求，规则式压缩（无模型依赖）
- 两者互补：gateway 压缩减少单次请求大小，compact 压缩整个对话历史
- 交互策略：gateway 压缩后的内容仍会被 compact 处理（如果超预算）
- 目标：gateway 压缩减少 50-70% 工具输出，compact 进一步压缩历史上下文

### 2.5 自动检测

**规则**：
- `silphium chat` 自动检测 Gateway 是否运行
- 如果运行，自动连接 Gateway（端口 20188）
- 否则仍尝试本机 Gateway 地址（端口 20188）；显式设置 `SILPHIUM_BASE_URL` 时直连该地址

## 3. 技术需求

### 3.1 进程管理

**PID 文件**：
- 写入 PID 到文件
- 读取 PID 检查进程状态
- 删除 PID 文件（进程停止时）

**信号处理**：
- SIGTERM/SIGINT - 优雅停止
- SIGHUP - 重新加载配置

**后台运行**：
- daemonize 进程
- 重定向 stdout/stderr 到日志文件
- 支持 `--debug` 前台运行

### 3.2 配置管理

**优先级**：
1. 命令行参数（最高）
2. 环境变量
3. 配置文件（~/.silphium/<service>/config.toml）
4. 默认值（最低）

**配置文件格式**：TOML

### 3.3 健康检查

**DB**：
- WebSocket 连接测试
- 返回连接状态、版本信息

**Gateway**：
- HTTP GET /gateway/health
- 返回运行时间、请求统计、压缩统计

## 4. 文件结构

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
├── db_config.go         # DB 配置
└── gateway_config.go    # Gateway 配置

internal/gateway/
├── server.go            # HTTP 服务器
├── handler.go           # 请求处理器
├── compressor.go        # 压缩逻辑
├── stream.go            # SSE 流处理
└── config.go            # Gateway 配置

internal/compress/
├── compress.go          # 主入口
├── detect.go            # 内容类型检测
├── lines.go             # 日志压缩
├── json.go              # JSON 压缩
├── code.go              # 代码压缩
├── prose.go             # 散文压缩
└── important.go         # 重要信息识别
```

## 5. 测试需求

### 5.1 单元测试

- PID 文件管理（写入/读取/删除）
- 进程检查（运行中/已停止）
- 配置加载（优先级测试）
- 压缩算法（各类型内容）

### 5.2 集成测试

- DB 服务启动/停止
- Gateway 服务启动/停止
- 自动依赖（Gateway 启动时自动启动 DB）
- 压缩功能（端到端）

## 6. 文档需求

- 更新 README.md（服务管理章节）
- 更新 AGENTS.md（架构说明）
- 添加使用示例

## 7. 约束

- 跨平台兼容（macOS、Linux、Windows）
- 不依赖外部进程管理工具（systemd、supervisor）
- 保持与现有代码风格一致
- 所有测试必须通过

## 8. 数据迁移

### 8.1 现有数据位置
- 当前 DB 数据：`var/data/silphium.db`（项目目录内）
- 当前 Makefile 配置：`BIND ?= 127.0.0.1:8000`

### 8.2 新数据位置
- DB 数据：`~/.silphium/db/data/`
- Gateway 配置：`~/.silphium/gateway/config.toml`
- PID 文件：`~/.silphium/db/db.pid` 和 `~/.silphium/gateway/gateway.pid`
- 日志文件：`~/.silphium/db/db.log` 和 `~/.silphium/gateway/gateway.log`

### 8.3 迁移策略
- **首次启动**：`silphium db start` 检测到 `~/.silphium/db/data/` 不存在时，自动从 `var/data/silphium.db` 复制数据
- **回退方案**：保留 `var/data/` 目录，用户可手动复制回去
- **Makefile 兼容**：`make db` 仍使用 `var/data/`，`silphium db start` 使用 `~/.silphium/db/`
- **端口变更**：Makefile 默认端口已更新为 20180，与 `silphium db start` 一致

### 8.4 迁移命令（可选）
```bash
# 手动迁移
mkdir -p ~/.silphium/db/data
cp -r var/data/silphium.db/* ~/.silphium/db/data/

# 或让 silphium 自动迁移
silphium db start  # 首次启动时自动检测并迁移
```

## 9. 技术约束

### 9.1 PID 文件竞争条件
- 使用文件锁（flock）防止多个实例同时启动
- 或使用原子操作：先创建临时文件再 rename
- 启动时检查 PID 文件，如果进程不存在则删除旧文件

### 9.2 跨平台兼容性
- Unix（macOS/Linux）：使用 syscall.Signal 发送信号
- Windows：使用 os.Process.Kill() 和任务管理器 API
- 第一版优先支持 Unix，Windows 支持标记为"实验性"

### 9.3 DB reload 行为
- SurrealDB 不支持 SIGHUP 重新加载配置
- `silphium db reload` 实际执行：stop + start（优雅重启）
- 文档中明确说明此行为

### 9.4 Schema 命令
- 使用 embed.go 嵌入 schema 文件，不依赖工作目录
- `silphium db schema` 从嵌入的文件系统读取 schema
- 与 `make schema` 行为一致，但更便携

### 9.5 依赖管理
- 新增依赖：`github.com/BurntSushi/toml`（配置文件解析）
- 或使用标准库 JSON 配置（避免新依赖）
- 在 go.mod 中明确声明所有新依赖

## 10. 验收标准

- `silphium db start` 能启动 DB
- `silphium db status` 能显示状态
- `silphium db stop` 能停止 DB
- `silphium gateway start` 能启动 Gateway（自动启动 DB）
- `silphium gateway status` 能显示状态
- `silphium gateway stop` 能停止 Gateway
- 压缩功能正常工作
- 所有测试通过
