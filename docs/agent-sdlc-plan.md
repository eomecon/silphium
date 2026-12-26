# Agent SDLC Plan

> 目标：把 Silphium 从“聊天工具”扩展为单用户、本地优先的 Agent SDLC 平台。
> Web 聊天与 SDLC 编排都使用默认 CLI profile `qodercn` 作为 Agent Runtime，
> Silphium 负责流程、提示词、状态、权限门禁与可追踪性。

## 1. 方向与边界

### 做什么

- **SDLC 控制面**：需求 → 设计 → 实现 → 审查 → 测试 → 发布确认 → 完成。
- **阶段状态机**：阶段流转、回退（review changes_requested、test fail、release rejected）、人工门禁。
- **Bot 角色**：Coordinator / Developer / Reviewer / Tester，每个角色有固定职责、工具权限与提示词。
- **Prompt 控制**：结构化 Prompt IR + 固定顺序渲染 + 版本/哈希快照；提示词是受控资产。
- **Driver 抽象**：统一 Agent CLI 事件协议与能力描述，首个实现为 `qodercn`。
- **可追踪**：每次派发保存 prompt 快照、解析后的输出、工具事件、token 使用、workspace diff。
- **可恢复**：状态持久化到 SurrealDB；取消会终止子进程；重启后 running 派发标记为 interrupted，可重试。
- **最小 Web UI**：创建/查看工作项、阶段进度、任务、工具事件流、审批、重试/取消。
- **Skill + Playbook 演进（后续里程碑）**：从执行证据提取可复用流程，经评测后人工确认晋级。

### 不做什么

- 不做多用户、权限体系、云端多租户。
- 不引入 SQL 数据库或 ORM；持久化只用 SurrealDB / SurrealQL。
- 不把 `internal/tools` / heron 的旧 Agent 设计搬进 Web 聊天或 SDLC。
- 不做 AutoWonder 式无人值守项目自主执行；流程必须受 SDLC 阶段和门禁约束。
- 不让 `/v1` 代理触发编排递归；只有 SDLC / Chat API 派发 Agent。

## 2. 总体架构

```
Web UI / API
    │
    ├── Chat API ──> core (existing)
    │
    └── SDLC API / SSE
            │
        internal/orchestrator (engine)
            ├── internal/sdlc       工作项/阶段/状态机/工作流模板
            ├── internal/bot        角色定义 + 意图识别 + 路由
            ├── internal/prompt     Prompt IR / renderer / schema validator
            ├── internal/driver     Driver 接口 / 事件 / 能力 / 注册表
            │       └── qodercn     `qoderclicn -p --output-format stream-json`
            └── internal/store      SurrealDB 持久化
```

### 2.1 Prompt 格式

内部使用结构化 Prompt IR，渲染为：

1. Markdown 散文（策略、角色、项目规则、Playbook）
2. 有限固定 XML 边界标签（`<system_policy>`、`<bot_role>`、`<project_rules>`、
   `<playbook>`、`<task_contract>`、`<artifacts>`、`<untrusted_input>`、`<output_contract>`）
3. JSON 结构化载荷与 JSON Schema 输出契约

固定顺序保证静态前缀稳定，利于上游 prefix cache。XML 标签只是格式边界，不是安全边界：
用户输入整体 JSON 字符串编码，避免 `</untrusted_input>` 注入。

### 2.2 输出契约

- 阶段模型最终输出必须包含一个 JSON 对象，由 `prompt.ExtractJSON` 提取（支持 fenced block / 散文包裹）。
- 使用 JSON Schema 子集校验（`type`、`required`、`properties`、`additionalProperties`、`enum`、`items` 等）。
- 阶段流转、回退、门禁由引擎决定，不相信模型散文。
- 校验失败：保存原始输出 artifact，阶段失败，工作项进入 `blocked`，可人工重试。

### 2.3 Driver 协议

统一事件：`run_started`、`text_delta`、`text`、`thinking`、`tool_call`、`tool_result`、
`session`、`result`、`error`、`run_finished`。

`qodercn` 适配：
`qoderclicn -p --output-format stream-json --permission-mode accept_edits
--allowed-tools <tool> ... [-m model] [-w cwd] [--resume session] <prompt>`

- 子进程环境清除 `QODER*` / `SILPHIUM*` 泄漏变量。
- prompt 作为单个位置参数传入，避免 `--` 兼容问题。
- 独立进程组，取消/超时时终止整个进程组。
- assistant `text` / `thinking` / `tool_use`、user `tool_result`、result 终态归一化。

## 3. 数据模型（SurrealDB）

迁移：`schema/0018_sdlc.surql`。

- `project`：workspace 对应项目。
- `bot`：角色、系统提示词、允许工具、driver profile。
- `agent_driver_profile`：driver 类型、模型、权限模式、超时。
- `workflow_template`：内置 `bugfix` / `feature` 工作流定义。
- `work_item`：标题、描述、类型、workspace、状态、当前阶段。
- `stage_run`：每次阶段执行尝试，保存状态、结果摘要、结构化输出。
- `task`：阶段任务单元（扩展为多任务调度）。
- `gate`：人工门禁（发布确认）。
- `artifact`：阶段输出、workspace diff、原始失败输出等。
- `dispatch`：一次 Agent 派发，关联 bot/driver/prompt 版本/session。
- `dispatch_event`：归一化事件序列（seq 唯一），用于 SSE 与追溯。
- `inbox_message`：Bot 间控制消息。
- `prompt_template` / `prompt_version`：提示词模板与不可变版本快照。

## 4. 工作流

### bugfix

`requirement → implementation → review → test → release → done`

- review `changes_requested` → implementation
- test `fail` → implementation
- release 人工门禁：approve → done；reject → implementation

### feature

`requirement → design → implementation → review → test → release → done`

- review `changes_requested` → implementation
- test `fail` → implementation
- release 人工门禁：approve → done；reject → implementation

其他阶段输出 `status=pass` 自动前进；输出 `blocked` 或校验失败进入 blocked，等待重试。
回退会创建新的 stage_run attempt，保留历史。

## 5. 里程碑

### M0 — 基础层（本次）

- Prompt IR、固定顺序 renderer、哈希快照、JSON 提取与输出契约校验。
- Driver 接口、事件、能力描述、注册表。
- SDLC 领域模型、bugfix/feature 工作流、状态机与输出 schema。
- Bot 角色定义与确定性意图路由。
- SurrealDB `0018_sdlc` 迁移与 store 持久化层。
- 单元测试与 golden/行为测试。

### M1 — 首个迭代：qodercn 单工作项闭环（本次）

- `qodercn` headless stream-json driver（进程组取消、超时、事件归一化）。
- Orchestrator：工作项/阶段/任务/派发/门禁/artifact/inbox/prompt 版本/SSE 事件。
- 最小 bugfix + feature 工作流，review/test/release 回退与人工审批。
- Gateway API + SSE：工作项 CRUD、start/cancel/retry、审批、事件、模板/bot/driver、意图识别。
- 最小 Web UI：工作项列表/创建、阶段进度、任务、工具事件、审批、重试/取消。
- 验收：
  - bugfix 端到端：requirement → implementation → review(changes_requested) → implementation → review → test → release → 人工批准 → done。
  - trace、prompt 版本/哈希、workspace diff 已保存。
  - 取消会终止子进程。
  - 重启后状态持久化，running 派商标记 interrupted，可重试。

### M2 — 多 CLI 与任务编排增强

- 更多 Driver：OpenCode、Qoder CN 远程/本地 profile、Claude/Codex 等。
- 多任务拆分、并行 worker、依赖图、inbox 路由与调度策略。
- Bot 配置 UI、工作流模板可视化。

### M3 — Skill + Playbook 沉淀

- 从成功/失败执行证据提取候选 Skill/Playbook。
- Curator 去重、脱敏、参数化。
- 评测/回放/试运行后人工确认晋级；版本不可变，可按派发回滚。

### M4 — 受控自主进化

- 提示词与 Skill A/B 评测、canary 比例、指标对比、自动降级。
- 组织级记忆与项目规则自动建议，仍保留人工确认。

## 6. 当前进度

- 2026-12-26：M0、M1 已实现并通过单元测试与本地 store 集成测试。
  - 基础层：`internal/prompt`、`internal/sdlc`、`internal/bot`、`internal/driver`、`internal/driver/qodercn`。
  - 持久化与编排：`schema/0018_sdlc.surql`、`internal/store/sdlc.go`、`internal/orchestrator`。
  - API 与 UI：`internal/gateway/sdlc_api.go`、`cmd/silphium/gateway.go`、`web/src/pages/WorkPage.tsx`。
- 验证入口：
  - 编排状态机（回退、审批、取消、重启恢复、输出契约校验）：`go test ./internal/orchestrator`。
  - qodercn driver（参数、事件流、超时、进程组取消）：`go test ./internal/driver/qodercn`。
  - 真实 SurrealDB store 回归：`SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/store ./internal/orchestrator`。
