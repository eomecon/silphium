# 运维编排剧本

## 产品说明

- **用来做什么**：运维上线时，每个项目、每个环境的要求和工具都不同，靠人记住差异再口头传递效率很低；把工具封装成能力，把操作顺序写成可复用剧本，让操作者或任意 agent 会话按环境直接调用。
- **做成后干成哪一件事**：操作者或任意 agent 会话可以按项目环境启动一份已确认的运维剧本，在人工确认点暂停并从另一个会话继续，最终拿到结果摘要和证据引用。
- **第一版核心功能**：把工具封装成能力包并绑定到项目环境；用声明式剧本编排能力；运行可暂停、恢复、取消和追踪；CLI/MCP 只返回摘要与证据引用。
- **使用端**：不做页面（仅 CLI / MCP，供操作者和 agent 调用）
- **页面风格**：本期无页面（CLI/MCP 文案自解释、不写说明书旁白）
- **有哪些页面**：不做页面

  | 页面 | 一句话职责 | 关键操作 | 多榜呈现（模式+理由） | 长列表加载（策略+理由） |
  |------|------------|----------|------------------------|--------------------------|
  | 无 | 本期无页面，入口为 CLI / MCP | — | 无 | 运行与证据列表由 CLI/MCP 按 limit + cursor 分页拉取 |

- **谁用**：运维工程师，以及被授权调用其 CLI / MCP 的 agent。
- **怎样算失败**：操作者仍要靠自己记命令或在会话里临时拼工具；换会话或服务重启后不知道执行到哪；工具换了剧本就失效；原始日志淹没上下文；未确认的剧本或写步骤直接进入生产。
- **目标**：让一次上线按项目环境自动解析工具、按已确认剧本推进，可暂停、可恢复、可追溯，换 agent 会话或换工具实现仍能继续使用同一份剧本。
- **做/不做与优先级**：

  | 功能 | 档 | 理由 |
  |------|----|------|
  | 工具能力包注册与环境绑定 | 必须 | 没有它，剧本无法跨项目、跨环境复用 |
  | 可校验、可确认的声明式剧本 | 必须 | 编排记忆的载体，替代 agent 临场拼接 |
  | 运行账本、人工确认点、暂停/恢复/取消 | 必须 | 跨会话不遗忘和可审计的核心 |
  | 沙箱隔离与写入/生产保护 | 必须 | 独立于主 agent 上下文执行，避免误写生产 |
  | 工具实现可替换 | 必须 | 工具差异通过环境绑定解决，剧本不绑死工具 |
  | 失败后按剧本验证与回滚 | 应该 | 降低失败损失，可先以只读预检跑通主链路 |
  | CLI / MCP 摘要信封 | 必须 | 控制主 agent 上下文长度，换 agent 仍可用 |
  | 页面管理端 | 不做 | 本期用 CLI/MCP 验证编排闭环 |
  | 自动改写并激活剧本或自动采纳改进候选 | 不做 | 必须先由人确认，本期只落版本与审计 |
  | 多用户、权限系统与分布式调度 | 不做 | 这是单人本机产品 |

- **操作清单**：

  | 动作 | 结果 | 谁可操作 | 本期 | 来源 |
  |------|------|----------|------|------|
  | 安装工具能力包 | 能力出现在能力目录，可供环境绑定 | 操作者 | 做 | 口述 |
  | 配置/更换项目环境绑定 | 目标环境可解析到具体工具实现与密钥引用 | 操作者 | 做 | 说明补全 |
  | 校验并确认剧本 | 生成不可变的已确认版本，列出所需能力、人工确认点和回滚 | 操作者 | 做 | 说明补全 |
  | 查看可用能力与已确认剧本 | 看到版本、所需能力和适用环境；草稿不可启动 | 操作者 / agent | 做 | 说明补全 |
  | 启动剧本 | 创建运行并固定剧本版本，锁定目标写操作 | 操作者 / agent | 做 | 口述 |
  | 查看运行状态 | 看到进度、待确认点、摘要和证据引用 | 操作者 / agent | 做 | 说明补全 |
  | 审批人工确认点 | 运行继续，或被拒绝停止并记录原因 | 操作者 | 做 | 说明补全 |
  | 恢复中断运行 | 已完成步骤不重复，安全步骤继续或进入等待确认 | 操作者 / agent | 做 | 说明补全 |
  | 读取证据 | 查看脱敏后的日志、计划或快照 | 操作者 / agent | 做 | 说明补全 |
  | 取消运行 | 未执行步骤不再继续，已有证据保留 | 操作者 | 做 | 说明补全 |
  | 修改已确认剧本 | 生成新版本，旧运行仍固定原版本 | 操作者 | 做 | 说明补全 |
  | 删除能力包、环境绑定或运行记录 | — | — | 不做（保留审计与追溯） | 说明补全 |
  | 自动改写并激活已确认剧本 | — | — | 不做（必须人工确认） | 说明补全 |
  | 页面管理界面 | — | — | 不做（本期只提供 CLI/MCP） | 说明补全 |

- **图**：

```mermaid
flowchart TD
  A[安装工具能力包] --> A1{能力声明有效?}
  A1 -->|否| A2[拒绝安装并说明原因]
  A1 -->|是| B[配置项目环境绑定]
  B --> C[校验并确认剧本]
  C --> C1{校验通过?}
  C1 -->|否| C2[不能确认并列出问题]
  C1 -->|是| D[启动已确认剧本]
  D --> D1{绑定和参数齐全?}
  D1 -->|否| D2[拒绝启动并列出缺口]
  D1 -->|是| D3{同目标已有写运行?}
  D3 -->|是| D4[拒绝并返回已有运行]
  D3 -->|否| E[创建运行并执行步骤]
  E --> F{命中人工确认点?}
  F -->|是| G[等待任意会话确认]
  G -->|拒绝或取消| H[停止并保留证据]
  G -->|批准| I[继续执行]
  F -->|否| I
  I --> J{步骤或验证失败?}
  J -->|是且有回滚| K[执行回滚并保留失败证据]
  J -->|是且无回滚| L[停在失败并保留证据]
  J -->|否| M{还有步骤?}
  M -->|有| E
  M -->|否| N[完成并返回摘要与证据引用]
```

行为描述见同目录 [ops-playbook.feature.md](ops-playbook.feature.md)。

- **依赖与归属**：依赖现有项目记录和技能包安装；不依赖页面或新增守护进程。本期只做本计划，归属本文件；有界诊断 worker 与运行证据改进候选下期另立。

## 开发设计

同产品说明的流程图先放在这里；下面的选型、数据、接口和任务都围绕这条链路展开。

```mermaid
flowchart TD
  A[安装工具能力包] --> A1{能力声明有效?}
  A1 -->|否| A2[拒绝安装并说明原因]
  A1 -->|是| B[配置项目环境绑定]
  B --> C[校验并确认剧本]
  C --> C1{校验通过?}
  C1 -->|否| C2[不能确认并列出问题]
  C1 -->|是| D[启动已确认剧本]
  D --> D1{绑定和参数齐全?}
  D1 -->|否| D2[拒绝启动并列出缺口]
  D1 -->|是| D3{同目标已有写运行?}
  D3 -->|是| D4[拒绝并返回已有运行]
  D3 -->|否| E[创建运行并执行步骤]
  E --> F{命中人工确认点?}
  F -->|是| G[等待任意会话确认]
  G -->|拒绝或取消| H[停止并保留证据]
  G -->|批准| I[继续执行]
  F -->|否| I
  I --> J{步骤或验证失败?}
  J -->|是且有回滚| K[执行回滚并保留失败证据]
  J -->|是且无回滚| L[停在失败并保留证据]
  J -->|否| M{还有步骤?}
  M -->|有| E
  M -->|否| N[完成并返回摘要与证据引用]
```

### 选型结论

- 本功能是单人本机的运维编排控制面，不是通用工作流 SaaS；核心闭环是「能力包 -> 环境绑定 -> 剧本确认 -> 运行/门禁 -> 摘要与证据」。
- 代码位置：新增 `internal/ops`（类型、存储、校验、运行引擎、沙箱、适配器、脱敏），Gateway 增量 `internal/gateway/ops_api.go`，CLI `cmd/silphium/ops.go` 与技能包注册入口 `cmd/silphium/skill.go`，MCP 入口 `cmd/silphium/mcp.go` 扩展 `ops` 子命令。不把执行逻辑塞进 `internal/tools` 的主聊天工具链，避免主 agent 直接调用原始命令；也不与 `internal/orchestrator` 的 SDLC 状态机耦合。
- 选型：

  | 线 | 结论 | 理由 |
  |----|------|------|
  | 语言 | Go 1.27+ 标准库，无新语言扩展 | AGENTS.md |
  | 存储 | SurrealDB 4.0，迁移 `schema/0025_ops.surql`；不引入 SQLite / SQL | 仓库 SurrealDB-only |
  | 运行形态 | 现有 Gateway 进程内托管 ops engine；CLI/MCP 通过本机 Gateway 调用 | 会话断开或 Gateway 重启后运行账本仍在，少一个守护进程 |
  | 使用端 | 不做页面，只做 CLI + MCP | 产品说明 |
  | API | 老项目沿用旧约定，复用 `/api/*`、`writeAPIJSON` / `writeAPIError` | 现有 Gateway |
  | 能力包清单 | 技能包根目录可选 `ops.toml`，复用现有 `BurntSushi/toml` 严格解析 | 仓库已有依赖，不自写 YAML 解析，不让清单含未校验字段 |
  | 工具接入 | v1 适配器 `cli` + `http`；`mcp` / `builtin` 适配器下期 | 先覆盖 AWS CLI 与 HTTP 包装 |
  | 执行隔离 | 确定性 adapter 在 local sandbox 或 Docker sandbox 执行；写入与 `prod` 写步骤必须 Docker；无 shell 拼接 | 不把命令/密钥塞进主 agent 上下文，降低误写风险 |
  | 编排 | 声明式 DAG 剧本；确认后不可变；运行固定剧本版本和环境快照 | 编排记忆可复用、可追溯 |
  | 诊断 worker | 本期不做 LLM 诊断 worker；运行结果只给摘要信封 | 先建立可信执行账本 |

- 一人能装能改优先：单二进制、无新增外部依赖；数据和在途运行都落在现有 DB 与 Gateway，不需要额外消息队列或调度服务。

### 使用端与排版（对齐产品说明）

- 使用端：不做页面，与产品说明一致。
- CLI/MCP 文案自解释：错误必须说清「缺什么 + 怎么补」，不写说明书旁白；命令输出用固定摘要字段，不把帮助文本当结果。
- 本期无页面，不创建 `{页}.page.md` 或前端资源；无布局、导航、样式 token 设计。
- 长列表策略：CLI/MCP 的剧本、运行、事件、证据列表统一用 `limit`（默认 50，最大 200）+ `cursor` 返回 `{items, next_cursor}`；证据正文默认截断到 16 KiB 并带 `truncated` 和 `sha256`，完整脱敏证据再用证据 id 分页读取，不一次性灌进上下文。
- 摘要信封固定字段：`run_id`、`status`、`playbook`（key/version）、`profile`、`current_step`、`summary`、`pending_gate`、`evidence_refs`、`next_actions`、`updated_at`；MCP 工具结果用同一 JSON，不返回原始命令输出或环境变量。

### 同域路径（硬）

- 业务接口：`/api/ops/...`，挂在现有 Gateway（默认 `127.0.0.1:20188`），同源访问；不新建第二个端口或第二个 API 进程。
- 管理接口：与业务接口同一组 `/api/ops/...`；单用户本机，不新增 `/api/admin`。所有写方法沿用 Gateway 的 `requireSameOrigin` 与现有 token 校验（`X-Silphium-Token` / 既有认证方式）；CLI/MCP 不绕过 Gateway 直接改运行状态。
- 管理页：本期无页面（不创建管理端页面）。
- 业务页：本期无页面（不创建业务端页面）。
- CLI/MCP 入口：`silphium ops ...` 与 `silphium mcp ops` 只做参数解析、调用 Gateway、打印摘要信封；`silphium skill install` 在安装目录有 `ops.toml` 时调用 `internal/ops` 注册能力包。无新增守护进程。
- 本地数据：临时运行目录固定 `~/.silphium/ops/runs/<run_id>/`；证据正文和审计写 SurrealDB（脱敏后），不另建文件日志索引。

### 页面与站内导航

本期无页面。无页面文件、无站内导航；CLI 帮助按 `skill`（能力包入口）与 `ops profile|capability|playbook|run|gate|evidence` 分组，MCP 只暴露 ops 工具。

### 接口轮廓

- **公司 API 标准**：老项目沿用旧约定。复用现有 Gateway 的 `/api/<domain>/...`、`writeAPIJSON` / `writeAPIError`、JSON body 与 HTTP 状态码；不引入新项目的 `errno / 400000 / 400001 / 提示符` 信封。采用同源校验与 token 校验，不采用新项目没有的额外 envelope 字段。错误返回 `{"error":"..."}`，缺口类错误在 `error` 中列出缺失项。
- 列表统一：`limit`（默认 50，最大 200）+ `cursor`，响应 `{"items": [...], "next_cursor": "..."}`；`next_cursor` 为空表示结束。
- 写操作都记 actor；CLI 使用本机操作者，MCP 从 `SILPHIUM_ACTOR` 读取 `session_id/turn_id/bot_key/work_item_id/stage_run_id/dispatch_id`，经请求上下文传到 Gateway。

| 方法 | 路径 | 用途 | 关键请求 / 响应 |
|------|------|------|-----------------|
| GET | `/api/ops/capabilities` | 查看能力目录 | `limit/cursor`；返回能力及可用 adapter 版本 |
| GET | `/api/ops/profiles` | 列出环境绑定 | 返回 profile key、project、env、bindings 摘要 |
| GET | `/api/ops/profiles/{key}` | 查看环境绑定 | 返回绑定、vars、secret_refs、policy、rev |
| PUT | `/api/ops/profiles/{key}` | 新建/更新环境绑定 | body: `project, env, bindings, vars, secret_refs, policy, rev`；校验能力存在，返回新 rev |
| GET | `/api/ops/playbooks` | 查看可用剧本 | 支持 `profile` 过滤；返回已确认版本信息、所需能力与适用环境，草稿不列为可启动 |
| GET | `/api/ops/playbooks/{key}` | 查看剧本版本 | 返回版本列表、各版本状态与内容摘要 |
| POST | `/api/ops/playbooks` | 新建剧本草稿 | body: `key, name, description, definition`；返回新版本，状态 `draft` |
| POST | `/api/ops/playbooks/{key}/versions` | 基于已确认版本新建草稿 | body: `definition`；生成新版本，旧版本不动 |
| PUT | `/api/ops/playbooks/{key}/versions/{version}` | 修改草稿 | 只允许 `draft`；已确认返回 409 |
| POST | `/api/ops/playbooks/{key}/versions/{version}/validate` | 校验剧本 | 返回缺失能力/绑定、DAG 错误、非法重试、缺失人工门禁/生产保护项；不改变状态 |
| POST | `/api/ops/playbooks/{key}/versions/{version}/confirm` | 确认剧本 | 仅校验通过的 `draft` -> `confirmed`；记录确认人/时间；之后不可改 |
| POST | `/api/ops/runs` | 启动运行 | body: `playbook, version?, profile, params, idempotency_key`；`version` 省略取最新已确认；返回摘要信封与固定版本；草稿/缺项/冲突返回 4xx |
| GET | `/api/ops/runs` | 列出运行 | `limit/cursor`，可按 `profile/status` 过滤；返回摘要信封（不内联原始日志） |
| GET | `/api/ops/runs/{id}` | 查看运行状态 | 返回摘要信封、待办 gate、证据引用 |
| POST | `/api/ops/runs/{id}/resume` | 恢复中断运行 | 仅 `interrupted`；安全步骤继续，需确认步骤进入等待确认 |
| POST | `/api/ops/runs/{id}/cancel` | 取消运行 | 停止继续调度并记录取消原因；保留已有证据 |
| POST | `/api/ops/gates/{id}/decide` | 审批人工确认点 | body: `decision`（`approve` / `reject`）、`reason`；记录 actor；重复审批返回冲突 |
| GET | `/api/ops/runs/{id}/evidence` | 列出运行证据 | `limit/cursor`；返回证据元数据与摘要 |
| GET | `/api/ops/evidence/{id}` | 读取脱敏证据 | 返回脱敏内容或摘要、`truncated`、`sha256`；密钥不返回 |
| GET | `/api/ops/runs/{id}/events` | 查看运行审计事件 | `limit/cursor`；只读追加事件 |

- CLI：
  - `silphium skill install`：发现并解析目标技能包根目录可选 `ops.toml`，注册能力/适配器；声明无效则安装失败。
  - `silphium ops capability list|show`
  - `silphium ops profile list|show|set`
  - `silphium ops playbook list|show|validate|confirm|version`
  - `silphium ops run start|status|list|resume|cancel`
  - `silphium ops gate decide`
  - `silphium ops evidence list|show`
  - `silphium ops event list`
- MCP（`silphium mcp ops`）：`ops_list_playbooks`、`ops_start_run`、`ops_run_status`、`ops_list_runs`、`ops_resume_run`、`ops_cancel_run`、`ops_answer_gate`、`ops_read_evidence`、`ops_list_events`。每个工具只返回摘要信封或分页列表；`ops_read_evidence` 返回脱敏内容。
- 约束：`ops_start_run` 不接受原始命令或 adapter 名；只接受 `playbook/version/profile/params/idempotency_key`，防止 agent 绕过剧本自行拼工具。`ops_answer_gate` 必须显式传 `approve/reject`，不会默认批准。

### 数据模型与约束

迁移 `schema/0025_ops.surql` 沿用 `USE NS silphium DB main;`、`DEFINE TABLE IF NOT EXISTS ... SCHEMAFULL`、`DEFINE FIELD IF NOT EXISTS`、`DEFINE INDEX IF NOT EXISTS`，每行一条语句；只新增表，不改旧表字段。`internal/ops` 负责业务约束，SurrealDB 负责唯一索引与原子更新。

| 表 | 作用 | 关键字段 | 索引 / 约束 |
|----|------|----------|-------------|
| `ops_capability` | 稳定能力契约的不可变版本 | key, version, name, description, input_schema, output_schema, effect(`read|write|destructive`), risk, idempotent, timeout_sec, docs, source_skill, package_hash, created_at/by | 唯一 `(key, version)`；同 key/version 不同 hash 拒绝 |
| `ops_adapter` | 能力的工具实现版本 | key, version, capability, capability_version, kind(`cli|http`), command, args_template, url, method, headers_ref, env_allowlist, workdir, mounts, network, image, timeout_sec, max_output_bytes, source_skill, package_path, package_hash, created_at/by | 唯一 `(key, version)`；必须指向已注册能力及版本；sha256 绑定包内容 |
| `ops_profile` | 项目+环境差异与绑定 | key(project:env), project, env, bindings[{capability, capability_version, adapter, adapter_version, config}], vars(非敏感), secret_refs(名字->引用), policy, rev, created_by/at, updated_by/at | 唯一 `key`；`rev` 乐观锁；保存前校验能力及版本已存在；secret_refs 只存引用不存值 |
| `ops_playbook` | 剧本稳定身份 | key, name, description, created_at/by, updated_at, rev | 唯一 `key` |
| `ops_playbook_version` | 剧本内容版本 | playbook_key, version, status(`draft|confirmed|retired`), definition, content_hash, validation_summary, confirmed_at/by, created_at/by, rev | 唯一 `(playbook_key, version)`；确认后 store 层禁止 update/delete，只能新建版本 |
| `ops_run` | 一次运行的账本与固定快照 | id, playbook_key, playbook_version, profile_key, profile_snapshot, params, status, idempotency_key, target_key, current_step, failure_step, cancel_reason, summary, started_at/updated_at/ended_at, actor 字段, rev | 索引 `(profile_key,status)`、`idempotency_key`、`target_key`；快照保存非敏感配置与引用，不保存解析后的密钥 |
| `ops_step_run` | 每步每次尝试 | run, step_id, capability, capability_version, adapter, adapter_version, attempt, status, input_digest, output_summary, error_kind, retryable, checkpoint, evidence_refs, started_at/ended_at | 唯一 `(run, step_id, attempt)`；只存摘要/摘要值，不存密钥 |
| `ops_gate` | 人工确认点 | run, step_id, status(`pending|approved|rejected|cancelled`), prompt, risk_summary, requested_at, decided_at, decided_by, actor 字段, comment | 同一 `(run, step_id)` 只允许一个 pending gate |
| `ops_evidence` | 脱敏后的证据 | run, step_id, kind(`plan|stdout|stderr|snapshot|http_response`), media_type, content, original_bytes, truncated, content_sha256, created_at | 索引 `(run, created_at)`；内容先脱敏/截断，再写入；只追加 |
| `ops_event` | 追加式审计 | ts, kind, run, step_id, gate_id, playbook_key/version, profile_key, actor 字段, reason, payload(脱敏) | 索引 `(run, ts)`、`ts`；只插入不改不删 |
| `ops_lock` | 目标写互斥 | target_key, run_id, acquired_at, heartbeat_at, expires_at | 唯一 `target_key`；运行结束/取消释放；启动恢复清理过期锁 |

关键不变量：

1. `ops_capability`、`ops_adapter` 与 `confirmed` 的 `ops_playbook_version` 不可变；更换工具或改剧本都产生新版本，旧运行固定旧版本。
2. 启动运行必须使用 `confirmed` 版本；运行快照固定剧本版本、profile rev 对应的 bindings/vars/secret_refs/policy；之后改 profile 不影响已启动运行。
3. 密钥只保存引用（如 `env:AWS_PROFILE` / 本机配置键），执行时解析到进程环境，不写入 DB、剧本、运行摘要、事件或证据；证据写入前按引用值脱敏。
4. 一个 profile/target 同时只允许一个 active 写运行（锁）；只读运行可并行。相同 `idempotency_key` 在同一 profile+playbook+actor 下返回已有运行，不新建。
5. `effect=write|destructive` 且 `profile.env=prod` 的步骤必须以人工 gate 保护、Docker sandbox 执行、且 profile policy 允许写；缺一项校验/启动拒绝。剧本声明的 `on_failure` 回滚步骤受触发它的主步骤 gate 授权，不二次弹门，但必须在同一 Docker sandbox 执行并记证据；未在 gate 风险说明里覆盖的回滚步骤校验失败。
6. `idempotent=false` 的步骤禁止自动重试；声明重试次数 >1 的剧本直接校验失败，只能走显式 `on_failure` 回滚或人工恢复。
7. 所有状态改变追加 `ops_event`（谁、何时、发生了什么、为什么）；不物理删除运行、证据或事件。剧本/能力停用用 `retired` 状态而非删除。
8. `ops_lock` 带心跳；重启时只清理心跳过期且对应 run 不活跃的锁，不清理正在执行的 run。

### 身份与协作（无账号时也要写）

单人本机产品，无账号、无登录、无多用户和跨端协作；不新增用户表或角色系统。沿用现有 Gateway token 做本机受保护访问，写方法要求同源校验。身份只用于归因：CLI 记本机操作者；MCP 从 `SILPHIUM_ACTOR` 带 session/turn/bot/work_item/stage_run/dispatch 字段；所有 profile 修改、剧本确认、运行启动、gate 审批、取消/恢复都记入 `ops_event` 与对应记录。另一个 agent 会话能批准 gate，前提是它使用同一操作者的受保护入口显式提交决定；不会自动批准。协作边界：本机单操作者，不做远程共享账号或权限审批流。

### 时间与「按日」

无页面、无按日统计或日榜。所有时间以 UTC datetime 存 SurrealDB，CLI/MCP 按本机时区显示 RFC3339；运行/事件/证据排序使用 `started_at` / `ts` / `created_at`。运行可跨日不切分，跨日仍是一条 `ops_run`。`ops_lock` 的 `expires_at` 只用于重启恢复判断，不参与业务按日聚合。`next_actions` 只给下一步动作，不做自然语言日期推断。

### 失败态与边界

- 启动前：能力未安装、环境缺绑定、参数不符合 schema、密钥引用缺失、剧本为草稿、DAG 有环/缺失依赖、非法重试、生产写缺 gate/Docker/策略 -> 返回 4xx 与缺口列表，不创建运行或拒绝确认，不执行步骤。
- 运行中：adapter 非零退出、超时、输出超限、沙箱不可用、网络被策略拒绝、密钥解析失败 -> 记录 step 失败和脱敏证据；只读且幂等步骤可按声明重试（最多 3 次），非幂等不自动重试。
- 验证失败：若后续验证步骤失败，按剧本 `on_failure` 执行声明回滚并保留失败与回滚证据；生产回滚受主步骤人工 gate 授权、仍走 Docker sandbox，不再次等待人工；回滚失败则 run 标为 `failed`，`failure_step` 和证据指向失败原因，不冒充成功。
- 人工 gate：等待期间不消耗步骤超时；拒绝 -> `cancelled` 并记录原因；取消 -> 停止后续调度，正在执行的进程被终止，非幂等写可能部分完成，证据保留。
- 恢复：Gateway 重启时把未完成的 `running` 标为 `interrupted` 并记事件；`resume` 跳过已成功步骤；只读幂等中断步骤可重跑，写/非幂等步骤必须重新走人工确认，不假设幂等。
- 重复请求：相同幂等键返回已有运行；同目标已有写运行返回 409 + 已有运行摘要；gate 重复决定返回冲突。
- 沙箱：local sandbox 无 shell，argv 数组、环境变量白名单、临时 workdir、超时与输出上限；Docker sandbox 默认无网络、只读根挂载、按需只读 mount、非 root 用户；需要 Docker 而 Docker 不可用时拒绝有写步骤的运行，不降级为 local。
- 证据：每步输出上限 256 KiB（可配置），摘要 4 KiB；先脱敏再存储；脱敏/存储失败按失败处理，绝不回退存原始输出。

### 运行与部署路径

- 本地构建：沿用 `make build`（产出 `bin/silphium`）、`make test`、`make check`；无新增语言运行时或包管理器。
- 本地启动：`silphium gateway start` 自动带起约定 DB；`schema/0025_ops.surql` 加入现有嵌入迁移列表，按顺序幂等执行。ops engine 与 Gateway 同进程启动，启动时执行一次中断运行恢复和过期锁清理。无新端口、无新 daemon；CLI/MCP 连接现有 Gateway 配置地址（默认 `127.0.0.1:20188`）。
- 数据与目录：SurrealDB 数据沿用现有 DB 路径；临时沙箱目录 `~/.silphium/ops/runs/<run_id>/`，运行结束只保留脱敏证据索引，临时目录按策略清理。密钥从本机进程环境/本机配置读取，不落盘到运行目录或 DB。
- 远程选型：本期只做本机；若经现有 Gateway 远程访问，沿用其 token 鉴权，不新增公网匿名入口、不做多租户或远程 agent 共享；远程部署与 CI 放行不在本功能范围（交 ct-ops）。
- 回滚/停用：新增表可留在 DB；功能未开启前不影响现有 Gateway 路由与主聊天工具链；剧本、能力、profile 通过状态或新版本回退，不删历史运行。

### 验收对齐与优先级

以下每条都是一个完整的、可勾选的交互循环；按顺序做，前一条的产物是后一条验收的前提。

| 优先级 | 任务 | 完整闭环（触发 -> 可观察结果） | 验收证据 |
|--------|------|-------------------------------|----------|
| 必须 | T1 规格与样例封板 | 写齐产品说明、行为场景与开发设计，并准备样例能力包/剧本夹具 -> `check_design_thin.py` 通过，样例能对照场景走查 | `docs/spec/ops-orchestration/` 文档与 `testdata/ops/` 夹具（AWS CLI 能力包、只读预检与受保护写入剧本）；thin-gate 输出 |
| 必须 | T2 数据层与审计 | 执行 `schema/0025_ops.surql` 迁移并写入能力/绑定/剧本/运行 -> 重复迁移幂等，已确认版本不可改、旧运行固定旧版本、每次变更产生一条 `ops_event` | `internal/ops` store 测试：唯一索引、不可变、审计、原子 rev |
| 必须 | T3 能力包注册与环境绑定 | 安装带 `ops.toml` 的技能包并绑定到项目环境 -> 能力目录可查、绑定可解析到 adapter；无效声明安装失败且不污染目录 | `skill install` + `ops capability/profile` 测试；样例 AWS CLI 包装包；场景 1、2、3 |
| 必须 | T4 剧本 DSL 与确认 | 作者写草稿、校验并确认 -> 通过后生成不可变确认版本；有环、缺能力、非法重试或生产写缺保护时不能确认；修改确认剧本生成新版本且不影响旧运行 | 解析/校验/确认测试；场景 4、5、6、12、19 |
| 必须 | T5 沙箱、适配器与脱敏 | 执行一个 cli 或 http 能力步骤 -> 无 shell 执行、环境白名单、超时/输出上限生效、密钥按引用解析且证据脱敏；Docker 不可用时写步骤拒绝启动 | sandbox 与 adapter 集成测试；场景 13、16、17 |
| 必须 | T6 运行引擎与跨会话恢复 | 启动运行、命中 gate、在另一会话批准/拒绝/取消，以及服务重启后恢复 -> 已成功步骤不重复，安全步骤继续，非幂等步骤等待确认，状态与账本一致 | Gateway 引擎测试；场景 7、8、9、10、11、12、14、15、18 |
| 应该 | T7 验证、回滚与生产保护 | 验证失败触发剧本声明的回滚 -> 回滚证据保留；无回滚时停在失败；生产写缺人工 gate/Docker/策略时拒绝执行 | 失败注入测试；场景 8、11、13、14 |
| 必须 | T8 CLI、Gateway API 与 MCP 摘要信封 | 操作者/任意 agent 会话通过 CLI/MCP 完成查剧本、启动、查状态、审批、读证据 -> 返回固定摘要信封，不内联原始日志，actor 进入审计 | 接口测试 + MCP stdio 测试；场景 3、6、7、8、9、15、16、17、18 |
| 必须 | T9 试点与回归 | 用只读预检剧本在测试环境跑通；再跑一个非生产带 gate/验证/回滚的写剧本并注入失败 -> 全链路通过，主聊天工具链无回归，文档与运维说明可交接 | 试点记录、`make check`、回归测试与更新说明 |

后续（本期不做）：有界 LLM 诊断 worker（只读能力、预算限制、固定 JSON 信封）；根据运行证据生成剧本改进候选并由人确认的新版本。两者都依赖 T2/T5/T6 的账本、沙箱和版本管理，另立后续计划。

### 设计对说明交叉验证

| 产品说明里的说法 | 设计中的落点 | 结论 |
|------------------|--------------|------|
| 安装工具能力包 | `skill install` 读取可选 `ops.toml`，写不可变 `ops_capability` / `ops_adapter`，记包 hash | 对齐 |
| 配置/更换环境绑定 | `ops_profile` 保存 bindings（含能力/适配器版本）、vars、secret_refs、policy 与 rev；运行固定 profile 快照 | 对齐 |
| 校验并确认剧本 | `ops_playbook_version` 草稿校验后确认；DAG、能力、重试、生产 gate/Docker 约束在确认前检查 | 对齐 |
| 查看可用剧本 | GET 可用剧本只列已确认信息，草稿不列为可启动 | 对齐 |
| 启动剧本并拿摘要、证据引用 | `POST /api/ops/runs`、MCP `ops_start_run` 返回固定摘要信封，原始输出只进脱敏 `ops_evidence`；版本固定 | 对齐 |
| 生产写入停在等待确认、另一个会话批准后继续 | `ops_gate` 持久化等待状态，`POST /api/ops/gates/{id}/decide` 可由另一会话调用并记 actor | 对齐 |
| 缺绑定/参数、重复写、草稿启动被拒绝 | 启动前校验与 `ops_lock` / 幂等键检查返回 4xx 和已有运行信息，不创建并行运行 | 对齐 |
| 验证失败回滚、无回滚停在失败 | `on_failure` 与 `ops_step_run` 证据；回滚失败标 `failed` | 对齐 |
| 服务重启/换会话可接续 | 运行账本与 step checkpoint；启动恢复为 `interrupted`，安全步骤续跑、非幂等重新确认 | 对齐 |
| 更换工具实现不改变剧本 | 剧本只引用能力 key/version；profile binding 指向能力版本与 adapter key/version，运行记录实际 adapter | 对齐 |
| 证据脱敏、不泄漏密钥 | 密钥仅 `secret_ref`；执行时解析；证据存储前脱敏与截断，读取接口不返回密钥 | 对齐 |
| 取消运行、修改剧本生成新版本 | cancel 只停调度并保留证据；确认版本不可变，修改产生新版本，旧运行保持旧版本 | 对齐 |
| 不做页面、不做自动激活/候选/多用户 | 本期无页面文件；无删除/自动确认接口；单用户本机；候选与 worker 列入后续 | 对齐 |

### 技术不做

- 不做页面、前端资源、管理后台；本期只有 CLI 与 MCP。
- 不做多用户、账号登录、角色权限、远程协作或共享令牌模型；沿用单用户本机 Gateway 入口。
- 不做分布式调度、多节点 worker、高可用队列；运行账本与引擎在单个 Gateway 进程内，靠重启恢复。
- 不做 LLM 诊断 worker、自动生成/自动激活剧本、自动采纳运行改进候选。
- 不做 `mcp` / `builtin` 适配器；v1 只实现 `cli` 与 `http`。
- 不做任意脚本 DSL、shell 拼接、主 agent 直接调用原始 CLI 的旁路。
- 不做无人工 gate 的生产写入，不做非幂等步骤自动重试。
- 不物理删除运行、证据、审计或已确认版本；不使用 SQLite/SQL，不新增第二个存储。
