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
| A1 | 私聊消息实时入账并通知 | 通过（假 dws） | `TestServiceDwsFlowIntegration`：`o2o_all` 行 → `im_private` + `NotifySent`（通知计数 3） |
| A2 | 群里 @我 入账并通知 | 通过（假 dws） | 同测试：at-me 先到 → `m-2` 记 `im_group_at` + 通知（计数 2） |
| A3 | 群里没 @我 只入账不通知 | 通过（假 dws） | 同测试：group 先到 → `im_group`、通知计数 0；重复 group 行不再通知 |
| A4 | OA 待我审批入账并通知 | 通过（假 dws） | 同测试：`user_oa_approval_task_created` → `oa_approval`（pending）+ 通知（计数 4） |
| A5 | 新邮件入账并通知 | 通过（假 dws） | 同测试：`user_mail_message_created` → `mail` + 通知（计数 5） |
| A6 | 重复推送不重复入账、不重复通知 | 通过 | 集成：唯一 `(source, external_id)`，重复 `m-1` group 后 unread 仍 1、通知仍 1；store 测试重复 `INSERT IGNORE` created=false |
| A7 | 通知失败不影响入账、详情可见原因 | 通过 | store：`MarkNotifyFailed` → `failed` + `notify_error`；gateway 测试与页面读 `notify_state/notify_error` |
| A8 | 列表倒序、来源 / 类型筛选、关键字搜索 | 通过 | `TestStoreEventsIntegration`：顺序 `mail-1,t-1,p-1,m-1`、`source/kind/status/q` 过滤、`limit=2` 两页游标无重叠 |
| A9 | 已读 / 取消已读、忽略 / 取消忽略 | 通过（接口） | store：`SetStatus` 三态迁移与非法值拒绝；页面按钮走同一 `POST …/status`（浏览器未逐项点，见「未做」） |
| A10 | 暂停 / 恢复来源，暂停期间不入账、不补拉 | 通过 | 集成：`SetPaused` 持久化 `paused`、恢复后新起 3 个 IM 监听；live：`POST …/im/pause` → `state=paused`、`…/resume` → `disconnected`（重新尝试拉起 dws） |
| A11 | dws 未安装 / 未登录 / 断开提示 | 未安装：live 实测；未登录：仅代码路径 | live：三源 `disconnected` + 原因 `启动 dws 失败：exec: "dws": executable file not found in $PATH`（mail 另报无法取 UID）；页面顶部提示条 + 来源卡原因。`waiting_login` 由 stderr 的未登录关键字与 30s 重试实现，真实 dws 未登录未实测 |
| A12 | OA 办结后事件标已办、不另通知 | 通过（假 dws） | 集成：`task_finished` → `oa_state=done`、通知计数不变（仍 4）；store：`MarkOADoneByTask` / `MarkOADoneByInstance` |
| A13 | 只积累不回应 | 通过 | 唯一对外写命令是 `notify.go` 的 `dws chat +messages-send --as user --open-dingtalk-id <self> --text … --yes`（`TestDwsNotifierSendsToSelf` 断言参数）；无回复会话 / 群消息的代码路径 |
| A14 | 重启 gateway 后账本仍在、监听恢复、已通知不重复通知 | 部分实测 | live：`make update-local` 重启 gateway（pid 51117 → 62030）后 `/api/events/sources` 200，`paused` 状态跨重启保留（0034 表已应用）；「已通知不重复通知」由唯一索引 + `MarkNotified` 仅 `not_sent` CAS 保证（集成测试第二次 `MarkNotified` 不改 `notified_at`）；真实 dws 重放未测 |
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

## 未做 / 待实测

- **真实 dws 端到端**：本机装 `dws`（`dingtalk-workspace-cli`）并 `dws auth login` 后，按 A1–A15 逐项跑真实钉钉事件；据实样校正 `internal/events/normalize.go` 里的字段候选与 `listener.go` 的命令参数（`+listen-im` / `event consume` / `+messages-send` / `contact user get-self` / `mail mailbox list`）。
- **页面交互逐项点验**：标已读 / 取消已读 / 忽略 / 取消忽略 / 加载更多 / 窄窗（≤960px）单列滚动，本次只做了接口测试与静态页面检查（live 账本为空，没有可点的事件）。
- 侧栏未读角标、批量已读、「通知规则配置」均为「不做」项，未实现。
