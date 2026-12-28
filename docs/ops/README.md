# 运维编排（Ops）使用与交接

本文是 `docs/spec/ops-orchestration/ops-playbook.md` 落地后的运维交接说明：怎么装能力包、配环境、校验并确认剧本、启动/审批/恢复运行，以及出问题时看哪里。试点记录见 [pilot-2026-12-29.md](pilot-2026-12-29.md)。

## 组成与运行位置

- **能力包（capability package）**：技能包目录里的可选 `ops.toml`，声明 `capability` 与 `adapter`；`SKILL.md` 只写契约和用法，不写凭证。
- **Profile**：项目 + 环境的绑定，决定每个能力走哪个 adapter，以及策略和 `secret_ref`。
- **Playbook / 版本**：声明式剧本 DSL；草稿可改，确认后版本不可变；运行时固定版本。
- **Run / StepRun**：一次执行及其步骤；确认后状态变化都会追加 `ops_event`。
- **Gate**：人工确认点；运行停在 `waiting_gate`，可由另一个会话显式批准/拒绝。
- **Evidence**：计划、stdout、stderr、快照、HTTP 响应；写入前先脱敏、再截断，列表只返回元数据摘要。
- **Lock**：按 profile 目标互斥的写锁；只读运行可并行。

运行时在现有 Gateway 进程内，不新增守护进程或端口。CLI 和 MCP 都通过 `/api/ops/*` 调用 Gateway，沿用同源校验与现有 token 鉴权，并记录 actor。

## 部署与准备

1. 升级二进制并迁移 schema（新增 `schema/0025_ops.surql`、`schema/0026_ops_run_interrupted.surql`）：

   ```sh
   silphium update --schema
   silphium gateway restart
   ```

   或在新机器上直接 `silphium setup`。用 `silphium doctor` 确认 schema 已应用。

2. 本地门禁 `make check` 会执行 `fmt-check + vet + test + lint`。`test` 会构建内嵌 Web UI，需要 Node 26（否则 TypeScript 7 / Vite 报错）；未安装 `golangci-lint` 时 `lint` 回退到 `go vet`，不会从公网下载工具。示例：

   ```sh
   PATH="$HOME/.nvm/versions/node/v26.15.1/bin:$PATH" make check
   ```

3. 需要跑真实库集成测试时设置 `SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180`。多个包共用同一个本地测试库，`make test` 在该变量存在时会自动加 `-p 1` 串行执行，避免并发迁移 schema 冲突。

## 安装能力包

样例包位于 `testdata/ops/aws-cli-kit/`，只用于对照契约，请替换成自己的真实包。安装时同目录 `ops.toml` 会被解析并登记能力与 adapter：

```sh
silphium skill install testdata/ops/aws-cli-kit --key aws-cli-kit
silphium ops capability list
```

写入 adapter 必须配置 `image`，或在 profile policy 中设置 `docker_image`；凭证只通过 `secret_refs` 在运行时解析，不写进 `ops.toml`、剧本、运行摘要、事件或证据。

## 配置项目环境 Profile

以样例绑定为例（四个能力都绑定到样例 adapter）：

```sh
silphium ops profile set aws-dev \
  --project demo --env dev \
  --bindings '[
    {"capability":"aws.identity.caller","capability_version":1,"adapter":"aws-cli.identity.caller","adapter_version":1},
    {"capability":"aws.s3.list_buckets","capability_version":1,"adapter":"aws-cli.s3.list_buckets","adapter_version":1},
    {"capability":"aws.ecs.describe_service","capability_version":1,"adapter":"aws-cli.ecs.describe_service","adapter_version":1},
    {"capability":"aws.ecs.update_service","capability_version":1,"adapter":"aws-cli.ecs.update_service","adapter_version":1}
  ]' \
  --secret-refs '{"AWS_PROFILE":"env://AWS_PROFILE","AWS_REGION":"env://AWS_REGION"}' \
  --policy '{"allow_write":true,"docker_image":"demo/aws-cli:1"}'
```

要点：

- `env=prod` 的写入/破坏性步骤必须有 gate、Docker 沙箱和 `policy.allow_write=true`；缺任一项会在校验/预检阶段拒绝，不会降级到本地执行。
- `vars` 用于非敏感变量；`secret_refs` 支持 `env://NAME` 与本机配置引用。
- 更新已有 profile 用 `--rev N` 做并发版本校验，先 `silphium ops profile show <key>` 看当前 `rev`。
- 修改绑定不会改变已确认剧本的版本固定；adapter 实现更换通过 profile 绑定调整。

## 剧本生命周期

```sh
# 创建草稿（definition 支持文件、@文件 或 - 从 stdin 读）
silphium ops playbook create aws-account-preflight \
  --name "AWS 账号只读预检" \
  --definition testdata/ops/playbooks/aws-account-preflight.json

# 用目标 profile 校验
silphium ops playbook validate aws-account-preflight 1 --profile aws-dev

# 确认（可通过；确认后版本不可变）
silphium ops playbook confirm aws-account-preflight 1 \
  --profile aws-dev --rev 1 --confirmed-by alice

# 查看可用（仅返回已确认版本）
silphium ops playbook list --profile aws-dev
```

修改已确认剧本要生成新版本：

```sh
silphium ops playbook version aws-account-preflight \
  --definition /path/to/new-definition.json
silphium ops playbook confirm aws-account-preflight 2 --profile aws-dev --rev 1 --confirmed-by alice
```

校验失败时按返回的 issue 修正：缺绑定、缺参数 schema、缺 gate、缺少 Docker 保护、回滚未被触发链 gate 的 `risk_summary` 覆盖等，都不会进入确认/启动。

## 启动、审批与查看

```sh
# 只读预检
silphium ops run start --playbook aws-account-preflight --profile aws-dev \
  --params '{"expected_account_id":"123456789012"}' \
  --idempotency-key preflight-2026-12-29

# 非生产受保护写入
silphium ops run start --playbook aws-ecs-guarded-scale --profile aws-dev \
  --params '{"cluster":"demo","service":"svc-a","desired_count":3}' \
  --idempotency-key scale-2026-12-29

silphium ops run status <run-id>
silphium ops run list --profile aws-dev --status waiting_gate
```

运行停在 `waiting_gate` 时，从另一个会话显式审批（不能隐式默认批准）：

```sh
silphium ops gate decide <gate-id> --decision approve --reason "变更窗口已确认"
# 或拒绝：--decision reject --reason "..."
```

查看证据与审计：

```sh
silphium ops evidence list <run-id>
silphium ops evidence show <evidence-id>            # 默认最多 16 KiB 脱敏正文
silphium ops evidence show <evidence-id> --limit 262144 --cursor <offset>
silphium ops event list <run-id>                    # 追加式事件流
```

其他运行操作：

```sh
silphium ops run resume <run-id>                    # 仅 interrupted 可恢复
silphium ops run cancel <run-id> --reason "停止变更"
```

## Agent / MCP 接入

启动 ops stdio MCP 服务：

```sh
silphium mcp ops
# 可选：--gateway http://127.0.0.1:20188
```

暴露 9 个工具：`ops_list_playbooks`、`ops_start_run`、`ops_run_status`、`ops_list_runs`、`ops_resume_run`、`ops_cancel_run`、`ops_answer_gate`、`ops_read_evidence`、`ops_list_events`。

- `ops_start_run` 只接受 `playbook/version/profile/params/idempotency_key`；不接受原始命令或 adapter。
- `ops_answer_gate` 必须显式传 `decision=approve|reject`（或 `approve`/`reject=true`），不会默认批准。
- MCP 从 `SILPHIUM_ACTOR` 读取 JSON actor：`session_id`、`turn_id`、`bot_key`、`work_item_id`、`stage_run_id`、`dispatch_id`；缺失时仍可用，但事件归属为空。由对话驱动拉起 MCP 时会自动注入。
- MCP 返回与 CLI/HTTP 一致的固定摘要信封：`run_id`、`status`、`playbook`、`profile`、`current_step`、`summary`、`pending_gate`、`evidence_refs`、`next_actions`、`updated_at`；不返回原始命令输出或环境变量值。

## 状态机与失败处理

运行状态：`running` → `waiting_gate` → `succeeded` / `failed` / `rolled_back` / `cancelled`，以及进程重启后的 `interrupted`。

- `waiting_gate`：gate 持久化在库里，Gateway 重启后仍会继续等待；重启后原会话关闭时可换会话审批。
- `interrupted`：Gateway 重启时把未完成的 `running` 置为 `interrupted`；`resume` 跳过已成功步骤，需人工确认的步骤仍会重新等待确认；不会自动重试非幂等步骤。
- 验证失败：若失败步骤在 `on_failure.trigger_steps` 且剧本声明回滚，则用主步骤已批准的 gate 授权回滚，仍走 Docker sandbox 并保留失败与回滚证据，运行终态为 `rolled_back`；没有回滚或回滚失败则为 `failed`。
- 写锁冲突：同一 profile 已有活动写运行时，新写启动返回 409 与 `existing_run`；等待人工确认的写运行也会持锁。取消/失败/完成后释放锁，清理只针对非活动运行的过期锁。
- Docker 不可用：写运行在预检/执行前拒绝（`docker_unavailable` / `sandbox_unavailable`），不会降级到本地沙箱。
- 本地沙箱：无 shell、argv 数组传递、环境变量白名单、独立临时工作目录、超时与输出上限；临时目录位于 `~/.silphium/ops/runs/<run_id>/`。
- 证据读取：列表只返回元数据与摘要；正文接口默认截断到 16 KiB，返回 `truncated` 与 `sha256`，可按 cursor 分页读取完整脱敏内容。脱敏失败按步骤失败处理，不保存原文。

## 排障入口

1. `silphium doctor` 与 `silphium gateway status`：确认 DB/schema/Gateway 健康。
2. `silphium ops capability list`、`silphium ops profile show <key>`：确认能力包已登记、绑定与策略正确。
3. `silphium ops playbook validate <key> <version> --profile <profile>`：确认 issue 与缺失绑定。
4. `silphium ops run status <run-id>` 的 `next_actions` 与 `pending_gate`：确认是等待审批、可恢复还是需要读证据。
5. `silphium ops event list <run-id>` 与 `silphium ops evidence show <id>`：定位失败步骤、验证失败与回滚证据。
6. 写运行被拒时先查 `docker info`；不要通过去掉 gate/沙箱规避保护。

## 交接清单

- 代码：`internal/ops/`（领域与引擎）、`internal/gateway/ops_api.go`（HTTP API）、`cmd/silphium/ops.go`（CLI）、`cmd/silphium/ops_mcp.go`（MCP）。
- 数据：`schema/0025_ops.surql`、`schema/0026_ops_run_interrupted.surql`。
- 夹具：`testdata/ops/`。
- 规格与场景：`docs/spec/ops-orchestration/`。
- 验收测试：`internal/ops/pilot_test.go` 与各 `*_test.go`。
- 门禁：`make check`（`fmt-check + vet + test + lint`）。
