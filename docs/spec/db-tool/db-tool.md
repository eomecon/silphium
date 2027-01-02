# 数据库工具（db）：增强「访问」的数据库能力

记录日期 2027-01-01。行为场景见同目录 [db-tool.feature.md](db-tool.feature.md)，计划索引见 [_index.md](_index.md)。对应版本：**0.11.0**；0.17.0 增补共享凭据 CI（`credential`）。

上游调研与实测记录在本文件「调研与实测（2027-01-01）」一节。

## 产品说明

- **用来做什么**：agent 或操作者要查或改一个业务数据库时，数据库地址、库名、用户名等连接信息已经在 CMDB 的 `database` 配置项（CI）里，密码封存在同一个 CI 的 `cmdb_secret` 里（多台库共用同一套账号时，密码封存在一个 `credential` CI 里、由这些 `database` CI 引用）；silphium 已有的「访问」（access broker，`internal/access`）本来就是受控连接 SSH / DB / K8s 的通道，带策略、人工审批、会话与加密录像。这一版把 [mink](https://github.com/eomecon/mink)（8 种引擎的 Go 库）接进「访问」的数据库通道，并让「访问」按 CMDB 的 `database` CI 工作——不再另起一套数据库工具。
- **做成后干成哪一件事**：给出一个 `database` CI 的 key 和一条语句，就能经「访问」的授权、人工审批、会话与录像执行并拿到结构化结果。只读语句直接执行；改、删、DDL 以及判定不出的语句停下来等人在 `/ui/access` 或 `silphium access approve <session_key>` 批准，不批准就不执行。
- **第一版核心功能**：
  - **8 种引擎**：`mysql`、`postgres`、`clickhouse`、`mssql`、`sqlite`、`surrealdb`、`trino`、`redis`（mink v0.4.0 驱动；`pg`/`mariadb`/`sqlite3` 等别名归一到这 8 个）。
  - **CMDB 为源，派生 target**：`database` CI 的 attrs 存连接信息；每次按 CI 执行前由 gateway 把 CI 派生（或更新）成一条 `access_target`（key = CI key）+ 一个默认 `access_account`（密码引用 `cmdb://<ci-key>/<name>` 或共享凭据 CI 的 `cmdb://<credential-ci>/<name>`，无密钥时为空密码账号）+ 三条默认 `access_grant`（读直通、写与破坏需审批）+ 一条 `cmdb_link`。
  - **共享凭据 CI（0.17.0）**：同一套账号密码用于多台库（如 `db-*.haochang.tv`）时，建一个 `credential` CI 持有共用用户名（`username` attr）与密码（它的 `cmdb_secret`），可声明 `host_pattern` 限定适用的地址；`database` CI 的 `password_secret` 指向它，不再每台复制一份密码——轮换只改一处，下次查询即生效。
  - **策略与审批复用「访问」**：`analyzeSQL` 抽成共享 `internal/sqlpolicy` 并扩到 8 引擎方言；判不出只读的语句按 `destructive`（fail-closed）走审批；解析失败或多语句直接拒绝。人工审批走「访问」既有的 `waiting_approval` 会话：`/ui/access` 批准/拒绝，或 `silphium access sessions --status waiting_approval` 找到后 `silphium access approve <session_key>`；等待上限 5 分钟，超时取消。
  - **入口**：内置工具 `silphium tool db list|query`（`silphium tool list` 可见 `db`）+ MCP `silphium-db`（`silphium mcp db`，工具 `db_list` / `db_query`）+ gateway `/api/access/databases` 与 `/api/access/exec` 的 `ci` 字段；gateway 启动自动注册 `mcp_server` 行与同名 skill，自家 chat 与 SDLC agent 自动可用。
  - **审计与观测复用「访问」**：`access_session` / `access_event` / `access_recording`（加密、脱敏，含查询结果 JSON）、`/ui/access` 页面；不新建 `db_query_log` 表。
- **使用端**：CLI（终端）+ MCP（agent，serve 给自家 chat / SDLC / 外部 agent）+ 既有 Web `/ui/access`（看会话、审批、看录像）。本期**不做新页面**。
- **不做什么（非目标）**：独立 `internal/dbtool` 服务、`/api/db/*`、`db_query_log`、`confirm_token`；SSH 跳板机新实现（保留「访问」既有的 `gateway_key` 跳板通道，派生时按 CI attr `gateway_key` 透传）；查询结果导出；批语句与参数化查询；连接池；密钥值展示；`/ui/access` 改版。

### 目标

- **G1 按 CI 查询**：给定 `type=database` 且 `status=active` 的 CI key 与一条语句，连接信息全部来自该 CI 的 attrs，密码来自同 CI 或它引用的 `credential` CI 的 `cmdb_secret`，经「访问」的 grant 判定后执行并返回结构化结果。
- **G2 改删需人工审批**：写（INSERT/UPDATE/DDL 等）与破坏（DELETE/DROP/TRUNCATE 等）语句进入 `waiting_approval` 会话，由人在 `/ui/access` 或命令行批准；拒绝、超时、取消都不执行。
- **G3 内置工具 `db`**：`silphium tool db list` 列出 CMDB 里的 `database` CI（引擎、目标、库名、用户名、是否配了密钥、是否就绪）；`silphium tool db query <ci-key> --sql <SQL> [--timeout-sec N] [--json]` 执行一条语句；`--json` 输出网关原样 JSON。
- **G4 MCP `silphium-db`**：`silphium mcp db` 提供 `db_list` 与 `db_query`；gateway 启动时自动注册 `mcp_server` 行与同名 skill；自家 chat / SDLC agent 自动可用。
- **G5 完整留痕**：每次查询都有 `access_session`、`access_event`（`query.executed` 等）与加密录像；不记密钥值，不落新的查询日志表。

### 行为规则

- **R1 只认 CMDB**：按 CI 执行时，CI 必须存在、`type=database`、`status=active`。不存在、类型不对、已退役都在派生与连接前拒绝。
- **R2 连接信息只来自 CI attrs**：引擎、地址、端口、库名、用户名、TLS 等只读该 CI 的 attrs（词汇表见「数据模型与约束」）。引擎不支持、必填 attr 缺失或不合法、端口越界 → 拒绝并说明原因，不尝试连接。
- **R3 密码只用 `cmdb://`**：`password_secret` attr 给出时必须是 `cmdb://<ci-key>/<name>`——`ci-key` 可以是本 CI（自己的密钥），也可以是一个 `credential` CI（共享凭据）；没给时若本 CI 有名为 `password` 的密钥就用它；都没有 → 空密码连接（sqlite、无密码 Redis、trust 认证的库）。显式给了 `password_secret` 但解析或解密失败 → 直接报 `secret_unavailable`，**不静默回退**到空密码。引用 `credential` CI 时：该 CI 必须存在、`type=credential`、`status=active`（否则 `invalid_attr`）；有 `host_pattern` attr 时数据库 `address` 必须匹配置（glob、大小写不敏感，如 `db-*.haochang.tv`），不匹配 → `invalid_attr` 且不派生；本 CI 的 `username` 为空时继承 `credential` CI 的 `username`，写了就以本 CI 为准。
- **R4 每次执行现读、现派生、现解密**：不缓存 CI、密码、连接；CI attrs 改了，下一次查询就生效。派生 target 的字段随每次执行更新，派生 grant 只补缺不覆盖。
- **R5 读直通、写与破坏需人工审批**：语句效果由 `internal/sqlpolicy` 判定：`read` 走读 grant 直接执行；`write` 命中写 grant（`require_approval=true`）→ `waiting_approval`；`destructive` 一律 `waiting_approval`。判不出的语句按 `destructive`（fail-closed）。解析失败、多语句 → 直接拒绝（`denied`），不进入审批。
- **R6 审批是人做的**：「访问」的 MCP 工具不暴露批准/拒绝；批准只能在 `/ui/access` 或 `silphium access approve <session_key>`（CLI）。审批等待最长 5 分钟（`access.ServiceOptions.ApprovalWait` 缺省值）；拒绝 → `approval_rejected`，超时 → `timeout`，取消 → `session_closed`；三者都不执行。
- **R7 结果脱敏、有上限**：沿用「访问」的 DB 结果上限（行数 1000、单格 64 KiB、结果 JSON 受录像上限约束并标记 `truncated`）；结果只放在返回值与加密录像里，不写日志、不进提示词。
- **R8 冲突保护**：CI key 与已有 access target key 相同时，若那条 target 不是本机制派生的（没有 `cmdb_derived=1` 标签）→ 拒绝派生（`target_conflict`），不覆盖人工登记的 target。
- **R9 不反向污染 `cmdb seed`**：`cmdb seed` 跳过带 `cmdb_derived=1` 标签的 access target，不把派生 target 再回填成 `db:db:*` 这样的重复 CI。
- **R10 派生记录归 CI 所有**：CI 退役或删除后，已经派生的 target/account/grant 不自动删除（保留审计引用），但按 CI 执行一律被 R1 拒绝。
- **R11 密钥值不进提示词/参数/日志**：工具参数只有 CI key 与语句；不提供把密码写进命令行的入口；派生账号只存 `cmdb://` 引用。

### 工具面

| 面 | 名称 | 工具 / 子命令 | 说明 |
|---|---|---|---|
| 内置工具 | `db` | `silphium tool db list [--q <text>] [--status active\|all] [--limit N] [--json]` | 列出 CMDB 的 `database` CI：CI key / 名称 / 引擎 / 目标 / 库 / 用户名 / 密钥（已配置/无）/ 就绪（就绪/问题） |
| | | `silphium tool db query <ci-key> --sql <SQL> [--timeout-sec N] [--json]` | 执行一条语句；只读直接返回；写/破坏阻塞等待人工审批（提示去 `/ui/access` 或 `silphium access approve`）；返回结果与会话 |
| MCP | `silphium-db` | `db_list(q?, status?, limit?)` | 同 CLI `list`，只读、不含凭据 |
| | | `db_query(ci, sql, timeout_sec?)` | 同 CLI `query`；写/破坏会阻塞到人工批准、拒绝或超时（≤5 分钟），工具说明写清先向用户说明语句与目标并让人去 `/ui/access` 批准 |
| HTTP | gateway | `GET /api/access/databases` | 列表（CI + 派生就绪状态 + 密钥元数据，不含密钥值） |
| | | `POST /api/access/exec`（新增 `ci` 字段，与 `target` 二选一） | 按 CI 执行一条语句；返回现有 `ExecResult` |
| | | 既有 `/api/access/sessions*`、`/api/access/targets`、`/api/access/accounts`、`/api/access/grants` | 会话查看、批准/拒绝/取消、派生 target 查看，全部沿用 |
| CLI（access 原生） | — | `silphium access sessions --status waiting_approval`、`silphium access approve <key>`、`silphium access show/events/recording <key>` | 审批与审计查看，沿用 |
| Web | `/ui/access` | 会话列表、时间线、录像、批准/拒绝/取消 | 沿用，不改 |

CLI 输出：人类可读用表格（对齐现有 `silphium access` / `silphium cmdb` 风格）；`--json` 输出与网关 API 相同的 JSON 对象。MCP 始终返回 JSON 对象。

### 验收场景

| 编号 | 场景 | 档位 |
|---|---|---|
| A1 | 只读语句按 CI 直接执行，返回结果与会话，无审批 | 必须 |
| A2 | 写语句（INSERT/UPDATE/DDL）进入 `waiting_approval`，批准后执行并返回结果 | 必须 |
| A3 | 破坏语句（DELETE/DROP/TRUNCATE）进入 `waiting_approval`，拒绝后不执行并报 `approval_rejected` | 必须 |
| A4 | 审批无人处理超过等待上限 → `timeout`，会话取消，不执行 | 应该 |
| A5 | 密码来自同 CI 或引用的共享凭据 CI 的 `cmdb_secret`（`password_secret` 或 `password`），派生账号只存 `cmdb://` 引用 | 必须 |
| A6 | 显式 `password_secret` 指向不存在或无法解密的密钥 → `secret_unavailable`，不回退空密码 | 应该 |
| A7 | CI 不存在 / 不是 `database` / 已退役 → 分别报 `not_found` / `not_database` / `retired`，不连接 | 必须 |
| A8 | 引擎不支持 / 必填 attr 缺失 / 端口越界 → `unsupported_engine` / `invalid_attr`，不派生不连接 | 必须 |
| A9 | 多语句或解析失败 → `denied`，不执行、不进审批 | 必须 |
| A10 | 判不出类型的语句（如未知方言关键字）→ 按 `destructive` 进入审批 | 应该 |
| A11 | 8 引擎的 mink Spec 装配与 TLS 模式映射有单测；至少 sqlite 走真实执行端到端 | 应该 |
| A12 | 改 CI attrs（如 `database`）后下一次查询即生效；已改过的派生 grant 不被覆盖 | 必须 |
| A13 | `silphium tool db list` 与 MCP `db_list` 列出 database CI、就绪状态与密钥有无，不含密钥值 | 必须 |
| A14 | `/ui/access` 与 `silphium access sessions/show/events/recording` 能查到查询会话、事件与录像；无新增日志表 | 必须 |
| A15 | 同 key 已有非派生 target → `target_conflict`，不覆盖人工目标 | 应该 |
| A16 | gateway 启动后 `mcp_server` 有 `silphium-db` 行与同名 skill；chat / SDLC agent 能调用 `db_list` / `db_query` | 应该 |
| A17 | 六平台 `CGO_ENABLED=0` 编译通过（含 windows/amd64、windows/arm64） | 必须 |
| A18 | 共享凭据：`credential` CI 持有 `username`/`host_pattern` 与密码；两个 `database` CI 的 `password_secret` 都指向它，派生账号都引用 `cmdb://<credential-ci>/password`，用户名沿用凭据 CI，凭据 CI 与每个派生 target 各有一条 `cmdb_link`（`role=credential`）；地址不匹配 `host_pattern` / 引用非 `credential` / 已退役 CI → `invalid_attr` 不派生；轮换只改凭据 CI 的密钥一次 | 必须 |

## 调研与实测（2027-01-01）

### mink v0.4.0 实测（M0）

在 silphium 的临时副本里加一个 `internal/dbtool` 探针包（空白导入 8 个驱动 + `mink.Open`）与 `cmd/silphium` 的 init 引用，用发布脚本同参数（`CGO_ENABLED=0 GOOS=… GOARCH=… go build -trimpath -buildvcs=false -ldflags "-s -w -X main.version=0.10.0"`）构建：

| 平台 | 0.10.0 基线 | 嵌入 mink 后 | 增量 |
|---|---|---|---|
| linux/amd64 | 26.1 MiB | 43.1 MiB | +17.0 MiB（+65%） |
| linux/arm64 | 21.6 MiB | 37.8 MiB | +16.2 MiB（+75%） |
| darwin/amd64 | 26.7 MiB | 44.0 MiB | +17.4 MiB（+65%） |
| darwin/arm64 | 22.2 MiB | 38.8 MiB | +16.7 MiB（+75%） |
| windows/amd64 | 26.7 MiB | 43.8 MiB | +17.1 MiB（+64%） |
| windows/arm64 | 21.8 MiB | 38.0 MiB | +16.1 MiB（+74%） |

- **Windows 纯 Go 编译通过**（amd64 与 arm64 都过）；darwin/arm64 真跑 `sqlite :memory:` 的 `select 1` 成功。
- 单驱动边际（darwin/arm64，逐个去掉该驱动后节省）：clickhouse 3.3、pg 3.7、sqlite 3.7、redis 2.8、trino 2.2、mssql 1.3、mysql 0.4、surrealdb 0.1 MiB。
- 依赖变化：`github.com/eomecon/mink v0.4.0`、`github.com/kevinburke/ssh_config v1.6.0`；唯一版本升级 `golang.org/x/sync v0.22.0 → v0.25.0`；`golang.org/x/crypto` 维持 v0.62.0。goproxy.cn 能拉取 v0.4.0。
- mink 驱动注册名：`mysql`、`postgres`、`clickhouse`、`mssql`、`sqlite`（别名 `sqlite3`）、`surrealdb`、`trino`、`redis`；`redis` 与 `surrealdb` 标了 `QueryOnly`（所有语句走查询路径）。
- `mink.Spec` 字段：`Driver/DSN/Path/Host/Port/Username/Password/Database/TLS/Props/SSH/DialAddr/TLSName`；`TLS` 取值 `disable`/`skip-verify`/`preferred`/`verify-full`（部分驱动拒绝 `preferred`）；`DialAddr` 可把拨号地址改到本地 listener（TLS 校验仍用 `Host`/`TLSName`）。
- `mink.Result`：`Stmt/Outcome(rows|affected|failed)/Count/Cols [][3]string（名字、声明类型、编码）/Rows/Error`；数值一律字符串输出，二进制列用 Base64 并在 `Cols[2]` 标 `base64`；`Opts.Preview` 限返回行数，`Count` 是总行数（查询）或影响行数（执行）。
- 认证与字段：mssql/trino 需要用户名；trino 的 `Password` 需 TLS；surrealdb 的 `Database` 是 `ns/db`；trino 是 `catalog/schema`；redis 的 `Database` 是 DB 编号 0–15。
- 顺带发现：`schema/0032_cmdb_secret.surql` 已被 0.10.0 占用，本版迁移号从 **0033** 起。

### 「访问」（access）现状盘点

`internal/access` 已经是完整的访问代理：target（`ssh`/`db`/`k8s`）+ account（`secret_ref` 支持 `env://`、`keychain://`、`encrypted-file://`、`cmdb://<ci-key>/<name>`，且 `cmdb://` 只对绑定了该 CI 的 target 解析）+ grant（effect、`query_allow`/`query_deny` 正则、`require_approval`）+ `Exec`（策略判定 → 审批等待 → 密钥解析 → 连接执行 → 会话/事件/加密录像）+ `/ui/access`（会话、时间线、录像、批准/拒绝/取消、trust）+ CLI `silphium access …` + MCP `silphium mcp access`（`access_list_targets` / `access_exec` / `access_session_get` / `access_session_events`）+ gateway `/api/access/*`。

与旧草案（另起 `internal/dbtool`）的重叠与差距：

| 能力 | 「访问」已有 | 差距 / 处理 |
|---|---|---|
| 连接登记 | `access_target(kind=db)` + `access_account` + `access_grant` | CMDB 为源时由 gateway 派生；复用 |
| 引擎 | 仅 mysql / postgres（手写协议），TLS 只有 bool | 本版用 mink 扩到 8 引擎，加 `tls_mode`/`tls_name` |
| SQL 分类 | `internal/access/sqlpolicy.go` 的 `analyzeSQL`，只认 MySQL/PG | 抽到 `internal/sqlpolicy` 并扩方言 |
| 改删确认 | `waiting_approval` 人工审批（`/ui/access`、`silphium access approve`，阻塞等待 5 分钟） | 直接用；不再做 `confirm_token` |
| 审计 | `access_session` / `access_event` / 加密 `access_recording`（查询结果脱敏 JSON 也在录像里） | 直接用；不再建 `db_query_log` |
| 入口 | `/api/access/exec`、`silphium access exec`、`silphium mcp access` | 增 `ci` 字段与 `/api/access/databases`，再包一层薄壳 |
| CMDB 联动 | `access target add --ci` 写 link；`cmdb seed` 把 access target 回填成 CI + link；`cmdb_context` 带绑定 target 摘要；`access_list_targets --ci` | 反向：CI 派生 target；`cmdb seed` 跳过派生 target |

### CMDB 现状与调研入口

查 CMDB 账本的现成入口（本次调研实跑过前两类）：

- CLI：`silphium cmdb ci list [--type database] [--status active|retired|all] [--json]`、`show <key>`、`search`、`neighbors <key>`、`context <key>`、`events <key>`、`export`（全量）、`silphium cmdb secret ls <ci-key>`（只回元数据：name/kind/fingerprint/rev）、`silphium cmdb link list`、`silphium cmdb rel list`。
- MCP：`silphium mcp cmdb` 的 `cmdb_search` / `cmdb_get` / `cmdb_neighbors` / `cmdb_context`（上下文包含绑定的 access target 摘要，不含凭据）。
- HTTP：`/api/cmdb/cis`、`/api/cmdb/cis/{key}`、`/api/cmdb/cis/{key}/context`、`/api/cmdb/export` 等。
- 直连：SurrealDB `127.0.0.1:20180`，namespace `silphium`，表 `cmdb_ci` / `cmdb_rel` / `cmdb_link` / `cmdb_secret` / `cmdb_event`。

实测 live 数据（2027-01-01）：CI 共 1 条 `service:aliyun-yitushenghua`（名称「毅塗生花」，labels `provider:aliyun`，attrs `provider`/`remark`）；密钥 1 条 `aliyun_aksk`（kind `token`，fingerprint `a7378857c5117985`，rev 1，仅元数据）；relation 0、link 0；**没有 `database` 类型 CI**；access 侧 target 0、session 0。结论：`db_list` 今天会返回空列表，`database` CI 需要先用 CLI 登记（或在 access 里已有 db target 后由 `cmdb seed` 回填）。

CMDB `database` CI 的 key 规则：`^[a-z0-9][a-z0-9:._-]{1,63}$`（例如 `db:orders-prod`）；attrs 是扁平标量（字符串 ≤256 字符、数值、布尔；`silphium cmdb ci add --attr port=5432` 会把 `5432` 解析成数值），所以派生时 `port` 等兼容字符串与数值两种形态；CI 自身有 `project`/`env`/`labels`/`status`/`rev` 等字段。`cmdb_link` 的 `ref_kind=access_target`、`ref_key=<target key>` 是 access `cmdb://` 密钥解析的前提（`ResolveSecretForTarget` 校验 link）。

## 开发设计

同产品说明的链路先画在这里：

```mermaid
flowchart TD
  A[在 CMDB 登记 database CI 与 cmdb_secret] --> B[操作者或 agent 按 CI 发起一条语句]
  B --> C{CI 存在、type=database、active?}
  C -->|否| C1[拒绝：not_found / not_database / retired]
  C -->|是| D{engine 与 attrs 合法?}
  D -->|否| D1[拒绝：unsupported_engine / invalid_attr]
  D -->|是| E[派生或更新 access target、账号、默认 grant 与 link]
  E --> F{sqlpolicy 分类}
  F -->|解析失败或多语句| F1[拒绝：denied，不执行]
  F -->|read / write / destructive| G{grant 判定}
  G -->|无匹配 grant| G1[拒绝：denied，记会话]
  G -->|read 直通| I[解析 cmdb 密钥并连接执行]
  G -->|write 或 destructive| H[进入 waiting_approval 会话]
  H -->|批准| I
  H -->|拒绝 / 超时 / 取消| H1[不执行：approval_rejected / timeout / session_closed]
  I --> J{连接与语句成功?}
  J -->|否| J1[失败并记会话：connect_failed / exec_failed / secret_unavailable]
  J -->|是| K[脱敏结果与加密录像，返回结果与会话]
```

行为描述见同目录 [db-tool.feature.md](db-tool.feature.md)。

### 选型结论

| 项 | 选择 | 理由 |
|---|---|---|
| 语言 | Go（仓库既有） | 同域既有代码 |
| 数据库执行库 | `github.com/eomecon/mink v0.4.0`，8 驱动空白导入进 `internal/access` | 用户点名；纯 Go 六平台实测可编（见调研）；不调用 mink 的 CLI/datasource/credential 包，不碰 `~/.mink` |
| 归属 | 增强 `internal/access`（用户 2027-01-01 决定） | target/account/grant/审批/会话/录像/UI 已存在，另起 `internal/dbtool` 会重复一半能力；mink 只替换 `mode=query` 的执行器 |
| 事实源 | CMDB `database` CI + 同 CI 的 `cmdb_secret`（用户决定） | 符合「数据库地址存储在 cmdb 中」；access target 由 gateway 在执行前派生（key = CI key） |
| 存储 | SurrealDB 4.0 既有 `access_*` / `cmdb_*` 表；迁移 `schema/0033_access_db_mink.surql` 只加 `access_target.tls_mode` 与 `tls_name` 两列 | 不新增表；审计复用 `access_session`/`access_event`/`access_recording` |
| SQL 分类 | 抽 `internal/sqlpolicy`（从 `internal/access/sqlpolicy.go` 抽出），扩 8 引擎方言，fail-closed | access 策略与 `modeMinimumEffectFor` 共用一套；判不出按 `destructive` |
| 改删确认 | 「访问」既有 `waiting_approval` 人工审批（用户决定） | 人在 `/ui/access` 或 `silphium access approve` 批准；MCP 不暴露批准；不设 `confirm_token` |
| 工具面 | 薄壳 `silphium tool db list\|query`（内置工具 `db`）+ `silphium mcp db`（`silphium-db`：`db_list`/`db_query`）（用户决定） | 保留 agent 熟悉的入口与自动注册；内部只调 `/api/access/*` |
| 运行形态 | gateway 进程内；无新守护进程、无新页面 | 与 access/cmdb 同生命周期 |
| 鉴权 | gateway token + `X-Silphium-Actor`；审批是人工动作 | 沿用现有 access API 约定 |
| 对照同域契约 | 本期无页面，不涉及 fullstack-packaging | 使用端为 CLI / MCP / 既有 `/ui/access` |

**分流**：语言：仓库是 Go，沿用 Go。存储：仓库是 SurrealDB 4.0，沿用 `access_*` / `cmdb_*` 表；不引入 SQLite 存业务数据、不引入 Redis/队列。页面：产品说明没有新页面要求，本期无页面。

**为何不保留独立 `internal/dbtool` 服务**：旧草案的 target/account、SQL 分类、审计、审批都能在 `internal/access` 找到同构实现；保留独立栈会让同一台数据库在 access 与 CMDB 两边各有一份登记（`cmdb seed` 与派生互相打架）。改为「CMDB 派生 access target」后只有一条链路。

### 使用端与排版（对齐产品说明）

- **使用端**：终端 CLI + MCP（agent 在 PC/服务器上调用）+ 既有 Web `/ui/access`（看会话、审批、看录像）。不新增页面。
- **本期无页面**：不建 `{页}.page.md`；`/ui/access` 不改版、不加导航项。审批提示与工具说明的自解释文案写清楚去哪里批：
  - CLI/MCP 工具说明：「改、删、DDL 或无法判定的语句会停止执行并等待人工审批：打开 `/ui/access` 或另开终端执行 `silphium access sessions --status waiting_approval` 找到会话后 `silphium access approve <session_key>`；拒绝或 5 分钟未处理则不执行。」
  - 等待审批时 CLI 先打印一行提示（在发起 HTTP 请求前）：`改删语句需人工审批，最长等待 5 分钟…`，然后阻塞直到返回。
- **CLI 输出**：
  - `silphium tool db list` 表格列：`CI / 名称 / 引擎 / 目标 / 库 / 用户名 / 密钥 / 状态`（`密钥` 显示 `已配置` / `无`；`目标` 是 `host:port`，sqlite 是文件路径；`状态` 是 `就绪` 或 `问题：<原因>`）。
  - `silphium tool db query` 结果：`--json` 原样输出 `ExecResult` JSON；否则用 `text/tabwriter` 渲染 `session.db_result` 的行列（列头 `columns`），随后一行 `N 行（共 M 行）· 耗时 X ms · session <key>`；`affected` 语句打印 `影响 N 行 · session <key>`；失败打印 `error` 与 `kind` 并用非零退出码返回（审批被拒、超时同样非零）。
  - MCP 返回值的 `content[0].text` 是 JSON（`items` / `ExecResult` / 错误体）。
- **MCP 的等待行为**：`db_query` 对写/破坏语句是同步阻塞到批准、拒绝或超时（≤5 分钟）；工具说明与 skill 都提示 agent 不要重复调用、先向用户复述语句与目标。

### 同域路径（硬）

| 路径 | 变化 | 要点 |
|---|---|---|
| `internal/sqlpolicy/` | 新增 | `Analyze(engine, sql string) (Analysis, error)`；`Analysis{Effect, Normalized}`；错误哨兵 `ErrEmpty`/`ErrMultiStatement`/`ErrUnsupportedEngine`/`ErrInvalid` |
| `internal/access/sqlpolicy.go` | 改 | `analyzeSQL` 改为调用 `internal/sqlpolicy`，保留本包内的 `compileSQLPolicyPattern` / `sqlAllowed` / `deniedBySQLPatterns` |
| `internal/access/db.go` | 改 | `normalizeDBEngine` 扩 8 引擎与别名；`dbDefaultPort` 补默认端口；`dbTLSMode(target)` 把 `TLSMode`/旧 `TLS` 映到 mink 的 TLS 字符串；`validateTarget` 认 sqlite 免 `address`、端口 1–65535 |
| `internal/access/minkrun.go` | 新增 | `runMinkQuery(ctx, target, username, password, query, limits)`：装配 `mink.Spec`、DialAddr 本地转发（`GatewayKey` 存在时）、`Open`→`Exec`→`Close`、`Batch`→`DBResult` 映射、错误归一为 `ErrConnectFailed`/`ErrExecFailed` |
| `internal/access/mysql.go`、`internal/access/postgres.go` | 删除 | MySQL/PG 也改走 mink 驱动；既有结果契约（行上限、单格上限、脱敏、`DBResult` 字段）保留 |
| `internal/access/secret.go` | 改 | 账号 `secret_ref` 为空串时跳过解析（空密码账号）；其余不变 |
| `internal/access/store.go` | 改 | `validateTarget`：DB 引擎集合扩到 8；sqlite 要求 `database`（路径）非空而 `address` 可空。`validateAccount`：`db_password`/`db_token` 允许 `username` 为空与 `secret_ref` 为空串 |
| `internal/access/policy.go` | 改 | DB 分支用 `sqlpolicy.Analyze`；分类错误 → deny（原因「SQL 无法识别或包含多条语句」）；其余 grant 判定与 `RequiresApproval` 语义不变 |
| `internal/gateway/db_derived.go` | 新增 | `parseDatabaseCI(ci)`、`ensureDerivedDBTarget(ctx, ciKey)`（upsert target/account、补 link、补 3 条默认 grant）、`listDatabases(ctx, q, status, limit)` |
| `internal/gateway/access_api.go` | 改 | `access.ExecRequest` 增 `CI` 字段；`handleAccessExec` 在 `CI != ""` 时调 `ensureDerivedDBTarget` 再以 `TargetKey=CI` 进 `access.Service.Exec`；新增 `handleAccessDatabases`；新增 `writeDBInputError`（`error` + `kind`） |
| `internal/gateway/server.go` | 改 | 注册 `GET /api/access/databases` |
| `internal/cmdb/seed.go` | 改 | `proposeSeed` 跳过 `labels["cmdb_derived"] == "1"` 的 target（记入 skipped，原因 `derived from cmdb`） |
| `schema/0033_access_db_mink.surql` | 新增 | `access_target.tls_mode`（string，默认 `''`）、`access_target.tls_name`（string，默认 `''`） |
| `schema/0037_cmdb_credential.surql` | 新增（0.17.0） | `cmdb_ci.type` 白名单增加 `credential`（`DEFINE FIELD OVERWRITE ... ASSERT INSIDE [... , 'credential']`，只换定义不动已存行） |
| `schema/0038_cmdb_link_credential.surql` | 新增（0.17.0） | `cmdb_link.single_ref` 改由 `DEFINE FIELD OVERWRITE` 定义：`ref_kind='doc'` 或 `role='credential'` 时为 `NONE`，让共享凭据 link 与属主 `role=access` link 能指向同一个 `access_target`（`cmdb_link_edge` 仍保证每个 CI 对同一 target 只有一条） |
| `internal/dbtool/` | 新增（薄客户端） | `cli.go`（`Run(ctx, args, streams)`：`list`/`query`）、`client.go`（读 `~/.silphium/config.toml` 的 gateway 地址与 token，调 `/api/access/databases` 与 `/api/access/exec`）、`skill.go`（`BuiltinSkillMarkdown`、`BuiltinSkillDir`，同 `internal/repomap/skill.go`） |
| `internal/tool/builtin.go` | 改 | 加 `dbSpec()`（`Name: "db"`，`Run` 转 `internal/dbtool.Run`），并在 `BuiltinSpecs()` 返回 |
| `cmd/silphium/db_mcp.go` | 新增 | `silphium mcp db`：stdio JSON-RPC，工具 `db_list` / `db_query`，调 `/api/access/databases` 与 `/api/access/exec` |
| `cmd/silphium/mcp.go` | 改 | 路由 `case "db": return runDBMCP(args[1:])`；usage 加 `db` |
| `internal/driver/driver.go` | 改 | `SilphiumDBServerKey = "silphium-db"`、`SilphiumDBSkillKey = "silphium-db"` |
| `internal/store/sdlc.go` | 改 | `EnsureBuiltinDBMCPServer(ctx, command)`、`EnsureBuiltinDBSkill(ctx, dir)`（镜像 repo 的两个函数） |
| `cmd/silphium/gateway.go` | 改 | 启动时与 kb/repo 并列注册 `EnsureBuiltinDBMCPServer(ctx, dbMCPCommand())` 与 `EnsureBuiltinDBSkill(ctx, skillDir)` |
| `internal/gateway/chat_agent.go` | 改 | 内置 skill 列表加 `driver.SilphiumDBSkillKey` |
| `internal/orchestrator/engine.go` | 改 | `appendBuiltinDBSkill` 与 KB/Repo 并列调用 |

### 页面与站内导航

本期无页面。审批、会话时间线与录像查看复用既有 `/ui/access`（`web/src/pages/AccessPage.tsx`，已有批准/拒绝/取消/信任对话框），不改导航、不加新路由。

### 接口轮廓

公司 API 标准：老项目沿用旧约定（`/api/*`、`writeAPIJSON` 写回、`{"error": "...", "kind": "..."}` 错误体、`X-Silphium-Token` 与 `X-Silphium-Actor` 头；不套 errno 信封，不新增 message key 表）。

**1. `GET /api/access/databases`（新）**

查询参数：`q`（对 CI key / name / engine 小写子串匹配）、`status`（`active` 缺省｜`all`）、`limit`（缺省 50，最大 200）。

响应 200：

```json
{
  "items": [
    {
      "ci": "db:orders-prod",
      "name": "订单库",
      "status": "active",
      "project": "shop",
      "env": "prod",
      "engine": "postgres",
      "address": "10.0.0.5",
      "port": 5432,
      "database": "orders",
      "username": "app",
      "tls": "verify-full",
      "target": "10.0.0.5:5432",
      "target_key": "db:orders-prod",
      "secret_name": "password",
      "secret_configured": true,
      "ready": true,
      "problem": ""
    }
  ],
  "truncated": false
}
```

- 只读：不写任何记录，不解析密钥值；`secret_configured` 看密钥属主 CI（本 CI，或 `password_secret` 引用的凭据 CI）有没有对应名称的密钥元数据（`password_secret` 指向的名字或 `password`）；引用了外部凭据 CI 时响应多一个 `credential` 字段给出其 key。
- `ready=false` 时 `problem` 给出原因（`unsupported_engine` / `invalid_attr` 的中文说明）；`target` 对 sqlite 是文件路径。
- 排序：按 CI key 升序；`status=active` 只列 active CI。
- 失败：访问或 CMDB 未启用 → 503 `{"error": "..."}`。

**2. `POST /api/access/exec`（扩展现有）**

请求体在现有 `access.ExecRequest` 上新增 `ci` 字段（与 `target` 二选一）：

```json
{ "ci": "db:orders-prod", "query": "select id from orders limit 3", "timeout_sec": 30 }
```

- 同时给 `ci` 与 `target` → 400 `{"error": "...", "kind": "validation"}`。
- 给 `ci` 时 gateway 先做 `ensureDerivedDBTarget(ci)`，成功后以派生 target key（= CI key）调用 `access.Service.Exec`。派生阶段的错误响应形如 `{"error": "…", "kind": "not_found|not_database|retired|unsupported_engine|invalid_attr|target_conflict"}`，HTTP 状态：`not_found` 404、`target_conflict` 409、其余 400。
- 执行阶段的响应与错误完全沿用现有 `/api/access/exec`：成功 200 返回 `access.ExecResult`（含 `session`、`db_result`、`recording` 等）；策略拒绝、审批被拒、超时、密钥不可用、连接/执行失败分别用现有 `kind`（`denied`、`approval_rejected`、`timeout`、`secret_unavailable`、`connect_failed`、`exec_failed`，403/504/424/502 等由 `accessHTTPStatus` 决定），错误体为 `{"error": "...", "kind": "...", "session": {...}}`。
- 写/破坏语句：请求会阻塞在 `access.Service.Exec` 里直到 `/api/access/sessions/{key}/approve|reject|cancel` 被调用或 5 分钟超时；gateway `WriteTimeout=0`，access CLI/MCP 的 HTTP 客户端不设总超时，长等待可用。

**3. 既有接口（不改）**

- `GET /api/access/sessions`、`GET /api/access/sessions/{key}`、`…/events`、`…/recording`、`POST …/approve`、`POST …/reject`、`POST …/cancel`。
- `GET/POST /api/access/targets|accounts|grants|gateways`（派生 target/account/grant 可在这些列表里看到；`access target list --ci` 按 CMDB 绑定过滤）。
- `GET /api/cmdb/cis?type=database`、`/api/cmdb/cis/{key}/context` 不变。

**4. CLI 与 MCP 映射**

| 入口 | 调用 |
|---|---|
| `silphium tool db list …` / MCP `db_list` | `GET /api/access/databases` |
| `silphium tool db query <ci> --sql …` / MCP `db_query` | `POST /api/access/exec`，体 `{ci, query, timeout_sec?}` |
| `silphium access sessions/show/approve/…` | 既有 `/api/access/sessions*` |

错误呈现：CLI 收到 `{"error","kind"}` 时打印 `错误：<error>（<kind>）`，非零退出；MCP 返回 `isError: true` 与同一 JSON 文本。

### 数据模型与约束

**CMDB `database` CI attrs 词汇表**（全部为字符串标量，未知 attr 忽略）：

| attr | 必需 | 约束与说明 |
|---|---|---|
| `engine` | 是 | 8 引擎之一或别名，规范化后必须是 `mysql`/`postgres`/`clickhouse`/`mssql`/`sqlite`/`surrealdb`/`trino`/`redis`（别名：`mariadb`→mysql、`postgresql`/`pg`→postgres、`sqlserver`→mssql、`sqlite3`→sqlite）；否则 `unsupported_engine` |
| `address` | 非 sqlite 必需 | 主机名或 IP；sqlite 不用 |
| `port` | 否 | 1–65535 的整数文本或数值（`5432` 或 `"5432"` 都认）；缺省或 0 按引擎默认：mysql 3306 / postgres 5432 / clickhouse 9000 / mssql 1433 / redis 6379 / surrealdb 8000 / trino 8080；越界或非数字 → `invalid_attr` |
| `database` | sqlite 必需，其余可选 | 库名；sqlite 是文件路径；surrealdb 是 `ns/db`；trino 是 `catalog/schema`；redis 是 DB 编号（`0`–`15`） |
| `username` | 否 | 为空则不传用户名（redis/sqlite 正常；mssql/trino 由驱动报连接错误）；引用了 `credential` CI 且本 attr 为空时继承凭据 CI 的 `username` |
| `tls` | 否 | `disable`（缺省）｜`skip-verify`｜`preferred`｜`verify-full`；其它值 → `invalid_attr`；映射到 `access_target.tls_mode` |
| `tls_name` | 否 | TLS 校验用的服务器名；空 = `address`；映射到 `access_target.tls_name` |
| `password_secret` | 否 | 必须是 `cmdb://<ci-key>/<name>`（`name` 匹配 `^[a-z][a-z0-9_]{0,31}$`）；`ci-key` 是本 CI 或一个 active 的 `credential` CI；其余 CI（不存在/非 credential/已退役）→ `invalid_attr`；省略时用本 CI 名为 `password` 的密钥（若存在） |
| `gateway_key` | 否 | 透传 `access_target.gateway_key`（复用 access 既有 SSH 网关跳板） |

**CMDB `credential` CI attrs 词汇表**（共享账号，被 `database` CI 引用；凭据本身仍封在它的 `cmdb_secret` 里，attrs 不放密码）：

| attr | 必需 | 约束与说明 |
|---|---|---|
| `username` | 否 | 共用用户名；引用它的 `database` CI 未写 `username` 时继承 |
| `host_pattern` | 否 | 适用地址的 glob（如 `db-*.haochang.tv`，大小写不敏感，只允许 `*`/`?` 通配，不含空白与 `/`）；设置后引用它的 `database` CI 的 `address` 必须匹配，否则 `invalid_attr` 且不派生；模式本身非法 → `invalid_attr` |

凭据 CI 的密码用 `silphium cmdb secret set <credential-ci> <name>` 写入（通常名 `password`），`database` CI 用 `password_secret=cmdb://<credential-ci>/<name>` 引用；多个 `database` CI 引用同一个名字即共用同一份密钥。

**派生记录（全部由 gateway 的 `ensureDerivedDBTarget` 写入）**：

| 记录 | key | 字段 |
|---|---|---|
| `access_target` | `= CI key`（如 `db:orders-prod`） | `kind=db`、`engine`（规范化）、`address`、`port`、`database`、`tls`（`tls_mode==verify-full` 时 true 兼容旧字段）、`tls_mode`、`tls_name`、`gateway_key`、`name=CI.name`、`project`/`env`=CI 的、`labels=CI.labels 加 {"cmdb_derived":"1"}`、`enabled=true`；`created_by`/`updated_by`=`cmdb-sync` |
| `access_account` | `<ci-key>:default` | `target_key=CI key`、`auth_type=db_password`、`username=attr username`（可空；引用 `credential` CI 时可为继承的共用用户名）、`secret_ref=cmdb://<ci-key>/<name>` 或 `cmdb://<credential-ci>/<name>` 或空串、`is_default=true`、`enabled=true` |
| `access_grant` | `<ci-key>:read` | `effect=read`、`query_allow=["(?s).*"]`、`require_approval=false` |
| `access_grant` | `<ci-key>:write` | `effect=write`、`query_allow=["(?s).*"]`、`require_approval=true` |
| `access_grant` | `<ci-key>:destructive` | `effect=destructive`、`query_allow=["(?s).*"]`、`require_approval=true` |
| `cmdb_link` | CI → `ref_kind=access_target`、`ref_key=CI key` | `role=access`；`cmdb://` 密钥解析的前提（`ResolveSecretForTarget` 校验 link） |
| `cmdb_link` | 被引用的 `credential` CI → `ref_kind=access_target`、`ref_key=CI key` | `role=credential`；仅在 `password_secret` 指向别的 CI 时补建（已存在跳过），让 `ResolveSecretForTarget` 放行共享凭据并把 `secret_used` 审计关联到凭据 CI 与 target |

**约束**：

- `access_target.key` 全局唯一；派生 key 与 CI key 相同。若同 key 已有非派生 target（无 `cmdb_derived=1`）→ `target_conflict`。
- 派生只 upsert target/account 并由每次执行前刷新；grant 只在 key 不存在时补（操作者改过的 `query_deny`、`require_approval` 不被覆盖）。
- 引擎集合与别名只在 `internal/access` 的 `normalizeDBEngine` 一处定义；默认端口只在 `dbDefaultPort` 一处定义。
- schema 迁移：`schema/0033_access_db_mink.surql` 只加两列（`tls_mode`、`tls_name`），`DEFINE FIELD IF NOT EXISTS ... TYPE string DEFAULT '' MIGRATE EXISTING ROWS ...` 幂等（`access_target` 是 SCHEMAFULL 且升级后的库已有行，SurrealDB 4.0 要求非 option 新字段带 `MIGRATE EXISTING ROWS` 回填空串），启动时由 `store.ApplySchema` 应用。
- 结果上限沿用 `internal/access/db.go`：`dbMaxRows=1000`、`dbMaxCellBytes=64KiB`、`dbMaxQueryBytes=1MiB`（请求体里的 `query` 长度）；`Opts.Preview=limits.MaxRows`。
- `target_key` / `account_key` / `grant` key 只含小写、数字、`:`、`.`、`-`、`_`，长度由 CI key 的 64 字符上限加后缀决定。
- 不新增表；不写 `db_query_log`；审计字段都在 `access_session.effect`、`access_event` 的 `query.executed` payload（`engine/database/query(已脱敏)/effect/exit_code/row_count/affected_rows/truncated/duration_ms`）与 `access_recording`（脱敏结果的 JSON）。

### 身份与协作（无账号时也要写）

- silphium gateway 是本机单用户服务，没有多账号体系；调用方身份是 gateway token 对应的本机用户 + `X-Silphium-Actor`（CLI 缺省 `silphium-db-cli`，MCP 缺省 `silphium-db-mcp`，access 原生入口沿用各自 actor）。
- 审批动作的 actor 来自批准时调用的 CLI（`cli`）或 `/ui/access`（页面会话）；`access_event` 记 `approval.approved`/`approval.rejected` 与 actor。
- agent 不能自批：`silphium mcp access` 与 `silphium mcp db` 都不提供 approve/reject 工具；批准入口只在 `/ui/access` 与 `silphium access approve`。
- 协作边界：谁拿到 gateway token 谁就能调用 CLI/MCP；生产库的「谁能改」靠人在审批时把关（R5/R6），以及 grant 的 `query_deny` 收紧。

### 时间与「按日」

- 所有时间戳用 UTC（RFC3339），沿用 access session/event 的写入方式；没有按日聚合、没有日报口径。
- 审批等待上限是相对时长（`ApprovalWait`，缺省 5 分钟），不是按自然日。
- 查询超时：`timeout_sec` 沿用 access 的 `ExecRequest.TimeoutSec`（缺省与上限由 `sessionCap` 决定，见 `access.Service` 既有校验：0 用缺省，超上限报 `validation`）。

### 失败态与边界

| 阶段 | 条件 | 响应 / `kind` | 是否写会话 |
|---|---|---|---|
| 派生 | CI 不存在 | 404 `not_found` | 否 |
| 派生 | CI `type != database` | 400 `not_database` | 否 |
| 派生 | CI `status != active` | 400 `retired` | 否 |
| 派生 | 引擎不在 8 个里 | 400 `unsupported_engine` | 否 |
| 派生 | 缺 `address`/`database`（按引擎）、端口非法、`tls` 非法、`password_secret` 格式非法、引用的 `credential` CI 不存在/非 credential/已退役、地址不匹配其 `host_pattern` | 400 `invalid_attr`（message 点名 attr / 地址） | 否 |
| 派生 | 同 key 已有非派生 target | 409 `target_conflict` | 否 |
| 请求 | `ci` 与 `target` 同时给 / 空语句 / 超 1 MiB | 400 `validation` | 否 |
| 分类 | 多语句、无法解析 | 403 `denied`（原因「SQL 无法识别或包含多条语句」） | 是（`denied`） |
| 策略 | 没有匹配 grant、`query_deny` 命中、effect 不足 | 403 `denied` | 是（`denied`） |
| 审批 | 被拒绝 | 403 `approval_rejected` | 是（`closed`，事件记 rejected） |
| 审批 | 5 分钟无处理 | 504 `timeout`（「审批等待超时」） | 是（`cancelled`） |
| 审批 | 调用方断开或 gateway 关闭 | `session_closed` | 是（`cancelled`） |
| 密钥 | `cmdb://` 引用的密钥不存在/无法解密/link 缺失 | 424 `secret_unavailable` | 是（`failed`） |
| 连接 | 连不上、认证失败、TLS 握手失败 | 502 `connect_failed` | 是（`failed`） |
| 执行 | 语句在服务端报错 | 200 `ExecResult` 里 `db_result` 带错误或 502 `exec_failed`（沿用 access 现有行为：语句错误进 session 事件与 error） | 是（`failed`） |
| 列表 | access 或 CMDB 服务未启用 | 503 `{"error": "访问代理服务未启用"}` 等 | 否 |

边界：

- 空密码账号（`secret_ref == ""`）只在 DB 目标生效；不尝试解析，直接以空密码调 mink。
- `surrealdb`/`redis` 是 mink 的 `QueryOnly` 驱动：任何语句都走查询路径，读/写判定由 `sqlpolicy` 按 `surrealdb` 关键字与 Redis 命令白/黑名单给出；判不出按 `destructive`。
- mink 自己的 SSH 跳板（`Spec.SSH`）不用；跳板只走 access 既有 `gateway_key`，mink 通过 `DialAddr` 指向本地转发 listener，`Host` 保持 CI 的 `address`，保证 TLS 校验用真实主机名。
- 不重试、不重放：`mink.Exec` 一次 `Stmt` 执行一次；连接失败或语句失败直接返回。

### 运行与部署路径

- **本地启动**：沿用仓库既有流程——`make update-local`（构建前端 + 安装 `~/.local/bin/silphium` + 重启 gateway），检查 `curl -s http://127.0.0.1:20188/health`；不需要新进程或新端口。gateway 启动时 `store.ApplySchema` 自动应用 `schema/0033_access_db_mink.surql`、`schema/0037_cmdb_credential.surql` 与 `schema/0038_cmdb_link_credential.surql`。
- **测试入口**：`go test ./internal/sqlpolicy/... ./internal/access/... ./internal/gateway/... ./internal/dbtool/... ./cmd/silphium/...`；集成测试沿用 access 既有 `service_integration_db_test.go` 的做法（sqlite 用 `:memory:`，MySQL/PG 需要真实服务时由环境开关控制）。
- **远程/部署**：仓库发布流程不变（`scripts/build-release.sh` 与 `.github/workflows/release.yml` 用 `CGO_ENABLED=0` 交叉编译；M0 已实测六平台可编译）。无新环境变量、无新端口、无新守护进程。
- **首次可用路径**：在 CMDB 登记一个 `database` CI（例如 `silphium cmdb ci add --type database --key db:orders-prod --name 订单库 --attr engine=postgres --attr address=10.0.0.5 --attr port=5432 --attr database=orders --attr username=app`），再存密钥（`silphium cmdb secret set db:orders-prod password --kind password`，交互式输入，值不走参数），然后 `silphium tool db list` 应显示就绪，`silphium tool db query db:orders-prod --sql "select 1"` 直通。
- **agent 接入**：gateway 启动后自动注册 `mcp_server` 行（key `silphium-db`，命令 `silphium mcp db`）与同名 skill；chat / SDLC agent 无需手工配置。

### 部署配置说明

- **CMDB 侧配置**：一个 `database` CI 的 attrs（见数据模型表）+ 同 CI 的 `cmdb_secret`（名 `password`，或由 `password_secret` 指向的名字）；多台库共用同一套账号密码时，建一个 `credential` CI（attrs `username` / `host_pattern`），用 `silphium cmdb secret set <credential-ci> password` 写一次密码，各 `database` CI 写 `password_secret=cmdb://<credential-ci>/password`。密钥值只经 CLI 交互式输入或 stdin 写入，不从命令行参数、提示词、MCP 传入（沿用 0.10.0 规则）。
- **gateway 配置**：不需要新配置项。`~/.silphium/config.toml` 现有 gateway 地址与 token 被 `silphium tool db` / `silphium mcp db` 读取（同 `silphium access`）。
- **迁移**：启动时自动执行 0033、0037 与 0038；旧 access target 的 `tls=true` 在 mink 路径等价 `verify-full`，`tls=false` 等价 `disable`，无需手工迁移；已有 7 种 CI 类型的数据不受 0037 影响，`credential` 是新可选类型。
- **跨方配置**：无（不引入第三方服务或新凭据来源）。

### 验收对齐与优先级

| 编号 | 档位 | 验收点 | 落点 |
|---|---|---|---|
| A1 | 必须 | 只读直通 | `/api/access/exec` + `ci` → `ensureDerivedDBTarget` → `access.Exec`；`sqlpolicy` 判 read；读 grant |
| A2 | 必须 | 写语句审批后执行 | 写 grant `require_approval=true` → `waiting_approval`；`/ui/access` 或 `silphium access approve` |
| A3 | 必须 | 破坏语句拒绝不执行 | destructive grant；`approval_rejected` |
| A4 | 应该 | 审批超时 | `ApprovalWait` 5 分钟 → `timeout`，会话 `cancelled` |
| A5 | 必须 | 密码来自 CMDB 密钥 | 派生 account `secret_ref=cmdb://<ci>/<name>`；`ResolveSecretForTarget` 校验 link |
| A6 | 应该 | 显式引用失败不回退 | `resolveCMDB` 报 `secret_unavailable`；不做空密码回退 |
| A7 | 必须 | CI 不存在/类型错/退役 | `parseDatabaseCI` 与 `ensureDerivedDBTarget` 的 `not_found`/`not_database`/`retired` |
| A8 | 必须 | 引擎或 attrs 不合法 | `parseDatabaseCI` 的 `unsupported_engine`/`invalid_attr` |
| A9 | 必须 | 多语句/解析失败 | `sqlpolicy` 错误 → `Check` deny |
| A10 | 应该 | 判不出按 destructive | `sqlpolicy.Analyze` 未知语句规则 |
| A11 | 应该 | 8 引擎装配与 sqlite 端到端 | `internal/access/minkrun.go` 单测 + sqlite 集成测试 |
| A12 | 必须 | CI 改动即时生效、grant 不被覆盖 | 每次 exec 前 upsert target/account；grant 只补缺 |
| A13 | 必须 | 列表 | `GET /api/access/databases` + `silphium tool db list` + `db_list` |
| A14 | 必须 | 审计与录像复用 | `access_session`/`access_event`/`access_recording`；`/ui/access` |
| A15 | 应该 | 非派生 target 冲突 | `labels.cmdb_derived` 检查 → `target_conflict` |
| A16 | 应该 | 内置注册与 skill | `EnsureBuiltinDBMCPServer`/`EnsureBuiltinDBSkill` + chat/SDLC skill 并列 |
| A17 | 必须 | 六平台编译 | M0 已实测通过；发布前再跑 `make release-build` |
| A18 | 必须 | 共享凭据 CI | `resolveCredentialSpec`（凭据 CI 校验 / `host_pattern` / 用户名继承）+ `ensureCredentialLink`；`TestSharedCredentialCI` |

### 设计对说明交叉验证

- 产品说明的「8 引擎」↔ `normalizeDBEngine` + mink 8 驱动；「CMDB 为源派生 target」↔ `ensureDerivedDBTarget`；「读直通、写与破坏人工审批」↔ 三条默认 grant + `Check` 的 `RequiresApproval`；「不建 `db_query_log`」↔ 复用 `access_session`/`access_event`/`access_recording`；「薄壳」↔ `internal/dbtool` 只做 HTTP 客户端与渲染。
- 行为规则逐条落点：R1→派生校验；R2→`parseDatabaseCI`；R3→派生 account `secret_ref`（含 `resolveCredentialSpec` 的共享凭据 CI 校验与用户名继承）；R4→每次 exec 前 ensure；R5/R6→`internal/access` 策略与审批；R7→`DBResult` 上限与录像；R8→`cmdb_derived` 冲突检查；R9→`cmdb seed` 跳过；R10→派生记录不删；R11→工具参数只有 CI 与语句。
- 旧草案中被替换的条目：`internal/dbtool` 服务端与 `/api/db/*`、`confirm_token`、`db_query_log`、`ResolveSecretForFeature("db_tool")` 全部删除；`silphium tool db` / `silphium mcp db` / 内置注册保留为薄壳。

### 技术不做

- 不做独立 `internal/dbtool` 服务、`/api/db/*`、`db_query_log`、`confirm_token`、确认令牌存储。
- 不做 `mink.SSH` 跳板接入（跳板只走 access 既有 `gateway_key`）；不做 SSH host key 新模型。
- 不做查询结果导出、分页游标、参数化查询、批语句、连接池、查询缓存。
- 不做 `/ui/access` 改版或新的 Web 页面；不做按 CI 的 `query_deny` 配置界面（用 CLI `silphium access grant` 改派生 grant）。
- 不做 CI 退役后派生记录的自动清理；不做 `cmdb seed` 反向覆盖派生记录。
- 不改 `internal/cmdb` 的 import 约束（不得 import access/ops/kb）；派生逻辑只在 gateway。

### 详细设计

#### 1. 派生流程（`internal/gateway/db_derived.go`）

1. `cmdb.Service.GetCI(ctx, ciKey)`：`ErrNotFound` → 404 `not_found`。校验 `ci.Type == "database"`（否则 400 `not_database`）、`ci.Status == "active"`（否则 400 `retired`）。
2. `parseDatabaseCI(ci)`：读 `ci.Attrs`，规范化引擎、端口（缺省表）、tls、tls_name、gateway_key、password_secret（拆成 `SecretCIKey`/`SecretName`，`ci-key` 允许是本 CI 或别的 CI）；校验（R2）；输出 `derivedSpec{Engine, Address, Port, Database, Username, TLSMode, TLSName, GatewayKey, SecretCIKey, SecretName}`。
2a. `resolveCredentialSpec(ctx, ci, spec)`：`SecretCIKey` 指向别的 CI 时，`GetCI` 该凭据 CI——必须 `type=credential` 且 active，有 `host_pattern` 时地址必须匹配，本 CI `username` 为空时继承凭据 CI 的 `username`；设 `SecretRef=cmdb://<credential-ci>/<name>`。错误 → 400 `invalid_attr`。
3. 冲突检查：`access.Service.Targets(ctx)` 找不到同 key，或找到但 `Labels["cmdb_derived"] == "1"`；否则 409 `target_conflict`。
4. `access.Service.PutTarget(ctx, Target{Key: ciKey, Kind: "db", ...}, "cmdb-sync")`——upsert。`TLS` 兼容字段 = `TLSMode == "verify-full"`。
5. 账号：`access.Service.PutAccount(ctx, Account{Key: ciKey + ":default", TargetKey: ciKey, AuthType: "db_password", Username: spec.Username, SecretRef: spec.SecretRef, Default: true, Enabled: true}, "cmdb-sync")`。
   - `spec.SecretRef`：`password_secret` attr 给出 → `cmdb://<secret-owner>/<name>`（owner 是本 CI 或引用的凭据 CI，见步骤 2a）；否则 `cmdb.ListSecrets(ctx, ciKey)` 有名为 `password` 的密钥 → `cmdb://<ciKey>/password`；否则 `""`（空密码账号）。
6. grants：`access.Service.Grants(ctx, ciKey)` 里按 key 补缺 `read`/`write`/`destructive`（`PutGrant`），已有的不动。
7. link：`cmdb.LinkedTargetKeys(ctx, ciKey)` 不含 `ciKey` → `cmdb.AddLink(ctx, "cmdb-sync", LinkInput{CIKey: ciKey, RefKind: "access_target", RefKey: ciKey, Role: "access"})`（已存在则跳过，不报错）；`SecretCIKey` 指向外部凭据 CI 时，`ensureCredentialLink` 对凭据 CI 补 `LinkInput{CIKey: <credential-ci>, RefKind: "access_target", RefKey: ciKey, Role: "credential"}`（已存在跳过）——`ResolveSecretForTarget` 因此放行，`secret_used` 事件同时带凭据 CI 与 target。
8. 全部成功才调 `access.Service.Exec`；任何一步失败都不连接数据库。

> `access.Service.Grants` 是既有方法（`internal/access/service.go:182`）；`cmdb.Service.AddLink` / `LinkedTargetKeys` 也是既有方法（`internal/cmdb/service.go:395/479`）。

#### 2. mink 执行器（`internal/access/minkrun.go`）

```go
type minkRun struct {
    spec mink.Spec
    preview int
}
```

- 装配 `mink.Spec`：`Driver=target.Engine`；`Host=target.Address`；`Port=target.Port`；`Username=account.Username`；`Password=dbPassword`；`Database=target.Database`；`TLS=dbTLSMode(target)`；`TLSName=target.TLSName`；`Path=target.Database`（sqlite）；`Props` 暂空。
- 跳板：`target.GatewayKey != ""` 时起 `net.Listen("tcp", "127.0.0.1:0")`，每个连接用现有 `dialDBThroughGateway(...)` 拨到真实目标地址并 `io.Copy` 双向转发；`Spec.DialAddr = listener.Addr().String()`，`Host` 仍是真实 `address`（TLS ServerName 正确）。退出时关 listener 与转发连接。
- 执行：`mink.Open(ctx, spec)`（`ErrConnectFailed` 包装；错误文案先过 `redactor.Redact`，不带密码）→ `Conn.Exec(ctx, []mink.Stmt{{SQL: query}}, mink.Opts{Preview: limits.MaxRows})` → `Conn.Close()`。
- 结果映射 `Batch.Results[0] → DBResult`：
  - `Columns` = `Cols[i][0]` 名字；`Rows` = `Rows`（mink 已把数值规整为字符串，二进制为 Base64 文本）；
  - `Outcome=="rows"`：`RowCount = Count`（命中总数）、`Truncated = Count > len(Rows)`、`AffectedRows=0`；`Outcome=="affected"`：`AffectedRows = Count`、`RowCount=0`、`CommandTag="OK"`（与旧 MySQL 路径一致）；
  - `Outcome=="failed"`：`Result.Error` 的 `Message` → `ErrExecFailed`（脱敏后返回）；
  - `Engine = target.Engine`；结果再做 `redactDBResult`、单元格与字节上限检查（沿用 `dbResultJSON` 的截断逻辑）。
- 删除 `mysql.go`/`postgres.go` 后，`openDBSession`/`dbSession` 接口删除；`dialDBThroughGateway` 保留（被 `minkrun.go` 复用）。

#### 3. `internal/sqlpolicy`

```go
package sqlpolicy

type Analysis struct {
    Effect     string // read | write | destructive
    Normalized string
}

var (
    ErrEmpty              = errors.New("空语句")
    ErrMultiStatement     = errors.New("包含多条语句")
    ErrUnsupportedEngine  = errors.New("不支持的数据库引擎")
    ErrInvalid            = errors.New("无法解析语句")
)

func Analyze(engine, sql string) (Analysis, error)
```

- 引擎类：`sql`（mysql、postgres、clickhouse、mssql、sqlite、trino）沿用现有词法分析（去注释、分号判多语句、规范化），关键词表按方言补：读 `select/show/describe/desc/explain/values/table/help/use/with/prql`（含 `WITH ... SELECT` 归 read）；写 `insert/update/upsert/replace/create/alter/rename/truncate?`（truncate 归 destructive）/`grant/revoke/merge/copy/load/set/begin/commit/rollback/start/call/exec/execute/prepare/deallocate`；破坏 `delete/drop/truncate/alter?`（alter 归 write）等（实现时按现有表逐项过一遍，单测锁定）。
- `surrealdb`：读 `select/info/return/live/show`；写 `insert/update/upsert/create/relate/let/use/begin/commit/cancel/define/rebuild?`（rebuild 归 destructive）；破坏 `delete/remove/kill`；其余 → destructive。
- `redis`：单条命令（按空白切词；含换行或多余 `;` 判多语句拒绝）；读命令白名单（`get/mget/strlen/exists/type/ttl/pttl/keys/scan/hget/hmget/hgetall/hkeys/hvals/hlen/hexists/lrange/llen/smembers/scard/sismember/zrange/zcard/zscore/dbsize/info/ping/echo/time/randomkey/dump/xrange/xlen/xinfo/object/memory bitcount/getrange/sinter/sunion/sdiff` 等）；破坏黑名单（`del/unlink/flushall/flushdb/config/shutdown/script/eval/evalsha/fcall/swapdb/migrate/restore/debug/acl/client/monitor` 等，`config get` 可以单独归 read）；其余 → write。
- 规则总则：白名单读 → read；明确的写 → write；**其余（含未知关键字/未知命令）→ destructive**（fail-closed，走审批）；空语句/多语句/明显语法坏 → error（`Check` 直接 deny）。
- `internal/access/policy.go` 的 `Check` DB 分支：`Analyze` 报错 → `Decision{Allow:false, Reason:"SQL 无法识别或包含多条语句"}`；`modeMinimumEffectFor` 同步改用 `Analyze`。

#### 4. 策略与审批（复用，不新写）

- 默认三 grant 的匹配：`checkDBPolicy` 选取 effect 等级最低且通过的 grant：读请求命中 `read`；写请求命中 `write`（`require_approval=true`）；破坏请求命中 `destructive`。`Decision.RequiresApproval = effect == destructive || best.RequireApproval` 的语义保证读不会因为写 grant 被拖进审批。
- 操作者收紧：`silphium access grant add --target db:orders-prod --key … --effect read --query-deny '^delete'` 之类的新增 grant 参与竞争；要改派生 grant 的 `query_deny` 可 `silphium access grant …`（需要时补一个更新入口或先删除再建；实现时确认 `PutGrant` 是 upsert）。
- 审批会话：`access.Service.Exec` 在 `decision.RequiresApproval` 时写 `waiting_approval` 并阻塞在 `approvalWait`；批准入口 `POST /api/access/sessions/{key}/approve`（`/ui/access` 与 `silphium access approve` 都调它）；拒绝 `…/reject`；取消 `…/cancel`。
- 客户端提示：`silphium tool db query` 在发请求前对「非只读」不做预判（分类在服务端），统一打印一行「若语句需要审批，将在 /ui/access 等待批准（最长 5 分钟）」。

#### 5. 列表（`GET /api/access/databases`）

- `cmdb.Service.Search(ctx, cmdb.Filter{Type: "database", Status: status, Limit: limit})` 得 `[]cmdb.CISummary` 与 `truncated`（`CISummary` 不带 attrs）→ 对每条 CI 调 `cmdb.Service.GetCI` 拿 attrs 后 `parseDatabaseCI` + `resolveCredentialSpec` 得 `engine/target/username/credential/problem`；`cmdb.Service.ListSecrets(ctx, secretOwner)`（`SecretCIKey` 或本 CI）查 `secret_name` 是否存在 → `secret_configured`；`target_key = ci.Key`；`ready = problem == ""`。`limit` 上限 200，N+1 次 `GetCI` 在这个规模内可接受。
- `q` 在 gateway 侧对 key/name/engine 做小写子串过滤（CMDB 的 `q` 搜索范围不同，避免语义混淆）；`limit` 缺省 50、最大 200；超过截断时 `truncated=true`。
- 不写记录、不调用 `ensureDerivedDBTarget`（列表只读）；`ready` 只反映 attrs 合法性。

#### 6. 薄壳 CLI（`internal/dbtool` + `internal/tool/builtin.go`）

- `internal/dbtool.Run(ctx, args, streams)`：`list` / `query` 两个子命令与帮助；读 `~/.silphium/config.toml` 的 gateway base URL 与 token（与 `cmd/silphium/access.go` 的 `newAccessGatewayClientForConfig` 同一来源；`internal/dbtool` 自备小 HTTP 客户端，头带 `X-Silphium-Token`、`X-Silphium-Actor: silphium-db-cli`、可选 `X-Silphium-Trace` 透传环境）。
- `list`：`GET /api/access/databases?q=&status=&limit=` → 表格（列见「使用端与排版」）或 `--json` 原样输出。
- `query <ci-key> --sql <SQL> [--timeout-sec N] [--json]`：参数校验（ci 必填、sql 必填且 ≤1 MiB、timeout 1–3600）；`POST /api/access/exec` `{ci, query, timeout_sec?}`；成功渲染 `session.db_result` 或 `--json`；`{"error","kind"}` 打印错误并非零退出；HTTP 客户端不设总超时（长审批）。
- `internal/tool/builtin.go`：`dbSpec()` 返回 `Spec{Name:"db", Summary:"数据库工具：按 CMDB database CI 查询（改删需人工审批）", Run: …}`；`BuiltinSpecs()` 返回 `ocrSpec()`、`dbSpec()`；`silphium tool list` 自动可见。

#### 7. MCP `silphium mcp db`（`cmd/silphium/db_mcp.go`）

- 复制 `cmd/silphium/cmdb_mcp.go` 的 stdio JSON-RPC 骨架（`initialize` / `tools/list` / `tools/call`、`opsMCPTool`、`opsMCPResponse`）；server 名 `silphium-db`；gateway 客户端用 `newAccessGatewayClientForConfig(accessTraceFromEnv(), base, cfg.Gateway.Token)`（与 `access_mcp.go` 一致，gateway 未起时报错提示）。
- 工具：
  - `db_list`：参数 `q`（string 可选）、`status`（`active|all` 可选）、`limit`（integer 可选）；调 `GET /api/access/databases`；说明：列出 CMDB `database` CI 与就绪状态，不含凭据；优先用 `cmdb_search`/`cmdb_context` 找 CI。
  - `db_query`：参数 `ci`（string 必填，CI key）、`sql`（string 必填，一条语句）、`timeout_sec`（integer 可选 1–3600）；调 `POST /api/access/exec {ci, query: sql, timeout_sec}`；说明里写清：只读直接执行；写、删、DDL 或无法判定的语句会等待人工审批（最长 5 分钟，批准在 `/ui/access` 或 `silphium access approve <session_key>`），期间不要重复调用，并先向用户复述语句与目标。
- `cmd/silphium/mcp.go`：`case "db": return runDBMCP(args[1:])`；usage 行 `silphium mcp <kb|ops|access|cmdb|repo|db>`。

#### 8. 内置注册与 skill

- `internal/driver/driver.go`：加 `SilphiumDBServerKey = "silphium-db"`、`SilphiumDBSkillKey = "silphium-db"`（注释同 KB/Repo 两对）。
- `internal/store/sdlc.go`：`EnsureBuiltinDBMCPServer(ctx, command)`（key `silphium-db`、名称 `Silphium DB`、stdio、`command mcp db`）与 `EnsureBuiltinDBSkill(ctx, dir)`（`skill` 表 upsert，key `silphium-db`），镜像 `EnsureBuiltinRepoMCPServer` / `EnsureBuiltinRepoSkill`。
- `internal/dbtool/skill.go`：`BuiltinSkillMarkdown`（说明先 `cmdb_search`/`cmdb_context` 找 database CI → `db_list` 确认就绪 → `db_query`；写/破坏等审批；不要把密码写进 SQL）；`BuiltinSkillDir(baseDir)` 同 `internal/repomap/skill.go:37`（`filepath.Join(baseDir, driver.SilphiumDBSkillKey)`）。
- `cmd/silphium/gateway.go`：在 `attachUsageStore` 成功分支里与 KB/Repo 的 `EnsureBuiltin*` 并列调用（`dbMCPCommand()` 同 `kbMCPCommand()` 取可执行文件路径，参数 `mcp db`）；`EnsureBuiltinDBMCPServer` 失败不阻塞启动，只记日志（同 KB/Repo 的处理）。
- `internal/gateway/chat_agent.go`：`chatAgentTools` 的内置 skill 列表加 `driver.SilphiumDBSkillKey`（MCP server 行已是 enabled 后全量挂载，无需特判）。
- `internal/orchestrator/engine.go`：加 `appendBuiltinDBSkill` 并在 `appendBuiltinRepoSkill` 之后调用。
- `qodercn.go:255` 只特判 `SilphiumKBServerKey`，DB MCP 不需要新增特判（它和 access MCP 一样从 config 拿 gateway token）。

#### 9. 兼容与清理

- 旧 access DB target（mysql/postgres，`tls=true/false`）继续可用：`tls=true` → mink `verify-full`；`tls=false` → `disable`。
- 现有 `silphium access exec` / `access_exec` MCP / `/api/access/exec`（不带 `ci`）行为不变；`/api/access/exec` 新增 `ci` 字段向后兼容。
- `internal/access/mysql_test.go`、`postgres_test.go` 随手写协议删除；`service_integration_db_test.go` 改为经 mink 的 sqlite 端到端（`:memory:`）或假 runner。
- 旧草案文件（`00-research.md`、`01-product-design.md`、`02-technical-design.md`）由本文件与 `db-tool.feature.md` 取代。

#### 10. 测试计划

- `internal/sqlpolicy/*_test.go`：8 引擎的 read/write/destructive 样例、多语句拒绝、未知语句 → destructive、空语句。
- `internal/access/minkrun_test.go`：各引擎 `mink.Spec` 装配表（端口缺省、TLS 映射、sqlite Path、surrealdb/trino database 形态）、`Batch→DBResult` 映射（rows/affected/failed、Truncated）、sqlite `:memory:` 真跑 select/insert/update/delete。
- `internal/access` 既有 policy/sqlpolicy 测试更新到新包；`service_integration_db_test.go` 改 sqlite。
- `internal/gateway/db_derived_test.go`：`parseDatabaseCI` 全分支（缺 attr、非法端口、别名、tls 非法、password_secret 格式）、`ensureDerivedDBTarget`（新派生、二次幂等、CI 改 attrs 后 target 更新、grant 被改后不覆盖、冲突 key、link 补建）、`TestSharedCredentialCI`（共享凭据 CI 派生/继承用户名/`host_pattern` 校验/凭据 link 幂等/列表）、`/api/access/databases` 响应、`/api/access/exec` 带 `ci` 与 `target` 互斥。
- `internal/cmdb/seed_test.go`：派生 target 被跳过。
- `internal/store/sdlc_test.go`：`EnsureBuiltinDBMCPServer` / `EnsureBuiltinDBSkill` 幂等。
- `cmd/silphium/db_mcp_test.go`（或 `internal/dbtool`）：`db_list`/`db_query` 对假 gateway 的请求形状与错误映射；MCP 工具定义。
- 端到端验收：`docs/db-tool/acceptance.md`（sqlite 文件库 + 临时 `database` CI 走 A1–A16；MySQL/PG/ClickHouse 等真实库由操作者提供 CI 后补测）。

#### 11. 实现顺序

| 步 | 内容 | 完成标志 |
|---|---|---|
| M0 | 调研与实测（本节 + 「调研与实测」） | 六平台可编、体积与依赖记录在案 |
| M1 | `internal/sqlpolicy` 抽包 + 8 引擎方言 + 单测；`internal/access` 改用它 | `go test ./internal/sqlpolicy ./internal/access -run SQL` 通过 |
| M2 | `internal/access` 扩引擎与 `tls_mode`/`tls_name`、`minkrun.go`、删 mysql.go/postgres.go、空密码账号、schema 0033 | sqlite 集成测试通过；既有 access 测试全绿 |
| M3 | gateway `db_derived.go`、`/api/access/databases`、`/api/access/exec` 的 `ci`、`cmdb seed` 跳过 | gateway 测试通过；`curl` 手测 A1/A2/A7 |
| M4 | `internal/dbtool` 薄客户端 + `internal/tool/builtin.go` 的 `db` | `silphium tool db list/query` 可用 |
| M5 | `cmd/silphium/db_mcp.go` + `driver`/`store`/`gateway.go`/chat/SDLC 的内置注册与 skill | 启动后 `mcp_server` 有 `silphium-db`；`silphium mcp db` 工具列表正确 |
| M6 | README 中英、CHANGELOG、验收文档、`make check` | 门禁全过，验收记录写入 `docs/db-tool/acceptance.md` |

#### 12. 风险

| 编号 | 风险 | 缓解 |
|---|---|---|
| H1 | **二进制变大**：实测每平台 +16.1～17.4 MiB（+64～75%） | 已记录实测；是否接受由用户定；若要裁，按单驱动边际（clickhouse/pg/sqlite/redis 各 2.8–3.7 MiB）按需去掉驱动 |
| H2 | **替换手写 MySQL/PG 的回归**：访问现有 mysql_test/postgres_test 绑着手写协议细节 | 结果契约（`DBResult` 字段、行/格上限、脱敏、错误 kind）用新测试锁住；mink 的输出契约（数值字符串、Base64 二进制）写进验收 |
| H3 | **方言漏判** | `internal/sqlpolicy` 白名单读 + 明确写 + 其余 destructive；解析失败 deny；每个引擎有单测样例 |
| H4 | **审批长阻塞（≤5 分钟）**：CLI/MCP 的 HTTP 客户端必须无总超时；gateway `WriteTimeout=0` | 沿用 access CLI/MCP 客户端配置；工具说明提示不要重复调用；超时落 `timeout` |
| H5 | **agent 自批**：MCP 不暴露 approve，但 agent 若能在本机执行 shell 就能 `silphium access approve` | 本机单用户产品的既有信任模型；审批页/CLI 是给人的；后续可加「审批需交互终端」之类限制 |
| H6 | **派生与人工 target 碰撞**：同 key 已有非派生 target | R8 冲突检查；`cmdb seed` 跳过派生 target（R9） |
| H7 | **mink 驱动差异**：`preferred` 被部分驱动拒绝、mssql/trino 要用户名、trino 密码需 TLS、surrealdb/trino 的 database 形态 | `parseDatabaseCI` 只做通用校验，驱动侧错误原样返回（`connect_failed` / `exec_failed`）；文档与 skill 写清各引擎取值 |
| H8 | **Redis/SurrealDB QueryOnly**：mink 不按首关键字分路 | 分类只在 `sqlpolicy` 做；Redis 命令白名单/黑名单与 SurrealQL 关键字表单测覆盖 |
| H9 | **网关跳板与 mink**：mink 自己拨 TCP，不接 access 的 SSH 连接 | `DialAddr` 指向本地转发 listener，`Host` 保持真实地址；只对 `gateway_key` 非空的目标起转发 |
| H10 | **CI 退役后遗留派生记录** | 不自动删（保留审计）；执行被 R1 拒绝；后续切片做清理 |
| H11 | **`cmdb seed` 每 CI 的派生循环** | R9 跳过 `cmdb_derived=1` 的 target；seed 单测覆盖 |
| H12 | **schema 0032 已被占用** | 采用 `0033_access_db_mink.surql`（已核对 `schema/` 现有编号） |
