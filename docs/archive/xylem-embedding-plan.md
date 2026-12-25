# 历史方案：把 xylem 内嵌进 silphium（已废弃）

> 状态：已废弃（2026-12-26）。v0.5.5 起 Gateway 直接管理 `[[gateway.providers]]`，默认不再依赖 xylem，本内嵌方案不再实施；仅保留作历史调研记录。

## 现状

```
Agent / silphium chat ──▶ silphium gateway (:20188) ──▶ xylem (:10178) ──▶ 各家模型 API
                              │ 压缩 / 统计 / 仪表盘        │ 路由 / 冷却 / 多模型
```

- silphium 的 `internal/gateway` 目前只是**反向代理**：把请求转发到 `http://127.0.0.1:10178/v1`（xylem 进程），在转发前做工具输出压缩。
- 用户机器上必须**另外安装并运行 xylem**（`xylem serve`，端口 10178，配置在 `~/.xylem/config.json`）。`silphium setup` 只配置 agent 指向 silphium gateway，不负责启动 xylem。
- 目标：**silphium 直接在进程内引用 xylem 的 Go 包**，一个进程同时做「压缩 + 路由转发」，不再需要单独的 xylem 进程和 10178 端口。

## 为什么不能直接 import（先决条件）

调研 xylem 仓库（`~/code/github/eomecon/xylem`，module `github.com/eomecon/xylem`）：

1. **所有业务代码都在 `internal/` 下**：`internal/core`、`internal/protocol`、`internal/httpapi`、`internal/sse`、`internal/modelspec`、`internal/fsx`（约 10,570 行非测试代码）。Go 的 `internal` 规则禁止其他 module import → **xylem 侧必须先暴露一个公开包**。
2. **模块路径与 tag 不匹配**：仓库 tag 是 `v2.10.2`，但 `go.mod` 写的是 `module github.com/eomecon/xylem`（没有 `/v2` 后缀）。`go get github.com/eomecon/xylem@v2.10.2` 会因语义化导入版本校验失败。需要二选一：
   - 把 xylem 的 module path 改成 `github.com/eomecon/xylem/v2`（改动小但影响所有 import），或
   - silphium 用 `replace github.com/eomecon/xylem => ../xylem` 本地开发（发布时再解决），或
   - xylem 打一个新的 `v1.x` tag 作为第一个可被引用的稳定接口。
3. xylem 的路由挂载 `mount(mux)` 在 `app/routes_gen.go`（`package main`，由 `tools/genroutes` 生成），不在可导入包里 → 需要把「注册路由」挪到公开包。
4. `internal/core` 用了包级全局 registry（`CurrentRegistry()` / `InitRegistry` / `LoadRegistry(path)`），配置读 `XYLEM_SERVER_DIR`/`~/.xylem`。嵌入后要能指定配置目录，避免和独立 xylem 冲突。

好消息：`internal/core` / `protocol` / `httpapi` / `sse` / `modelspec` 只依赖标准库（cobra/bubbletea 只在 CLI/TUI 层），嵌入不会把 TUI 依赖带进来。

## 目标架构

```
Agent / silphium chat ──▶ silphium gateway (:20188) ──▶ 模型 API
                              │
                    ┌─────────┴──────────┐
                    │ 压缩中间件(现有)     │
                    │ ↓                  │
                    │ xylem 路由(内嵌)    │  ← 进程内调用 xylem.Handler()
                    └────────────────────┘
```

- 一个 `silphium` 进程、一个二进制。
- 保留外部模式：配置里 `upstream` 指向外部地址时仍走反向代理（向后兼容）。

## 分阶段计划

### Phase 0：xylem 侧暴露可引用 API（1-2 天，xylem 仓库）

在 xylem 新增公开包（建议 `pkg/gateway`，或顶层 `gateway`）：

```go
// package gateway
type Config struct {
    ConfigDir string // 默认沿用 xylem 的 roots 规则；嵌入时指向 ~/.silphium/xylem
}

// Handler 返回一个挂好全部 xylem 路由（/v1/*、/ui/、/api/*）的 http.Handler。
func Handler(cfg Config) (http.Handler, error)

// 或更简单：
func Mount(mux *http.ServeMux, cfg Config) error
```

实现要点：
- 把 `app/routes_gen.go` 的生成目标从 `package main` 改为公开包（`tools/genroutes` 改输出），或公开包内直接调用 `httpapi.*` 的导出 handler。
- 提供一个 `LoadConfig(dir)`，把 `core.LoadRegistry` + `InitRegistry` 包装成显式调用，不让嵌入方依赖进程级隐式状态。
- 解决 module path 问题（见上）：改 `module github.com/eomecon/xylem/v2` 或打 `v1.0.0` 接口 tag。
- 补测试：`Handler` 挂载后 `/v1/messages`、`/v1/responses`、`/v1/chat/completions` 可用（可复用现有 `internal/httpapi` 测试）。

### Phase 1：silphium 引入依赖并替换转发层（2-3 天，silphium 仓库）

- `go get github.com/eomecon/xylem@<version>`（或开发期 `replace` 指向本地）。
- `internal/gateway`：
  - 新增 `embedded.go`：若配置为内嵌模式（默认），用 `xylem/gateway.Handler` 作为上游处理器，请求经过**压缩中间件**（`compress.CompressAnthropicRequest` 等现成逻辑）后再交给 xylem handler；不再发 HTTP 到 10178。
  - 保留现有 `proxy()` 作为外部上游模式（`upstream` 非空且非 `embedded` 时）。
  - 统计/`/stats`/`/ui` 保持在 silphium gateway 层（压缩指标），xylem 自己的 `/ui` 可通过路径前缀暴露（如 `/xylem/`）。
- 配置 `~/.silphium/config.toml` 新增：

```toml
[gateway]
mode = "embedded"            # embedded（内嵌 xylem） | proxy（外部 upstream，兼容旧行为）
xylem_config_dir = "~/.silphium/xylem"   # 内嵌 xylem 的 provider/路由配置目录
upstream = "http://127.0.0.1:10178/v1"  # 仅 mode = "proxy" 使用
```

- `silphium setup`：内嵌模式下不再依赖外部 xylem；生成 `xylem_config_dir` 的默认配置（从 provider 配置或用户已有 `~/.xylem/config.json` 迁移）。

### Phase 2：配置迁移与共存（1 天）

- 首次启动检测 `~/.xylem/config.json` 存在且 `xylem_config_dir` 为空：提示或自动复制（不删除原文件）。
- 独立 xylem 仍在运行且占用端口时不影响 silphium（内嵌模式不监听 10178）。
- `silphium gateway status` 增加显示「上游：embedded（xylem vX）/ proxy → URL」。

### Phase 3：验证与发布（1 天）

- 集成测试：内嵌模式下 `/v1/messages`、`/v1/responses`、`/v1/chat/completions` 走「压缩 → xylem handler → 模型」端到端；压缩统计正确。
- 对比测试：同一请求经 embedded 与 proxy 两种模式，响应与压缩一致。
- `go vet` / `go test ./...` / CI 通过；版本 `0.5.0`。
- 文档：README 说明 `silphium setup` 不再需要单独运行 xylem；`~/.silphium/config.toml` 新增字段。

## 风险与权衡

| 风险 | 说明 | 应对 |
|------|------|------|
| xylem 需要改公开 API | `internal/` 不可跨 module 引用 | Phase 0 单独在 xylem 仓库完成，先合入再推进 silphium |
| module 版本不匹配 | tag v2.10.2 但 module 无 `/v2` | 改 module path 或先发 v1 接口 tag；开发期用 `replace` |
| 全局状态冲突 | xylem 的 registry 是进程级全局 | 嵌入时显式 `InitRegistry`，并固定 config dir |
| 双份网关职责 | silphium 已压缩/统计/仪表盘，xylem 也有 | 明确边界：silphium 管压缩与观测；xylem 管路由/模型选择，xylem UI 挂在 `/xylem/` 前缀下 |
| 体积 | 内嵌 xylem core 约 1 万行 + modelspec 等 | 只 import 需要的包，不引入 CLI/TUI 依赖 |
| 耦合 | silphium 发布跟随 xylem 版本 | 固定 xylem 版本号，升级走 `go get` 独立提交 |

## 工作量

- Phase 0（xylem 侧）：1-2 天
- Phase 1（silphium 内嵌 + 配置）：2-3 天
- Phase 2（配置迁移/共存）：1 天
- Phase 3（测试/文档/发布）：1 天
- **合计：5-7 天**

## 立即可做的第一步

在 xylem 仓库开一个分支，新增 `pkg/gateway` 公开包（`Handler(cfg)` 挂载现有 `httpapi` 路由），并决定 module path 方案（`/v2` 或 v1 接口 tag）。完成后 silphium 才可 `go get`。
