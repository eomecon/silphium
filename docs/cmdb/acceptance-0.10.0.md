# CMDB 密钥封存（0.10.0）验收记录

- 日期：2027-01-01
- 环境：macOS / arm64，Go 1.27.5，本地 SurrealDB `ws://127.0.0.1:20180`
- 依据：[产品设计稿](../spec/cmdb/01-product-design.md)（G5、非目标、R11、R13、F14、验收 A10–A11）、[技术设计稿](../spec/cmdb/02-technical-design.md) 第十四节
- 范围：`cmdb_secret` 的写入 / 轮换 / 删除 / 元数据列表、`cmdb://<ci-key>/<name>` 在 access 运行时的解析。「不通过提示词写密钥」由 CLI 只接受交互式 TTY 明文输入（两次须一致）或 `--from-stdin`、无 `--value`、无 MCP 工具保证。

## 走查方式

- **隔离实验室实测（写入侧）**：独立 `HOME=/tmp/silphium-secretlab`、独立数据库 `127.0.0.1:20181`（namespace `silphium_secret_lab`）、临时 gateway `127.0.0.1:20288`、临时二进制 `/tmp/silphium-dev`；不触碰 live gateway `:20188` 与 `~/.silphium/access`。跑完进程已停、临时目录已删。
- **自动化测试（写入侧 + 解析侧）**：全部跑在真实 SurrealDB（集成测试用 `silphium_cmdb_test` / access 测试 namespace，不碰 `silphium/main`）。

复现命令：

```sh
go test ./internal/cmdb/ -run 'TestSeal|TestOpen|TestParse|TestNormalize' -count=1
go test ./internal/access/ -run 'TestSecretProviderCMDBRef|TestCMDBSecretRefAcceptedByValidation' -count=1
go test ./internal/gateway/ -run 'TestCMDB' -count=1
go test ./cmd/silphium/ -run 'TestCMDBSecret|TestValidateAccessSecretRefAcceptsCMDB' -count=1
SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/cmdb/ -run 'TestCMDBSecret' -count=1 -v
SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/access/ -run 'TestAccessServiceCMDBSecretRef' -count=1 -v
```

- **明文输入改版复核（2027-01-01）**：`make update-local` 安装后的 `~/.local/bin/silphium` 在 pty 里跑 `cmdb secret set service:pty-probe-does-not-exist probe --kind token`（不存在的 CI，不会写入）：两次输入 `probe-value-123`，终端回显可见，随后才被网关以 `cmdb: not found: ci service:pty-probe-does-not-exist (not_found)` 拒绝；两次输入 `first-value-aaa` / `second-value-bbb`，本地直接报「两次输入不一致，未写入」，不调用网关。

## 逐条结果（A10–A11）

| 编号 | 实际走查 | 证据 | 结果 |
|---|---|---|---|
| A10 写入、轮换与不泄露 | 实验室：`silphium cmdb secret set service:order-api db_password --from-stdin` 写入，rev1 指纹 `20bb789858f876c2`；再写入一次轮换为 rev2 指纹 `77fc6626e7bf43ca`；`secret ls` 只列元数据；`secret rm` 删除成功。非 TTY 不带 `--from-stdin` 报「写入密钥需要在交互式终端里明文输入，或用 --from-stdin 从管道读取」；`--value` 报 `flag provided but not defined: -value`；pty 明文输入两次（终端回显可见）不一致拒写、两次一致才提交；未知 CI 报 `cmdb: not found: ci service:nope (not_found)`。`SELECT * FROM cmdb_secret` 只有 `sealed` 与 `fingerprint`；在数据库数据文件与 gateway 日志中 grep 明文字面零命中；`cmdb ci show / context / export / events` 无明文、无 `sealed` | 实验室实测；`TestSealOpenRoundTrip`、`TestOpenSecretFailsClosed`、`TestParseSecretRef`、`TestCMDBSecretLifecycleIntegration`（写入 / 轮换 / 删除 / 密文行搬移拒解 / 导出与事件无明文 / MCP 无工具）、`TestCMDBSecretCLI`、`TestCMDBSecretInteractivePlaintextPrompts`、`TestCMDBSecretSetRefusesNonTerminalWithoutStdinFlag`、`TestCMDBSecretListReturnsMetadataOnly`、`TestCMDBSecretSetAcceptsValueButEchoesMetadataOnly`、`TestCMDBSecretDeleteAndMethodNotAllowed`、`TestCMDBSecretErrorMapping` | PASS |
| A11 `cmdb://` 只给绑定的 target | 解绑状态下用 `cmdb://service:order-api/db_password` 的 target 解析被拒（`ErrSecretUnavailable`），与“密钥名不存在”不可区分；`cmdb link add` 绑定后解析出原值，其它 target 仍被拒；`secret_used` 事件恰一条且只有 `name / kind / fingerprint / rev / target`，序列化后不含明文或 `sealed`；`link rm` 解绑后再次被拒。access 端到端（测试 SSH 服务器）：未注入 resolver 时 `Exec` 失败；注入后账号的 `cmdb://` 引用按本次 `target.Key` 解析并成功认证，命令输出中的密钥被替换为 `[REDACTED]`；resolver 拒绝的另一个 target 在拨号前返回 `ErrSecretUnavailable`。gateway 装配为 `attachCMDB` 后注入 `accessSvc.SetCMDBSecretResolver(cmdbSvc.ResolveSecretForTarget)`，由编译与 `cmd/silphium` 测试覆盖 | `TestCMDBSecretTargetScopeIntegration`（真库）、`TestAccessServiceCMDBSecretRef`（真库 + 测试 SSH 服务器）、`TestSecretProviderCMDBRef`、`TestCMDBSecretRefAcceptedByValidation`、`TestValidateAccessSecretRefAcceptsCMDB` | PASS |

## 没做 / 已知边界

- 未做：`silphium cmdb secret reveal` 明文回显（只限写入时输入阶段可见，写后再取回明文仍不做）、Web 表单、逐条密钥授权、`ops` profile 的 `secret_refs` 引用 `cmdb://`（现仍被 ops 校验拒绝）、主密钥轮换时的重加密。
- A11 的 gateway 装配层没有单独的真库 HTTP 端到端（需要一台可连的 SSH 目标并在链接中真实配置）；已由 `TestAccessServiceCMDBSecretRef` 覆盖 access 运行时，接口层由 `internal/gateway/cmdb_secret_api_test.go` 覆盖。
- 诚实边界：主密钥与数据库同机；防的是库文件 / 备份 / 导出 / 日志中的明文以及模型/普通 API 调用方读不到值，防不了同机同时拿到主密钥与库文件的人，也防不了能在本机直接跑 shell 的 agent 绕过 TTY 限制。交互式输入改为明文回显后，值会留在终端回滚区 / 录屏里（这是为了让人当场核对输入）；在意时用 `--from-stdin` 从密码管理器管道喂入。
