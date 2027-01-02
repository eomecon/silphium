# 周报助手（weekly-report）

## 产品说明

**背景**：两个固定截止的真实任务——每周二 18:30 下班后要上报「本周做了哪些和 AI 相关的内容、开发了哪些 AI 相关项目、项目进度如何，不限于技能、MCP」；每周五 14:25 左右要生成周报。素材散在钉钉（事件账本）、办公室 Mac 本机（Alma 活动记录、git 提交）和脑子里（手动补录），到点靠回忆翻记录费时又容易漏。周报助手让这两件事共用一条流水线：定时取材 → 草稿 → 人改 → 复制 / 提交。

用户原话：「每周二 18:30 下班后要上报：本周做了哪些和 AI 相关的内容、开发了哪些 AI 相关项目、项目进度如何，不限于技能、MCP」「每周五 14:25 左右生成周报」（2027-01-02 15:00）；「家里的 macos 就不用上报了, 家里的 macos 主要只是为了开发自己的一些小工具」（2027-01-02 15:24）。

**做成后能做什么**

1. **两套固定节奏的期次，提前把草稿备好**：周二 AI 专项上报（截止周二 18:30）与周五周报（截止周五 14:25）。默认在截止前 1 小时生成草稿（周二 17:30、周五 13:25），打开就能改。期次按截止日期编号：`tuesday-2027-01-05`、`friday-2027-01-08`。
2. **取材窗口是「上一次同类截止 → 本次截止」的 7×24 小时**（`[weekly_report].timezone`，默认 Asia/Shanghai）：周二期的窗口是上周二 18:30 到本周二 18:30；周五期是上周五 14:25 到本周五 14:25。窗口外的素材不取。
3. **四类素材**：
   - **事件账本**：kube 库里窗口内入账的钉钉事件（IM 私聊、群聊、群 @我、OA 审批、邮件；已忽略的事件不进素材）。
   - **办公室 Mac 客户端素材**：Alma 活动记录（每天一份：`alma activity report <日期>`）与 git 提交（`[repo] scan_roots` 下各仓库里、作者是仓库 `user.email` 的提交）。**家里 Mac 不上报**：服务端只收 `[weekly_report].material_clients` 白名单里的设备 token（空 = 全部拒绝）；kube 配置里只列「办公室 Mac」，家里 Mac 的 token 或本机直连上传一律 403。
   - **记忆 / CMDB / 知识库**：只在写草稿时当背景（对齐项目名、称呼），不算本周事实、不进依据。
   - **手动补录**：页面上随时补一条（日期 + 内容），可改、可删；按所选日期属于哪期窗口的日期范围，就出现在哪期。
4. **两份模板**：周二简洁进度口径（三节：本周 AI 相关工作 / AI 项目与进度 / 技能与 MCP）；周五完整周报（四节：本周工作 / 关键产出 / 问题与风险 / 下周计划）。模板是 Markdown 骨架（标题 + `##` 小节 + `<!-- 写作提示 -->`），内置默认两份；在 `~/.silphium/weekly-report/templates/{tuesday,friday}.md` 放同名文件即可覆盖，不用改代码、不用重启。
5. **只依据素材写，不编造**：草稿每条都引素材（页面素材列表里被引用到的标「依据」）；模型引了不存在的素材的条目直接丢弃；**本周窗口内一条素材都没有时不调模型**，草稿只留模板标题、正文留空，并标「空周」。
6. **人改、人确认才发出**：草稿可在页面上当文本改（停 1 秒自动保存，标「已人改」）。出口只有人点：
   - 「复制全文」→ 自己粘到公司入口 → 点「标记已提交」；
   - 配置了 `[weekly_report].send_target`（钉钉个人或群）时多一个「发送到钉钉」按钮 → 弹确认 → 才经 dws 发出（幂等键 `report:<期次 key>`，失败可再点重试）。
   - 没有任何自动发送路径。「重新生成」用最新素材重写正文（先弹确认，人改会被覆盖）。
7. **休眠 / 失败补跑**：网关启动时立刻检查一次，之后每分钟检查；生成时间已到、还没生成的期次要补生成（只补最近一个到期期次，且只在截止后 24 小时内）；生成失败每 2 分钟自动重试（最多 30 次，或截止后 24 小时停止）；页面有「重试生成」「重试发送」。办公室 Mac 客户端每 30 分钟采一次，休眠醒来由 launchd 补跑：从上次成功日（最多回补 6 天）采到今天，失败不推进游标。
8. **周报页 `/ui/reports`**：侧栏主菜单在「事件」下面加「周报」；一体化桌面布局（窗口工具栏 + 左期次列表 + 右草稿与素材）。看状态（生成中 / 待确认 / 已提交 / 生成失败）、改草稿、重新生成、补录 / 改 / 删、复制全文、发送到钉钉、标记已提交。

**做成后干成哪一件事**：周二 17:30、周五 13:25 各有一份按模板写好的草稿，每条都能指出依据；打开「周报」看一眼、改两笔、补一条，点「复制全文」（或「发送到钉钉」）→ 标记已提交，18:30 / 14:25 前交出去。

**已知限制与边界**

- 所有截止时刻、窗口、日期只按 `[weekly_report].timezone`（默认 Asia/Shanghai）判断，服务器本地时区不参与。
- 补跑只补最近一个到期期次，且只在截止后 24 小时内；网关停了一周以上，错过的更早期次不补、不留记录。
- 补录按所选日期落在哪期窗口的日期范围就属于哪期（两期窗口重叠时两期都能看到它），不支持跨期移动；已提交期次不能再补录。
- 已提交的期次只读：草稿、素材区不再提供改 / 重新生成 / 补录 / 发送，只可复制全文。
- 模板覆盖文件写坏（没有 `##` 小节）时回退内置模板并记日志，不让生成失败。
- 本周模型用量（0.17.0 用量归属的周段）暂不进草稿，列为后续候选（先定家里 Mac 的用量算不算上报素材）。

**使用端**：仅 PC 网页（`/ui/reports`）+ 办公室 Mac 命令行（`silphium report collect`，由 LaunchAgent 每 30 分钟拉起）。不做手机专版（窄屏按既有外壳单列堆叠）。

**页面风格**：一体化桌面风格（`docs/design/desktop-style.md`）：窗口工具栏 `.reports-topbar` + 左列表 / 右检查器两栏，1px 细线分区，无卡中卡；间距 / 字号 / 颜色取设计令牌与 4/8 刻度；文案自解释，不写说明书旁白。

**有哪些页面**

| 页面 | 路由 | 职责 | 关键动作 |
|------|------|------|----------|
| 周报 | `/ui/reports` | 看各期周报草稿、依据与状态；到点改完交出去 | 改草稿、重新生成、补录一条 / 改 / 删、复制全文、发送到钉钉、标记已提交 |

**操作清单**

| 操作 | 结果 | 谁可操作 |
|------|------|----------|
| 看期次列表 | 左栏按截止时间倒序（全部 / 周二 / 周五可筛）；每行类型徽标、标题、状态、截止时间 | 本人 |
| 看一期明细 | 右栏：头栏标题 + 状态 + 操作；取材窗口与素材计数；草稿；本期素材（含依据标记） | 本人 |
| 改草稿 | 文本编辑，停 1 秒自动保存，标「已人改」；已提交或生成中不可改（409） | 本人 |
| 重新生成 | 二次确认后以最新素材重写正文（覆盖人改）；已提交不可（409） | 本人 |
| 补录一条 | 日期（默认今天）+ 内容（≤ 2000 字）；日期须在本期窗口内；保存后进本期素材，不自动改草稿 | 本人 |
| 改一条补录 | 只对手动补录可见；可改日期与内容 | 本人 |
| 删一条补录 | 只对手动补录可见；确认后删除 | 本人 |
| 复制全文 | 剪贴板得到当前草稿 Markdown | 本人 |
| 标记已提交 | 期次变「已提交（复制）」、只读 | 本人 |
| 发送到钉钉 | 仅配置了 `send_target` 时出现；确认后经 dws 发送；成功变「已提交（钉钉）」，失败提示可重试 | 本人 |
| 重试生成 | 生成失败期次立即重跑生成 | 本人 |
| 定时生成 / 补跑 | 网关每次启动与每分钟检查到期期次；失败自动重试 | 系统 |
| 客户端取材上传 | 办公室 Mac `silphium report collect` 上传 Alma 活动记录与 git 提交；白名单外设备 403 | 系统（办公室 Mac） |

**做 / 不做与优先级**

| 项 | 级别 | 说明 |
|---|---|---|
| 两套期次（周二 / 周五）到点生成、窗口取材 | 必须 | 含启动补跑、失败重试 |
| 素材四来源 + 家里 Mac 白名单拒绝 | 必须 | 事件账本、办公室 Mac 素材、上下文、手动补录 |
| 两份内置模板 + 文件覆盖 | 必须 | 周二三节、周五四节 |
| 空周留空不编造（不调模型）、无效引用丢弃 | 必须 | |
| 周报页（列表、编辑、素材依据、补录增改删、复制、标记已提交） | 必须 | `/ui/reports` 主菜单第二项 |
| 重新生成（确认覆盖）、重试生成、重试发送 | 必须 | |
| 发送到钉钉（配置 `send_target` 后才出现） | 应该 | 未配置时页面不显示按钮 |
| `silphium report collect` + 上次成功日游标 + `--dry-run` | 必须 | 办公室 Mac 装 LaunchAgent 每 30 分钟 |
| 模板在页面里编辑 | 不做 | 放文件覆盖即可 |
| 自动发送 / 无人确认发出 | 不做 | 硬边界：人确认才发出 |
| 手机专版排版 | 不做 | 仅 PC 网页（窄屏按既有外壳堆叠） |
| 家里 Mac 素材并入上报 | 不做 | 用户口径：家里 Mac 只做个人小工具 |
| 补录跨期移动 | 不做 | 日期落在哪期窗口就属于哪期 |
| 本周用量证据块 | 不做 | 后续候选（口径未定） |

**说明补全**（回复里点名请用户确认）

1. **窗口口径**：取「上次同类截止 → 本次截止」的 7×24 小时（周二 17:30 生成的草稿窗口是上周二 18:30 ~ 本周二 18:30），不是自然周周一到周二。
2. **提前量**：默认提前 1 小时生成（周二 17:30 / 周五 13:25 出草稿），`[weekly_report].lead` 可改。
3. **模板默认版式**：按用户原话的口径内置——周二「本周 AI 相关工作 / AI 项目与进度 / 技能与 MCP」；周五「本周工作 / 关键产出 / 问题与风险 / 下周计划」；用户还没给固定模板，先把默认版式写进模板文件，可覆盖。
4. **出口**：默认「复制全文 → 标记已提交」；钉钉发送只在配置了 `send_target` 后出现（周二上报的交到哪个入口、有没有固定模板，仍待用户补充）。
5. **周报页放侧栏主菜单**（「事件」之下），不放设置——它是人到点要用的东西，不是给 AI 的数据。

## 开发设计

### 选型结论

- **新包 `internal/weeklyreport`**，不塞进 triage：周报有自己的期次、模板与调度；只复用既有模式——gateway 内后台 goroutine（同 `attachTriage`）、`Sources` 三接口（同 `internal/triage/evidence.go` 的 `MemorySearcher` / `CMDBReader` / `KBDocSearcher`）、dws 发送（同 `triage.DwsSender` 的 `dws chat +messages-send --as user … --idempotency-key … --yes`）、`BuildFeatureCompleter(gateway.FeatureReport, …)`（0.17.0 已备好「周报」功能标签，用量归属 `feature=report`）。
- **期次一行一期**：`report_period`，`period_key = <kind>-<截止日期>` 唯一索引；生成、重试、人改、提交都在这一行上，同一期永远只有一行。状态机 `generating → ready | failed`、`failed → generating`（重试）、`ready → submitted`（终态，只出不回）。
- **素材现查不复制**：事件直接读既有 `event_item`（窗口 `occurred_at`），客户端素材与手动补录落新表 `report_material`（`(source, ref)` 唯一，重传覆盖）；生成时把引用到的素材快照进 `report_period.evidence`，之后改素材不影响已生成草稿的依据。
- **调度用 ticker，不引 cron 库**：`Run(ctx)` 启动立刻 tick 一次 + 每 60 秒 tick；`Schedule.DuePeriod(now)` 算「最近一个已到生成时间、且还在截止后 24 小时内」的截止，期次没有记录或 `failed` 就入队生成；在途用内存 map 防重入，DB 唯一索引兜底；启动时把遗留的 `generating` 改成 `failed`（错误「生成中断」）后照常补跑。
- **模板是文件 + 内置兜底**：启动时与每次生成前读 `~/.silphium/weekly-report/templates/{tuesday,friday}.md`（网关进程用户 home 下）；解析出标题行与 `##` 小节（`<!-- -->` 是写作提示，不进草稿正文），`{{date}}` / `{{range}}` 占位；文件不存在或没有 `##` 小节就用内置模板。
- **模型输出结构化 JSON**：按模板小节返回条目与引用（素材编号 `M1…Mn`），服务端校验引用、丢弃引不上素材的条目、渲染 Markdown；空素材不调模型；有素材但所有条目都被丢弃视为生成失败。
- **客户端是命令不是服务**：`silphium report collect` 走远程模式（读 `~/.silphium/config.toml` 的 `[gateway] url` + `token`，头 `X-Silphium-Token`，同 `silphium chat` 远程路径），由 launchd `StartInterval=1800` 拉起；游标 `~/.silphium/report-collector.json`。
- **老项目沿用旧约定**：新增接口挂 `/api/reports/` 前缀，`writeAPIJSON` / `writeAPIError` 直接返回 JSON，不引入公司 API 标准 envelope / errno；前端沿用 `api()` + `useQuery`。

### 同域路径

| 位置 | 改动 |
|------|------|
| `internal/weeklyreport/`（新） | `types.go`（期次、素材、模板、状态常量）；`schedule.go`（截止 / 窗口 / `period_key` / `DuePeriod` / `Next` 纯函数）；`template.go`（两份内置模板、覆盖文件读取、解析与渲染）；`sources.go`（窗口取材：事件 + `report_material`；上下文三接口）；`prompt.go`（提示词、JSON 解析、引用校验）；`service.go`（`Run`、`enqueue`、`generate`、`Regenerate`、`SaveBody`、`Submit`、`Send`、补录增改删、`UploadMaterials`）；`store.go` |
| `internal/gateway/report_api.go`（新） | `ReportService` 接口 + `/api/reports/*` 处理函数（同 `triage_api.go` 的接口注入写法） |
| `internal/gateway/server.go` | `report ReportService` 字段与 `SetReport`；`mux.HandleFunc` 注册 `/api/reports/*`（`/api/events/*` 那一段旁）；上传接口用 0.17.0 guard 放进上下文的 `callerIdentityFrom(r)` 取设备名 |
| `cmd/silphium/gateway.go` | `attachWeeklyReport(srv, db, cfg, mem, kbSvc, cmdbSvc)`：`cfg.WeeklyReport.Enabled` 为真才建；`srv.BuildFeatureCompleter(gateway.FeatureReport, cfg.WeeklyReport.Model, 90*time.Second)`；发送用与 `attachTriage` 同一个 dws 解析结果 `integrations.ResolveDWS(cfg.Events.DwsBin)`；`srv.SetReport(svc)`；`go svc.Run(ctx)` 与 triage 同处启动 |
| `internal/service/config.go` | `WeeklyReportConfig`（`[weekly_report]`）与默认值、校验（见「运行与部署路径」） |
| `cmd/silphium/report.go`（新） | `silphium report collect [--date YYYY-MM-DD] [--since YYYY-MM-DD] [--dry-run]`：采集 Alma 活动记录与 git 提交、上传、游标 |
| `cmd/silphium/main.go` | 子命令 `report` 与 usage |
| `schema/0040_weekly_report.surql`（新） | `report_period`、`report_material` 两张新表与索引（只加新表，幂等） |
| `web/src/pages/ReportsPage.tsx`（新）、`web/src/router.tsx`、`web/src/components/AppShell.tsx`、`web/src/types.ts`、`web/src/styles.css` | `/ui/reports` 周报页；主菜单第二项「周报」；`.reports-*` 样式（窄窗 ≤ 960px 周报页单列堆叠、无横向滚动） |

### 接口轮廓

- **老项目沿用旧约定**：新接口挂 `/api/reports/`，`writeAPIJSON` / `writeAPIError` 直接返回 JSON（错误形如 `{"error":"…"}`），不引入公司 API 标准 envelope / errno；前端沿用 `api()` + `useQuery`；客户端上传走 `X-Silphium-Token`（同远程模式）。
- `[weekly_report].enabled = false` 时：调度不跑，`/api/reports/*` 一律 503 `{"error":"周报助手未启用"}`（同 triage 未启用的口径）。

| 方法与路径 | 用途 | 请求 / 响应要点 |
|------------|------|-----------------|
| `GET /api/reports/periods?limit=30` | 期次列表 + 下一期 | 200：`{"enabled":true,"timezone":"Asia/Shanghai","send_configured":false,"next":{"kind":"tuesday","label":"周二 AI 上报","period_key":"tuesday-2027-01-05","deadline_at":"…","generate_at":"…"},"periods":[{"id":"report_period:…","kind":"tuesday","period_key":"tuesday-2027-01-05","title":"AI 专项上报 · 1 月 5 日","status":"ready","edited":false,"empty_week":false,"deadline_at":"…","window_start":"…","window_end":"…","generated_at":"…","material_count":9,"submitted_at":null,"submitted_via":"","send_state":"not_sent","error":""}]}`；按 `deadline_at` 倒序 |
| `GET /api/reports/periods/{id}` | 一期明细 | 200：`{"period":{…列表字段…,"body":"# …","model":"…","attempts":1,"send_error":"","sent_at":null},"evidence":[{"ref":"git_commit:silphium:a1b2c3d","source":"git_commit","kind":"git_commit","label":"git 提交","occurred_at":"…","title":"…","text":"…"}],"materials":[{"ref":"manual:m-1a2b3c4d","source":"manual","kind":"manual","label":"补录","occurred_at":"…","title":"…","text":"…","device":"","manual":true,"cited":true}],"counts":{"event":5,"alma_activity":2,"git_commit":1,"manual":1,"cited":6,"truncated":false}}` |
| `PUT /api/reports/periods/{id}/body` | 保存人改的正文 | 请求 `{"body":"…"}`；200 `{"body":"…","edited":true,"updated_at":"…"}`；正文 > 64 KiB → 400；`generating` / `submitted` → 409 |
| `POST /api/reports/periods/{id}/regenerate` | 重新生成（覆盖人改） | 202 `{"status":"generating"}`；`submitted` → 409「已提交的期次不能重新生成」；`generating` → 409「草稿还在生成中」；404 |
| `POST /api/reports/periods/{id}/submit` | 标记已提交（复制路径） | 请求 `{"via":"copy"}`；200 返回更新后的 `period`；`status != ready` → 409；已提交 → 409 |
| `POST /api/reports/periods/{id}/send` | 发送到钉钉（人已确认） | 200 `{"status":"submitted","submitted_via":"dingtalk","sent_at":"…"}`；未配置 `send_target` → 400「未配置钉钉发送目标」；`status != ready` → 409；dws 失败 → 502 `{"error":"发送失败：<原因>"}`（期次留 `ready`，`send_state=failed`、`send_error` 已记） |
| `POST /api/reports/periods/{id}/materials` | 补录一条 | 请求 `{"date":"2027-01-04","text":"…"}`；201 返回素材项；日期不在本期窗口 → 400「日期需在取材窗口（M 月 D 日 ~ M 月 D 日）内」；内容空或 > 2000 字 → 400；期次 `submitted` → 409「该期已提交，不再补录」 |
| `PATCH /api/reports/materials/{id}` | 改一条手动补录 | 请求 `{"date":"…","text":"…"}`；200 返回素材项；非 `manual` → 400「只能改手动补录」；404 |
| `DELETE /api/reports/materials/{id}` | 删一条手动补录 | 204；非 `manual` → 400「只能删手动补录」；404 |
| `POST /api/reports/materials` | 客户端上传素材（设备 token） | 请求 `{"items":[{"source":"alma_activity","ref":"2027-01-02","occurred_at":"2027-01-02T00:00:00+08:00","title":"Alma 活动记录 2027-01-02","body":"…"}]}`；200 `{"created":8,"updated":1}`；调用方设备名不在 `material_clients` → 403「设备不在周报素材白名单」；`source` 只收 `alma_activity` / `git_commit`，其它 → 400；单项超限：`title` 截 200 字、`body` 截 32 KiB（按 rune），一次最多 300 条，超出 → 400 |

### 数据模型与约束

新 schema `schema/0040_weekly_report.surql`（只加新表，启动时由 `store.ApplySchema` 幂等应用）：

- **`report_period`**（SCHEMAFULL，一行一期）：
  - `kind` string ASSERT INSIDE `['tuesday','friday']`；`period_key` string（`<kind>-<YYYY-MM-DD>`，截止日期按配置时区）；`deadline_at`、`window_start`、`window_end` datetime（`window_end = deadline_at`，`window_start = deadline_at − 7×24h`）；
  - `status` string DEFAULT `'generating'` ASSERT INSIDE `['generating','ready','failed','submitted']`；
  - `body` string DEFAULT `''`（当前正文，人改后覆盖）；`edited` bool DEFAULT false（人改过）；`empty_week` bool DEFAULT false；
  - `evidence` array DEFAULT `[]`（生成时引用的素材快照：`{ref, source, kind, occurred_at, title, text}`，`text` 截 200 字）；
  - `error` string DEFAULT `''`；`attempts` int DEFAULT 0；`generated_at` option<datetime>；`model` string DEFAULT `''`；
  - `submitted_at` option<datetime>；`submitted_via` string DEFAULT `''` ASSERT INSIDE `['','copy','dingtalk']`；
  - `send_state` string DEFAULT `'not_sent'` ASSERT INSIDE `['not_sent','sent','failed']`；`send_error` string DEFAULT `''`；`sent_at` option<datetime>；
  - `created_at`、`updated_at` datetime DEFAULT `time::now()`；
  - 唯一索引 `report_period_key(period_key)`；普通索引 `report_period_deadline(deadline_at)`。
- **`report_material`**（SCHEMAFULL，客户端素材 + 手动补录）：
  - `source` string ASSERT INSIDE `['alma_activity','git_commit','manual']`；`ref` string；`occurred_at` datetime；`title` string DEFAULT `''`；`body` string DEFAULT `''`；`device` string DEFAULT `''`（上传设备 token 名，手动补录为空串）；`created_at`、`updated_at` datetime DEFAULT `time::now()`；
  - 唯一索引 `report_material_ref(source, ref)`；普通索引 `report_material_occurred(occurred_at)`。
- **素材引用键 `ref`**（草稿依据与素材列表共用）：事件 `event:<event_item 记录 id>`；活动记录 `alma_activity:<YYYY-MM-DD>`（`ref` 字段就是日期）；git 提交 `git_commit:<仓库目录名>:<sha>`（`ref` 字段是 `<仓库目录名>:<sha>`）；手动补录 `manual:m-<8 位 hex>`（`ref` 字段是 `m-<8 位 hex>`）。
- **期次算法（`schedule.go` 纯函数）**：`Deadline(kind, date)` = 该日期的 `tuesday_deadline`（默认 18:30）/ `friday_deadline`（默认 14:25），时区取配置；`DuePeriod(now, kind)` = 满足 `deadline − lead ≤ now < deadline + 24h` 的那个截止（没有则 nil）；`Next(now)` = 第一个 `deadline > now` 的截止；`Window = [deadline − 7×24h, deadline)`。`lead` 默认 `1h`。
- **调度与幂等**：`Run(ctx)` 启动先跑一次 `tick`，然后 60 秒 ticker。`tick`：对两种 kind 各算 `DuePeriod`；期次无记录 → 建行（`generating`，attempts=1）并入队生成；期次 `failed` 且 `attempts < 30` 且距上次 `updated_at` ≥ 2 分钟 → 入队重试（attempts+1）；启动时把 `status = 'generating'` 的历史行改 `failed`（`error` = 生成中断）。在途期次用内存 map 锁住，重复入队丢弃；`period_key` 唯一索引兜底。
- **取材**：事件 = `event_item` 中 `occurred_at ∈ [window_start, window_end)` 且 `status != 'ignored'`，按 `occurred_at` 倒序取最近 300 条；客户端素材（`alma_activity` / `git_commit`）同样按 `occurred_at ∈ [window_start, window_end)`；手动补录（`manual`）按 `occurred_at` 的日期（配置时区）落在 `[window_start 的日期, window_end 的日期]` 闭区间判定（日期粒度）。三类合起来按 `occurred_at` 取最近 300 条；任一超限 `counts.truncated = true`。上下文 = 用素材标题 + 摘要拼的查询文本，调 `Sources.Memory.Recall`、`Sources.CMDB.Search`（`Limit 5`）、`Sources.KB.SearchDocsLimit`（5），取至多 15 条，只进提示词，不进依据。
- **生成**：素材为空（events + report_material 都为 0）→ 不调模型：`empty_week = true`、`body` = 模板标题 + 各 `##` 小节标题（正文留空）、`evidence = []`、`model = ''`、`status = ready`。否则调模型（`Complete`，带 `feature=report` 用量标签），提示词给模板小节与提示、素材清单（每条带编号 `M1…Mn`、来源、时间、标题、正文截 1500 字）与背景段；模型返回 `{"sections":[{"heading":"…","items":[{"text":"…","refs":["M1","M3"]}]}]}`；服务端把 `M#` 映射回素材 `ref`，丢掉解析不到素材的 ref；一条 ref 都不剩的条目整条丢弃；若素材非空但所有条目都被丢弃 → 视为生成失败（error「草稿没有一条引得上素材」）。渲染正文：`# <模板标题>` + 每个 `## <小节>` + `- <条目>`；`evidence` 取所有被引素材的快照（去重保序）；写回 `ready`、`edited=false`、`generated_at=now`、`model=<模型名>`、`error=''`。模型调用或 JSON 解析失败 → `failed`，记 `error`。
- **人改**：`PUT body` 只在 `ready` 时允许：写 `body`、`edited = true`、`updated_at`；不动 `evidence`。
- **提交 / 发送**：`submit` 只从 `ready`：`submitted_at=now`、`submitted_via=copy`。`send` 只从 `ready`：dws 参数 `--text <body>`、`--idempotency-key report:<period_key>`、`--yes`，目标由 `send_target` 解析（`user:<openDingTalkId>` → `--open-dingtalk-id`；`group:<conversationId>` → `--group`）；成功 → `submitted`、`submitted_via=dingtalk`、`send_state=sent`、`sent_at=now`；失败 → 留 `ready`、`send_state=failed`、`send_error`。
- **手动补录**：`POST periods/{id}/materials` 建 `report_material`：`source=manual`、`ref=m-<随机 8 位 hex>`、`occurred_at` = 所选日期 00:00:00（配置时区）、`title` = 内容首行截 80 字、`body` = 内容；校验日期在 `[window_start 的日期, window_end 的日期]` 闭区间内（配置时区）；列表与素材计数按上面的「手动补录按日期」规则并入。`PATCH` 只改 `occurred_at` / `title` / `body`；`DELETE` 只删 `source=manual`。补录不改草稿正文、不改 `evidence`；草稿里是否出现它取决于人点「重新生成」。
- **客户端上传**：`POST /api/reports/materials` 先看 `callerIdentityFrom(r)` 的调用方名称：本机直连（`local`）或设备名不在 `material_clients` → 403；按 `(source, ref)` 先查后写：新建 → `created+1`，已存在 → 覆盖 `occurred_at/title/body/device/updated_at` → `updated+1`；`device` = 调用方设备名。

### 运行与部署路径

- 本机验证：`go test ./internal/weeklyreport/... ./internal/gateway/... ./cmd/silphium/...`、`cd web && bun run typecheck`、`make check`、`make check-ui`、`scripts/check_page_layout.py`、`check_design_thin.py docs/spec/weekly-report/weekly-report.md`、`check_frontend_bdd.py docs/spec/weekly-report/weekly-report.feature.md --page docs/spec/weekly-report/weekly-report.page.md --project .`。
- kube（唯一主脑，调度 + 库 + dws 都在它上面）：`/data/home/kube/.silphium/config.toml` 加（改前备份）：
  ```toml
  [weekly_report]
  enabled = true
  timezone = "Asia/Shanghai"
  lead = "1h"
  model = "ha-gateway/qwen/deepseek-v4.1-flash"   # 空 → 网关 default_model；素材是公司事件，配公司账号
  material_clients = ["办公室 Mac"]                 # 设备 token 名称白名单；默认空 = 全部拒绝
  send_target = ""                                   # 例 "user:<openDingTalkId>" / "group:<conversationId>"；空 = 页面不显示发送
  ```
  升级 kube 二进制并 `silphium gateway restart --host 0.0.0.0 --port 20188`；重启后核对 `GET /api/reports/periods`（`enabled: true`、`next` 指向 2027-01-05 18:30 或 2027-01-08 14:25）、`/ui/reports` 页面能打开。原「事件研判」的 dws 解析与公司模型照旧。
- 模板覆盖（可选）：在 kube 写 `/data/home/kube/.silphium/weekly-report/templates/tuesday.md` / `friday.md`，下次生成即生效，不用重启。
- 办公室 Mac（`dawning`，`~/.local/bin/silphium`）：升到 0.18.0 官方资产；`~/.silphium/config.toml` 保持远程 `[gateway] url = "http://10.0.2.253:20188"` + `token`（办公室 Mac 的 token，名称「办公室 Mac」），加 `[repo] scan_roots = ["<办公室 Mac 的代码根>"]`（以实机为准）；写 LaunchAgent `~/Library/LaunchAgents/com.silphium.report-collect.plist`：`StartInterval = 1800`、`ProgramArguments = ["/Users/dawning/.local/bin/silphium","report","collect"]`、输出到 `~/.silphium/report-collector.log`；先手动跑一次 `silphium report collect --dry-run` 看清单，再跑 `silphium report collect`，在 kube 的 `GET /api/reports/periods/{id}` 里核到 `alma_activity` 与 `git_commit` 素材、`device = "办公室 Mac"`。
- 家里 Mac：不配 `scan_roots` 取材、不装 LaunchAgent；就算手工跑 `silphium report collect` 也被 kube 403 拒。
- 回滚：`enabled = false` + 重启 → 调度停、接口 503、页面显示「周报助手未启用」；新表保留，不影响旧功能。
- 真实草稿预期：部署后下一期是 2027-01-05 周二 17:30 生成（`tuesday-2027-01-05`，窗口 2026-12-29 18:30 ~ 2027-01-05 18:30）；只产生草稿，不自动发送。

### 失败态与边界

- **空周**：窗口内 0 条素材 → 不调模型，`empty_week = true`，草稿只有模板标题与小节标题；页面横幅说明；可照常改、复制、提交。
- **生成失败**：`failed` + `error`；自动重试每 2 分钟、最多 30 次、截止后 24 小时止；页面「重试生成」立即重跑（不受次数限制）。
- **生成中断**：进程重启时 `generating` 行改 `failed`（生成中断），按补跑规则重新入队。
- **无效引用**：模型引的 `M#` 不存在 → 丢弃该 ref；条目无有效 ref → 丢弃；素材非空但全部条目被丢 → 生成失败（不落到「空草稿」）。
- **补录校验**：日期不在窗口 → 400 带窗口日期文案；内容为空 / 超 2000 字 → 400；已提交期次 → 409；改 / 删非手动素材 → 400。
- **只读**：`submitted` 期次 `PUT body` / `regenerate` / `send` / 补录 → 409，`PATCH` / `DELETE` 手动补录仍允许（素材不归期次所有）。
- **发送**：未配 `send_target` → 接口 400、页面不显示按钮；dws 未安装 / 未登录 → 502，页面显示「发送失败：<原因>」并附「去设置 → 集成」链接（沿用 triage 口径）；重试用同一个幂等键。
- **白名单**：`material_clients` 为空 → 全部设备 403；家里 Mac token、本机直连 → 403；客户端传 `manual` 或未知 `source` → 400。
- **上限**：素材事件 300 条、客户端 / 补录 300 条，超出取最近并置 `truncated`；单请求上传 ≤ 300 条；草稿正文 ≤ 64 KiB。
- **时间**：截止 / 窗口 / `occurred_at` 比较全按配置时区；`occurred_at` 存绝对时间（datetime），输出 RFC3339 带 `+08:00`。
- **并发**：同一期同一时刻只跑一次生成（内存 in-flight map）；`period_key` 唯一索引防重复建行。

### 验收对齐与优先级

- P0：`weeklyreport` 包（schedule / template / sources / prompt / service / store）+ `schema/0040`；`/api/reports/*`；gateway 挂载与调度；kube 配置与升级。
- P0：`silphium report collect` 子命令（Alma 活动记录 + git 提交 + 游标 + `--dry-run`）；办公室 Mac 升级与 LaunchAgent；白名单 403。
- P0：周报页 `/ui/reports`（主菜单第二项）：期次列表、编辑器自动保存、素材与依据、补录增改删、重新生成确认、复制全文、标记已提交、发送到钉钉（配置后）、失败与空态。
- P1：`send_target` 钉钉发送（等用户给出口）；模板覆盖文件。
- 单测覆盖：`schedule_test.go`（截止 / 窗口 / DuePeriod 24 小时边界 / Next / 补跑只补最近一期）、`template_test.go`（内置两份模板解析、文件覆盖、写坏回退）、`prompt_test.go`（解析、引用校验、全部丢弃算失败、空周渲染）、`service_test.go`（空周不调模型、补跑、失败重试、只读 409、发送失败重试）、`report_test.go`（取材解析 alma / git 输出、游标、dry-run）。
- 验收证据：单测 + `web typecheck` + 检查脚本；kube 上真生成一期草稿（用 `POST /api/reports/periods/{id}/regenerate` 或等 17:30）核对正文与依据、补录与复制；办公室 Mac 真跑一次 collect 看到素材。

### 设计对说明交叉验证

- 说明第 1 条（两套期次、提前 1 小时生成）→ `schedule.go` 的 `Deadline` / `DuePeriod` / `Next` + `lead` 配置 + `Run` 的 tick。
- 说明第 2 条（7×24 小时窗口）→ `Window = [deadline − 7×24h, deadline)`，取材按 `occurred_at` 落窗。
- 说明第 3 条（四类素材、家里 Mac 403）→ `sources.go`（事件账本 + `report_material` + `Sources` 上下文）+ `POST /api/reports/materials` 的白名单校验 + 手动补录接口。
- 说明第 4 条（两份模板 + 文件覆盖）→ `template.go` 内置 `tuesday` / `friday` 模板与 `~/.silphium/weekly-report/templates/*.md` 覆盖。
- 说明第 5 条（依据、不编造、空周不调模型）→ `prompt.go` 引用校验、丢弃规则；空素材分支直接渲染模板。
- 说明第 6 条（人改、人确认才发出）→ `SaveBody` / `Submit` / `Send` 三个只在人点后触发的接口；没有任何自动发送调用点。
- 说明第 7 条（休眠 / 失败补跑）→ `Run` 启动 tick + 失败重试（2 分钟 × 30 次、截止后 24 小时止）；客户端游标 `~/.silphium/report-collector.json`、最远回补 6 天、失败不推进。
- 说明第 8 条（周报页）→ `ReportsPage.tsx` + `reports.page.md` 页面三层。
- 操作清单的每个动作 → 「接口轮廓」里各接口（看列表 / 明细、PUT body、regenerate、submit、send、补录 POST / PATCH / DELETE、上传）。

### 技术不做

- 不做自动发送、不做定时直发钉钉：发送只有 `POST /api/reports/periods/{id}/send` 一个人工触发的调用点。
- 不做模板页面内编辑（只认文件覆盖）；不做模板版本管理。
- 不做补录跨期移动；不做期次删除 / 归档。
- 不做多用户 / 多租户权限（单用户系统，沿用现有无账号 UI）。
- 不做周段的模型用量证据块（后续候选）；不改 0.17.0 用量报表接口。
- 不做事件素材的复制入库（直接读 `event_item`）；不改事件入账与研判。
- 不清理历史 `report_material`（量小，先不做）。
- 不做手机专版、不做图表。
