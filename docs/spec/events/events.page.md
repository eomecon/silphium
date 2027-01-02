# 事件页（/ui/events）— 页面三层

产品说明与开发设计见 [events.md](events.md)。使用端：仅 PC 网页（左侧主菜单只有「事件」一项，路由 `/ui/events`；0.16.0 首页简化后主菜单只留事件，见 [../home/home.md](../home/home.md)）。

页面外壳沿用共享 `.page`（铺满主区、不再居中限宽、无页边留白，见 `docs/design/frontend-layout.md`）；事件页不使用通用 `PageHeader`，而是把页头做成工作区自带的桌面窗口工具栏 `.events-topbar`（宽屏跨两栏 = 原生应用的标题栏/工具栏，一行 47px，见 `docs/design/desktop-style.md`）：左「事件」`<h1>`（16px / 650）+ 问号按钮（悬停或聚焦弹出页面用途 tooltip）；随后是分段状态切换（全部 / 未读 / 已读 / 已忽略）；中间是来源 / 类型 / 研判三个下拉（有筛选时出现「清除」）与搜索框；右侧是未读计数（tooltip 说明口径）、来源状态按钮（圆点 + 来源正常 / 来源异常 · N / 来源待处理 · N，点开浮层看三源状态与暂停 / 恢复）。工具栏不放「设置」：侧栏左下角已有常驻设置入口，不重复。dws 未安装 / 等待登录不再占横幅，收进来源状态浮层顶部的提示行（含「前往平台集成下载 / 登录」链接，`/settings/integrations`）；页面级提示条只剩服务未启用、加载事件失败、加载来源状态失败三种。**一体化桌面布局**：事件页不用共享 `.page` 的外边距与卡片，也不画外框——`.page.events-page` 改为 `padding:0` 的整窗 Flex 纵向容器（`height:100dvh; overflow:hidden`），从侧栏 1px 分界线（`.app.app-flush .sidebar::after` 由阴影改为 `1px solid var(--border)`）一直铺到窗口右缘与底缘，像原生桌面应用的主窗口。宽屏（> 960px）：`.events-layout` 占满剩余高度（CSS Grid 三区 `top / list / detail`，无边框、无圆角），顶部工具栏 `.events-topbar` 跨两栏、贴窗口顶（底部 1px 线，背景 `var(--panel)`）；下面左栏（400px）= 事件列表（背景略深的 `var(--pane-list)`，列表头显示当前视图名与条数，行区域内部滚动），右栏 = 详情检查器（`events-detail-card`，背景 `var(--panel)`，无独立边框和阴影，内部滚动；顶部标题 + 操作做成吸顶的检查器头栏，随详情滚动保持可见），两栏之间一条 1px 竖线 `.events-main-col`。页面级提示条不再扣减高度，而是作为整幅横条贴在工具栏上方（`flex:none`，无圆角，底部 1px 线）。≤ 960px：改回上下单列（工具栏吸顶、事件列表在上，详情在下），整页随窗口滚动，列表 `max-height:480px`。

## 结构层

```mermaid
flowchart TB
  W["一体化桌面工作区 .events-layout（铺满主区、无外框无圆角；>960px 跨两栏工具栏；≤960px 上下单列）"] --> T["窗口工具栏 .events-topbar（贴窗口顶、跨两栏，47px）：事件 + ? 用途 tooltip ｜ 分段状态切换 ｜ 来源 / 类型 / 研判下拉 + 清除 ｜ 搜索框 ｜ 未读计数 · 来源状态按钮"]
  W --> LP["左栏（400px）：事件列表"]
  W --> D["右栏：详情检查器（全文 / IM 整段消息、元信息、推送与审批状态、操作按钮、研判）"]
  LP --> L["列表头：当前视图名（全部事件 / 未读 / 已读 / 已忽略）· N 条"]
  LP --> R["整幅密集行：时间倒序条目（IM 一段会话一条，带条数）+ 未读点 + 加载更多"]
  T -. 来源状态按钮点开 .-> S["来源状态浮层：dws 缺失 / 等待登录提示行（前往平台集成）+ im / oa / mail 状态、最近事件、暂停 / 恢复"]
  P["事件页 /ui/events"] --> N["页面级提示条（仅三种，整幅横条贴在工具栏上方）：服务未启用 / 加载事件失败 / 加载来源状态失败"]
  P --> W
```

### 交互表

| 可点控件 | 效果 | 哪里变 |
|----------|------|--------|
| 状态胶囊（全部 / 未读 / 已读 / 已忽略） | 原位替换 | 事件列表换成该状态的事件；详情卡回到未选中态 |
| 来源下拉（全部来源 / 钉钉 IM / OA 审批 / 新邮件） | 原位替换 | 事件列表 |
| 类型下拉（全部类型 / 私聊消息 / 群聊 @我 / 群聊消息 / 待我审批 / 新邮件） | 原位替换 | 事件列表 |
| 筛选条「清除」（有状态 / 来源 / 类型 / 研判任一筛选时出现） | 原位替换 | 清空状态、来源、类型、研判与搜索关键字，回到「全部 / 全部来源 / 全部类型 / 全部研判」 |
| 搜索框输入关键字（防抖 300ms 后） | 原位替换 | 事件列表（标题、正文、发送人、会话名含关键字的；IM 段内任意一条消息含关键字也命中） |
| 事件列表里的一行 | 原位替换 | 详情卡换成这条事件的详情（IM 是一段会话：显示整段每条消息；**不自动标已读**）；该行变为选中态 |
| 详情卡「标为已读」 / 「标为未读」 | 原位替换 | 详情卡按钮；事件列表该行的未读标记；工具栏未读计数 |
| 详情卡「忽略」（未忽略时）/ 「取消忽略」（已忽略视图里） | 原位替换 | 事件列表（默认视图移出该行 / 已忽略视图移回）；详情卡回到未选中态；页头未读计数（忽略一条未读时减一） |
| 事件列表底部「加载更多」 | 翻页 | 事件列表（接上下一页的事件，按钮变为「没有更多了」或消失） |
| 来源状态按钮（工具栏右侧，未读计数旁） | 原位替换（点开 / 收起浮层） | 按钮下方靠右浮出「来源状态」浮层：顶部按需出现 dws 缺失 / 等待登录提示行（带「前往平台集成下载 / 登录」链接），下面钉钉 IM / OA 审批 / 新邮件三行；点浮层外或按 Esc 收起，焦点回到按钮 |
| 浮层「暂停」 | 原位替换 | 该来源行：状态徽标变「已暂停」，按钮变「恢复」，原因文字说明暂停期间不入账；列表头按钮的汇总随之更新 |
| 浮层「恢复」 | 原位替换 | 该来源行：状态回到运行时状态（连接中 → 已连接 / 等待登录 / 已断开 + 原因）；列表头按钮的汇总随之更新 |

- 任何请求失败：右下角吐司（沿用 `Toasts.tsx`，`role="alert"`），页面保留上一次成功的数据；空列表显示空态文案，不显示错误页。
- 不做的控件：删除、批量已读、回复、导出、逐条推送 / 通知规则编辑、手动补拉历史。

### 窄屏

- ≤ 960px：整页仍不滚动——`.page.events-page` 保持 `height:100dvh; overflow:hidden`，`.events-layout` 改为单列（`grid-template-rows:auto auto minmax(0,1fr); grid-template-areas:"top" "list" "detail"`，`flex:1 1 auto; min-height:0; overflow:hidden`），工具栏留在顶部（不吸顶，整页不滚）；左栏底部 1px 线代替右分割线，`.events-main-col{max-height:min(480px,38dvh)}`，`.events-list{flex:1}` 在栏内滚动；详情占剩余 `1fr`，由 `.events-detail-card{overflow-y:auto}` 自己滚动，头栏保持吸顶（`margin:0 -16px; padding:14px 16px 12px` 对齐 16px 内边距）。点开事件时既有的 `scrollIntoView` 不再引起整页位移。
- ≤ 760px：工具栏自然换行（标题 + 分段一组；下拉与搜索框一组，搜索框可独占一行；右侧三件一组左对齐），无横向溢出；来源状态浮层改为相对工具栏定位、横跨工具栏宽度（`left:8px; right:8px; width:auto`），超出视口高度时浮层内滚动；详情区内边距 14px（头栏同步 `-14px` 满幅出血）。
- 不做移动端专版。

## 组件层

| 区域 | 有什么 | 关键约束 |
|------|--------|----------|
| 窗口工具栏 | `.events-topbar`：跨两栏贴在窗口顶部的一行（一体化外壳的一部分，无外框）—— 左「事件」`<h1>`（16px / 650）+ 问号按钮（悬停或聚焦弹出 tooltip，内容是页面用途：钉钉私聊、群聊、OA 审批、新邮件实时入账，只积累查阅、不逐条推送到钉钉）；分段状态切换（全部 / 未读 / 已读 / 已忽略）；来源 / 类型 / 研判三个下拉（有任一筛选条件时末尾出现「清除」）；搜索框；右侧未读计数「未读 N」（tooltip 说明未读口径）、来源状态按钮（工具栏不放「设置」，侧栏左下角已有） | 不用通用 `PageHeader`，但保留同一套「标题 + 问号 tooltip」规则（`scripts/check_page_layout.py` 认可窗口工具栏写法）；不写 eyebrow；用途说明不常驻，收在 tooltip；未读 N 用 `font-variant-numeric: tabular-nums`，N 为 0 不显示；分段按钮 `<button>` + `aria-pressed`（组 `role="group"` `aria-label="按状态筛选"`）；下拉有中文 label；搜索框 `type="search"`、占位「搜索标题、正文、发送人…」；筛选区 `role="search"` `aria-label="筛选事件"` |
| 来源状态按钮 + 浮层 | 工具栏右侧一个轻量状态按钮：状态圆点 + 汇总文字（来源正常 / 来源待处理 · N / 来源异常 · N）+ 小三角；点开浮层，顶部按需是 dws 缺失 / 等待登录提示行（带「前往平台集成下载 / 登录」链接），下面三行来源：来源名（钉钉 IM / OA 审批 / 新邮件）、状态徽标（悬停 / 聚焦 tooltip 说明该状态含义）、原因文字、最近事件时间、「暂停 / 恢复」按钮 | 按钮是 `<button>`，`aria-haspopup="dialog"` + `aria-expanded` + `aria-controls`；浮层 `role="dialog"`、`aria-label="来源状态"`，Esc 关闭并把焦点还给按钮，点浮层外关闭；浮层靠按钮右边对齐（`right:0`），≤760px 时横跨工具栏宽度（`left/right:8px`）；汇总口径：任一已断开 → 异常（bad）、任一等待登录或已暂停 → 待处理（warn）、否则正常（good）；状态不只靠颜色：徽标有文字；已连接 = good、等待登录 = warn、已断开 = bad、已暂停 = 中性；原因文字在徽标下一行；「暂停 / 恢复」是 `<button>`，仅请求中的那个来源 `disabled`；来源加载失败时按钮不出现，沿用页面级错误提示条 |
| 页面级提示条 | 仅三种：服务未启用（「事件服务未启用（[events].enabled = false）」）、加载事件失败、加载来源状态失败；dws 未安装 / 等待登录不再占横幅，改为来源状态浮层顶部的提示行 | 用 `.notice`，但抹掉外边距 / 圆角 / 左右边框，做成整幅横条贴在工具栏上方（`padding:8px 14px; border-bottom:1px solid var(--bad-border)`）；因页面是 `100dvh` 的 Flex 纵向容器，工作区 `flex:1` 自动让出高度，不再用 `:has()` 扣减 |
| 事件列表 | 每行：未读点 + 标题 + 相对或绝对时间；下方元信息：类型徽标、研判徽标、条数（IM 且 `message_count` > 1 时显示「N 条」）。IM 标题按钉钉会话口径拼好 —— 群聊「群名 · 发送人：摘要」、私聊「对方：摘要」（群名由 dws 解析，拿不到时回退「群聊」；摘要为清洗过的最新一条消息首行，媒体占位显示 `[图片]` / `[文件]`），会话名与发送人已经在标题里，元信息不再重复显示 who；OA / 邮件标题分别是审批标题 / 邮件主题，元信息仍显示发送人 · 会话；底部「加载更多」按钮 / 「没有更多了」；加载中骨架或文字 | 用 `<ol>` + `<li>`，每行是 `<button>`（可键盘操作），选中行 `aria-current="true"`；未读不只靠颜色：未读点 + 标题加粗 + 视觉隐藏的「未读」文字；标题用 `InlineMarkdown` 行内渲染：去掉开头的 `#### ` 等标题标记，`<font color>` 按该颜色显示，`<br>` 换行，其余未知标签当文本；不显示原始 `####` / `<font` 字样；空态文案见下 |
| 详情卡 | 标题、来源 / 类型（徽标 tooltip 解释该类型含义）、发送人（名 + 稳定 ID 可省略）、会话、事件时间、正文、推送状态（未发送「不推送（只入账）」/ 已发送 + 时间（旧版）/ 失败 + 原因（旧版）；值带 tooltip 说明事件只入账、不推送到钉钉，原消息已在钉钉里）、审批状态（待处理 / 已办，仅 oa_approval；徽标 tooltip 解释）、操作按钮「标为已读 / 标为未读」「忽略 / 取消忽略」 | 未选中时显示空态提示「从左侧选一条事件查看详情」；**IM 会话段的正文是整段消息列表**：每条一行「发送人 · 时间」小字 + 正文（Markdown 渲染，被 @我 的那条在发送人后带「@我」小徽标），按时间升序，超过 `max-height` 可滚；邮件 / OA 仍是单个正文块；标题同列表用 `InlineMarkdown`；正文用 `.md-content` 渲染 Markdown（标题、分隔线、无序 / 有序列表、加粗、斜体、行内代码、链接、`<font color>` 着色、`<br>` 换行；其它 HTML 标签当文本显示），空正文显示「（无正文）」；正文容器 `overflow-wrap: anywhere`、`max-height` 内可滚、可选中复制；元信息用 key-value 行，宽屏（≥ 1500px）排成两对一行（4 列）；忽略/已读按钮按当前状态切换文案与动作；`aria-live="polite"` 报「已标为已读」等结果 |
| 吐司 | 请求失败的提示（沿用 `Toasts.tsx`） | `role="alert"`；内容带服务端 `error` 文本 |

### 空态与失败态文案

| 场景 | 文案 |
|------|------|
| 列表为空（无任何事件） | 标题「还没有事件」；说明「钉钉私聊、群聊（含 @我）、待我审批的 OA 和新邮件接入后，会出现在这里。」 |
| 筛选 / 搜索后为空 | 「没有符合条件的事件」+ 「清除筛选」按钮（清空来源、类型、状态、关键字） |
| 未选中详情 | 「从左侧选一条事件查看详情」 |
| 来源等待登录 | 工具栏来源状态按钮显示「来源待处理 · N」；浮层顶部提示行「dws 等待登录：在终端运行 dws auth login，或在平台集成页点「登录钉钉」，登录后来源会自动重连。」+ 链接「前往平台集成登录」；对应来源徽标「等待登录」 |
| 找不到 dws | 工具栏来源状态按钮显示「来源异常 · N」；浮层顶部提示行「未找到可用的 dws：安装 dingtalk-workspace-cli，并确认 [events].dws_bin 指向可执行文件。」+ 链接「前往平台集成下载」；对应来源徽标「已断开」 |
| 找不到 dws（来源明细） | 「已断开」+ 原因文字「未找到 dws 可执行文件（检查 [events].dws_bin）」（在来源状态浮层的该来源行） |
| 服务未启用 | 窗口顶部横条「事件服务未启用（[events].enabled = false）」（工具栏上方，整幅通栏） |
| 请求失败 | 吐司显示服务端 `error` 文本，如「加载事件失败：…」 |

## 样式层

数值只取既有令牌或 4px 基线刻度（4 / 8 / 12 / 16 / 24）；不发明中间值。新增类统一 `.events-*` 前缀，`:root` 与 `body.light` 两套变量都继承。

| 用途 | 值 |
|------|----|
| 页面外边距 | 事件页覆盖共享 `.page` 的留白：`.page.events-page{display:flex; flex-direction:column; height:100vh; height:100dvh; min-height:0; padding:0; overflow:hidden}`——铺满主区、从侧栏分界线贴到窗口右缘与底缘；侧栏与内容的分界由阴影改为 1px 线：`.app.app-flush .sidebar::after{width:1px; background:var(--border)}`（`app-flush` 只挂在事件路由上，由 `AppShell` 按 `isEvents` 加）；窄屏不恢复 `.page` 的 padding |
| 工具栏标题 | 替代通用 `PageHeader`：`.events-topbar-title` 内 `<h1 id="events-title">` 16px / 650、行高 28px、`letter-spacing:-.015em`；问号按钮沿用 `.page-help`（20px 圆、`var(--faint)`、hover `var(--fg)`、`focus-visible` 2px `var(--accent)`）；不再渲染 `.page-head` |
| Tooltip | `Tooltip.tsx`：`role="tooltip"`、`aria-describedby` 关联触发器，悬停延迟约 260ms、聚焦立即显示，Esc / 滚动 / 失焦关闭，`position:fixed` 气泡在视口内夹紧并翻转；`.tip-bubble` 统一为 `var(--toast-bg)` 底、`1px solid var(--border-strong)` 边框、圆角 8px、padding 8px 12px、12px 字、`pointer-events:none`；纯文本触发器加 `.has-tip`（虚线下划线） |
| 来源状态按钮 | 工具栏右侧、未读计数旁；透明底、无边框、`min-height:24px`、padding `0 6px`、圆角 999px、12px 字、`var(--muted)`；圆点 6px；hover / 展开时背景 `var(--panel-2)` + 边框 `var(--border)`；待处理 / 异常文字用 `var(--warn)` / `var(--bad)`；小三角 7×4px，随 `aria-expanded` 旋转 180°（`prefers-reduced-motion` 关闭过渡） |
| 来源状态浮层 | 相对按钮 `position:absolute; top:calc(100% + 6px); right:0; left:auto; z-index:30; width:min(320px, calc(100vw - 120px)); max-height:calc(100vh - 140px); overflow-y:auto`（≤760px 改为相对工具栏 `left:8px; right:8px; width:auto`）；背景 `var(--panel)`、边框 `1px solid var(--border)`、圆角 12px、padding `2px 12px`、阴影 `0 10px 30px var(--shadow)`；提示行 `.events-source-hint`：`padding:8px 0 10px` + 下边框 `var(--border)`，字 `var(--warn)` 12px，链接 `var(--accent)`；来源行 `padding:10px 0` + 行间 `border-top:1px solid var(--border)`；来源名 13px / 600；最近事件时间 12px `var(--faint)` `tabular-nums`；暂停 / 恢复按钮 24px 高、边框 `var(--border)`、圆角 8px |
| 状态徽标 | 沿用共享 `.badge`（11px、圆角 4px、边框随色调）：已连接：字 `var(--good)` + 边 `var(--good-border)`；等待登录：字 `var(--warn)` + 边 `var(--warn-border)`；已暂停：中性（默认 `var(--muted)` + `var(--border)`）；已断开：字 `var(--bad)` + 边 `var(--bad-border)` |
| 窗口工具栏 | `.events-topbar`：`grid-area:top`，`display:flex; flex-wrap:wrap; align-items:center; gap:6px 8px; padding:9px 14px; border-bottom:1px solid var(--border); background:var(--panel)`，单行高 47px（宽了自然换行，工作区总高不变；≤960px 改为 `position:sticky; top:0; z-index:20` 吸顶）；标题 `h1` 16px / 650、行高 28px；分段控件 `.events-status-tabs`（`background:var(--panel); border:1px solid var(--border); border-radius:9px; padding:2px; gap:2px`），按钮 `.events-status-tab` 高 22px、padding `0 9px`、圆角 7px、激活 `background:var(--accent-soft)` + 边框 `var(--accent-border)`；筛选组 `.events-topbar-search` `flex:1 1 360px`、`gap:6px`；下拉 `.events-select` 原生宽度（`width:auto`，不超过 120px）、高 28px、圆角 8px、12px 字；搜索 `.events-search` `flex:1 1 180px; max-width:420px`、高 28px；「清除」`.events-filter-clear` 高 28px、透明底、边框 `var(--border)`、圆角 8px；右侧组 `.events-topbar-right` `margin-left:auto; gap:8px`；未读计数 12.5px / 600 `var(--accent)` |
| 工作区 | `.events-layout`：`display:grid; flex:1 1 auto; min-height:0; grid-template-columns:minmax(320px, 400px) minmax(0, 1fr); grid-template-rows:auto minmax(0, 1fr); grid-template-areas:"top top" "list detail"; background:var(--panel); overflow:hidden`——**没有外框、圆角和外边距**（不是一张大卡片），面板直接贴着窗口和侧栏；左栏 `.events-main-col` `grid-area:list; border-right:1px solid var(--border); background:var(--pane-list)`（主题令牌：暗色 `#171715`、亮色 `#f6f5f0`，比详情面板略深一档，分出「来源列表 / 阅读窗格」的桌面层次）；检查器 `.events-detail-card` `grid-area:detail; background:var(--panel)`；页面级提示条作为整幅横条排在 `.events-layout` 之前、分走自己的高度；≤960px `flex:none; grid-template-areas:"top" "list" "detail"`、`height:auto; overflow:visible` |
| 列表行 | 整幅密集行而非独立卡片：`.events-list` `flex:1; min-height:0; overflow-y:auto; padding:0; gap:0`；列表头 `.access-list-head` 透明底、`padding:7px 14px`、底部 1px 线，左侧写当前视图名（全部事件 / 未读 / 已读 / 已忽略）、右侧条数；相邻 `li` 之间 `border-top:1px solid color-mix(in srgb, var(--border) 60%, transparent)`；`.events-item` 无边框、透明底、圆角 0、padding `11px 14px`、行内 gap 3px，hover / 选中都整行满幅；hover `background:var(--hover)`；选中行 `background:var(--accent-soft)` + `box-shadow:inset 2px 0 0 var(--accent)`；聚焦 `outline:2px solid var(--accent); outline-offset:-2px`；标题 14px / `line-height:1.35`，未读标题 `font-weight:600`；元信息 12px / `line-height:1.4`、间距 `3px 6px` |
| 未读点 | 6px 圆点 `var(--accent)`；旁边视觉隐藏文字「未读」 |
| 类型徽标 | 12px，`var(--chip-fg)` 字 + `var(--panel-3)` 底、圆角 12px、padding `2px 8px` |
| 条数徽标 | 紧随标题后的 `N 条`：12px、`var(--muted)` 字、`var(--panel-3)` 底、圆角 12px、padding `2px 8px`；`font-variant-numeric: tabular-nums`；仅 IM 且 `message_count` > 1 时显示 |
| 整段消息列表 | `.events-messages`：`list-style:none; margin:10px 0 0; padding:0`（不再套 `.events-body` 的框）；每条 `padding:8px 0; border-bottom:1px solid var(--border)`（最后一条无）；发送人行 12px `var(--muted)`（发送人 + ` · ` + 时间，`tabular-nums`）；正文 14px / `line-height:1.6` 复用 `.md-content`；@我 小徽标同类型徽标尺寸，字 `var(--accent)` |
| 详情检查器 | `.events-detail-card`：背景 `var(--panel)`、无边框 / 圆角 / 阴影（直接是右栏面板），`padding:0 24px 28px`、`overflow-y:auto`、`scrollbar-gutter:stable`；头栏 `.access-detail-head` 做成吸顶检查器头（`position:sticky; top:0; z-index:2; margin:0 -24px; padding:16px 24px 14px; border-bottom:1px solid var(--border); background:var(--panel)`），长事件滚动时标题与「标为已读 / 忽略」一直可见；正文按文档读，不再套卡片：`.events-body` 透明底、无边框、无内边距、不设 `max-height`（随详情一起滚），14px / `line-height:1.65`，内部复用既有 `.md-content` 的标题 / 列表 / 链接 / 代码样式；元信息、正文、研判区 `max-width:900px` 限行宽；未选中空态 `.events-detail-empty` 取消虚线框、垂直水平居中占满右栏；标题 16px / 600；元信息行 12px，键 `var(--faint)`、值 `var(--fg)`，≥ 1500px `.events-kv` 为 4 列（两对一行）；空正文 `var(--muted)`；≤960px 头栏取消吸顶（`position:static`）并保留满幅 1px 下划线 |
| 按钮 | 沿用既有 `.btn` / `.btn-ghost` 风格（若 `.access` 页有对应类则复用）；最小高度 30px；聚焦 `:focus-visible` 2px `var(--accent)` 描边（全局既有） |
| 空态 | 沿用 `.empty-state`（居中、`var(--muted)` 文字） |
