# 事件收件箱（events）验收记录

日期 2027-01-01；版本 **0.12.0**；环境 macOS/arm64，Go 1.27.5，gateway `127.0.0.1:20188`（pid 62030），SurrealDB `ws://127.0.0.1:20180`（namespace `silphium`，database `main`）。

**本机未安装 `dws`**（`dingtalk-workspace-cli`），所以真实钉钉事件的端到端（A1–A5、A12 的真源）没有走过。同一执行链路由「假 dws 进程 + 真 SurrealDB」的集成测试覆盖：stderr `ready` 行、stdout NDJSON 事件行、at-me 升级、通知调用次数、OA 办结、暂停 / 恢复。真实 dws 的字段名与参数以「未做 / 待实测」为准。

## 自动化验证（全部 PASS）

| 命令 | 结果 |
|------|------|
| `go test ./internal/events/ -count=1` | PASS（normalize / notify / cursor / limit 单测） |
| `SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/events/ -count=1 -run Integration -v` | PASS：`TestStoreEventsIntegration`（15.5s）、`TestServiceDwsFlowIntegration`（0.9s）；在隔离 namespace `silphium_events_test` 里跑，0034 重复应用两次验证幂等 |
| `go test ./internal/gateway/ -run TestEvents -count=1` | PASS（6 条路由 + 参数校验 + 404 / 503） |
| `make check` | PASS（fmt-check / vet / test / lint `0 issues`） |
| `npm --prefix web run build` | PASS（tsc + vite） |
| `python3 /Users/hoofor/.agents/skills/ct-indie/scripts/check_design_thin.py docs/spec/events/events.md` | `OK: 开发设计非薄（1 个文件）` |
| `python3 /Users/hoofor/.agents/skills/ct-ui/scripts/check_frontend_bdd.py docs/spec/events/events.feature.md --page docs/spec/events/events.page.md --project .` | `OK: 前端 BDD 断言可判定` |
| `python3 scripts/readme.py --check` | `readme outputs are up to date` |

## 场景对照（A1–A15）

| 编号 | 场景 | 结论 | 证据 |
|------|------|------|------|
| A1 | 私聊消息实时入账且不推送 | 通过（假 dws + live 真实） | `TestServiceDwsFlowIntegration`：`o2o_all` 行 → `im_private`，`NotifyState=NotifyNotSent`；live 真实私聊（段海生、钟守敏）入账；0.13.7 起不再产生新的 `sent` |
| A2 | 群里 @我 入账且不推送 | 通过（假 dws） | 同测试：at-me 先到 → `m-2` 记 `im_group_at`，未发送；at-me 后到升级已有 `im_group` 同样不推送 |
| A3 | 群里没 @我 只入账 | 通过（假 dws + live 真实） | 同测试：group 先到 → `im_group`；live 真实群告警 37 条均为 `im_group`、`not_sent` |
| A4 | OA 待我审批入账且不推送 | 通过（假 dws） | 同测试：`user_oa_approval_task_created` → `oa_approval`（pending），未发送；live 真实 OA 待审批创建事件仍待实测（当前只收到 2 条办结事件） |
| A5 | 新邮件入账且不推送 | 通过（假 dws） | 同测试：`user_mail_message_created` → `mail`，未发送；live 真实新邮件仍待实测 |
| A6 | 重复推送不重复入账 | 通过 | 集成：唯一 `(source, external_id)`，重复 `m-1` group 后 unread 仍 1；store 测试重复 `INSERT IGNORE` created=false |
| A7 | 本人发出的消息（含回声）不入账 | 通过（假 dws + live） | 集成：`sender_open_dingtalk_id=open-self` 的私聊消息不入账、不通知；live：部署 0.13.7 后以本人身份给本人发消息，8 秒后账本无新增 |
| A8 | 列表倒序、来源 / 类型筛选、关键字搜索 | 通过 | `TestStoreEventsIntegration`：顺序 `mail-1,t-1,p-1,m-1`、`source/kind/status/q` 过滤、`limit=2` 两页游标无重叠 |
| A9 | 已读 / 取消已读、忽略 / 取消忽略 | 通过（接口） | store：`SetStatus` 三态迁移与非法值拒绝；页面按钮走同一 `POST …/status`（浏览器未逐项点，见「未做」） |
| A10 | 暂停 / 恢复来源，暂停期间不入账、不补拉 | 通过 | 集成：`SetPaused` 持久化 `paused`、恢复后新起 3 个 IM 监听；live：`POST …/im/pause` → `state=paused`、`…/resume` → `disconnected`（重新尝试拉起 dws） |
| A11 | dws 未安装 / 未登录 / 断开提示 | 未安装：live 实测；未登录：仅代码路径 | live：三源 `disconnected` + 原因 `启动 dws 失败：exec: "dws": executable file not found in $PATH`（mail 另报无法取 UID）；页面顶部提示条 + 来源卡原因。`waiting_login` 由 stderr 的未登录关键字与 30s 重试实现，真实 dws 未登录未实测 |
| A12 | OA 办结后事件标已办、不另产生事件 | 通过（假 dws） | 集成：`task_finished` → `oa_state=done`；store：`MarkOADoneByTask` / `MarkOADoneByInstance`；旧版通知失败状态的历史记录仍可读 |
| A13 | 只积累不回应 | 通过 | 0.13.7 起没有任何 dws 写命令（`notify.go` 已删除，dws 只用于长连接监听）；无回复会话 / 群 / 本人消息的代码路径 |
| A14 | 重启 gateway 后账本仍在、监听恢复、不产生重复事件 | 通过（live） | live：多次 `make update-local` 重启后账本仍在、五个监听恢复 connected；唯一索引保证不因重放产生重复事件（集成测试覆盖 `INSERT IGNORE` 去重） |
| A15 | 事件页空态 | 通过（live UI） | Playwright 截图：三张来源卡（已断开）+ dws 提示条 + 空态「还没有事件」+ 工具条 + 未选中详情空态 |

## live 走查（2027-01-01 12:2x UTC+8）

- `make update-local`：`build OK`、`install OK`、`restart pid 51117 -> 62030`、`health OK`、`ui 2/2 assets match`。
- `GET /api/events/sources` → `im`（3 个 listener：all-direct / all-group / at-me）、`oa`（1 个）、`mail`（1 个）三源 `disconnected`；im / oa 原因「启动 dws 失败：exec: "dws": executable file not found in $PATH」；mail 原因「无法获取邮箱账号 UID：dws mail mailbox list 失败（可在 [events] 写 mail_email_uid）」。
- `GET /api/events/items` → `{"items":[],"next_before":"","unread":0}`。
- `POST /api/events/sources/im/pause` → `state=paused, paused=true`；`…/resume` → `state=disconnected, paused=false`；`…/sources/x/pause` → 400。
- `GET /api/events/items?status=bogus` → 400 `status 只能是 active、unread、read 或 ignored`；`GET /api/events/items/event_item:nope` → 404 `事件不存在`；`POST …/status` 同 id → 404。
- `/ui/events` → 200；Playwright（`playwright-cli`）打开：标题「事件 · Silphium Gateway」、三张来源卡、dws 提示条、空态、工具条（全部 选中 / 未读 / 已读 / 已忽略、来源下拉、类型下拉、搜索框）、未选中详情空态；点「暂停」→ 卡片变「已暂停」+ 按钮变「恢复」→ 点「恢复」→ 回「已断开」。

## 0.13.0 实测校正（2027-01-01 13:0x UTC+8）

通过新的「设置 → 集成」页在本机真实安装了 `dingtalk-workspace-cli` 1.0.74（`/opt/homebrew/bin/dws`），按 dws 真实输出校正了两处：

- `internal/events/listener.go`：IM 监听 `dws event +listen-im --kind all-direct|all-group|at-me -f ndjson` **去掉 `--flatten`**（dws v1.0.74 对 `+listen-im` 报 unknown flag；`-f ndjson` 仍有效）。校正后未登录状态下 `/api/events/sources`：`im` 三个监听与 `oa` 一个监听均为 `waiting_login`，detail「等待登录：在平台集成页点「登录钉钉」（或运行 dws auth login）」；`mail` 仍为 `disconnected`「无法获取邮箱账号 UID」（要登录后 `dws mail mailbox list` 才能解析，待实测）。
- `web/src/pages/EventsPage.tsx`：`needDws` 判定改为只认启动 dws 失败（`/启动 dws 失败|executable file not found|no such file/i`），不再把「dws mail mailbox list 失败」这类含 dws 字样的原因误报成未安装；来源提示条加「前往平台集成下载 / 登录」链接。

真实钉钉登录后（2027-01-01 13:2x–13:3x UTC+8，用户在本机完成 `dws auth login`）：

- `/api/events/sources`：五个监听（im all-direct / all-group / at-me、oa、mail）全部 `connected`（ready marker 已收到）；`dws mail mailbox list --format json` 实样（`emailAccounts[0].emailUid`）被 `resolveMailUID` 成功解析。
- 真实事件已入账：`GET /api/events/items?limit=5` 返回 3 条真实 `im_group` 事件（发送人「线下告警」「小普」，标题为告警 Markdown 文本，`occurred_at` 2027-01-01T05:19:44Z / 05:34:32Z / 05:34:43Z），`notify_state=not_sent`（群里没 @我，按规则不通知）；`normalize.go` 对真实 group 消息的 `message_id` / 会话 / 发送人 / 正文 / 时间字段解析成功。`dws contact user get-self --format json` 实样返回 `result[0].orgEmployeeModel.openDingTalkId`，`resolveSelfID` 可解析。

仍待实测：真实私聊 / @我 / OA 审批 / 新邮件事件入账与 dws 通知发送（`notify.go` 的 `chat +messages-send` 尚未在真实登录态下触发）；`normalize.go` 对这几类真实 NDJSON 的字段候选仍需按实样复核。

## 0.13.2 渲染修订（2027-01-01 13:4x UTC+8）

真实钉钉告警事件进来后，事件页把标题和正文当纯文本显示（标题露出 `#### <font color="#FF0000">…</font>`，正文是 `<pre>` 原始 Markdown），已改为：

- `web/src/components/Markdown.tsx`：行内渲染新增 `<font color="…">…</font>`（只接受 `#` 十六进制或字母颜色名，渲染成带颜色的 `<span>`；未闭合的 `<font>` 丢掉开标签保留文字）与 `<br>` / `<br/>`；未知 HTML 标签仍按文本显示；导出 `InlineMarkdown`（去掉开头 `#{1,6} ` 标题标记、换行折叠为空格后走行内渲染）。
- `web/src/pages/EventsPage.tsx`：事件列表与详情卡标题改用 `InlineMarkdown`；详情正文改用 `<Markdown content={detail.body} />`（`.events-body.md-content`），空正文显示「（无正文）」；`.events-body` 去掉等宽 `<pre>` 样式。
- live 验证（Playwright + 真实告警事件 `event_item:w1osw6kep6vc0395mpy0`）：列表行与详情 h2 文本都是「S2 - Triggered - 磁盘空间使用率超过80」，DOM 为 `<span style="color: rgb(255, 0, 0);">`（计算色 rgb(255, 0, 0)），无 `####` / `<font` 字样；正文渲染为 `<h4>`（含红色 span）、`<hr>`、`<ul>` 5 个列表项（`<strong>` 规则标题 / 监控指标 / 触发时间 / 触发时值 / 发送时间）与末尾「@舒顶超」；截图 `.playwright-cli/page-2027-01-01T05-42-16-634Z.png`。

## 0.13.3 布局修订（2027-01-01 14:0x UTC+8）

工具 / 知识库 / 访问 / CMDB / 项目 / 事件六页（以及同样使用 `.page` 的模型 / 调试 / 观测 / 平台集成四页）统一到共享外壳：铺满主区的 `.page` + 单行 `PageHeader`。

- 改前（1728 宽、侧栏收起 56）：主栏 1672，`.page` 1240 居中（工具页 1180）→ 左右各空 216（工具页 246）；`.page-head` 93px（工具页 59px 含右侧标签页），右侧大多空着。
- 改后（同条件）：`.page` 宽 1672 = 主栏（内容区 1624，左右 padding 24）；`.page-head` 43px（工具页 53px，右侧放标签页）；访问 / CMDB / 项目 / 事件详情卡宽 1248 / 1248 / 1248 / 1228；工具网格 4 列（395px）；事件来源卡 3 × 533；≥ 1500px 时 `.access-kv`（`140px 464px 140px 464px`）、`.cmdb-kv`（`150px 454px 150px 454px`，项目详情同）、`.events-kv`（`72px 505px 72px 505px`）为 4 列两对一行；`.kb-memory-list` 2 列（807px × 2），KPI 六格满宽。
- 1280 宽：页头仍单行 43px（工具页 53px）；1024 / 820 / 480 宽：页头右侧槽换到标题下方、无横向溢出（`scrollWidth <= innerWidth`）。
- 截图（会话 `.playwright-cli/`）：`final-{tools,knowledge,access,cmdb,projects,events}.png`、`final-events-detail.png`、`final-access-detail.png`、`final-cmdb-detail.png`。
- 门禁：`python3 scripts/check_page_layout.py` → `OK: 页面外壳符合布局约定`；`check_frontend_bdd.py` → `OK: 前端 BDD 断言可判定`；`npm --prefix web run build` 通过。

## 0.13.4 tooltip 修订（2027-01-01 14:2x UTC+8）

延续布局修订，把低频补充信息从常驻文字改为统一 tooltip，页头进一步变轻：

- 页头（10 个使用 `PageHeader` 的页面）：`.page-head` 只剩「标题 + `.page-help` 问号按钮 + 右侧槽」，高 43px（工具页 53px，含右侧标签页）；用途说明进 `.tip-bubble`（悬停 260ms / 聚焦立即出现，Esc 关闭）。实测 10 页：`page-help.focus()` 后 `.tip-bubble` 出现、文本为用途说明（如事件「钉钉私聊、群聊（含 @我）…」），派发 Escape 后关闭。
- 交互实测（Playwright，`tip-bubble` 文本）：
  - 事件：来源徽标「已连接」→「已连接：dws 监听进程运行中，新事件实时入账」；详情「通知」值 → 通知规则说明；列表类型徽标、OA 待处理 / 已办、未读计数同款 tooltip。
  - 访问：列表状态「已取消」→「已取消：执行前被取消」；协议、效果徽标、输出已截断、目标全名同理。
  - CMDB：`rev 1` →「修订号：每次写操作 +1，当前是第 1 版」；active / retired、来源 manual / discovered / imported、truncated 同理。
  - 项目：内置接入徽标 →「silphium-repo 内置接入：MCP 与技能都已注册」；列表路径 `~/code/github/eomecon/dsh-skills` → 完整路径 `/Users/hoofor/code/github/eomecon/dsh-skills`（原 button 原生 `title` 已移除，避免双气泡）。
  - 知识库：KPI「记忆总数」→「知识库里的记忆总条数：已入册 + 待确认 + 已过期」；记忆卡 5 个指标合并为整行一个 tooltip，不再逐个挂 `title`。
  - 工具：Skill / MCP 徽标、传输方式、启用状态、来源 / 路径 / endpoint 全文。
  - 侧栏：导航项「工作区」→「工作区：和 Silphium 对话」，气泡在侧栏右侧（rect 60,92）；展开侧栏 200px 时导航项仍 184px 满宽。
- 截图（会话 `.playwright-cli/`）：`page-2027-01-01T06-19-34-310Z.png`（事件页头 tooltip）、`tip-kb.png` / `tip-kb-tall.png`（KPI 口径与两列记忆）、`tip-tools.png`。
- 门禁：`python3 scripts/check_page_layout.py` → `OK: 页面外壳符合布局约定`；`check_frontend_bdd.py` → `OK: 前端 BDD 断言可判定`；`npm --prefix web run build` 通过。

## 0.13.5 内容优先清理（2027-01-01 14:3x UTC+8）

延续布局与 tooltip 修订，去掉常驻说明和零值噪音（事件页本轮无改动，列表 / 详情保持 0.13.4 形态）：

- 工具：工具条两条说明与新建 MCP 弹窗说明移除；标题旁 `?` 聚焦 tooltip 实测 `通过 silphium skill install <source> 安装，随后在机器人配置中绑定。`。
- 项目：详情四个区块标题旁 `?`（repo-map 摘要 / 地图预览 / 符号搜索 / 近 7 天调用）聚焦依次弹出 4 条说明；页脚口径注、外部接入命令说明段、空态教程段不再出现。
- 访问：状态筛选实测只渲染 5 个胶囊 `全部 13 / 失败 1 / 已拒绝 4 / 已取消 1 / 已结束 7`（零计数的待审批 / 活跃 / 待处理 / 已中断隐藏）；空态只剩一句标题。
- 知识库：记忆卡指标实测只显示有值的 `注入 8 12/30 06:16`，五个 0 计数不再占位。
- 六页可见「。；」整句扫描：清理后只剩数据与空态短句（`本次会话没有生成录像。`、`没有绑定 access 目标。`、`这个范围内没有登记关系。`）与工具描述（数据）。
- 门禁：`python3 scripts/check_page_layout.py` → `OK: 页面外壳符合布局约定`；`check_frontend_bdd.py` → `OK: 前端 BDD 断言可判定`；`npm --prefix web run build` 通过。

## 0.13.6 真实私聊入账与通知修正（2027-01-01 14:5x UTC+8）

第一条真实私聊事件到来（`event_item:yz46mhm29s4fk75exgd8`）：`kind=im_private`、发送人「段海生」、标题与正文「你能看到cdn 那边的日志吗？」、`occurred_at` 2027-01-01T06:54:32.232Z —— `normalize.go` 对真实私聊 NDJSON 的发送人 / 会话 / 正文 / 时间字段解析正确，入账无改动；同批真实群消息（未 @我）仍为 `not_sent`。

- **发现**：该条 `notify_state=failed`，`notify_error` 为 dws `validation` 错误：`dws chat +messages-send 需要用户确认，当前环境无法交互…以相同参数追加 --yes 执行`（exit 3）。原命令在非交互环境缺少 `--yes`。
- **修正**：`internal/events/notify.go` 的发送命令追加 `--yes`（单测断言同步）；`docs/spec/events/events.md` 的「发给本人」命令更新。
- **实测**：`dws chat +messages-send --as user --open-dingtalk-id <self> --text … --dry-run --yes` 退出 0（`executed:false`，计划 `send_personal_message`）；去 `--dry-run` 的真实发送返回 `ok: true`、`success: true`（`send_personal_message`），本人钉钉收到测试消息；同参数的旧命令（无 `--yes`）exit 3。

## 0.13.7 只入账不逐条推送 + 回声过滤（2027-01-01 15:4x–16:0x UTC+8）

用户在真实使用中发现「每一件事情都会通知我一次，我收到任何消息都是收到了两次」。核对账本与真实事件后确认两层问题，均已修复并部署：

- **逐条推送本身重复**：0.13.6 修好 `--yes` 后，每条 `im_private`（以及 @我 / OA / 新邮件）都会给本人再发一条钉钉单聊；原消息已经在钉钉里，等于每件事收到两遍。按用户反馈（2027-01-01 15:39）改为只入账不推送：`Service.afterInsert` 不再调用通知，`internal/events/notify.go`（`Notifier` / `dwsNotifier` / `notifyText`）删除，dws 只用于长连接监听，不再有任何写命令。
- **通知回声自循环**：通知以本人身份发给本人 → IM all-direct 监听把这条消息当作新的 `im_private` 收入账本（`sender_id` = 本人 openDingTalkId）→ 再次推送 → 再回声。账本里 19 条 `sender_id` = 本人 ID 的记录（`【私聊消息】胡毅` 套娃、`【测试】silphium 通知通道验证…`、以及本人给自己发的消息）就是回声，其中一段在 1 秒内连续套娃 5 层。修复：`ingestIM` 丢弃发送人 openDingTalkId 等于本人的 IM 事件（不入账、不通知）；本人 ID 来自 `[events].self_open_dingtalk_id` 或 `dws contact user get-self`。
- **清理**：`DELETE event_item WHERE source='im' AND sender_id=<本人>` 删掉 19 条回声记录；账本剩 47 条（37 条 `im_group` + 10 条他人真实 `im_private`，其中 7 条旧版已发送、3 条旧版失败，通知状态只作历史保留）。
- **live 验证**：部署 0.13.7 后，`dws chat +messages-send --as user --open-dingtalk-id <self> --text 【测试】… --yes` 返回 `ok: true / success: true`，等 8 秒后 `GET /api/events/items` 最新仍是部署前的旧记录、总数不变——自己发的消息不再入账；五个监听仍 connected。
- **测试**：`TestServiceDwsFlowIntegration` 改为断言所有事件 `NotifyState == NotifyNotSent`、无通知发生，并新增 self-sender 消息被忽略的用例；删除 `TestNotifyText` / `TestNotifyRequiresSelfID` / `TestDwsNotifierSendsToSelf` 与 `fakeNotifier`。`go test ./internal/events/ -count=1` 与 `SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/events/ -count=1 -run Integration` PASS。
- **仍待实测**：真实 @我、OA 待审批创建、新邮件事件入账（OA 监听当前只收到 2 条办结事件、无对应待审批，被记为丢弃：`last_drop = OA 办结事件未找到对应待审批事件`）。

## 2027-01-02 · 0.16.0 事件页来源状态收进列表头按钮

- 构建与部署：`./scripts/update-local.sh` OK（gateway 重启，`/health` ok，嵌入 UI 资源与 `web/dist` 一致）。
- live 页面（`playwright-cli`，1440×900）：事件列表头「事件」旁显示轻量按钮「来源异常 · 1」（圆点 + bad 色，对应当时一个来源等待登录）；页面顶部不再有三张来源大卡。
- 点开浮层：`role="dialog"`「来源状态」列出 钉钉 IM（已连接）/ OA 审批（等待登录）/ 新邮件（已断开 + 原因），各带最近事件时间与「暂停」按钮；Esc 收起且焦点回到按钮；点浮层外收起。
- 窄屏（420×820）：按钮留在「事件」行内，浮层宽度随视口夹紧，三行内容在视口内可见。
- `bun run typecheck` 通过；未实际点「暂停 / 恢复」（会改动本机真实监听状态），接口与旧卡片共用同一 mutation，仅 `disabled` 改为按来源判断。

## 2027-01-02 · 0.16.0 事件页桌面分栏与紧凑筛选条

- 布局（1440×900，`playwright-cli` 量 `getBoundingClientRect`）：`.events-layout` 为单一外框（top 137、高 740、宽 1336），底边 877，主滚动区 `scrollHeight == clientHeight`（无整页竖滚）；左栏 400 + 1px 分割线 + 右栏 934；列表与详情各自内部滚动（`overflow-y:auto`）。
- 筛选条：两行 28px 控件（分段「全部 / 未读 / 已读 / 已忽略」+ 搜索框；来源 / 类型 / 研判三个下拉），删掉外框卡片后高度由约 175px 降到 70px；选中来源与类型后末尾出现「清除」，点它恢复全部。
- 列表：19 条事件为 1px 细线分隔的密集行（双行行高约 61.7px，改前卡片 + 7px 缝约 75px）；hover、选中行（accent-soft + 2px 内强调条）、详情在右栏滚动均实测截图确认；未读点在浅色主题下颜色显示正常。
- 窄屏（420×820）：无横向溢出（`scrollWidth == innerWidth == 420`），工作区改单列、高度放开（1557），列表 `max-height:480px` 内滚。
- 规格与设计整理：`docs/spec/events/events.page.md`、`events.feature.md` 同步；新增 `docs/design/desktop-style.md`（原生桌面风格约定：线条清晰、排版合理）并在 `frontend-layout.md` 互链。

## 2027-01-02 · 0.16.0 事件页顶部改为桌面窗口工具栏

- 结构：去掉独立 `PageHeader` 与左栏筛选条，工具栏 `.events-topbar` 跨两栏贴在 `.events-layout` 顶部；1440×900 实测工具栏单行 43px，工作区 top 16 / 高 852 / bottom 868，主滚动区 `scrollHeight == clientHeight == 900`（整页无竖滚）；1024×768 工具栏折成 2 行 77px，工作区仍贴合视口（720px，bottom 736），无横向溢出。
- 工具栏内容实测：标题「事件」+ 问号；分段「全部 / 未读 / 已读 / 已忽略」；三个下拉（修掉 `.input{width:100%}` 把 select 撑到 809px 的问题，改 `width:auto` 后各约 88–110px）；搜索框（`max-width:420px`）；右侧「未读 15 · 来源异常 · 1 · 设置」。选来源 + 研判后出现「清除」，点击恢复全部（清除后行数回到 7，其余在「加载更多」）。
- 来源状态按钮移到工具栏右侧：浮层改为靠右对齐（1440 宽：x 1012–1332，宽 320，不越界）；`needDws` 时浮层顶部出现提示行「未找到可用的 dws…」+「前往平台集成下载」链接，原整行琥珀色提示条已移除。
- 窄屏 420×820：工具栏折成 3 组（标题 + 分段 / 三个下拉 + 搜索 / 未读 · 来源异常 · 设置），`scrollWidth == innerWidth == 420`；浮层改为相对工具栏 `left:8px; right:8px`（x 77–399，宽 322，bottom 588 < 820）。
- `bun run typecheck`、`python3 scripts/check_page_layout.py`（已扩展认可窗口工具栏）通过；`./scripts/update-local.sh` 构建部署成功。

## 2027-01-02 · 0.16.0 事件页改为一体化桌面布局（去卡片外框）

- 外壳：`.page.events-page` 外边距归零（`padding:0`），`height:100dvh`；侧栏右侧投影改为 1px `var(--border)` 实线（`app-flush` 只在事件路由挂）。1440×900 实测：工作区 x 56→1440、y 0→900，`layout` 边框 0px、圆角 0px，主滚动区 `scrollHeight == clientHeight == 900`，无横向滚动。
- 分栏：工具栏贴窗口顶 47px（跨两栏），左栏 x 56→456（400px，背景 `--pane-list` `#171715`），右栏 x 456→1440（`var(--panel)`），中间 1px 线；列表行整幅满宽（padding 11px 14px、圆角 0），列表头显示当前视图（全部事件 / 15 条，切到未读变「未读」）。
- 详情：头栏吸顶 —— 详情滚动 400px 后头栏 `top == 47`（正好在工具栏下沿）；正文去掉卡片边框与 420px 内高，按文档随详情一起滚；元信息 / 正文 / 研判限宽 900px；研判区仍以 1px 上分隔线与正文分开。
- 亮色主题实测：侧栏 `#efeee8`、列表栏 `#f6f5f0`、详情 `#fff`，细线分栏清晰、无外框。
- 1024×768：工具栏单行 47px（三个下拉收到 120px 内后不再折行），左栏 400px + 右栏 568px，工作区仍贴合视口（768）。
- 420×820：工具栏折成 3 组 149px 并吸顶，单列（工具栏 → 列表 max-height 480 内滚 → 详情），`scrollWidth == innerWidth == 420`；详情头栏取消吸顶并满幅出血；点选事件后 `scrollIntoView` 让详情头落在吸顶工具栏下方（`scroll-margin-top:152px`）。
- `bun run typecheck`、`python3 scripts/check_page_layout.py` 通过；`./scripts/update-local.sh` 构建部署成功。

## 2027-01-02 · 0.16.0 窄窗（Alma 侧栏预览）不再整页长滚动

- 现象：在 Alma 侧栏里看 `/ui/events`（约 736×790），点开一封长邮件后整个页面能向下滑很长一段（实测 `scrollHeight` 4179–4729px）。
- 根因：`@media (max-width:960px)` 把外壳改回 `height:auto; overflow:visible`、`.events-layout{flex:none;height:auto;overflow:visible}`、详情 `overflow:visible`，单列内容（列表 + 整篇详情）全铺进文档流，整页跟着滚。
- 改动（`web/src/styles.css` 响应式块）：外壳保持 `height:100dvh; overflow:hidden`；单列 `grid-template-rows:auto auto minmax(0,1fr)`，`.events-main-col{max-height:min(480px,38dvh)}` 列表内滚；详情占 `1fr` 由 `.events-detail-card{overflow-y:auto}` 内滚、头栏保持吸顶（左右 -16px / 上下 14px 12px 对齐内边距）；去掉 `sticky` 工具栏、`scroll-margin-top` 与详情 `overflow:visible` 旧规则；≤760px 只保留内边距 14px 覆盖。
- 实测（本机 `update-local.sh` 后，Playwright 选中最长一封邮件）：736×790 → `docSH = 790 = innerHeight`、`docSW = 736`、列表 `clientHeight 234 / scrollHeight 473`、详情 `clientHeight 379 / scrollHeight 3739`，详情顶 411 底 790；420×820、900×800、960×700、961×700、1280×720、1440×900 均 `docSH == innerHeight`、无横向溢出。`bun run typecheck`、`scripts/check_page_layout.py` 通过。

## 2027-01-02 · 0.16.0 事件页工具栏去掉「设置」入口

- 右上角「设置」按钮（齿轮 + 文字，指向 `/settings/models`）已删除，`.events-topbar-link` 相关 4 条样式一并移除；设置改由侧栏左下角常驻入口进入，不再重复。
- 来源状态浮层里的「前往平台集成下载 / 登录」链接保留（`/settings/integrations`），弹层内的可操作提示不受影响。
- 1440×900 实测工具栏右侧只剩「未读 15 · 来源异常 · 1」，工具栏仍单行 47px，无溢出。

## 2027-01-02 · 0.16.0 IM 事件标题按钉钉口径显示用户 / 群组名

- 根因：dws IM 载荷只有 `conversation_id`（群聊是 `cid…==`）与发送人显示名，`conversation_name` 回退成 cid，列表元信息直接显示 cid；`title` 只是消息首个原始行（带 `#### <font …>` / `[图片消息](mediaId=…)`），没有会话名与发送人。
- 改动：新文件 `internal/events/conversation.go` —— 群名解析缓存（启动 / 重连 `dws chat +conversation-list --page-all`，未覆盖 cid 用 `chat +conversation-info --group` 单查并记 miss）；摘要清洗 `summaryFromBody`（去 HTML / Markdown、媒体占位 `[图片]` / `[文件]` / `[语音]` / `[视频]` / `[表情]`、跳过空行与 `---`）；标题拼装 `composeIMTitle`（群聊「群名 · 发送人：摘要」、私聊「对方：摘要」，总长 120 字内）；启动幂等回填 `backfillIMDisplay`（按段内最新一条消息重算会话名与标题）；`store.IngestIMMessage` 追加消息时刷新 `conversation_name`。前端列表对 IM 不再在元信息重复显示会话名 / 发送人。
- 单测：`TestSummaryFromBody`、`TestComposeIMTitle`、`TestFetchConversationListParsesNames`、`TestFetchGroupTitleParsesInfo`；集成：`TestIngestIMDingTalkDisplayIntegration`（群消息 → 群名 +「悦派对线下告警 · 小普：💔IDRAC 硬盘状态危急」；私聊 →「邮箱助手：[图片]」）。`SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/events/` 全通过。
- 真实数据（kube，59 条旧 IM 事件）：重启后 13 个群 cid 全部由 `conversation-list` 解析为群名，例如「悦派对线下告警 · 小普：S2 - Recovered - 机器负载-内存较高，请关注」「麻将线下服务器告警 · 线下告警：S1 - Triggered - 磁盘需要清理了-利用率达到92%」「监控测试--警告 · Monitor：[图片]」；私聊「邮箱助手：monitor」；消息串「邮箱助手：阿里云计算」带 8 条徽标。重启后三个来源 5 个监听 connected。
- 本地（dws 等待登录）：`conversation-list` 失败时不阻塞，7 条旧群事件回填为「群聊 · 小普：S2 - Triggered - 机器负载-内存较高，请关注」等，未登录重连后再补真实群名。

## 2027-01-02 · 0.16.0 新邮件补全主题 / 发件人 / 正文

- 现象（kube `/ui/events`）：真实新邮件事件全部显示标题「新邮件」、发送人空、正文空，会话名只有收信地址；账本里 `external_id` = `message_id`、`conversation_id` = `email_uid` 都正常。
- 根因：`dws event consume user_mail_message_created --flatten` 的真实载荷只有 `email` / `email_uid` / `message_id`（dws 参考文档也这么写），没有 `subject` / `from` / `summary`，`normalizeMail` 的字段候选全部落空，走了「新邮件」回退。
- 真实详情形状（kube `dws mail message get --email huyi@enjoypartytime.com --id <message_id> --format json`）：`{"success":"true","message":{"subject":"[报警恢复] 应用分组<all-monitor><DiskUsage> 报警恢复 …","from":{"email":"monitor@monitor.aliyun.com","name":"阿里云计算"},"markdownBody":"阿里云监控通知\n\n…","receivedDateTime":"2027-01-01T23:41:00Z","bodyHasMore":false,…}}`——5 封均为 `markdownBody`、无 `body` 字段。
- 改动：`internal/events/mail.go`（`parseMailDetail` / `fetchMailDetail` / `decorateMail` / `backfillMailDetails`）；`handleLine` 的 mail 分支在 `normalizeMail` 后补全再入账（dws 失败退回「新邮件」）；`store.MailEventsForBackfill` / `UpdateEventMailDetail`；服务启动与重新登录后回填旧邮件；`normalizeMail` 的「新邮件」常量收为 `mailFallbackTitle`。
- 单测：`mail_test.go` 6 个（真实详情形状、纯文本 `body` 优先与 `from.email` 回退、命令参数、补全保留邮箱字段与时间、失败 / 未启动 / 已带内容不查 dws、无主题取正文首行与标题截断）；`go test ./internal/events/` 全通过（含既有 IM / OA / 鉴权 / 重连用例）。
- kube 实测（0.16.0，旧二进制备份 `silphium.bak-0.16.0-20270102-0930`）：重启后启动回填把账本里 15 封旧邮件全部补全（`title = '新邮件'` 0 条、`body = ''` 0 条）；`/api/events/items?source=mail` 返回如标题「[报警恢复] 应用分组<all-monitor><DiskUsage> 报警恢复 ，影响haochang-master等1个实例」、发送人「阿里云计算」、正文 1610 字符；三个来源 connected。新到的真实邮件走同一条 `fetchMailDetail` / `applyMailDetail` 链路（入账前补全），待下一封真实新邮件到达时复核。

## 未做 / 待实测

- **真实 dws 事件**：已实测 `im_group` / `im_private` 入账与本人消息回声过滤、新邮件事件入账（15 封真实邮件已按实样补全主题 / 发件人 / 正文，见上文 2027-01-02 节）；仍待真实 @我、OA 待审批创建、以及补全上线后下一封真实新邮件到达时复核。dws 通知已按用户反馈停用（0.13.7），不再验证发送。
- **页面交互逐项点验**：标已读 / 取消已读 / 忽略 / 取消忽略 / 加载更多 / 窄窗（≤960px）单列滚动，本次只做了接口测试与静态页面检查（live 账本为空，没有可点的事件）。
- 侧栏未读角标、批量已读、逐条推送 / 通知规则配置均为「不做」项，未实现。
