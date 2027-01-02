# 原生桌面风格约定（线条清晰 · 排版合理）

适用：`/ui/*` 页面的内容区（事件页 0.16.0 起按本约定重排：整窗一体化的窗口工具栏 + 桌面分栏，事件页不再是一个带外框的大卡片）。与 [frontend-layout.md](frontend-layout.md)（页面外壳、页头、限宽）配套使用：外壳管页面怎么摆，这里管工作区内部怎么画。

> 来源说明：2027-01-02 本机无外网检索，以下要点整理自三家桌面平台公开规范的通行做法——Apple Human Interface Guidelines（macOS：Toolbars / Sidebars / Split Views / Lists and Tables / Layout）、Microsoft Fluent 2 与 WinUI 3（NavigationView、分层填充、Subtle Fill、1px 描边分割、4–8px 圆角）、GNOME HIG 与 libadwaita（HeaderBar、Boxed List、8px 网格）。未逐条附链接。

## 一句话

**用 1px 细线和 4/8/12 的间距把信息分好区，而不是用一堆圆角卡片、阴影和大缝隙把同样的信息撑开。**

## 六条原则

1. **一个工作区只有一个框。** 内容区放一个 `.events-layout` 式的容器（`border:1px solid var(--border)`、圆角 10px、`background:var(--panel)`），内部靠 1px 细线分区。不要在面板里再套浮起的卡片（card-in-card），也不要用 `gap:16px` 把几个面板隔成一盘散沙。
2. **分栏用一条线，不用一条缝。** 左列表 + 右检查器（split view）：两栏紧贴，中间 `border-right:1px solid var(--border)`；两栏各自滚动；工作区高度贴合窗口（`calc(100dvh - 页头与通知条高度)`，有通知条用 `:has(> .notice)` 扣减），列表在内部滚，整页不跟着滚。
3. **工具栏是贴在顶上的条，不是卡片。** 首选做成跨两栏的窗口工具栏（事件页 `.events-topbar`）：左边标题 + 问号 tooltip，中间互斥视图用分段控件、紧接下拉与搜索框，右边未读计数与状态按钮（设置入口只在侧栏，不在工具栏重复）；`padding:9px 14px` + 底部 1px 线；控件同高 28px、同圆角 8px、12px 字；宽了自然换行，不另起一张工具条卡片。状态类提示（缺依赖、待登录）并进状态按钮的浮层，不再占一条横幅。
4. **列表用密集行，不用独立卡片。** 行与行之间 `border-top:1px solid var(--border)`，行本身透明底、无边框、小圆角（6–7px）；hover 只加浅填充（`var(--panel-2)`）；选中行用 `var(--accent-soft)` + 2px 强调条（`inset 2px 0 0 var(--accent)`）；行内 padding 上下 8px、行内 gap 3px。双行行高落在 56–62px，单行 28–34px。
5. **检查器直接是面板。** 右栏详情不再套一层带边框、阴影、大圆角的卡片：`background:var(--panel)`、无边框无阴影、`padding:16px 20px`、`overflow-y:auto`、`scrollbar-gutter:stable`；内部小节用 1px 横线分隔（如研判区、消息列表）。
6. **弹出层浮在按钮下面，不抢版面。** 状态、来源这类次要信息收成行内小按钮 + 角色为 `dialog` 的浮层（`position:absolute; top:calc(100% + 6px); z-index:30`、`box-shadow:0 10px 30px var(--shadow)`）；Esc 或点外部关闭并把焦点还给按钮。

## 排版与刻度

| 项 | 值 | 说明 |
|----|----|------|
| 基准字号 | 13–14px | 列表标题 14px / `line-height:1.35`；详情正文 14px / 1.6 |
| 辅助字号 | 12px | 元信息、时间、下拉与按钮文字；`line-height:1.4` |
| 分组头 | 11px | 大写字距 `.04em`、`var(--faint)`（如列表头「事件 / N 条」） |
| 字重 | 400 / 600 | 600 只给标题与未读、选中态；不滥用 650–700 |
| 数字 | `font-variant-numeric: tabular-nums` | 时间、条数、计数 |
| 间距刻度 | 4 / 8 / 12 / 16 / 20 | 行内 3–6，控件间 6，区块间 8–12，页脚 16–24；不再出现 16px 的卡片缝 |
| 控件高度 | 22–24（小）/ 28（常规）/ 32（触控） | 同一行控件必须同高 |
| 圆角 | 控件 7–8 / 分段容器 9–10 / 工作区 10–12 | 不要 14–16px 的大圆角套小圆角 |
| 线条 | 1px `var(--border)` | 外框、分栏、工具栏下沿、行间、列表头下沿，统一一种线 |
| 颜色 | 灰阶 + 单一 `var(--accent)` | 语义色（good / warn / bad）只给状态点与徽标；文字默认 `var(--muted)`，重点 `var(--fg)` |

## 对照清单（改页面前后各看一眼）

- [ ] 页面内容区最多一个外框；面板之间没有「大缝隙」（> 12px 的空档）。
- [ ] 左列表 / 右检查器之间有 1px 竖线；两栏各自滚动；整页在宽屏下不出现竖向滚动条。
- [ ] 工具栏贴顶、有底部 1px 线、控件同高；互斥的状态切换是分段控件；「清除」只在有筛选时出现。
- [ ] 列表行是 1px 分隔的密集行；hover 浅填充；选中行有强调条；行内不套第二层卡片。
- [ ] 空态不画虚线框（在面板内垂直居中纯文字即可）。
- [ ] 窄屏（≤960px）退回单列但**仍不出现整页竖向滚动**：外壳保持 `height:100dvh; overflow:hidden`，工作区单列 `grid-template-rows:auto auto minmax(0,1fr)`，列表 `max-height:min(480px,38dvh)` 内滚、详情占剩余高度由详情卡自己滚、头栏吸顶；分割线挪到底部；无横向滚动。
- [ ] 图标 / 徽标只做点缀：状态不只靠颜色（有文字）；解释性文字走 tooltip，不常驻占版面。

## 事件页的落地（参考实现）

| 部位 | 类名 | 关键值 |
|------|------|--------|
| 一体化外壳 | `.page.events-page` + `.app.app-flush` | 整窗铺满：`padding:0; height:100dvh; display:flex; flex-direction:column; overflow:hidden`；侧栏右侧的投影改成 1px 实线 `.app.app-flush .sidebar::after{width:1px; background:var(--border)}`；**不画外框、不加圆角、不留页边距**——面板直接贴窗口与侧栏 |
| 工作区 | `.events-layout` | `flex:1 1 auto; min-height:0`；`grid-template-columns:minmax(320px,400px) minmax(0,1fr)`；`grid-template-areas:"top top" "list detail"`；无边框 / 圆角，`overflow:hidden` |
| 窗口工具栏 | `.events-topbar` | 跨两栏贴窗口顶，单行 47px（`padding:9px 14px` + 底部 1px 线）；替代通用 `PageHeader`：`h1` 16px / 650 + `.page-help` 问号 tooltip；分段 `.events-status-tab` 高 22px；下拉 / 搜索 / 按钮统一 28px 高、8px 圆角；右侧 `.events-topbar-right` `margin-left:auto`（未读计数 · 来源状态按钮；设置入口只在侧栏左下角，工具栏不重复） |
| 左栏 | `.events-main-col` | `flex` 纵向、`border-right:1px solid var(--border)`、`min-height:0`、`background:var(--pane-list)`（暗 `#171715` / 亮 `#f6f5f0`，比右栏面板深一档，分出「列表 / 阅读」层次） |
| 列表 | `.events-list-panel` + `.events-list` | 列表头透明底 `padding:7px 14px` + 下划线，写当前视图名 + 条数；列表 `flex:1; overflow-y:auto; padding:0`；行间 1px 细线（`color-mix(in srgb,var(--border) 60%,transparent)`） |
| 行 | `.events-item` | 整幅满宽：padding `11px 14px`、圆角 0、hover `var(--hover)`、选中 `var(--accent-soft)` + 2px 内强调条 |
| 检查器 | `.events-detail-card` | `padding:0 24px 28px`、`overflow-y:auto`、无边框 / 阴影；头栏 `.access-detail-head` 吸顶（`position:sticky; top:0; z-index:2; margin:0 -24px; padding:16px 24px 14px` + 底部 1px 线 + `var(--panel)` 底）；正文 `.events-body` 按文档读（透明底、无边框、无内边距、不限高）；元信息 / 正文 / 研判 `max-width:900px`；空态 `.events-detail-empty` 居中 |
| 提示不进横幅 | `.events-source-hint` | dws 缺失 / 等待登录这类「可行动状态」收进工具栏来源状态按钮的浮层顶部（`padding:8px 0 10px` + 下边框，`var(--warn)` 12px + `var(--accent)` 链接）；页面横幅只留给服务未启用、加载失败三类，且做成整幅通栏条（无圆角、无左右边框，贴在工具栏上方） |
| 窄屏 ≤ 960px | 同上 | 外壳仍 `100dvh; overflow:hidden`，不放开高度；工作区单列 `grid-template-rows:auto auto minmax(0,1fr); grid-template-areas:"top" "list" "detail"`；左栏底部 1px 线代替右分割线；`.events-main-col{max-height:min(480px,38dvh)}` 列表内滚；详情占 `1fr` 由 `.events-detail-card{overflow-y:auto}` 内滚、头栏仍 `position:sticky; top:0`；工具栏留在顶部不吸顶（整页本来就不滚） |
