# 事件页（/ui/events）— 页面三层

产品说明与开发设计见 [events.md](events.md)。使用端：仅 PC 网页（现有 Web UI 的左侧栏新增「事件」，路由 `/ui/events`）。

页面外壳沿用共享 `.page`（铺满主区、不再居中限宽，见 `docs/design/frontend-layout.md`）与 `PageHeader` 单行页头：标题「事件」+ 问号按钮（悬停或聚焦弹出页面用途 tooltip）在左，未读计数在右。宽屏（> 960px）：主区左右双栏——左列工具条 + 事件列表，右列详情卡；两列都可滚动，左列面板 `position: sticky` 贴顶（照 `.access-layout` / `.access-list-panel` 的既有做法）。≤ 960px：主区改为上下单列（工具条、事件列表在上，详情卡在下），来源状态区自然折成单列。

## 结构层

```mermaid
flowchart TB
  P["事件页 /ui/events"] --> H["页头 PageHeader：标题「事件」 + 问号（用途 tooltip） + 未读计数（右）"]
  P --> S["来源状态区：im / oa / mail 三张来源卡"]
  P --> N["提示条：dws 未安装 / 未登录时出现"]
  P --> M["主区（>960px 左右双栏；≤960px 上下单列）"]
  M --> T["工具条：状态胶囊组 · 来源下拉 · 类型下拉 · 搜索框"]
  M --> L["事件列表：时间倒序条目（IM 一段会话一条，带条数）+ 未读标记 + 加载更多"]
  M --> D["详情卡：全文（IM 为整段消息）、发送人、会话、时间、推送状态、审批状态、操作按钮"]
  T --- L
  L --- D
```

### 交互表

| 可点控件 | 效果 | 哪里变 |
|----------|------|--------|
| 状态胶囊（全部 / 未读 / 已读 / 已忽略） | 原位替换 | 事件列表换成该状态的事件；详情卡回到未选中态 |
| 来源下拉（全部来源 / 钉钉 IM / OA 审批 / 新邮件） | 原位替换 | 事件列表 |
| 类型下拉（全部类型 / 私聊消息 / 群聊 @我 / 群聊消息 / 待我审批 / 新邮件） | 原位替换 | 事件列表 |
| 搜索框输入关键字（防抖 300ms 后） | 原位替换 | 事件列表（标题、正文、发送人、会话名含关键字的；IM 段内任意一条消息含关键字也命中） |
| 事件列表里的一行 | 原位替换 | 详情卡换成这条事件的详情（IM 是一段会话：显示整段每条消息；**不自动标已读**）；该行变为选中态 |
| 详情卡「标为已读」 / 「标为未读」 | 原位替换 | 详情卡按钮；事件列表该行的未读标记；页头未读计数 |
| 详情卡「忽略」（未忽略时）/ 「取消忽略」（已忽略视图里） | 原位替换 | 事件列表（默认视图移出该行 / 已忽略视图移回）；详情卡回到未选中态；页头未读计数（忽略一条未读时减一） |
| 事件列表底部「加载更多」 | 翻页 | 事件列表（接上下一页的事件，按钮变为「没有更多了」或消失） |
| 来源卡「暂停」 | 原位替换 | 该来源卡：状态徽标变「已暂停」，按钮变「恢复」，原因文字说明暂停期间不入账 |
| 来源卡「恢复」 | 原位替换 | 该来源卡：状态回到运行时状态（连接中 → 已连接 / 等待登录 / 已断开 + 原因） |

- 任何请求失败：右下角吐司（沿用 `Toasts.tsx`，`role="alert"`），页面保留上一次成功的数据；空列表显示空态文案，不显示错误页。
- 不做的控件：删除、批量已读、回复、导出、逐条推送 / 通知规则编辑、手动补拉历史。

### 窄屏

- ≤ 960px：`.events-layout` 单列（`.events-list-panel` 不再 sticky，`max-height` 放开）；点开一条事件后页面滚动到详情卡（`scrollIntoView` 行为与 `.access` 页一致）。
- ≤ 760px：来源状态卡单列；工具条换行（状态胶囊一组、来源与类型下拉一行、搜索框占满一行）。
- 不做移动端专版。

## 组件层

| 区域 | 有什么 | 关键约束 |
|------|--------|----------|
| 页头 | `PageHeader` 单行：左侧标题「事件」+ 问号按钮（悬停或聚焦弹出 tooltip，内容是页面用途：钉钉私聊、群聊、OA 审批、新邮件实时入账，只积累查阅、不逐条推送到钉钉）；右侧槽放未读计数「未读 N」（tooltip 说明未读口径） | 不写 eyebrow；用途说明不常驻，收在 tooltip；未读 N 用 `font-variant-numeric: tabular-nums`；N 为 0 时不显示计数；窄屏（≤ 820px）右侧槽换行到标题下方、左对齐 |
| 来源状态区 | 三张来源卡：来源名（钉钉 IM / OA 审批 / 新邮件）、状态徽标（悬停 / 聚焦 tooltip 说明该状态含义）、原因文字、最近事件时间、「暂停 / 恢复」按钮 | 状态不只靠颜色：徽标有文字；已连接 = good、等待登录 = warn、已断开 = bad、已暂停 = 中性；原因文字在徽标旁边或下一行；「暂停 / 恢复」是 `<button>`，`disabled` 时说明原因 |
| 提示条 | dws 未安装 / 未登录时的可操作提示（去哪装、去哪登录）+ 链接按钮「前往平台集成下载」/「前往平台集成登录」 | 仅在存在 `waiting_login` 或「未找到 dws」的 `disconnected` 时出现；用 `.notice.notice-action` 样式（左右排布，窄屏换行）；链接跳到 `/ui/settings/integrations` |
| 工具条 | 状态胶囊组（全部 / 未读 / 已读 / 已忽略）、来源下拉、类型下拉、搜索框 | 状态胶囊用 `aria-pressed`；下拉有中文 label；搜索框 `type="search"`、占位文案「搜索标题、正文、发送人…」 |
| 事件列表 | 每行：未读点 + 类型徽标 + 标题（IM = 最新一条消息摘要）+ 会话名（私聊显示对方名、群聊显示群名）+ 条数（IM 且 `message_count` > 1 时显示「N 条」）+ 相对或绝对时间；底部「加载更多」按钮 / 「没有更多了」；加载中骨架或文字 | 用 `<ol>` + `<li>`，每行是 `<button>`（可键盘操作），选中行 `aria-current="true"`；未读不只靠颜色：未读点 + 标题加粗 + 视觉隐藏的「未读」文字；标题用 `InlineMarkdown` 行内渲染：去掉开头的 `#### ` 等标题标记，`<font color>` 按该颜色显示，`<br>` 换行，其余未知标签当文本；不显示原始 `####` / `<font` 字样；空态文案见下 |
| 详情卡 | 标题、来源 / 类型（徽标 tooltip 解释该类型含义）、发送人（名 + 稳定 ID 可省略）、会话、事件时间、正文、推送状态（未发送「不推送（只入账）」/ 已发送 + 时间（旧版）/ 失败 + 原因（旧版）；值带 tooltip 说明事件只入账、不推送到钉钉，原消息已在钉钉里）、审批状态（待处理 / 已办，仅 oa_approval；徽标 tooltip 解释）、操作按钮「标为已读 / 标为未读」「忽略 / 取消忽略」 | 未选中时显示空态提示「从左侧选一条事件查看详情」；**IM 会话段的正文是整段消息列表**：每条一行「发送人 · 时间」小字 + 正文（Markdown 渲染，被 @我 的那条在发送人后带「@我」小徽标），按时间升序，超过 `max-height` 可滚；邮件 / OA 仍是单个正文块；标题同列表用 `InlineMarkdown`；正文用 `.md-content` 渲染 Markdown（标题、分隔线、无序 / 有序列表、加粗、斜体、行内代码、链接、`<font color>` 着色、`<br>` 换行；其它 HTML 标签当文本显示），空正文显示「（无正文）」；正文容器 `overflow-wrap: anywhere`、`max-height` 内可滚、可选中复制；元信息用 key-value 行，宽屏（≥ 1500px）排成两对一行（4 列）；忽略/已读按钮按当前状态切换文案与动作；`aria-live="polite"` 报「已标为已读」等结果 |
| 吐司 | 请求失败的提示（沿用 `Toasts.tsx`） | `role="alert"`；内容带服务端 `error` 文本 |

### 空态与失败态文案

| 场景 | 文案 |
|------|------|
| 列表为空（无任何事件） | 标题「还没有事件」；说明「钉钉私聊、群聊（含 @我）、待我审批的 OA 和新邮件接入后，会出现在这里。」 |
| 筛选 / 搜索后为空 | 「没有符合条件的事件」+ 「清除筛选」按钮（清空来源、类型、状态、关键字） |
| 未选中详情 | 「从左侧选一条事件查看详情」 |
| 来源等待登录 | 「等待登录：在平台集成页点「登录钉钉」（或运行 dws auth login）」 |
| 找不到 dws | 「已断开：未找到 dws 可执行文件（检查 [events].dws_bin）」 |
| 服务未启用 | 页头下方提示「事件服务未启用（[events].enabled = false）」 |
| 请求失败 | 吐司显示服务端 `error` 文本，如「加载事件失败：…」 |

## 样式层

数值只取既有令牌或 4px 基线刻度（4 / 8 / 12 / 16 / 24）；不发明中间值。新增类统一 `.events-*` 前缀，`:root` 与 `body.light` 两套变量都继承。

| 用途 | 值 |
|------|----|
| 页面外边距 | 沿用共享 `.page`：`width:100%; max-width:none; margin:0; padding:16px 24px 32px;`（铺满主区，不再限宽居中）；窄屏 ≤ 820px 改为 `padding:16px;`，≤ 480px 改为 `padding:12px;` |
| 页头 | `PageHeader`：`.page-head` 单行 `display:flex; flex-wrap:wrap; align-items:center; justify-content:space-between; gap:8px 24px; padding-bottom:12px;`、底边 `1px solid var(--border)`；`.page-head-main` 内标题 20px / 600 与问号按钮 `.page-help` 同一行，说明文字在 tooltip 气泡 `.tip-bubble` 内（12px）；右侧 `.page-status` 为 `display:flex; gap:8px; justify-content:flex-end;`；窄屏 ≤ 820px 换行左对齐 |
| Tooltip | `Tooltip.tsx`：`role="tooltip"`、`aria-describedby` 关联触发器，悬停延迟约 260ms、聚焦立即显示，Esc / 滚动 / 失焦关闭，`position:fixed` 气泡在视口内夹紧并翻转；`.tip-bubble` 统一为 `var(--toast-bg)` 底、`1px solid var(--border-strong)` 边框、圆角 8px、padding 8px 12px、12px 字、`pointer-events:none`；纯文本触发器加 `.has-tip`（虚线下划线） |
| 来源状态区 | `display:grid; grid-template-columns:repeat(auto-fit, minmax(220px, 1fr)); gap:12px; margin-top:16px` |
| 来源卡 | 背景 `var(--panel)`、边框 `1px solid var(--border)`、圆角 12px、padding `12px 16px` |
| 状态徽标 | 已连接：字 `var(--good)` + 边 `var(--good-border)`；等待登录 / 已暂停：字 `var(--warn)` + 边 `var(--warn-border)`；已断开：字 `var(--bad)` + 边 `var(--bad-border)`；底色 `var(--panel-2)`，圆角 12px，12px（无 `--good-soft` 变量，不用）|
| 工具条 | 沿用 `.access-toolbar`（背景 `var(--panel)`、边框 `var(--border)`、圆角 12px、gap 12px、padding `12px 16px`）；状态胶囊沿用 `.access-filter` / `.access-filter.active` |
| 主区双栏 | `.events-layout`: `display:grid; grid-template-columns:minmax(300px, 380px) minmax(0, 1fr); gap:16px; align-items:start`；≤960px 改为单列 `minmax(0,1fr)` |
| 列表行 | padding `8px 12px`、`border-bottom:1px solid var(--border)`、选中行 `background:var(--accent-soft)`、`border-color:var(--accent-border)`；hover 边框 `var(--border-strong)`；标题 14px `var(--fg)`，未读标题 `font-weight:600`；元信息 12px `var(--muted)` / `var(--faint)` |
| 未读点 | 8px 圆点 `var(--accent)`；旁边视觉隐藏文字「未读」 |
| 类型徽标 | 12px，`var(--chip-fg)` 字 + `var(--panel-3)` 底、圆角 12px、padding `2px 8px` |
| 条数徽标 | 紧随标题后的 `N 条`：12px、`var(--muted)` 字、`var(--panel-3)` 底、圆角 12px、padding `2px 8px`；`font-variant-numeric: tabular-nums`；仅 IM 且 `message_count` > 1 时显示 |
| 整段消息列表 | `.events-messages`：`list-style:none; margin:0; padding:0`；每条 `padding:8px 0; border-bottom:1px solid var(--border)`（最后一条无）；发送人行 12px `var(--muted)`（发送人 + ` · ` + 时间，`tabular-nums`）；正文 14px / `line-height:1.6` 复用 `.md-content`；@我 小徽标同类型徽标尺寸，字 `var(--accent)` |
| 详情卡 | 背景 `var(--panel-2)`、边框 `1px solid var(--border)`、圆角 12px、padding `16px`；标题 16px / 600；元信息行 12px，键 `var(--faint)`、值 `var(--fg)`，≥ 1500px `.events-kv` 为 4 列（两对一行）；正文容器 `.events-body`: 14px / `line-height:1.6`、`max-height:420px` 可滚，内部复用既有 `.md-content` 的标题 / 列表 / 链接 / 代码样式；空正文 `var(--muted)` |
| 按钮 | 沿用既有 `.btn` / `.btn-ghost` 风格（若 `.access` 页有对应类则复用）；最小高度 30px；聚焦 `:focus-visible` 2px `var(--accent)` 描边（全局既有） |
| 空态 | 沿用 `.empty-state`（居中、`var(--muted)` 文字） |
