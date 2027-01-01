# 数据库工具（db，0.11.0）验收记录

- 日期：2027-01-01
- 环境：macOS / arm64，Go 1.27.5，本地 SurrealDB `ws://127.0.0.1:20180`（namespace `silphium` / database `main`），本地 gateway `127.0.0.1:20188`（`make update-local` 安装的本地二进制并重启）
- 依据：[db-tool 规格](../spec/db-tool/db-tool.md)（验收对齐 A1–A17）
- 范围：CMDB `database` CI 为源的数据库查询——派生 access target/账号/授权、`internal/sqlpolicy` 语句分类、mink 执行器（sqlite 端到端）、`silphium tool db list|query`、`silphium mcp db`、`GET /api/access/databases`、`POST /api/access/exec` 的 `ci` 字段、人工审批、`cmdb seed` 跳过派生 target、内置注册与 skill。

## 走查方式

- **live 端到端**：在 live gateway 上登记临时 `database` CI（sqlite 文件库 `/tmp/silphium-db-acceptance/app.db` 与 `empty.db`，含行 `items(1 alpha, 2 beta, 3 gamma)`、`t(42)`、`old_rows(1)`）与各类坏配置 CI，用 `silphium tool db`、`silphium mcp db`、`silphium access approve/reject`、`silphium cmdb …` 手工走查；跑完把临时 CI 全部 retire（CMDB 只追加不删，退役后的 CI 与 `access_session` / `access_event` / `access_recording` 留存作审计证据）。
- **自动化测试**：`make check`（fmt-check / vet / test / lint）全过；真库集成测试用 `SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test -p 1 ./internal/access/ ./internal/cmdb/ ./internal/gateway/ ./internal/orchestrator/`。

复现命令：

```sh
go test ./internal/sqlpolicy/ ./internal/access/ -run 'SQL|Mink|PolicyDB' -count=1
go test ./internal/gateway/ -run 'TestParseDatabaseCI|TestEnsureDerivedDBTarget|TestAccessExecWithCI|TestAccessDatabasesRoute' -count=1
go test ./internal/cmdb/ -run TestProposeSeed -count=1
go test ./internal/dbtool/ ./internal/tool/ -count=1
go test ./cmd/silphium/ -run TestDBMCP -count=1
SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/access/ -run 'TestAccessServiceEndToEndSQLite|TestAccessServiceSQLiteEmptyPassword' -count=1 -v
SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/store/ -run TestEnsureBuiltinDBRegistrations -count=1 -v
make check
```

走查用的临时 CI（live）：`db:accept-sqlite`（sqlite + `cmdb_secret` 名 `password` + 用户名 `app`）、`db:accept-empty`（`engine=sqlite3`，无密钥，验证别名与空密码账号）、`db:accept-badengine`、`db:accept-noaddr`、`db:accept-retired`、`db:accept-badsecret`（`password_secret=cmdb://db:accept-badsecret/missing`）、`db:accept-conflict`（同 key 先手工登记了非派生 access target）。

走查结束后已清理：`db:accept-sqlite/password` 密钥已删除，7 个临时 CI 全部 `retired`（`silphium tool db list` 现无 active database CI）。派生出来的 access target / 账号 / grant、`db:accept-conflict` 的手工 target 与 `access_session` / `access_event` / `access_recording` 保留不动（access 与 CMDB 没有删除接口，审计只追加，R10 也不自动删派生记录）。

## 逐条结果（A1–A17）

| 编号 | 实际走查 | 证据 | 结果 |
|---|---|---|---|
| A1 只读直通 | `silphium tool db query db:accept-sqlite --sql "select id, name from items order by id"`：无审批直接返回 3 行（alpha/beta/gamma），`3 行（共 3 行）· 耗时 45 ms · session as_ddd19580583cb42e45db9cd5`；`POST /api/access/exec` 带 `ci` 先派生再执行（路径：`ci` → `ensureDerivedDBTarget` → `access.Exec` → `sqlpolicy` 判 read → 读 grant） | live 实测；`TestAccessExecWithCI`、`TestAccessServiceEndToEndSQLite` | PASS |
| A2 写语句审批后执行 | 后台发起 `update items set name='alpha2' where id=1`（`write` grant `require_approval=true`），`silphium access sessions --status waiting_approval` 看到 `as_925de63b8cd2bbd0060686ae`（effect=write），`silphium access approve <key>` 后返回 `影响 1 行 · session as_925de63b8cd2bbd0060686ae`（exit 0）；随后读到 `alpha2` | live 实测；`TestAccessServiceEndToEndSQLite`（UPDATE 审批后执行） | PASS |
| A3 破坏语句拒绝不执行 | 后台发起 `delete from old_rows`（`destructive` grant），`silphium access reject as_81856cb44c1ecccccbdccf92` → CLI 收到 `kind: approval_rejected`、`session: as_81856cb44c1ecccccbdccf92 (status denied)`、退出码 1；随后 `select count(*) from old_rows` 仍为 1（未执行） | live 实测；`TestAccessServiceEndToEndSQLite`（DROP 审批后 CommandTag=OK） | PASS |
| A4 审批超时 | 后台发起 `delete from old_rows` 不处理，等满 `ApprovalWait` 缺省 5 分钟：会话 `as_0ed591e1aacb02553e40999e` 11:14:37 进入 `waiting_approval`，11:19:40 返回 `错误: error: access 会话超时: 审批等待超时` / `kind: timeout` / `session: as_0ed591e1aacb02553e40999e (status cancelled)`、退出码 1；随后 `select count(*) from old_rows` 仍为 1（超时未执行），`silphium access show` 显示 `status: cancelled`、`error: cancelled approval wait ended` | live 实测（真实等待 5 分钟）；`waitForApproval` 为 access 既有逻辑未改 | PASS |
| A5 密码来自 CMDB 密钥 | `silphium cmdb secret set db:accept-sqlite password --kind password --from-stdin` 写入（指纹 `debbd59096abcb9c`，rev 1）；派生账号 `db:accept-sqlite:default` 的 `secret_ref=cmdb://db:accept-sqlite/password`（`silphium access account list --target db:accept-sqlite` 可见），`cmdb_link` 为 `cmdb->access_target->db:accept-sqlite (role=access)`；`tool db list` 显示 `密钥=已配置`；A1 查询走通说明 `ResolveSecretForTarget` 通过 link 校验并解密成功（sqlite 驱动忽略密码参数，解密是否真的发生由 A6 的失败路径反证） | live 实测；`TestEnsureDerivedDBTarget`（显式 `password_secret` 与回退 `password` 两条路径）、`TestAccessServiceCMDBSecretRef` | PASS |
| A6 显式引用失败不回退 | CI `db:accept-badsecret` 的 `password_secret=cmdb://db:accept-badsecret/missing`：查询返回 424 `kind: secret_unavailable`、`session: as_42b1e38e22e037d75b81bf33 (status failed)`，没有回退成空密码连接 | live 实测；`TestAccessServiceCMDBSecretRef`（缺密钥/link 缺失先失败再拨号） | PASS |
| A7 不存在 / 类型错 / 退役 | `db:nope` → `kind: not_found`（404）；`service:aliyun-yitushenghua` → `kind: not_database`（"类型是 service，不是 database"）；`db:accept-retired`（retire 后 rev=2）→ `kind: retired`。三者均在派生阶段拒绝、未建会话 | live 实测；`TestEnsureDerivedDBTarget`（not_found / not_database / retired） | PASS |
| A8 引擎或 attrs 不合法 | `db:accept-badengine`（`engine=oracle`）→ `kind: unsupported_engine`（列表 `状态=问题：不支持的数据库引擎: oracle（支持 …）`）；`db:accept-noaddr`（postgres 缺 `address`）→ `kind: invalid_attr`（`缺少 attr address`）；列表两行 `ready=false` | live 实测；`TestParseDatabaseCI`（缺 attr / 非法端口 / 非法 tls / `password_secret` 指向别的 CI / 别名归一） | PASS |
| A9 多语句 / 解析失败 | `select 1; delete from items` → `kind: denied`（"SQL 无法识别或包含多条语句"），`session: as_e381c405551c1798a33a14a4 (status denied)`，未进入审批；`TestAnalyzeSQL` 覆盖多语句、`/*!` 可执行注释、反斜杠转义、未闭合引号（`ErrInvalid` / `ErrMultiStatement` / `ErrEmpty`） | live 实测；`TestPolicyDBDeniesMultiStatementEvenIfAllowAll`、`TestAnalyzeDialectClassification`、`TestAnalyzeSurreal`、`TestAnalyzeRedis` | PASS |
| A10 判不出按 destructive | `FOOBAR items`（未知语句）进入 `waiting_approval`（被 `silphium access reject as_8a20b0dab7eac2dc30954db2` → `kind: approval_rejected`）；`internal/sqlpolicy` 单测锁定各引擎未知关键字/未知 Redis 命令 → `destructive`，Redis `CONFIG GET` 归 read | live 实测；`TestAnalyzeDialectClassification`（unknown destructive）、`TestAnalyzeRedis`/`TestAnalyzeSurreal`（unknown destructive） | PASS |
| A11 8 引擎装配与 sqlite 端到端 | `TestMinkSpecAssembly` 覆盖 8 引擎 Spec 装配（默认端口、TLS 映射、`tls_name`、sqlite 只用 `Path` 且清空网络字段、surrealdb `ns/db`、trino `catalog/schema`、redis DB 编号、`DialAddr` 保留真实 Host）；`TestMinkBatchToDBResult` 覆盖 rows/affected/failed/截断/单格超限；`TestMinkRunSQLite` 真跑 sqlite 建表 + insert/update/delete + 错语句；真库集成测试 `TestAccessServiceEndToEndSQLite` 与 `TestAccessServiceSQLiteEmptyPassword` 通过 | `go test ./internal/access/ -run TestMink -count=1`；`SILPHIUM_TEST_ENDPOINT=… go test ./internal/access/ -run 'TestAccessService(EndToEndSQLite|SQLiteEmptyPassword)' -v` | PASS |
| A12 CI 改动即时生效、grant 不被覆盖 | ① 先 `silphium access grant add --key db:accept-sqlite:write … --query-deny '^update items'`，再执行一次读查询触发重新派生，`grant list` 里 `db:accept-sqlite:write` 仍是 `query_deny=['^update items']`、`require_approval=true`（未被覆盖）；随后 `update items set name='zzz' where id=2` 命中 `query_deny` → `kind: denied`（session `as_c93976c2f47f9f0f615578de`，未执行）。② `cmdb ci set db:accept-sqlite --rev 1` 把 `database` 改为 `empty.db`，下一次查询 `select x from t` 返回 42（session `as_da66998c3ad3d463ab37a1e5`）；改回 `app.db`（rev 3）后 `select count(*) from items` 返回 3（session `as_dc981d37f78ccb20a9319867`），派生 target 的 `database` 同步更新 | live 实测；`TestEnsureDerivedDBTarget`（idempotent and preserves operator grants / CI attr change refreshes target） | PASS |
| A13 列表 | `silphium tool db list`（`CI / 名称 / 引擎 / 目标 / 库 / 用户名 / 密钥 / 状态` 八列；sqlite 目标列显示文件路径；坏 CI 显示 `问题：<原因>`；`db:accept-sqlite` 显示 `已配置` + `就绪`）；`--status all` 与 `--q` 过滤；`silphium mcp db` 的 `db_list` 经真 gateway 返回同结构 JSON；`GET /api/access/databases` 由 `TestAccessDatabasesRoute` 覆盖（limit/truncated/q/status/503） | live 实测；`TestAccessDatabasesRoute`、`TestRunListTableAndJSON`、`TestDBMCPDBListRequestShape` | PASS |
| A14 审计与录像复用 | 以 A2 会话 `as_925de63b8cd2bbd0060686ae` 为例：`silphium access events` 依次为 `session.created`（engine=sqlite、database、effect=write、normalized_query）、`approval_requested`、`approval_decided`（decision=approved, actor=cli）、`connected`、`command.started`、`query.executed`、`command.completed`、`session.closed`（含 recording_key/sha256/size）；`silphium access recording` 是脱敏后的 JSON 输出（`{"engine":"sqlite","row_count":0,"affected_rows":1,"command_tag":"OK"}`）；`/ui/access` 返回 200；未新建 `db_query_log` 表 | live 实测；`TestAccessServiceEndToEndSQLite`（事件序列 + 录像不含密码 + session/event 不含密钥） | PASS |
| A15 非派生 target 冲突 | 先用 `silphium access target add --key db:accept-conflict --kind db --engine postgres --address 127.0.0.1 --port 5432 --database app` 登记手工 target（无 `cmdb_derived` 标签），再按 CI `db:accept-conflict` 查询 → 409 `kind: target_conflict`（"已存在且不是由 CMDB 派生，不覆盖"），手工 target 未被改写 | live 实测；`TestEnsureDerivedDBTarget`（conflict with manual target） | PASS |
| A16 内置注册与 skill | gateway 启动后 `silphium skill list` 有 `silphium-db`（`/Users/hoofor/.silphium/skills/silphium-db`，与 `silphium-kb` / `silphium-repo` 并列）；SurrealDB `mcp_server` 有 `silphium-db`（name `Silphium DB`、transport `stdio`、command `/Users/hoofor/.local/bin/silphium`、args `["mcp","db"]`、enabled=true）；`printf initialize/tools/list \| silphium mcp db` 返回 `serverInfo.name=silphium-db`、工具恰为 `db_list` / `db_query`（无 approve/reject），`tools/call db_query` 的 `access_session.actor` 为 `silphium-db-mcp`；gateway 日志无 silphium-db 注册 skipped 行；chat（`chatAgentTools`）与 SDLC（`appendBuiltinDBSkill`）按 key 挂接 | live 实测；`TestEnsureBuiltinDBRegistrations`、`TestDBMCPToolsListAndInitialize`、`TestDBMCPDBQueryRequestShapeAndPendingApproval`、`TestDefaultRegistryHasOCR` 同族（`silphium tool list` 可见 `db`） | PASS |
| A17 六平台编译 | M0 已实测 mink v0.4.0 + `CGO_ENABLED=0` 六平台编译通过（体积见 spec「调研与实测」）；本地 `make update-local` 构建 darwin/arm64 通过 | 发布前再跑一次 `make release-build V=0.11.0`（留待发布步骤） | 待发布前复核 |

## 没做 / 已知边界

- live 的 MySQL / PostgreSQL / ClickHouse / MSSQL / SurrealDB / Trino / Redis 真实库端到端未做：本机没有这些库的连接信息；它们的 Spec 装配、结果映射与方言分类由单测覆盖，`sqlite` 真跑覆盖 mink 执行器（Open → Exec → Close）全链路。操作者按 [db-tool 规格](../spec/db-tool/db-tool.md) 登记真实 CI 后，同一 `silphium tool db query` 路径即可补测。
- A5 的「密码解密成功」由 sqlite 路径无法直接观察（sqlite 驱动忽略密码），由「缺密钥时先报 `secret_unavailable` 且不拨号」（A6）反证解析确实发生。
- A4 超时等待沿用 access 既有 `ApprovalWait=5m`（默认值 5 分钟）与 `waitForApproval` 逻辑，本版未改；live 等满 5 分钟观察了一次真实超时（见上表 A4）。
- 发布前需补跑 `make release-build V=X.Y.Z` 复核六平台产物（A17）。
