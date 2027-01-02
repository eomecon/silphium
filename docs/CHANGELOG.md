# Changelog

## 0.17.0 - 2027-01-02（未发布）

数据库查询支持共享凭据 CI：多台库共用同一套账号密码（如 `db-*.haochang.tv`）时，密码只封存在一个 `credential` CI 的 `cmdb_secret` 里，各 `database` CI 用 `password_secret=cmdb://<credential-ci>/<name>` 引用，轮换只改一处、下次查询即生效。

- CMDB 新增 `credential` 配置项类型：`internal/cmdb/types.go` 的 `TypeCredential` 与 `CITypes`；新迁移 `schema/0037_cmdb_credential.surql` 以 `DEFINE FIELD OVERWRITE` 把 `cmdb_ci.type` 白名单扩到 8 种（`credential`）；Web CMDB 页类型下拉与标签同步（「凭据」）；CMDB 规格 `01-product-design.md` / `02-technical-design.md` 同步。
- 数据库工具派生（`internal/gateway/db_derived.go`）：`password_secret` 从「只能指本 CI」放宽为 `cmdb://<ci-key>/<name>`，`ci-key` 可以是本 CI 或一个 active 的 `credential` CI；新增 `resolveCredentialSpec`——校验被引用 CI 存在、类型为 `credential`、状态 active，有 `host_pattern` attr 时数据库 `address` 必须匹配（glob、大小写不敏感，如 `db-*.haochang.tv`），本 CI 未写 `username` 时继承凭据 CI 的 `username`；`ensureDerivedDBTarget` 按密钥属主 CI 查 `cmdb_secret`，派生账号的 `secret_ref` 指向 `cmdb://<credential-ci>/<name>`，并补一条 `cmdb_link(凭据 CI → access_target, role=credential)` 让 `ResolveSecretForTarget` 放行、`secret_used` 审计能关联凭据 CI 与 target；新迁移 `schema/0038_cmdb_link_credential.surql` 让 `cmdb_link.single_ref` 对 `role=credential` 取 `NONE`（原先唯一索引把这条 link 当成与属主 `role=access` link 冲突而拒写，实测在真库上共享凭据无法解析）；`/api/access/databases` 增 `credential` 字段，`secret_configured` 看密钥属主 CI 的密钥元数据。
- 规格与测试：`docs/spec/db-tool/db-tool.md`（R3、A18、attrs 词汇表与凭据 CI 词汇表、派生流程、列表、迁移）与 `db-tool.feature.md` 增补共享凭据场景；`internal/gateway/db_derived_test.go` 新增 `TestSharedCredentialCI`（共享派生与 link、用户名覆盖与 link 幂等、非法引用四类拒绝、列表展示）。

模型用量归属：每条网关用量带来源（调用方设备 / 功能：对话、研判、周报、自动任务）× 账号归属（个人 / 公司），设备 token 可改名并绑定默认厂商，模型页「用量归属」按来源 × 账号展示并导出月度用量证明（CSV / Markdown）。

- 厂商配置新增 `account`（`personal` 个人 / `company` 公司 / 留空=未标注）与 `default_model`（`internal/service/config.go` 校验；`/api/providers` 透传；厂商弹窗新增「账号归属」选择）；`gateway_usage` 新增 `caller / feature / provider / account` 四列（`schema/0039_usage_attribution.surql`，既有行 `MIGRATE EXISTING ROWS` 补空串归「未标注」），落库当时快照厂商账号。
- 调用方由鉴权 guard 解析（`internal/gateway/server.go`）：设备 token → 该 token 名称（`TokenRecord.Caller`），本机回环 → `local`，静态 token → `token`；代理请求功能默认 `chat`，`X-Silphium-Feature` 头可声明 `chat|triage|report|auto`（未知值按 chat，转发前剥离）；后台 completer（`BuildFeatureCompleter`，研判打 `triage`）在 `llm.Reply.Usage` 解析上游 usage 后写入 `caller=local`、对应 feature 的用量。
- 设备默认厂商绑定：token 记录新增 `default_provider`；虚拟模型 `silphium` 或空模型在 token 绑定厂商时走该厂商 `default_model`（未设取首个启用模型），显式 `<厂商>/<模型>` 或精确模型名覆盖绑定；绑定厂商不存在 / 已禁用 / 无可用模型返回 503 并说明，不静默回退；`auto_route` 不受影响。CLI `silphium gateway tokens list` 显示绑定列，新增 `tokens rename <id> <name>`、`tokens bind <id> <provider|->`（校验厂商存在）；token 名称即报表里的「来源」。
- 保留与月度报表：`gateway_usage` 30 天原始明细超期时先按天 × 维度以绝对值和覆盖写永久表 `gateway_usage_daily`（一天一个事务：删旧日汇总 → 写新 → 删该天明细，幂等）再删明细；`store.GatewayUsageMonth` 按天优先日汇总、没有日汇总才取原始明细，不重不漏。新增 `GET /api/usage/report?month=YYYY-MM`（账号汇总 / 占比 / 结论句 / 明细）与 `GET /api/usage/export?month=&format=csv|md`（附件下载；CSV 带 BOM；Markdown 含账号汇总、结论、明细与脚注）。
- 模型页新增「用量归属」区（`ModelsPage.tsx`）：月份选择（近 6 个月）、个人 / 公司 / 未标注三块汇总、结论句、按功能拆分与 账号 × 来源 × 功能 × 厂商 × 模型 明细表、导出 CSV / 导出 Markdown 下载；`styles.css` 新增 `.usage-*`。规格三层 `docs/spec/usage/`、验收记录 `docs/usage/acceptance.md`、`docs/spec/_index.md` 同步；已知限制：网关内置网页对话与记忆抽取的直连调用暂不入账（报表脚注说明）。
- 测试：`internal/gateway/usage_attribution_test.go`（守护进程身份与绑定解析、显式覆盖、不可用报错、feature 头、featureCompleter 落库、报表聚合与结论、CSV / Markdown 渲染、月份解析、两个端点）、`tokens` 增补（改名 / 绑定 / 未知 id / Caller 回退）、`internal/llm/complete_test.go`（解析 usage）、`internal/store/gateway_usage_test.go` 集成 `TestGatewayUsageRollupAndMonth`（滚动汇总幂等、按天去重、最近明细）。

## 0.16.0 - 2027-01-02

首页与左侧栏简化、事件页收干净：首页 `/ui/` 只留 `hello world`，删除钉钉三步引导卡；左侧主菜单只保留「事件」，其余 8 个页面（工作区、任务、机器人、工具、知识库、访问、CMDB、项目）迁入「设置」，设置菜单分「平台」（集成、模型、观测、调试）与「AI 的数据」两组；路由不变，迁入页照旧直达。这是首页简化的第一版，后续可能继续修订。

- 侧栏 `AppShell.tsx`：`isSettings` 扩到 8 个迁入路由（`/ui/chat`、`/ui/work`、`/ui/bots`、`/ui/tools`、`/ui/knowledge`、`/ui/access`、`/ui/cmdb`、`/ui/projects`）与 `/settings/*`；主菜单只剩「事件」；设置菜单分两组（`.side-nav-group` + `.side-nav-group-label`，组标题「平台」「AI 的数据」，窄栏 12px 居中、展开栏 12px 左对齐）；页脚 tooltip 改为「主页：回到首页」「设置：平台接入与 AI 数据」；`document.title` 补上原先漏掉的 CMDB 分支（`/ui/cmdb` 标题为「CMDB · Silphium Gateway」）。
- 首页 `HomePage.tsx`：删掉钉钉引导卡组件与 `listIntegrations` 查询，只渲染 hello world；`styles.css` 删除 `.home-page-guide` / `.home-guide*`，新增 `.side-nav-group*`。
- 规格：新增 [home/home.md](spec/home/home.md) 三层（产品说明 + 开发设计、行为场景、页面三层）；integrations 三层去掉首页引导（原 R7 划掉、场景改为首页不显示引导卡、页面三层去掉首页引导）；`events.md` / `events.page.md` 与 `docs/spec/_index.md` 同步。
- 不改路由、不改任何迁入页 / 集成页 / 后端接口；`/api/integrations` 保留。
- 事件页 `EventsPage.tsx`：去掉页面顶部「钉钉 IM / OA 审批 / 新邮件」三张大来源卡，改为事件列表头「事件」旁一个轻量状态按钮（状态圆点 + 汇总文字 来源正常 / 来源待处理 · N / 来源异常 · N + 小三角，12px、透明底）；点开浮层看三源状态徽标、原因、最近事件时间与「暂停 / 恢复」，Esc 或点浮层外收起；`styles.css` 删除 `.events-sources*` 卡片样式，新增 `.events-source-btn` / `.events-source-pop` 等；已暂停徽标由 warn 改中性。规格 `events.page.md` / `events.feature.md` / `events.md` 同步。
- 事件页改为原生桌面分栏工作区（`docs/design/desktop-style.md`）：左栏 = 筛选条 + 事件列表，右栏 = 详情检查器，中间 1px 分割线，外框唯一、高度贴合窗口，两栏各自滚动；筛选条重排为两行 28px 紧凑控件（第 1 行分段状态切换 + 搜索框，第 2 行来源 / 类型 / 研判三个等宽下拉，有筛选时出现「清除」），去掉外框卡片；事件列表从带 7px 间隙的圆角卡片改为 1px 细线分隔的密集行（行高约 62px，hover 浅填充，选中 accent-soft + 2px 强调条）；右栏检查器去掉独立边框 / 阴影 / 大圆角，空态取消虚线框居中；`events.page.md` / `events.feature.md` 同步。
- 事件页顶部「事件」升级为桌面窗口工具栏（工作区自带，替代通用 `PageHeader`，跨两栏一行 43px）：左标题 + 问号 tooltip → 分段状态切换 → 来源 / 类型 / 研判下拉（有筛选出现「清除」）→ 搜索框 → 右侧未读计数 · 来源状态按钮；原来左栏里的独立筛选条与列表头里的来源状态按钮并入工具栏；dws 未安装 / 等待登录不再占整行提示条，收进来源状态浮层顶部的提示行（带「前往平台集成下载 / 登录」链接），页面级提示条只剩服务未启用 / 加载事件失败 / 加载来源状态失败；工作区高度改为贴合视口 `calc(100dvh - 48px)`（每条页面级提示扣 56px）；`scripts/check_page_layout.py` 认可窗口工具栏写法（`.events-topbar` + `h1` + `.page-help` + `Tooltip`）；`events.page.md` / `events.feature.md` / `events.md` / `docs/design/desktop-style.md` 同步。
- IM 事件标题改成钉钉会话口径并显示用户 / 群组名（`internal/events/conversation.go`）：群聊标题「群名 · 发送人：摘要」、私聊「对方：摘要」，摘要取最新消息首个有效行并清洗 Markdown / HTML 修饰（`#### <font …>` → 纯文字，`[图片消息](mediaId=…)` / `![image](…)` → `[图片]`，文件 / 语音 / 视频同理）；群名由事件服务启动 / 重连时跑 `dws chat +conversation-list --page-all --format json` 缓存 `conversation_id → 群名`，未覆盖的 cid 再用 `dws chat +conversation-info --group <cid>` 单查（失败记 miss 不反复调），拿不到时回退「群聊」；每次启动按段内最新消息回填已有 IM 事件的会话名与标题（幂等），旧事件同样显示群名与钉钉式标题（本地未登录 dws 时旧事件回填为「群聊 · 发送人：摘要」）；`store.IngestIMMessage` 追加消息时同步刷新 `conversation_name`；列表行元信息对 IM 不再重复显示会话名 / 发送人（标题里已有），非 IM 仍显示发送人 · 会话；新增 `conversation_test.go` 单测与 `TestIngestIMDingTalkDisplayIntegration`；`events.md` / `events.page.md` / `events.feature.md` 同步。
- 事件页窄窗不再整页长滚动：`@media (max-width:960px)` 不再把外壳放开成 `height:auto; overflow:visible`，保持 `100dvh; overflow:hidden` 单列三行 `top / list / detail`——列表 `max-height:min(480px,38dvh)`、详情占剩余高度，两者各自内滚，详情头栏仍吸顶；Alma 侧栏预览（736×790）点开长邮件后整页 `scrollHeight` 从 4179px 回到 790px；`desktop-style.md` / `events.page.md` / `events.feature.md` 同步。
- 新邮件事件补全主题 / 发件人 / 正文（`internal/events/mail.go`）：dws 新邮件事件（`user_mail_message_created --flatten`）的真实载荷只有 `email` / `email_uid` / `message_id`，此前每封邮件都记成标题「新邮件」、发送人与正文为空；现在入账前用 `dws mail message get --email <email> --id <message_id> --format json` 取 `subject`、`from`（`name` 优先，空则 `email`）、正文（`body` 优先，空则 `markdownBody`，按 `MaxBodyBytes` 截断），失败仍按「新邮件」入账；服务启动 / 重新登录后把标题为「新邮件」或发送人 / 正文为空的旧邮件幂等回填（`store.MailEventsForBackfill` / `UpdateEventMailDetail`）；新增 `mail_test.go`。
- 事件页改为一体化桌面布局，不再是「带外框的大卡片」：`.page.events-page` 抹掉外边距、改成 `100dvh` 的整窗 Flex 容器，工作区从侧栏 1px 分界线（`.app.app-flush .sidebar::after` 把投影换成 `var(--border)` 实线）一直铺到窗口右缘与底缘，`.events-layout` 去掉外框、圆角和固定高度扣减，直接 `flex:1` 占满；左栏列表用新主题令牌 `--pane-list`（暗 `#171715` / 亮 `#f6f5f0`）比右栏面板深一档，列表行改整幅满宽（padding `11px 14px`、圆角 0、hover `var(--hover)`、行间 60% 细线），列表头改显示当前视图名（全部事件 / 未读 / 已读 / 已忽略）+ 条数；右栏详情头栏改为吸顶检查器头（标题 +「标为已读 / 忽略」常驻），正文 `.events-body` 去掉边框与 `max-height` 按文档读，元信息 / 正文 / 研判限宽 900px；工具栏不再放「设置」入口（侧栏左下角已有常驻入口，避免重复），单行高 47px、标题 16px；页面级 `.notice` 改为工具栏上方的整幅通栏条；≤960px 工具栏吸顶、详情头栏不吸顶、`scroll-margin-top` 让出工具栏高度；`docs/spec/events/events.page.md` / `events.feature.md` / `docs/design/desktop-style.md` 同步。

## 0.15.0 - 2027-01-01

平台集成新增「退出登录」：在设置 → 平台集成页点「退出登录」并确认后，清除本机钉钉登录态，事件收件箱停止监听、本机不再接收钉钉消息，已有事件与研判一条不动；重新点「登录钉钉」成功后监听恢复。同时补上登录态失效提示（登录过期无法刷新时页面改为「需要重新登录」并可重新发起登录）、dws / npm 探测覆盖 nvm 目录、npm 失败原因提取，并修正 doctor 对 0036 新表 / 新索引的误报。

- 后端 `internal/integrations`：`Service.Logout`（先取消等待中的登录任务；未安装 / 未登录幂等返回；否则 30 秒超时运行固定 `dws auth logout`；成功清探测缓存、登录任务归零、调 `OnLoggedOut`；失败 `ErrLogoutFailed`）；新增 `Options.OnLoggedOut`。
- 事件收件箱 `internal/events`：`HaltForLogout` 停全部监听并等待退出，未暂停来源置 `waiting_login` +「已退出登录：在平台集成页点「登录钉钉」恢复接收」，`halted` 后不重试、`Reconnect` 也不重起；`ResumeAfterLogin` 清 `halted` 后重连；暂停来源保持 `paused`。
- gateway：`POST /api/integrations/{id}/logout` → 200 `{"item": Integration}`；未知 id 404；退出失败 502 `{"error":"退出登录失败：<原因>"}`；`OnAuthorized → ResumeAfterLogin`、`OnLoggedOut → HaltForLogout`。
- 登录态失效提示（R12）：`events.Service.AuthStale()` 识别「dws 探到已登录但监听已因认证失败停在等待登录」；集成视图带 `reauth_required=true` 时徽标改「需要重新登录」、账号标「（登录已失效）」、主按钮改「重新登录」，首页引导卡同步显示；此时 `POST /api/integrations/{id}/login` 不再因 `logged_in=true` 短路。主动退出登录造成的等待登录不算失效。
- 探测与安装：dws / npm 路径探测覆盖 nvm 目录（`$NVM_BIN`、`$NVM_DIR`、`$XDG_CONFIG_HOME/nvm`、`~/.nvm`、`~/.config/nvm` 下 `versions/node/*/bin`，新版本优先），npm 优先用 nvm 的，dws / npm 子进程 PATH 前置 dws 所在目录；npm 失败原因取输出里的 `Error:` 行。
- doctor：schema 必查表 / 索引补上 0036 新增的 `event_item_conv`、`event_message`、`event_maintenance` 及其索引（`triage_case_event_idx` 等），不再误报 schema 不完整。
- Web：已登录区「退出登录」次按钮 + 二次确认框（「取消」/「确认退出」、Esc / 遮罩关闭、确认中「退出中…」、失败框内提示）；成功后状态变未登录、吐司「已退出钉钉登录」。
- 规格：integrations 三层同步（R11 + 开发设计「退出登录修订」+ 7 条场景 + 页面确认框；R12 登录态失效提示）、验收记录、`_index.md` 任务清单。

## 0.14.0 - 2027-01-01

本版汇总 0.13.6、0.13.7 两个补丁与 0.14.0 特性：事件收件箱改为「只入账，不逐条推送」并忽略本人发出的消息；新增「事件研判」（triage）——事件入账后先由 AI 研判、人再决定，采纳后可经钉钉发送答复；IM 消息改为按会话聚合成一段事件，段安静 3 分钟后研判整段。

### 0.14.0 事件研判与 IM 按会话聚合

这一版新增「事件研判」（triage）：钉钉来的事件入账后，AI 先按归类、依据、草稿、量化指标、验收清单给出一张结构化研判卡，人扫一眼决定采纳 / 纠正 / 忽略，采纳后可点「发送答复」经钉钉发回原会话——从不自动发送、不自动执行。同时把 IM 事件从「一条消息一个事件」改为「一段会话一个事件」：私聊按对方、群聊按群，相邻消息间隔不超过 45 分钟并成一段，段安静 3 分钟后研判整段；旧账本一次性清空不回溯。另记录平台定位稿（[docs/positioning.md](positioning.md)：从编程平台转为解放双手、可监测的工作台 / 个人工作助手）。

**事件研判（triage）**

- **`internal/triage`**：`Service` + `Store`（SurrealDB，schema `0035_triage.surql`：`triage` 研判卡、`triage_case` 结案账本只增不改）。后台队列按事件入队：IM 段安静 3 分钟（`Options.Quiet`）才研判整段，邮件 / OA 入账即研判；范围 `im_private` / `im_group_at` / `mail` / `oa_approval`，`im_group` 不研判；已结案不自动入队。提示词把整段消息按时间逐条交给模型，模型只回归类 / `ref_id` / 说明 / 草稿 / 判定；依据的值与版本、量化指标（近 7 天 / 近 30 天 / 累计同类计数、连续出现天数、上次同类结案、依据源值对比）一律由代码从账本现查回填，不靠模型。
- **验收脚本**（代码执行，固定五项）：C1 结构合规、C2 引用存在、C3 事实一致（草稿里的具体值能在所引依据原文找到）、C4 源值未变、C5 判定有据；任一项失败标「验收未过」并列出失败项，判定按「不知道」处理，研判不丢弃。
- **人的决定与结案**：采纳 / 纠正 / 忽略；纠正须至少改一项（草稿、归类或判定），否则 400「纠正至少需要修改一项（草稿、归类或判定）」；忽略只记 `triage.decision=ignored` 不写案例账本；结案写最终答复、AI 判定与验收结果、依据快照、指标快照；同类计数按段去重并排除自身。
- **发送答复（人点才发）**：仅采纳或纠正后可发，只走 `Service.Send` 一条路径，目标只取自事件（私聊回该私聊、群 @我 回该群），以事件 ID 作 dws `--idempotency-key`；`mail` / `oa_approval` 只出草稿 / 建议，不代发、不代批；发送状态 未发送 / 已发送 / 失败（可重试）。
- **配置与接口**：`[triage]` 可选，`enabled` 默认 true，`model` 空则用 gateway 默认对话模型，disabled 时相关接口 503。`GET /api/triage/items/{eventId}`、`POST /api/triage/items/{eventId}/rerun`、`POST /api/triage/items/{eventId}/decision`、`POST /api/triage/items/{eventId}/send`。gateway 启动挂载 triage 服务并在事件入账回调时入队。
- **Web（`/ui/events` 事件详情卡）**：研判区——状态、归类、依据、草稿、结构化指标、验收清单、AI 判定、决定按钮（采纳 / 纠正 / 忽略）、重新研判、发送答复与发送状态；「有新消息」徽标，已结案段有新消息时显示「重新研判」；列表行显示研判状态并加「研判」筛选；样式沿用事件页令牌。

**IM 按会话聚合（events，规格修订）**

- **一段会话一个事件**：`events.Store.IngestIMMessage` 按 `(im, message_id)` 去重，私聊按对方、群聊按群聚段——与最新一段相邻间隔 ≤ 45 分钟（`IMSegmentWindow`）追进同段（`message_count` 累加、`occurred_at` / `title` / `body` / 发送人换最新一条、回到未读），否则开新段；本人消息不入段；已有消息再被 @我 监听送来只置 `mentioned=true`，群段整段升为 `im_group_at`。段内消息落新表 `event_message`（schema `0036_im_aggregation.surql`，`(source, external_id)` 唯一），`event_item` 加 `message_count`。
- **旧账本一次性清空**：`events.ClearLegacyLedger` 以 `event_maintenance.im_aggregation_v1` 标记，gateway 启动时只清一次 `event_item` / `event_message` / `triage` / `triage_case`，不回溯。
- **接口**：`Event` JSON 加 `message_count`，`GET /api/events/items/{id}` 返回整段 `messages`（按时间升序，带 @我 标记）；列表 `q` 搜索命中段内任意消息；`/api/events/items` 带 `triage_has_new`（`event.message_count > triage.message_count`）。
- **研判侧联动**：段内新消息重置安静计时；未结案的段安静后自动重研判整段（新行 `current=true`，旧行保留 `current=false`）；已结案的段有新消息只追加并标「有新消息」，不自动研判，人点「重新研判」可重开并留档旧结案；`triage_case.event_id` 由唯一改为普通索引 `triage_case_event_idx`（同一段可多次结案）。
- **Web**：事件列表行显示「N 条」；详情显示整段消息，@我 的消息带小徽标；研判卡与事件详情「有新消息」提示同步。
- **规格与定位**：`docs/spec/triage/` 三层（产品说明 / 行为场景 / 页面）、`docs/spec/events/` 三层 IM 聚合修订、`docs/positioning.md` 平台定位稿。

### 0.13.7 - 2027-01-01

事件收件箱改为「只入账，不逐条推送」，并堵住通知回声的自循环。

- 去掉逐条通知：0.13.6 让真实通知发得出去后，每条私聊 / @我 / OA / 新邮件都会经 `dws` 给本人再发一条钉钉消息——原消息已在钉钉里，等于每件事收到两遍；且以本人身份发出的通知会被 IM 监听器当成新的私聊事件收回，再次推送，形成回声循环。事件只入账，不再向钉钉发任何消息；`notify.go`（`Notifier` / `dwsNotifier` / `notifyText`）删除，dws 只用于长连接监听。
- 忽略本人发出的消息：`ingestIM` 丢弃发送人 openDingTalkId 等于本人（`[events].self_open_dingtalk_id` 或 `dws contact user get-self`）的 IM 事件，不入账、不通知。
- 保留 `notify_state` 字段作历史记录：旧版推送过的显示「已发送（旧版）/ 失败」，新事件为「不推送（只入账）」；详情「通知」tooltip 与类型提示同步改写，不再提「命中规则通知」。
- 规格 / 行为场景 / 页面三层 / README 中英 / 验收记录同步；清理账本里 19 条本人发出的回声记录。

### 0.13.6 - 2027-01-01

按真实私聊事件校正钉钉通知发送。

- 事件通知：`dws chat +messages-send` 在非交互环境必须带 `--yes`（否则 dws 以 exit 3 要求交互确认，真实私聊事件首条通知失败即因此）；`internal/events/notify.go` 追加 `--yes`，单测与 `docs/spec/events/events.md` 同步。
- 验收记录：`docs/events/acceptance.md` 记下真实 `im_private` 事件入账字段解析结果与通知修复。

## 0.13.5 - 2027-01-01

本版汇总 0.13.1–0.13.5 五个补丁：按真实 dws 输出校正平台集成账号解析、事件标题与正文按 Markdown 渲染、/ui 页面外壳铺满主区并改为单行页头、六页与侧栏统一 tooltip，以及「只展示真正需要的内容」清理常驻说明与零值噪音。

### 0.13.5 内容优先

按「只展示真正需要的内容」清理常驻说明与零值噪音。

- 工具：删掉工具条两条常驻说明（Skill 安装、MCP 启动/注册）与新建 MCP 弹窗说明，改为标题旁 `?`（`HelpTip`）tooltip；空态文案收紧。
- 项目：删掉「repo-map 摘要只统计定义」「地图预览等价于 repo_map…」「符号搜索等价于…」「近 7 天调用统计口径」「外部接入命令」五段常驻说明与页脚口径注，收进四个区块标题旁 `?` tooltip；概览里「内置接入」不再复述括号说明；详情空态只留一句标题；空列表引导压成一句。
- CMDB / 访问：详情与列表空态去掉解释段；访问页零计数的状态筛选（待审批 / 活跃 / 待处理 / 已中断）不再显示，当前选中项即使清零仍保留。
- 知识库：记忆卡的引用 / 注入 / 抓取 / 有效 / 失效计数为 0 时不显示，只留有值指标与创建时间。
- 防再犯：`docs/design/frontend-layout.md` 新增「内容优先：不展示无用的说明」六条；新增 `HelpTip.tsx` 并纳入布局守卫（必须走 `Tooltip`）；移除不再使用的 `.tools-toolbar-desc` / `.tools-modal-desc` 样式。

### 0.13.4 - 2027-01-01

按「高效前端靠渐进披露」继续优化：页头用途说明收进 tooltip，六页与侧栏的状态、口径、截断值补上统一 tooltip。

- 新增 `web/src/components/Tooltip.tsx`：无依赖、portal 到 body 的 `position:fixed` 气泡（不被滚动容器裁剪，贴边翻转并在视口内夹紧）；悬停 260ms / 聚焦立即显示，失焦 / Esc / 滚动 / 缩放关闭；`role="tooltip"` + 触发器 `aria-describedby`；非交互触发器自动可 Tab 聚焦（`focusable={false}` 用于按钮内部徽标，避免嵌套 Tab 停靠点）。`.tip-bubble` / `.tip-anchor` / `.has-tip` 样式。
- `PageHeader`：页面用途不再常驻一行，改为标题旁 `.page-help` 问号按钮（悬停 / 聚焦时以 `.tip-bubble` 显示原用途说明）；页头只剩「标题 + ? + 右侧状态 / 计数 / 标签页」。
- 侧栏 `AppShell`：15 个导航项补「名称：一句话用途」tooltip（收起态图标同样有说明），侧栏折叠 / 主题按钮的原生 `title` 换成同款 tooltip。
- 六页 tooltip：工具（Skill / MCP 徽标含义、传输方式、启用状态、被截断的来源 / 路径 / endpoint）；知识库（6 个 KPI 口径；记忆卡 5 个指标合成一个 tooltip）；访问（8 种会话状态、3 种操作效果、协议 / 模式、输出已截断、目标全名）；CMDB（active/retired、修订号、来源 manual/discovered/imported、truncated）；项目（内置接入、近 7 天调用次数、路径全名、目录 / Git 徽标）；事件（来源状态含义、未读口径、事件类型是否通知、OA 待处理 / 已办、通知规则）。
- 防再犯：`docs/design/frontend-layout.md` 新增「高效前端的布局要点」与 tooltip 规则（该用 / 不该用 / 键盘可达 / 不与原生 title 叠加）；`scripts/check_page_layout.py` 增查 `PageHeader` 必须走 `<Tooltip>`、`Tooltip.tsx` 保留 `role="tooltip"` 与 `aria-describedby`、`.tip-anchor` / `.tip-bubble` 样式存在。
- 规格与验收：`events.page.md` 的页头 / 来源状态区 / 详情卡 / Tooltip 样式行更新；`events.feature.md` 新增「补充说明走 tooltip」场景；`docs/events/acceptance.md` 记录实测。

### 0.13.3 - 2027-01-01

修订 /ui 页面外壳与布局。工具、知识库、访问、CMDB、项目、事件六页同时存在同一个问题：顶部三行页头（eyebrow + 标题 + 用途说明，约 93px）右侧空着；`.page` 居中限宽 1240px（工具页 1180），1728 宽的窗口里左右各空出约 216px，内容里的网格和详情卡也跟着变窄。

- **共享页头** `web/src/components/PageHeader.tsx`：`title` + 一句 `desc` + 可选 `right`（本页状态 / 计数 / 标签页 / 主操作）。十个使用 `.page` 的页面（工具、知识库、访问、CMDB、项目、事件、模型、调试、观测、平台集成）全部改用它，不再写 eyebrow。
- **`web/src/styles.css`**：`.page{width:100%;max-width:none;margin:0;padding:16px 24px 32px}`，删除 `.tools-page` 1180 上限与 `.tools-head` 特例；`.page-head` 改为单行（`.page-head-main` 内标题 20px 与说明 12px 同基线，`.page-status` 横向 flex 靠右，≤ 820px 换到标题下方左对齐）；`@media (min-width:1500px)` 下 `.kb-memory-list` 两列、`.access-kv` / `.cmdb-kv` / `.events-kv` 排成两对一行。
- **防再犯**：`docs/design/frontend-layout.md` 布局约定（页面铺满主区、单行 `PageHeader`、内容自己撑开、两档宽度验证）；`scripts/check_page_layout.py` 静态守卫（渲染 `.page` 的页面必须用 `<PageHeader>`、不许手写 `page-head` 或 `eyebrow`、`.page` / `.*-page` 不得带 < 1600px 的 `max-width` 或 `margin:…auto`、基础 `.page` / `.page-head` 规则保持约定形态）；新增 `make check-ui`、CI check 任务新增「Page-shell layout guard」步骤、`AGENTS.md` 新增「Frontend pages (/ui)」小节。
- **规格与验收**：`docs/spec/events/events.page.md` 的页头 / 样式层 / 详情元信息更新；`events.feature.md` 新增「宽屏下页面铺满主区且页头单行」场景；`docs/events/acceptance.md` 记录 1728 实测。

### 0.13.2 - 2027-01-01

修订事件页标题与正文渲染。

- `web/src/components/Markdown.tsx`：行内渲染支持钉钉常用 `<font color="…">…</font>`（颜色限 `#` 十六进制或字母颜色名，未闭合时丢开标签保留文字）与 `<br>`；新增导出 `InlineMarkdown`（标题行内渲染：去掉开头 `####` 等标题标记、换行折叠）。
- `web/src/pages/EventsPage.tsx`：事件列表与详情标题改用 `InlineMarkdown`，不再露出 `####` 与 `<font …>`；详情正文改用 Markdown 渲染（`.events-body.md-content`），不再显示原始 `**` / `---` / 列表标记；空正文显示「（无正文）」。

### 0.13.1 - 2027-01-01

按真实钉钉登录后的 `dws` 输出校正平台集成账号解析。

- `internal/integrations`：`dws auth status` 已登录实样键为 `user_name` / `corp_name` / `user_id`（snake_case，无 `openDingTalkId`），账号解析把实测键放最前；已登录且缺 open ID / 姓名 / 企业时补调 `dws contact user get-self --format json`（`result[0].orgEmployeeModel.openDingTalkId`，`orgUserName` / `orgName` 兜底）填充 `account`。真实登录后集成页显示「胡毅 · 重庆悦派对信息科技有限公司」，首页引导消失，事件收件箱五个监听全部 `connected`。

## 0.13.0 - 2027-01-01

这一版新增「平台集成」（integrations）：设置侧栏多一个「集成」页，第一个平台是钉钉——网页上看清本机 `dws` 装没装、钉钉登没登，点按钮发起下载（npm 全局安装 `dingtalk-workspace-cli`）与登录（`dws auth login` 授权链接，可取消、超时提示）；首页在 dws 未下载或钉钉未登录时给出分步引导。下载或登录成功后事件收件箱的监听自动换路径 / 重连。另按 dws v1.0.74 实测校正了事件收件箱 IM 监听的参数。

**平台集成（integrations）**

- **`internal/integrations`**：`Service`（不落库，状态来自实时探测 + 内存任务）——探测 dws 可执行文件（`[events].dws_bin` → PATH → `npm prefix -g` 的 bin 目录 → 常见安装目录）、`dws --version` 版本、`dws auth status --readonly --format json` 登录态与账号（候选键容错递归查找）；探测结果缓存 2 秒。下载任务运行 `npm install -g dingtalk-workspace-cli --no-audit --no-fund`（10 分钟超时、输出只留尾部 8 KiB、失败取最后一个非空行、找不到 npm 提示先装 Node.js、运行中重复发起幂等）。登录任务运行 `dws auth login --recommend --no-browser`，逐行抓取 `https://login.dingtalk.com/...` 授权链接（及可选授权码），退出后复核登录态：已登录 → `authorized` 并触发事件监听重连；未登录 / 非零退出 → `failed` 带原因；5 分钟超时 → `timeout`；可 `CancelLogin` 终止子进程组。
- **事件收件箱联动**：`events.Service` 新增 `SetBin`（换 dws 路径，监听与通知器都读当前 bin）与 `Reconnect`（重新解析 self ID / 邮箱 UID，逐个重起未暂停来源的监听；与 pause / resume 用 `opsMu` 串行化）；`attachEvents` 启动时先用 `integrations.ResolveDWS` 把 `dws_bin` 解析成绝对路径；gateway 关停时 `integrations.Stop()` 终止进行中的下载 / 登录子进程（最多等 3 秒）。
- **接口**：`GET /api/integrations`、`GET /api/integrations/{id}`、`POST /api/integrations/{id}/install`、`POST /api/integrations/{id}/login`、`POST /api/integrations/{id}/login/cancel`；未知 id 404 `未知集成`、未下载 dws 发起登录 400 `未找到 dws，请先下载`、没有等待中的登录取消 400 `没有等待中的登录`、服务未挂载 503 `平台集成服务未启用`。只执行固定命令与参数，不读请求体；不读取、不保存任何 token；不新增配置项（复用 `[events].dws_bin`）。
- **Web**：设置侧栏新增「集成」（标题「集成 · Silphium Gateway」），路由 `/ui/settings/integrations`——钉钉集成卡（已下载 / 未下载、已登录 / 未登录、下载中 / 等待授权徽标；dws 版本、路径、登录账号；操作区按状态切换：下载 dws + 安装输出 + 失败重试 / 登录钉钉 + 「打开钉钉授权页」链接 + 授权码 + 取消登录 + 失败 / 超时 / 已取消提示 / 「打开事件收件箱」）；有任务时 2 秒轮询、空闲 10 秒轮询；吐司提示下载完成、钉钉已登录、已取消登录。首页 `/ui/` 在 dws 未下载或钉钉未登录时显示「先把钉钉接进来」三步引导卡（当前步骤 / 已完成 / 未开始 + 「前往下载 dws」/「前往登录钉钉」按钮到集成页），已登录或集成服务不可用时不显示、不影响首页。
- **事件页提示条**：来源提示条加「前往平台集成下载 / 登录」链接。

**事件收件箱（events）按 dws v1.0.74 实测校正**

- IM 监听参数去掉 `--flatten`（dws v1.0.74 的 `+listen-im` 不接受该参数，只保留 `-f ndjson`），三个 IM 监听与 OA 监听未登录时都识别为「等待登录」；等待登录文案改为「等待登录：在平台集成页点「登录钉钉」（或运行 dws auth login）」。
- 事件页「未找到可用的 dws」提示只在来源确实启动 dws 失败时出现（不再把邮箱 UID 获取失败误判为 dws 未安装）。

**规格与文档**

- 产品说明与开发设计 `docs/spec/integrations/integrations.md`、行为场景 `docs/spec/integrations/integrations.feature.md`、页面三层 `docs/spec/integrations/integrations.page.md`；验收记录 `docs/integrations/acceptance.md`；README 中英文新增「平台集成（integrations）」节。

## 0.12.0 - 2027-01-01

这一版新增「事件收件箱」（events）：经外部 `dws`（钉钉 `dingtalk-workspace-cli`）的长连接，实时接入钉钉私聊与群聊消息（含 @我）、待我处理的 OA 审批与新邮件，归一、去重后记入事件账本，在 WebUI 的「事件」页（`/ui/events`）查看；命中默认通知规则的事件用 dws 发钉钉单聊消息通知本人。本期只积累：不回复任何人、不调用模型。

**事件收件箱（events）**

- **`internal/events`**：`Store`（SurrealDB，单语句写入）— `event_item` / `event_source` 两表（schema `0034_events.surql`；唯一 `(source, external_id)` 去重；正文上限 16 KiB 截断打标、标题 ≤ 120 字摘要；状态 `unread/read/ignored`、通知 `not_sent/sent/failed`、审批 `pending/done`）；游标分页（`occurred_at DESC, id DESC`，`before` = `<RFC3339Nano>|<record id>`）与实时未读计数；关键字搜索（标题 / 正文 / 发送人 / 会话名，大小写无关）。
- **dws 监听 supervisor**：随 gateway 启动 5 个监听子进程——IM `dws event +listen-im --kind all-direct|all-group|at-me`、OA `dws event consume user_oa_approval_task_created/task_redirected/task_finished/instance_terminated/instance_finished`、邮件 `dws event consume user_mail_message_created --email-uid <uid>`（`--flatten -f ndjson`）；stderr 的 `ready` 行置「已连接」，未登录识别为「等待登录」（30 秒重试），进程退出按 2s→5s→10s→30s 退避重启；gateway 退出时 SIGTERM 收尾（5 秒后强杀）；来源状态（已连接 / 等待登录 / 已断开 + 原因 + 最近事件时间）与暂停 / 恢复（`event_source.paused` 跨重启保留）。
- **归一与规则**：私聊 `im_private`、群聊 `@我` → `im_group_at`、群聊 `im_group`、OA 待审批 `oa_approval`、新邮件 `mail`；默认通知规则：私聊、@我、待我审批、新邮件通知，群里没 @我 的只入账不通知；同一条群消息先到 `im_group`、@我 后到时升为 `im_group_at` 并补通知（只在 `notify_state='not_sent'` 时发，同一事件只通知一次）；OA 任务完成 / 实例终止 / 完成把对应待审批事件标「已办」不另通知；缺 `message_id` 的推送不入账，只计 `dropped_count` 与 `last_drop`。
- **dws 通知**：`notify.go` 是本期唯一对外写命令——`dws chat +messages-send --as user --open-dingtalk-id <self> --text <摘要>`；通知对象取 `[events].self_open_dingtalk_id`，空则 `dws contact user get-self --format json`；通知失败只置 `notify_state='failed'` + `notify_error`，不影响入账、不重发。不回复任何人或群，不调用模型。
- **接口**：`GET /api/events/items`（`status` 默认 `active` = 未读+已读，可 `unread/read/ignored`；`source`、`kind`、`q`、`before`、`limit` 默认 50 上限 200）、`GET /api/events/items/{id}`、`POST /api/events/items/{id}/status`、`GET /api/events/sources`、`POST /api/events/sources/{source}/pause|resume`；未启用时 503 `{"error":"事件服务未启用"}`。
- **配置**：新增 `[events]` 节——`enabled`（默认 true）、`dws_bin`（默认 `dws`）、`mail_email_uid`（空则 `dws mail mailbox list --format json` 取第一个）、`self_open_dingtalk_id`（空则 `dws contact user get-self` 查询）。
- **Web「事件」页**：`/ui/events`（侧栏「事件」、标题「事件 · Silphium Gateway」）——来源状态卡（已连接 / 等待登录 / 已断开 + 原因、暂停 / 恢复）、工具条（全部 / 未读 / 已读 / 已忽略 + 来源 + 类型 + 关键字搜索）、事件列表（未读点 + 类型徽标 + 标题 + 发送人 / 会话 + 时间，游标「加载更多」）、详情卡（元信息、通知状态、审批状态、正文可选中复制、标为已读 / 未读、忽略 / 取消忽略）；≤960px 单列叠放；10 秒轮询刷新；空态 / 失败态 / dws 未安装或未登录提示。
- **前置**：本机需安装并登录 `dws`（`dingtalk-workspace-cli`）；未安装时来源显示「已断开 + 未找到 dws 可执行文件」，页面给出安装提示。

**规格与文档**

- 产品说明与开发设计 `docs/spec/events/events.md`、行为场景 `docs/spec/events/events.feature.md`、页面三层 `docs/spec/events/events.page.md`；README 中英文新增「事件收件箱（events）」节。

## 0.11.0 - 2027-01-01

这一版新增数据库查询工具（`db`）：把 [mink](https://github.com/eomecon/mink)（8 种引擎的 Go 库）接进已有的「访问」（access）通道，数据库地址、库名、用户名等连接信息以 CMDB 的 `database` 配置项为源，密码封存在同一 CI 的 `cmdb_secret` 里；只读语句直通，写与破坏语句需人工审批。

**数据库工具（`db`）**

- **`internal/sqlpolicy`**：从 `internal/access` 抽出的共享语句分类器，覆盖 8 种引擎——SQL 方言（mysql / postgres / clickhouse / mssql / sqlite / trino）、surrealdb 与 redis；白名单读 → `read`，明确写 → `write`，判不出 → `destructive`（fail-closed，走审批）；空语句、多语句、无法解析 → 错误（策略直接拒绝）。`query_allow` / `query_deny` 正则规则与 access 共用 `CompilePattern`。
- **`internal/access`**：引擎从 mysql/postgres 扩到 mysql/postgres/clickhouse/mssql/sqlite/surrealdb/trino/redis（含 `pg`/`postgresql`/`mariadb`/`sqlserver`/`sqlite3` 别名与各引擎默认端口）；手写 MySQL/PG 协议（`mysql.go`/`postgres.go`）由 `minkrun.go` 取代——`mink.Open` → `Conn.Exec`（一次一条 Stmt，不重试）→ `Batch` 映射回既有 `DBResult`（行数上限 1000、单格 64 KiB、结果 JSON 截断、脱敏、错误归一为 `connect_failed`/`exec_failed`）；网关跳板经本地 loopback 转发 + `DialAddr`，TLS 校验仍用真实主机名；`DBResult` 保持原契约，受影响语句 `CommandTag="OK"`；新增 `tls_mode`（`disable`/`skip-verify`/`preferred`/`verify-full`，旧 `tls=true` 等价 `verify-full`）与 `tls_name`（`schema/0033_access_db_mink.surql`，带 `MIGRATE EXISTING ROWS` 回填空串）；DB 账号允许空 `username` 与空 `secret_ref`（空密码账号，sqlite / 无密码 Redis / trust 认证）；sqlite 目标免 `address`、`database` 为文件路径、其它引擎 `database` 可空；多语句/解析失败在 `Exec` 里落一条 `denied` 会话（403 `denied`）。
- **`internal/gateway/db_derived.go`**：按 CMDB `database` CI 派生 access target/账号/授权——`parseDatabaseCI` 校验引擎、端口（缺省或 0 用默认表）、`tls`、`tls_name`、`password_secret`（必须是 `cmdb://<本 CI>/<name>`）等 attrs，错误带 `kind`（`not_found`/`not_database`/`retired`/`unsupported_engine`/`invalid_attr`）；`ensureDerivedDBTarget` 每次执行前现读 CI、upsert target（key = CI key、`labels["cmdb_derived"]="1"`）与默认账号 `<ci>:default`（`secret_ref=cmdb://<ci>/<name>`，无 `password_secret` 时用名为 `password` 的密钥，都没有则空密码）、按 key 补缺三条默认 grant（`read` 直通、`write`/`destructive` `require_approval=true`，已有 grant 不覆盖）、补 `cmdb_link`；同 key 已有非派生 target 时 409 `target_conflict`。
- **Gateway API**：`GET /api/access/databases`（`q`/`status`/`limit`，返回 `items[]`：`ci_key/name/engine/target/database/username/secret_configured/secret_name/target_key/ready/problem` 与 `truncated`）；`POST /api/access/exec` 新增 `ci` 字段（与 `target` 互斥），给 `ci` 时先派生再以 `target=ci` 执行；派生/列表错误体带 `error` + `kind`。
- **`internal/cmdb`**：`seed` 跳过 `labels["cmdb_derived"]=="1"` 的 access target（记入 `skipped`，原因 `derived from cmdb`），不把派生 target 回填成重复 CI；`TargetInfo` 增加 `labels` 投影。
- **CLI / 内置工具**：新增 `silphium tool db list [--q X] [--status active|retired|all] [--limit N] [--json]` 与 `silphium tool db query <ci-key> --sql '<SQL>' [--timeout-sec N] [--json]`（内置工具 `db`，`silphium tool list` 可见；表格渲染行列 / 影响行数 / 耗时 / session key，失败打印 `error` 与 `kind` 并返回非零；HTTP 客户端无总超时以承受 ≤5 分钟审批等待）。
- **MCP**：新增 `silphium mcp db`（stdio MCP 服务 `silphium-db`，工具 `db_list` / `db_query`，不暴露 approve/reject；等待审批时提示用 `/ui/access` 或 `silphium access approve <session_key>` 并提醒不要重复调用）；gateway 启动时自动注册 `mcp_server` 行 `silphium-db` 与同名技能 `silphium-db`，自家 web chat 与 SDLC 各阶段自动带上该技能。
- **文档与验收**：规格见 `docs/spec/db-tool/db-tool.md`（含 M0 六平台编译与体积实测），走查证据见 `docs/db-tool/acceptance.md`；README 中英文同步。

## 0.10.0 - 2027-01-01

这一版新增 Web「项目」页（只读），以及 CMDB 密钥封存：密钥值不进提示词和日志，只以 `cmdb://<ci-key>/<name>` 引用被绑定到该 CI 的 access target 在连接时解析。

**项目页**


- **`internal/repomap`**：新增 `Summarize`——只统计不渲染（文件数、定义数、语言分布、跳过数、耗时、截断标记），复用同一套根解析、忽略规则、敏感文件规则与标签缓存。
- **`internal/projects`**：新纯函数包——五类来源（KB 项目记录、工作区、会话绑定、工作项工作区、本机扫描）按规范化路径（展开 `~`、解析符号链接）合并去重，名称优先级「项目记录 > 工作区 > 目录名」；本机扫描找 git 目录（深度默认 2、上限 4；上限 500 个、2 秒预算；跳过隐藏目录 / `node_modules` / `vendor` / 符号链接）；repo-map 工具调用按会话绑定目录归属到项目，归不到的项目记「未归属」。
- **`internal/store`**：四个只读查询 `ListWorkspaces` / `SessionBindings` / `WorkItemWorkspaces` / `DebugCallToolRows`（`debug_call` 只取近 7 天含 `silphium-repo` 的行）；无 schema 变更。
- **Gateway API**（只读 GET）：`/api/repo/projects`（列表 + 未归属调用 + 内置接入状态）、`/api/repo/projects/summary`、`/api/repo/projects/map`（`tokens` / `focus`）、`/api/repo/projects/search`（`q` / `kind` / `limit` / `refs`）。详情接口只接受当前列表里的路径：不在列表 404、目录不存在 409、索引超时 504、非 GET 405。
- **配置**：新增 `[repo]` 节——`scan_roots`（最多 10 个、每项非空，默认空 = 不扫描本机）、`scan_depth`（默认 2，范围 1–4）；改后重启 gateway 生效。
- **Web「项目」页**：`/ui/projects`（侧栏「项目」、标题「项目 · Silphium Gateway」）——本地过滤、来源标签、目录不存在标记、内置接入 chip 与「复制外部接入命令」、repo-map 摘要、地图预览（tokens / focus）、符号搜索、近 7 天调用统计与未归属调用计数。
- **文档与验收**：调研 / PRD / 技术设计见 `docs/spec/projects/`，走查证据见 `docs/projects/acceptance.md`；README 中英文同步。

**CMDB 密钥（`cmdb_secret`）**

- **`schema/0032_cmdb_secret.surql`**：新表 `cmdb_secret`（`ci_key / name / kind / sealed / fingerprint / rev`，`(ci_key, name)` 唯一）。
- **`internal/cmdb`**：AES-256-GCM 封存——加密子钥由 access 主密钥经 HKDF 派生，AAD 绑定 `(ci_key, name)`，HMAC 指纹用于核对轮换；事件只记 `name / kind / fingerprint / rev`（`secret_added / secret_rotated / secret_deleted / secret_used`）。`ResolveSecretForTarget` 只在 CI 与该 access target 有 `cmdb_link` 时解密，否则 `ErrSecretUnavailable`；gateway 将其映射为 503 `secret_unavailable`。
- **Gateway API**（只回元数据）：`GET/POST /api/cmdb/cis/{key}/secrets`、`DELETE /api/cmdb/cis/{key}/secrets/{name}`；无 MCP 工具。
- **CLI**：`silphium cmdb secret set <ci-key> <name> [--kind password|token|ssh_key|kubeconfig] [--from-stdin]`（交互式 TTY 明文显示输入两次、须一致以便核对；没有 `--value`）、`secret ls`、`secret rm`。
- **access 引用**：account / gateway 的 `secret_ref` 新增 `cmdb://<ci-key>/<name>`；`SecretProvider.ResolveForTarget` 按本次访问的 target 解析，跳板机密钥也按目标 target 判定绑定；gateway 启动时把 `cmdb.Service.ResolveSecretForTarget` 注入 access。
- **文档与验收**：PRD G5 / 非目标 / R11 / R13 / F14 / A10–A11 与技术设计第十四节已修订，走查证据见 `docs/cmdb/acceptance-0.10.0.md`；未做 `reveal` 明文回显、Web 表单与 ops profile 引用。
**修复**

- **百炼用量改用 CMDB 封存密钥（`gateway.bailian_usage_secret_ref`）**：gateway 配置新增 `bailian_usage_secret_ref = "cmdb://<ci-key>/<name>"`（须为 `cmdb://` 引用）。配置后每次查询用量都解析该密钥，用其中的 `AccessKeyId,AccessKeySecret`（也接受空白分隔或 JSON 的 `access_key_id / access_key_secret`）调 `GenerateCLIAccessToken` 现换控制台 token，不再依赖会过期的 bl / OAuth 缓存 token，也不再读取环境变量 / `~/.aliyun`；未配置时保持原有凭据顺序。`internal/cmdb` 新增 `ResolveSecretForFeature(ctx, ciKey, name, feature)`（不要求 `access_target` 绑定，授权来自运维显式写入 gateway 配置的引用），每次成功解析记 `secret_used` 事件（`target: "gateway:bailian_usage"`，仅元数据）。`GET /api/providers/{name}/usage` 按当前配置构造请求级 fetcher，gateway 启动时注入 reader；密钥解析失败或格式错误时拒绝查询且报错不回显密钥值。
- **百炼多账户用量凭据（`usage_secret_ref`）与前端配置提示**：`[[gateway.providers]]` 新增 `usage_secret_ref = "cmdb://<ci-key>/<name>"`（须为 `cmdb://` 引用），只对该厂商的用量查询生效并优先于 `gateway.bailian_usage_secret_ref`；未填时仍走网关默认值，新增第二个百炼账户不会再读到旧账户的用量。`/api/providers` 暴露 `gateway.bailian_usage_secret_ref` 与各厂商的 `usage_secret_ref`；`POST/PUT /api/providers` 可写该字段（省略保留原值，空串清空）；`silphium gateway providers set --usage-secret-ref` 同步支持（空值清空），`providers list` 会打印已配置的引用。Web 端厂商弹窗在识别为百炼 Token Plan / Coding Plan（或编辑已有百炼用量厂商）时显示「百炼用量查询配置」清单：当前状态（未配置 / 网关默认 / 本厂商引用）、三步（`bl workspace init --yes` 账号授权、`silphium cmdb secret set` 封存 AK/SK、配置引用）、`usage_secret_ref` 输入框；用量条读取失败时的提示也指向该清单。配置步骤写入 README（中 / 英）及本文件。
- **百炼用量凭据兼容 OAuth 会话**：`internal/gateway/bailian_usage.go` 的 `loadBailianCLIConfig` 在 `~/.bailian/config.json` 没有顶层 `access_token` 时，读取 bl ≥ 2.33 `bl auth login --oauth` 写入的 `aliyun_oauth.session_ref` → `~/.bailian/oauth/<session_ref>.json` → `session.consoleTokens["[region,site,null,gateway]"].token`（匹配的键优先，否则按键序取第一个非空）；旧格式 `access_token` 仍优先。登录失效提示改为 `bl auth login --oauth`。

## 0.9.0 - 2027-01-01

这一版新增 repo-map（仓库地图）：给 coding agent 一个只读、本地计算、按预算裁剪的仓库骨架入口——三个 MCP 工具 + 同名 CLI + 自家 agent 自动接入。

- **`internal/repomap`**：纯 Go 包（新增唯一第三方依赖 `github.com/odvcencio/gotreesitter v1.0.0-rc.4`，纯 Go 无 CGO，只引 typescript / tsx / javascript / python 四个语法分包；Go 用 `go/ast`）。扫描受支持源码（Go / TS / TSX / JS / JSX / Python），按内置忽略目录 + 根 `.gitignore` 子集过滤，永不打开敏感文件、不跟随符号链接、不含函数体。
- **引用图排序**：符号定义/引用 → 文件引用图（自环 + 引用边，`k>20` 的噪声名忽略）→ personalized PageRank（`focus` 分词匹配路径段 / 文件名 / 定义名作为种子）→ 按相关度排序 → 在 `tokens` 预算内二分裁剪渲染成带签名与 `⋮` 省略标记的缩进骨架；确定性输出。
- **三个只读 MCP 工具**：新增 `silphium mcp repo [--root DIR]`（stdio，本地计算，不需要 gateway / 数据库），暴露 `repo_map`（`path` / `focus` / `tokens` / `format`）、`repo_outline`（单文件大纲：起止行、种类、签名，嵌套缩进）、`repo_search_symbol`（按名字查定义，四级匹配排序，可 `include_refs` 附引用）；无写工具。
- **CLI**：新增 `silphium repo map|outline|symbols`（`--root`、`--focus`、`--tokens`、`--format/--json`、`--kind`、`--refs`、`--limit`、`--path`），与 MCP 共用同一套校验与错误文案。
- **缓存**：进程内标签缓存 + 可选磁盘缓存 `~/.silphium/cache/repomap/v1/`（0700/0600，只存路径/名字/种类/行号/签名/引用计数，`SILPHIUM_REPOMAP_CACHE=off` 关闭）。
- **内置接入**：gateway 启动时自动注册 `silphium-repo` MCP 服务行与 `silphium-repo` 技能；自家 web chat 与 SDLC 各阶段自动带上该技能（`internal/gateway/chat_agent.go`、`internal/orchestrator/engine.go`）。外部 agent（Claude Code / Codex / opencode 等）按 README 的 `### Repo map (MCP)` 一节手动配置。
- **文档与验收**：设计稿见 `docs/spec/repo-map/`（调研 / PRD / 技术设计），A1–A9 走查证据见 `docs/repo-map/acceptance.md`（含外部 Claude Code 与线上 gateway 实测）。

## 0.8.1 - 2027-01-01

这一版补全 CMDB 的两项 P1 能力：Web 只读管理页与全量导出。

- **Web 只读页**：新增 `/ui/cmdb`（侧边栏「CMDB」入口）——CI 列表与关键字 / 类型 / 状态 / env / project / owner 过滤，详情展示属性、邻居（1–2 跳与按关系过滤、截断标记）、绑定的 access 目标与文档（缺失标 `missing`）以及最近 20 条变更事件；只调用 GET 接口，写操作仍走 CLI。
- **全量导出**：新增 `GET /api/cmdb/export` 与 `silphium cmdb export [--format json]`，一次导出全部 CI（含 retired）、Rel、Link（按 key 稳定排序、不设上限，不含事件），用于备份与迁移评估。
- **验收**：A1–A9 与 F12 / F13 的走查证据见 `docs/cmdb/acceptance-0.8.0.md`。

## 0.8.0 - 2027-01-01

这一版新增 CMDB（配置项台账），把服务、主机、数据库、Kubernetes 集群与 access 目标、文档挂到同一张资源地图上：CLI 写入、Gateway API 与只读 MCP 查询，为后续只读发现（M2）与根因排查（M3）打底。

- **资源台账**：新增 `cmdb_ci` / `cmdb_rel` / `cmdb_link` / `cmdb_event` 四张表（schema `0031_cmdb`，只增不改）；登记服务、主机、数据库、集群等 CI，支持 `runs_on` / `connects_to` / `depends_on` / `member_of` / `exposes` 关系、access target 与文档绑定、乐观锁（`rev`）的更新与退役/恢复，每次变更写追加式事件（actor + rev + detail）。
- **CLI 与 Gateway**：新增 `silphium cmdb`（`ci / rel / link / search / neighbors / context / events / seed`，支持 `--json`）与 16 条 `/api/cmdb/*` 路由；`cmdb seed [--apply]` 从现有 access target 幂等生成 `host` / `database` / `kube_cluster` CI 与绑定，不覆盖已存在的 CI。
- **邻居与上下文**：`cmdb neighbors` 按跳数（1–2）与 `rel` 过滤返回拓扑，节点上限 200、边上限 500，截断时 `truncated: true` 且不产生悬空边；`cmdb context` 一次返回邻居、绑定的 target 摘要、文档标题（查不到标 `missing`）与最近事件，不含任何凭据。
- **访问集成**：`/api/access/targets` 新增 `ci / project / env / kind / q` 过滤与 POST `ci_key`（先校验 CI 存在且 active，再写 target 并绑 link）；`silphium access target list` 同步过滤参数、`access target add --ci` 一体化写入；`access_list_targets` MCP 同步新参数与说明。
- **只读 MCP**：新增 `silphium mcp cmdb`，暴露 `cmdb_search` / `cmdb_get` / `cmdb_neighbors` / `cmdb_context` 四个只读工具，不提供任何写工具。
- **文档与验收**：设计稿见 `docs/spec/cmdb/`；A1–A9 验收走查与证据见 `docs/cmdb/acceptance-0.8.0.md`。Web 管理页 `/ui/cmdb` 与导出（P1）不阻塞本版，随 0.8.x 补。

## 0.7.0 - 2026-12-30

这一版把知识库与记忆从“存得下、搜得到”推进到“想得起来、说得清、能自维护”：语义召回、文档注入、切块检索、归因闭环、矛盾检测与定期维护。

- **语义召回**：配置 `[embedding]`（OpenAI 兼容 `/embeddings`）后，召回在 BM25 之外增加一路向量检索并进入 RRF 融合，未配置或调用失败自动退回纯 BM25；零命中查询写入 `kb_event` 便于用真实查询评估（schema `0030_memory_embedding`）。
- **文档注入与切块**：对话自动注入在记忆之外并入 `kb_doc_search` 命中的文档片段（`[gateway] doc_inject`，默认开启，按预算截断）；文档按标题/段落/窗口切块进入 `doc_chunk` 独立 FTS 索引，支持 PDF/DOCX 抽取正文，旧文档首次检索时懒回填（schema `0030_kb_doc_chunks`）。
- **归因闭环**：回答未显式引用 `[kb:id]` 时按本轮注入记忆做相似度兜底对齐（高置信计分、低置信只留审计事件）；`task_run` 终态绑定注入/引用的记忆；新增用户“有用/没用”反馈接口。
- **矛盾检测**：冲突检测从近重复升级为矛盾判定（同键异值、数值与单位归一、肯定/否定极性），按桶扫描并记录截断预算，结果区分 `contradiction` 与 `duplicate`。
- **定期维护**：`kb maintain` 支持内置定时调度、候选 TTL 过期（可恢复、不删行）与 importance 时间衰减（幂等），配置在 `[kb.maintain]`（schema `0030_kb_maintenance`）。
- **宿主兼容与质量**：`memory_search` 固化为 `kb_search` 的稳定别名并写入技能、MCP 说明与防回归测试；补齐 kb/memory 无库单测（kb 覆盖率 17.4% → 46%），CI 新增启动 SurrealDB 4.0 的 `kb-integration` job 跑集成测试。

## 0.6.6 - 2026-12-29

这一版新增自研 Access Broker，让 AI 与客户端通过受控代理访问 SSH、数据库和 Kubernetes 资源，目标凭据不落地到调用方。

- **访问代理（Access Broker）**：新增 SSH/SFTP、MySQL/PostgreSQL 与 Kubernetes 连接代理；目标凭据仅通过 `secret_ref` 在运行时解析，调用方只获得受控会话与短期凭据，连接全程经代理执行。
- **策略与审计**：按目标与操作做策略校验、破坏性操作人工审批/拒绝/取消、SSH 主机密钥信任、命令与输出脱敏、加密会话录像及事件时间线；被拒绝的操作同样留下可追溯会话。
- **接入与观测**：新增 `silphium access` CLI、`silphium mcp access`、`/api/access/*` Gateway API 与 `/ui/access` 访问观测页，支持会话筛选、详情、时间线、录像查看与人工处置；新增 schema `0027`–`0029`，并补充代理、策略、脱敏、录像、数据库与 Kubernetes 测试。

## 0.6.5 - 2026-12-29

- **运维编排（Ops）**：新增能力包/适配器登记、项目环境 profile、不可变剧本版本、人工确认门、Docker/本地沙箱执行、脱敏证据、追加式审计事件与并发写锁；提供 `/api/ops/*`、`silphium ops` CLI 与 `silphium mcp ops`（9 个只返回摘要信封的工具）。
- **试点与门禁**：使用 `testdata/ops/` 夹具完成只读预检与非生产“确认→写入→验证失败→回滚”全链路试点；新增 `make check`（`fmt-check + vet + test + lint`）。使用与交接说明见 `docs/ops/README.md`，试点记录见 `docs/ops/pilot-2026-12-29.md`。
- **代码质量**：清理 `golangci-lint` 全量检查问题，补齐资源关闭与清理调用的错误处理并移除未使用代码。

## 0.6.4 - 2026-12-28

这一版为远程 Gateway 客户端补齐数据库代理能力，并新增 omp（oh-my-pi）Agent 支持。

- **远程数据库代理**：Gateway 新增受鉴权保护的 `/api/remote/db/rpc` 与 `/api/remote/db/health` 接口，由主机侧代签 SurrealDB 凭据并固定 namespace/database，客户端无需接触数据库密码；`silphium chat` 在远程 Gateway 模式下通过 HTTP RPC 访问远端数据库，启用记忆、上下文压缩与任务/调试审计表，旧版 Gateway 自动降级为本地会话文件。
- **omp 支持**：`silphium setup` 与 `silphium login` 新增 `--agent omp`（别名 `oh-my-pi`），更新 `$PI_CODING_AGENT_DIR`（默认 `~/.omp/agent`）下 `config.yml` 的默认模型角色与 `models.yml` 的 `silphium` provider（含 Gateway token）。
- **远程连接修复**：`silphium chat` 始终连接配置的 Gateway 地址，不再回退到 `127.0.0.1`；未指定模型时从 Gateway `/v1/models` 获取；`device_code` 探测与 `/auth/status` 返回更清晰的错误提示，并校验目标地址确为 Silphium Gateway。
- **文档与测试**：更新中英文 README 与 Gateway 设计文档，补充数据库代理、远程探测、omp 配置及端到端验证测试。

## 0.6.3 - 2026-12-28

这一版修复仅配置远程 Gateway 的客户端仍会触发本地 SurrealDB 下载与启动的问题。

- **远程 Gateway 客户端模式**：`silphium setup --gateway <远程地址>`（以及配置中已有 `gateway.url` 时）判定为纯客户端，跳过 SurrealDB 安装、本地 DB 启动和 schema 迁移，也不再启动本地 Gateway；仅保留配置写入、远程鉴权探测/device_code 登录和 agent 配置更新。
- **文档与帮助**：更新 `silphium setup` 帮助文本与中英文 README，说明远程 Gateway 模式下不会下载 SurrealDB，也不会启动本地 DB 与 Gateway；补充 `setup` 远程模式回归测试。

## 0.6.2 - 2026-12-28

这一版完成 Windows 平台适配，并新增 PowerShell `irm` 一键安装与 Windows 发行包。

- **Windows 服务与进程管理**：新增 Windows 实现，PID 文件锁改用 `LockFileEx`，进程存活检测与终止改用 `OpenProcess`/`WaitForSingleObject`/`TerminateProcess`，后台服务以 `CREATE_NEW_PROCESS_GROUP | CREATE_NO_WINDOW` 启动；`silphium gateway reload` 在无 SIGHUP 的 Windows 上自动改为重启 Gateway。
- **Windows 自动安装与更新**：SurrealDB 自动安装支持 Windows amd64（下载 `surreal.exe`），Unix `.tgz` 改为进程内解压；`silphium update` 支持 Windows `.zip` 发行包与 `silphium.exe`，通过重命名运行中可执行文件完成替换。
- **执行器 Windows 支持**：将 heron 内置到 `third_party/heron` 并通过 `replace` 引入，Windows 上使用 PowerShell（`pwsh`/`powershell`）或 `cmd.exe` 执行，超时/取消时用 `taskkill /T /F` 终止进程树。
- **安装与发布**：新增 `scripts/install.ps1`，支持 `irm https://eomecon.com/silphium/install.ps1 | iex` 一键安装（按架构选包、校验 SHA-256、安装到 `%USERPROFILE%\.local\bin` 并加入用户 PATH）；`install.sh` 支持 Git Bash/MSYS/Cygwin；发布产物新增 `windows_amd64`、`windows_arm64` zip，CI 增加 Windows 交叉编译与 `go vet`。
- **修复**：修复 qodercn 取消对话时仍发送运行开始与终态事件的问题。

## 0.6.1 - 2026-12-28

这一版打通知识库治理与归因、SDLC 任务控制平面和 Web Agent 聊天，并补齐工具注册、调用调试与质量反馈闭环。

- **知识库治理**：新增内置知识库服务、MCP stdio 工具面（`silphium-kb`，30 个 `kb_*` 工具）与 `silphium mcp kb` / `silphium kb maintain` 命令；记忆、文档、附件与项目共用统一审计事件流，支持候选采纳、编辑、合并、置顶、遗忘/恢复、冲突检测、乐观版本校验、每轮变更上限、密钥/PII 扫描、软删除与可逆快照，并强制填写治理原因。新增 schema `0023`、`0024`，Web 端新增知识库页面与观测页统计。
- **归因与闭环**：Gateway 在对话与 Agent 流程中注入知识库内容，支持 `[kb:<id>]` 引用归因、抓取使用计数与重要性更新，并按注入、引用、抓取、结果四层记录指标；新增内置 `silphium-kb` 技能与维护工作流，让 Agent 在会话内完成可追踪、可回滚的治理。
- **SDLC 任务控制平面**：实现 M0/M1 领域模型、Prompt IR 与校验、Bot 意图路由、可替换 Driver 及 qodercn 适配，落地任务编排引擎、SurrealDB 持久化、Gateway API/SSE 与 Web 任务页；支持 bugfix 全流程、审查回退、人工发布门禁、取消重试与重启恢复。新增 Bot 创建管理与独立管理页面。
- **Bot 工具与技能**：新增 `silphium skill` 技能管理与 Bot 技能绑定、技能表迁移；Tool 页面接入 MCP 服务管理并按 Bot 下发技能与 MCP 配置；新增 `silphium tool` 注册表与内置 OCR 工具，支持规则解析、快照隔离和 diff 预览，无需外部 CLI。
- **Web 聊天与调试**：Web 聊天默认走 Agent 模式，支持工具调用事件与执行展示、thinking 脱敏、项目上下文注入与 Markdown 回复渲染；新增调用调试页、质量指标与人工反馈闭环，并将工具调用与用量归因到 qodercn / agent。
- **观测与测试**：修复缓存节省字节/节省率为负的问题，未压缩请求行明确标注；补充 Gateway 聊天接口测试，恢复覆盖率门禁。

## 0.6.0 - 2026-12-26

这一版新增 Web 工作区聊天界面与暗色星空主题，并完成一轮安全加固与代码整理。

- **Web 工作区**：Gateway 新增 `/api/chat` 会话、目录与 CLI 配置接口并接入 `core.Core`；Web UI 新增“工作区”页面，支持会话列表、新建/删除、流式对话与停止、CLI 切换、按目录浏览与筛选绑定项目目录；输入框显示当前绑定目录，目录选择器支持单输入过滤与路径跳转、响应式布局与错误提示。会话新增 `cli_profile`、`model`、`path` 字段（schema `0016`、`0017`），列表与更新接口补齐对应字段与轮次数。
- **暗色星空主题**：新增黑色星空暗色主题（闪烁星点与流星）、透明侧栏、胶囊式悬浮控件与渐变分离阴影，亮色主题保持简洁；侧栏底部提供亮暗切换，选择保存到 `localStorage` 并在刷新后恢复，内联主题启动脚本哈希同步加入 Gateway CSP 白名单。
- **安全加固**：本机免鉴权请求额外校验回环 Host，防止 DNS 重绑定；会话创建、修改、删除、发送消息与切换 CLI 增加同源校验；统一目录路径解析、规范化与存在性校验，目录浏览错误脱敏并默认回到用户主目录；CLI profile 白名单校验覆盖 `qodercn`。
- **修复与整理**：修复流式回复重复显示、新建工作区 CLI 匹配与错误处理、目录选择器竞态与关闭行为、API 客户端解析和页面布局冲突；修复现有 `golangci-lint` 静态检查问题并补充 ESLint 基础配置；清理格式化差异，统一 `CreateSession` 签名，移除误提交的根目录 `silphium` 二进制并加入忽略规则。

## 0.5.10 - 2026-12-26

这一版重构 Gateway Web UI，引入意图路由评分与计费分层，并合并按厂商/模型统计用量与缓存命中。

- **意图路由评分与计费分层**：新增 `router` 包，按代码/推理/对话/长上下文意图、模型能力与上下文窗口、可用性、延迟 EWMA、计费类型和厂商优先级评分选路；计价统一为 `coding_plan` 与 `postpaid`，Coding Plan 健康可用时优先不降级，全部不可用或超出上下文时才切换后付费；自动路由不再回退 `default_model`，无可用候选时返回 503。新增运行时健康跟踪与冷却（429 按 `Retry-After`、401/403/404 冷却 2 分钟、连续失败指数退避），并支持厂商/模型禁用与计费、模型元数据配置。
- **路由事件持久化**：新增 SurrealDB `gateway_route_event` 表（schema `0015`，90 天 TTL），记录路由决策、候选评分与切换事件，便于后续分析。
- **按厂商/模型合并统计**：Gateway 用量统计合并为 `by_vendor_model`，以 `<厂商>/<模型>` 为键汇总输入/输出 Token、缓存命中与命中率，仪表盘改为单表展示。
- **React Web UI 重构**：使用 Vite + React 19 + TypeScript + TanStack Router/Query 重写 Gateway UI，并通过 `go:embed` 内置到二进制；包含主页、模型设置、观测统计与 Device Login 页面，左侧菜单默认收起，设置页使用独立导航。支持厂商/模型禁用开关、目标模型下拉选择即保存、百炼 Coding Plan 与 Token Plan 用量分离查询（Coding Plan 展示月/周/5 小时窗口），以及用量进度条末尾标尺与 75/85/95 三级渐变色。
- **本地更新脚本**：新增 `make update-local` 与 `scripts/update-local.sh`，一次完成前端与二进制构建、原子安装、Gateway 重启、健康检查与内置 UI 资源逐字节校验；CI 与发布工作流同步构建嵌入式前端。

## 0.5.9 - 2026-12-26

这一版补齐多家厂商的推理与缓存适配，新增 Google Gemini 支持，并把 token/cache 命中统计持久化到 SurrealDB。

- **多厂商推理与缓存适配**：为百炼、DeepSeek、火山引擎、MiniMax、Kimi 3 / Moonshot 适配推理参数、缓存标记与稳定压缩边界；新增 Google Gemini 适配器，自动识别 Gemini 端点并规范化 `/v1beta/openai` 路径，Gemini 3/4 映射 `thinking_level`（受模型限制且无法关闭思考），Gemini 2.5 映射思考预算并支持 `none`，同步规范化 `google.thinking_config`、清理缓存标记、降级 `developer` 角色与规范化 `service_tier`。Kimi K3 始终开启推理（`low|high|max`，默认 `max`），K2 使用 `thinking` 参数。
- **显式厂商标记**：新增 `vendor` 字段与 `model_vendors` 单模型覆盖，显式标记优先于 Base URL 自动识别，`generic` 可关闭厂商适配；Gateway 仪表盘与 `silphium gateway providers` 支持选择厂商（含 Google Gemini）并展示覆盖标记。
- **Token 与缓存命中统计**：Gateway 统计输入/输出 Token、缓存命中与写入、命中率，支持按端点、按厂商、按模型汇总，并覆盖普通响应、SSE 流式响应与协议桥接响应；仪表盘新增总量卡片及按厂商/模型统计表。
- **用量统计持久化**：新增 SurrealDB `gateway_usage` 表（schema `0014`），请求完成后尽力同步写入，30 天 TTL；Gateway 启动时自动应用 schema、回填统计，并在启动与每小时清理过期记录；数据库不可用时自动回退到内存统计。
- **上下文与测试**：调整上下文顺序以固定缓存前缀并合并召回记忆到末尾用户消息；补充各厂商适配器、Gemini 路径与参数映射、Gateway 路由与稳定压缩、用量统计及持久化等测试。

## 0.5.8 - 2026-12-26

这一版为 Gateway 增加自动协议转发，修复 Claude Code 请求 OpenAI 兼容厂商时的 `400 url error`，并统一文档与版本号来源。

- **Gateway 自动协议转发**：新增 `internal/protocol`，按客户端入口与厂商 `api_type` 自动在 Anthropic Messages、OpenAI Chat Completions、OpenAI Responses 之间双向转换请求、非流式响应、错误与 SSE 流；同一协议继续原样透传并保留压缩。Claude Code 通过 `/v1/messages` 访问 OpenAI 兼容厂商时，Gateway 自动转发到 `/v1/chat/completions`。
- **流式与鉴权适配**：流式转换支持文本、思考内容、工具调用与用量统计，统一 finish_reason 并映射工具调用索引；识别上游 SSE 内嵌错误事件。桥接请求按厂商类型设置 `Authorization` / `x-api-key` / `anthropic-version`，避免 Anthropic 专有请求头泄漏到 OpenAI 厂商。
- **文档与版本来源整理**：`README.zh-CN.md`、`CHANGELOG.md` 与归档文档迁入 `docs/`；版本号统一取自 `docs/CHANGELOG.md` 顶部发布标题并移除 `VERSION` 文件，发布脚本、工作流与 README 同步更新。

## 0.5.6 - 2026-12-26

这一版为百炼 Token Plan 增加配额用量展示与快捷配置，可在 Gateway 仪表盘直接查看用量并跳转百炼后台。

- **Token Plan 快捷配置**：识别 `sk-sp-` Key 或 Token Plan 地址时，自动填入百炼 Token Plan 默认 Base URL；厂商配置区与编辑弹窗新增「打开百炼后台」入口，`silphium gateway providers` 也支持该默认地址补全。
- **Token Plan 用量展示**：新增 `GET /api/providers/{name}/usage`，通过阿里云 OpenAPI `GenerateCLIAccessToken` 换取控制台临时 token 后查询配额；凭据依次读取环境变量、`~/.bailian/config.json` 与 `~/.aliyun/config.json`，控制台 token 失效时自动刷新重试。仪表盘厂商卡片展示用量、进度条与重置时间，失败时给出可操作的中文指引（如 `NotAuthorised`、`NoPermission`、`NotLogined`）。
- **配额窗口解析**：按官方 `bl usage token-plan` 语义动态解析 `per<N><Hour|Day|Week|Month>` 配额窗口，展示接口返回的全部窗口（含月度配额），响应包含 `has_quota_data` 区分无数据与正常结果；无用量数据时提示该窗口可能不限量。

## 0.5.5 - 2026-12-26

这一版重构 Gateway 厂商配置与模型路由，新增厂商管理 UI、虚拟模型 `silphium` 与 `/v1/models`，让所有 agent 统一使用虚拟模型，并扩展对 Hermes 与 DSH 的配置支持。

- **Gateway 厂商配置**：移除对 xylem 的默认依赖和旧 `gateway.upstream` 默认值；新增 `[[gateway.providers]]`、`gateway.default_model` 与 `silphium gateway providers list/set/remove`。请求按 `models` 精确匹配或 `<provider>/<model>` 显式转发，不做自动路由或兜底；`SILPHIUM_BASE_URL` 默认改为本机 Gateway `http://127.0.0.1:20188/v1`，`silphium chat` 仍需显式设置 `SILPHIUM_MODEL` 或配置 `gateway.default_model`。
- **Gateway 厂商管理 UI**：`GET /ui` 改为中文仪表盘，新增“厂商配置”与“运行观测”页签，可在浏览器中增删改转发厂商、设置虚拟模型目标。新增 `GET/POST /api/providers`、`PUT/DELETE /api/providers/{name}` 与 `PUT /api/default-model`；API Key 只写不读（响应仅返回 `has_api_key`），保存后立即热生效。变更接口校验同源、JSON Content-Type 与 1 MiB 请求体上限，并沿用 Gateway 鉴权与 `0600` 配置文件权限。
- **Gateway 虚拟模型与 `/v1/models`**：Gateway 新增 OpenAI 兼容的 `GET /v1/models`（受现有 Gateway 鉴权保护），返回虚拟模型 `silphium`（可路由时）、目标模型及 `[[gateway.providers]]` 中配置的模型。客户端固定请求模型 `silphium`，Gateway 将其转发到 `gateway.default_model` 指定的目标（精确模型名或 `<provider>/<model>`），切换上游模型无需重新配置客户端；`gateway.default_model` 与厂商 `models` 均保留 `silphium`。`silphium setup` 为所有支持的 agent（Claude Code / Codex / opencode / Qoder CN / Hermes / dsh）统一写入虚拟模型 `silphium`（`SILPHIUM_MODEL` 仍可作为覆盖项）：Claude Code 更新 `ANTHROPIC_MODEL` 等模型环境变量，Codex 更新顶层 `model`，opencode（含 `.jsonc`）更新 `model` 与 provider `models` 条目，Qoder CN 更新 `model.name` 并清理过期的具体模型条目，Hermes 更新 `model.default`，dsh 更新默认模型 patch。
- **Setup Agent 扩展**：新增 `--agent hermes` 与 `--agent dsh` 支持，分别更新 `$HERMES_HOME/config.yaml` 的 provider/model 配置与 `$DSH_HOME/cordis.patch.yml` 的模型 patch（凭据写入 `.credentials.yaml`），均幂等并保留无关配置。

## 0.5.4 - 2026-12-25

这一版为 Gateway 增加 `device_code` 登录与自动下发 token，远程共享不再需要手工分发静态 token。

- **Device Authorization Grant 登录（RFC 8628）**：
  - 新增 `POST /auth/device/code`、`GET /auth/device`（浏览器验证页）、`POST /auth/device/approve`、`POST /auth/device/token` 与 `GET /auth/status` 端点。
  - 验证码 `XXXX-XXXX`、5 分钟有效、一次性使用；验证页支持批准/拒绝、错误次数限流与待处理会话上限。
  - 批准后签发 `sph_...` token；服务端仅保存 SHA-256 哈希到 `~/.silphium/gateway/tokens.json`（`0600`），客户端将明文 token 保存到本机配置。
  - 新增 `silphium gateway tokens list` 与 `silphium gateway tokens revoke <id>`；运行中的 Gateway 会感知文件变化并立即吊销。
- **Gateway 鉴权配置**：
  - 新增 `gateway.auth` 与 `silphium setup --gateway-auth device|none`；`device` 模式要求远程请求携带有效 token，静态 `gateway.token` 与 device 签发 token 可并存。
  - 鉴权策略：`/health` 与 `/auth/*` 登录端点开放；本机回环请求免 token；远程请求在启用鉴权时需携带 token，命中后在转发上游前剥离凭据头。
  - 修复 `gateway run` 子进程未继承 `gateway.token` / `gateway.auth` 配置的问题。
- **客户端自动登录**：
  - 新增 `silphium login --gateway <远程地址>`：发起 device_code 登录，提示浏览器验证地址与验证码，轮询至批准后自动保存 `gateway.token` 并写入各 agent 配置。
  - `silphium setup --gateway <远程地址>` 自动探测远程 `/auth/status`：需要鉴权且本地无有效 token 时自动走 device_code 登录，已有有效 token 则跳过（幂等）。
  - 新增 `--name` 设备名称、`--agent` / `--no-agents` 选项。
- **文档与测试**：
  - README 中英文说明同步更新（device_code 推荐流程、静态 token 备用方式、配置项与 `login` 用法）。
  - 补充设备授权流程、拒绝/过期/限流、token 存储与吊销、客户端登录与 setup 自动登录、配置校验等用例。

## 0.5.3 - 2026-12-25

这一版为 Gateway 增加远程共享能力与可选 token 鉴权，并升级 Go 工具链。

- **远程访问与多机共享**：
  - `silphium setup --gateway-host 0.0.0.0` 将监听地址写入 `gateway.host`，Gateway 监听所有网卡；本机健康检查、`silphium chat` 与写入 agent 配置的地址自动改用 `127.0.0.1`。
  - `silphium setup --gateway http://<IP>:20188` 将共享地址写入 `gateway.url`，本机 agent 与 `silphium chat` 直接使用远程 Gateway、不启动本地 Gateway；传本机地址则清空 `gateway.url` 恢复本地模式。
  - `silphium gateway start/restart` 支持 `--host`、`--port` 临时覆盖监听地址与端口。
  - `--gateway-host` 与 `--gateway` 增加参数校验：拒绝非法主机名、`userinfo`、查询参数与片段。
- **Gateway 访问 token 鉴权**：
  - 新增 `gateway.token` 与 `silphium setup --gateway-token`（至少 8 个字符，显式传空字符串可清除）。
  - 配置 token 后，除 `/health` 外的 API 请求需携带 `X-Silphium-Token`、`Authorization: Bearer` 或 `x-api-key`，使用常量时间比较，并在转发上游前移除网关 token 凭据头。
  - `silphium setup` 将 token 同步写入 Claude Code、Codex、opencode、Qoder CN 配置及 `silphium chat`；`silphium gateway reload` 可热更新 token。
  - `/stats`、`/ui` 与 `/` 始终仅允许本机回环访问。
  - 未配置 token 时保持无鉴权兼容；监听非回环地址且无 token 时启动打印警告。
  - `~/.silphium/config.toml` 强制以 `0600` 权限写入。
- **Go 工具链**：`go.mod` 要求 Go 1.27.5，修复 `govulncheck` 报告的 15 个标准库漏洞（重新扫描为 0 个漏洞）。
- **测试**：补充远程 Gateway 配置、token 鉴权与热重载、管理端点回环限制、参数校验、agent token 注入等用例。

## 0.5.2 - 2026-12-25

这一版扩展了 `silphium setup`：支持指定 agent，并新增 OpenCode 与 Qoder CN 配置。

- **`silphium setup --agent`**：只配置指定 agent，值可重复或用逗号分隔（`claude`、`codex`、`opencode`、`qodercn`，支持 `claude-code`/`qoder-cn` 别名）；未知 agent 会在启动任何服务前报错，`--no-agents` 与 `--agent` 互斥。
- **OpenCode 支持**：自动定位 `~/.config/opencode/opencode.json`（或 `$XDG_CONFIG_HOME/opencode/opencode.json`），按 `model` 的 `<provider>/<model>` 前缀定位当前 provider，兼容 v1（`provider.<name>.options.baseURL`）与 v2（`providers.<name>.settings.baseURL`）两种配置格式，只改当前 provider 的 `baseURL`。
- **Qoder CN 支持**：自动定位 `$QODER_CONFIG_DIR/settings.json`（默认 `~/.qoder-cn/settings.json`），按 `model.name` 前缀改写当前 provider 的 `baseUrl`；若尚未配置任何 provider，则自动创建 `xylem` 本地 OpenAI 兼容 provider 并选中（模型默认 `xylem-auto-1.1`，可用 `SILPHIUM_MODEL` 覆盖）。
- **测试**：补充 `--agent` 解析、OpenCode v1/v2、Qoder CN 已有/自动创建/缺失跳过等用例。
- **仓库清理**：移除根目录遗留的 `silphium` 二进制文件。

## 0.5.1 - 2026-12-25

这一版修复 Gateway 流式响应超时与代理健壮性问题，并把 `SILPHIUM_TIMEOUT` 改为流式空闲超时。

- **修复 SSE 流 30 秒被截断**：Gateway 上游 HTTP client 不再设置整体 `Timeout`（它会覆盖读取响应体），只限制建连与等待响应头；流式读取由入站请求上下文控制，下游断开即取消上游请求，修复 `read SSE stream: context deadline exceeded`。
- **流式空闲超时**：`SILPHIUM_TIMEOUT`（默认 120s）现在约束连接、等待响应头与相邻数据块之间的空闲时间，持续输出的长推理不再被总时长误杀；卡死的流仍按时报错。
- **Gateway 健壮性**：
  - 过滤请求/响应两个方向的 hop-by-hop 头（`Connection`、`Keep-Alive`、`TE`、`Proxy-Authorization` 等）
  - 规范化上游 URL，避免 `/v1/v1` 重复或双斜杠
  - 未匹配路径返回 404，不再误回仪表盘 HTML
  - 恢复 HTTP/2（`ForceAttemptHTTP2`），补充 `ReadHeaderTimeout`/`IdleTimeout`
  - 优雅关闭真正等待在途请求（最多 5s）；非 Flusher 的 SSE 响应在写响应头前正确处理
  - 请求体限制 64 MiB（超限返回 413）
- **Gateway 热重载**：`silphium gateway reload`（SIGHUP）重新读取配置并热更新 upstream 与压缩参数，不再误杀进程；host/port 变更需要重启。
- **指标**：新增返回客户端字节数 `resp_bytes` 与上游错误数 `upstream_errors`；延迟统计覆盖完整流式请求，流中途失败计入错误；仪表盘同步展示。
- **工具输出压缩**：UTF-8 多字节截断不再损坏字符，fallback 仅在确实更短时生效，负阈值钳制。
- **测试与覆盖率门禁**：新增 `make cover` / `make cover-check`（`scripts/cover-check.sh` 按包设定覆盖率下限），CI 接入覆盖率检查；补充 Gateway `/v1/responses`、错误分支、LLM 空闲超时与压缩边界用例。

## 0.5.0 - 2026-12-25

这一版把上下文压缩从「渐进式」改为「事件式锁定」，并增加压缩缓存表与回收联动的接口。

- **事件式锁定**：超出预算时一次性压缩到安全水位（默认 60%，`SILPHIUM_COMPACT_WATERMARK` 可调），压缩结果写入 `conversation_summary` 并锁定（`locked=true`，`version` 行序号）；两次事件之间发送给模型的历史前缀字节级稳定，前缀缓存可命中。
- **锁定版本与两套版本号**：`conversation_summary.version`（行序号）与 `session.compact_version`（上下文版本，回收后仍单调不回退）；`LockVersion`/`AdoptLegacyTail` 用 SurrealDB 事务语句组 + CAS 冲突处理（多终端并发、回收并发）。
- **legacy 兼容**：`SILPHIUM_COMPACT_MODE=legacy` 保持旧行为；迁移 `0012_context_lock.surql` 回填旧摘要（幂等，重放零行）。
- **压缩缓存（M2 预留）**：`0013_compression_cache.surql` 与 `internal/compact/cache.go` 缓存 key 纯函数（内容寻址，暂不在 M1 读取）。
- **M1 代码评审**：Codex 评审 7/10，F2（冲突结果被事件后处理覆盖）已修。

设计文档与评审记录在 `docs/design/compression-lifecycle/`（PRD v5、技术设计 v2、三轮 PRD 交叉评审 + 技术设计评审 + M1 代码评审、baseline）。

## 0.4.0 - 2026-12-24

这一版加了服务管理（DB + Gateway）、工具输出压缩代理、指标观测与一键初始化。

- **服务管理**：`silphium db` 管理 SurrealDB（start/stop/status/restart/reload/schema），
  `silphium gateway` 管理 API 网关（start/stop/status/restart/reload）。
  - PID 文件带文件锁，避免并发启动；子进程独立会话，父进程退出不影响
  - `gateway start` 自动检查并启动 DB 依赖
  - 首次运行自动创建 `~/.silphium/config.toml`（默认值，已有配置不覆盖）
  - 默认端口：DB `127.0.0.1:20180`，Gateway `127.0.0.1:20188`
- **Gateway 工具输出压缩**：代理三种 API 格式并在转发前压缩旧工具输出
  - `/v1/messages`（Anthropic）、`/v1/responses`（OpenAI Responses）、`/v1/chat/completions`（OpenAI Chat）
  - 按内容类型（JSON/代码/日志/散文）压缩，保留错误行，保护最近 N 个工具结果
  - 实测大工具输出可减少 ~88% 字节
- **观测**：`GET /stats` 返回 JSON 指标（请求数、压缩数、字节前后、节省率、平均延迟、
  按端点统计、最近 100 条请求）；`GET /ui`（及 `/`）提供自包含 HTML 仪表盘
- **`silphium setup` 一键初始化**：写默认配置、缺则安装 SurrealDB、启动 DB、应用 schema、
  启动 Gateway，并把 Claude Code / Codex 的配置文件指向 Gateway。幂等，`--no-agents` 跳过 agent 配置
- **`silphium chat` 自动探测 Gateway**：未显式设置 `SILPHIUM_BASE_URL` 时探测 20188 的 `/health`

## 0.3.0 - 2026-12-15

这一版加了一个命令，并把「schema 不对」从一句笼统的报错变成能定位的诊断。

- **`silphium update`**：一条命令完成换版本——下载 → 校验 `checksums.txt` → 替换二进制
  （跟随符号链接，旧文件留 `.bak-<旧版本>`）→ `syscall.Exec` 新二进制迁移 schema →
  输出状态。顺序固定：先换二进制，再迁 schema。新迁移只存在于新二进制里，旧进程迁不了；
  反过来先迁，会得到一个当前程序用不了的库。
  - `--check` 只报告当前/最新版本、schema 差什么、将要做的事，不写盘
  - `--binary` / `--schema` 可单独跑；`--repo`（github / gitee / gitcode）与 `--base-url`
    的选源逻辑同 `install.sh`；`--json` 输出单个对象，进度走 stderr
  - 从源码编译的 `dev` 构建不参与版本比较，仍可迁 schema
  - 失败可恢复：校验失败什么都不写；替换失败保留原文件；exec 失败提示手动跑
    `update --schema`；迁移失败报出失败的文件与语句并打印 doctor 快照，不回滚二进制
  - Windows 没有 `syscall.Exec`，用 build tag 返回明确错误（发布仍只覆盖 linux / darwin）
- **schema 诊断**：`chat` 与 `doctor` 共用 `SchemaStatus.Describe`，报错同时给出缺失的
  表 / analyzer / 索引 / 字段、实际连接的 endpoint / namespace / database、以及可直接
  执行的修复命令。此前三种不同故障（没跑迁移、跑到了别的库、漏了某个迁移）都是一句
  「先运行 make schema」，无法区分。
- **一个已知的坑，写进了修复提示**：`schema/*.surql` 每份都以
  `USE NS silphium DB main;` 开头，会压过 `surreal sql --ns/--db`，所以
  `make schema NS=/DB=` 实际写进 `silphium/main` 而不报错。非默认库的修复提示因此
  换成剥掉 `USE` 行、显式 `--ns/--db` 的命令。

**不改行为**：`ApplySchema` 与 `SchemaStatus` 的既有行为、`install.sh`、对话与记忆的
行为都没有变。

## 0.2.1 - 2026-12-14

这一版不改变对话与记忆的行为，只让系统能说清「这一轮注入了哪些记忆」。

- **记录注入**：`schema/0011` 给 `turn` 与 `task_run` 各加一个 `memories`
  （`array<record<memory>>`，默认 `[]`）。`core.Chat` 在第一次模型调用前发出
  `memory.injected` 事件，transport 收到后立即写 `turn.memories`；`task_run`
  创建时从对应 turn 复制。记录的是记忆 id，不是正文副本——正文仍以 `memory`
  行为唯一真相，跟着编辑走。
- **评估分三类失败**：`cmd/evalmem` 的正例不再只判「答案里有没有期望关键词」，
  而是分 `used`（注入了且答案用上）、`recalled_unused`（注入了但答案没用）、
  `not_recalled`（没进上下文）。三者分开统计，只有 `used` 算通过。
  实测：正例 3/4（用上了 3、召回没用 1、没召回 0），反例 4/4。一直失败的
  `不主动推送` 由此定位为「召回到了、模型没用上」，不是「没召回到」。
- **不改行为**：`core.Core` 接口、召回算法（`Recall` 与 RRF 融合）、
  `use_count` / `last_used_at` 的语义都没动，后者仍按召回瞬间累加。

**升级须知**：这一版要求 `schema/0011` 已应用。未迁移的旧库会被拦下并明确列出
缺失字段（`turn.memories`、`task_run.memories`），不会带病运行。升级后先跑
`make schema`（或 `silphium doctor` 确认），再启动 `chat`。

## 0.2.0 - 2026-12-13

- **TUI**：inline 终端界面（bubbletea v2 + lipgloss v2）并入 `silphium chat`，不再有单独的
  `tui` 子命令：stdin 与 stdout 都是真终端就起 TUI，管道、重定向、CI 走行模式，`--plain`
  强制行模式；非终端输入会先打印一行说明。两个分支共用同一份 flag 与同一个 `wireModel`，
  也共用同一个 core 和同一套接线（会话、记忆、压缩、工具），`core` 未改动。完成的一轮整块
  写进终端 scrollback（一轮只写一次），活区只重绘状态行、流式尾巴与输入框；流式增量按
  50 ms 合并，2000 字的回答不再逐字重绘。派发确认改成消息往返，拒绝可带理由且不中断对话。
- **布局翻转**：输入框移到活区顶部，状态行、流式尾巴、审批提示依次在下方。光标 Y 偏移
  归零——输入框在活区第一行，textarea 报告的 cursor 直接就是终端光标位置，IME 候选框
  不再需要额外偏移修正。
- **命令补全**：输入 `/` 开头时弹出补全列表（输入框与状态行之间），18 条斜杠命令前缀
  匹配，上下箭头选择、Tab/Enter 补全、Esc 关闭，最多显示 10 条超出滚动。
- **输入法**：输入框改用终端真实光标（textarea 关掉虚拟光标，`View()` 交出 `v.Cursor`，
  形状与闪烁沿用 textarea 的配置），中文候选框不再停在原处——之前光标藏在字符样式里，
  真实光标不动，候选框也就跟着不动。
- **会话身份**：`--session <id>` 按 id 或唯一前缀回到指定会话（`--resume` 保持「最近一个」）；
  退出时打印 `会话 session:xxx「标题」· N 轮` 与可复制的 `silphium chat --session …` 两行，
  行模式与 TUI 都有，Ctrl-C 中断退出也打；首轮用户输入按 40 显示列截断成会话标题；一句话
  都没说的会话在退出时删掉，不留空壳。
- **会话列表**：`silphium sessions`（命令行）与 `/sessions`（对话中）列出最近的会话，带轮数、
  最后活动时间与状态。新增 `session.last_active_at`（`AppendTurn` 顺手更新），`--resume`
  改为按最后活动排序——按创建时间排，昨天开的会话今天就续不到。
- **会话回收**：超过 `SILPHIUM_PRUNE_AFTER`（默认 168h，`0` 关闭）没有活动、且从未归档的会话，
  启动时自动释放：先导出 `var/archive/<id>.jsonl.gz`，再让模型写一条会话摘要（存
  `session.archived_summary`）和最多 3 条长期候选（进记忆，带 `archived-session` 标签），
  最后把 turn 正文换成 `[已释放 …]` 占位并标记 `archived`。`silphium prune` 可手动跑，
  默认 dry-run，`--apply` 才执行，`--no-summary` 跳过模型。**不删 turn 行**——`memory.source_turn`、
  `conversation_summary` 与 `/history` 都按 seq 引用，删行会造悬空引用；归档会话仍能打开，
  `/history` 显示占位符而不是报错。
- **流式节流测试不再按固定帧数断言**：2000 次写入的用例原先写死「不超过 40 帧」，
  但 `time.Sleep(200µs)` 在真机上实际按 ~1 ms 睡，整段耗时约 2 s 而不是注释里假设的
  0.4 s，于是 42–43 帧被误判超限、release 的 Vet and test 步骤失败。改成按实测耗时
  算上限（`elapsed/50ms + 2`），断言回到底层契约「每个 50 ms 窗口最多一帧」。

## 0.1.0 - 2026-12-12

首个版本：本机单用户的个人 agent，命令行里对话，内容落进 SurrealDB，可检索、可回溯。

- **对话**：流式输出；多会话；重启不丢，`--resume` 续最近一个会话。模型走 OpenAI 兼容
  接口（默认指向本机 xylem-gateway），`--echo` 可在不调模型的情况下排查输入输出。
  中断（模型报错、Ctrl-C）时屏幕上的半截回复按 `turn.interrupted` 落库，可查但不进下一轮
  上下文；Ctrl-C 以 130 退出。
- **记忆**：每轮结束后台用小模型抽候选，不挡下一轮输入；`/memo` 查看、`/adopt` 入册、
  `/drop` 作废、`/mem` 查看已入册、`/mem --search` 全文检索。只有已入册的记忆作为背景
  注入下一轮，并标注来源会话与轮次；相近的旧条目入册时转 stale 并记 `superseded_by`。
  中文检索先 `search::analyze('zh', …)` 分词再逐词 OR（`content @@ "整句"` 是 AND 语义，
  整句提问几乎必然零命中）。
- **工具**：模型在对话里调用 `exec_task`，由 heron 跑一个子任务。派发时确认一次
  instruction / workdir / max_steps，批准后整个任务 yolo 执行；拒绝不调用执行器，把理由
  作为工具结果回灌，整轮对话不失败。`--yes` 跳过派发确认。执行终态写 `task_run`，事件按
  seq 写 `run_event`。
- **schema**：编号迁移 `schema/0001`–`0004`，`make schema` 幂等；`doctor` 检查连通性与
  已应用字段。
- **发布**：`scripts/build-release.sh` 交叉编译 linux/darwin × amd64/arm64 并生成
  `checksums.txt`；`scripts/install.sh` 按 `uname` 选平台、校验 SHA-256 后装到
  `/usr/local/bin`（不可写时退回 `~/.local/bin`），支持 `--repo github|gitee|gitcode`。
