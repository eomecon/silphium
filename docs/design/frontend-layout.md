# 前端页面布局约定（/ui 页面）

所有 `/ui/*` 页面共用一套页面外壳：`web/src/components/PageHeader.tsx`（页头）+ `web/src/components/Tooltip.tsx`（提示气泡）+ `web/src/styles.css` 里的 `.page` / `.page-head` / `.tip-*`。新页面照这套来，不要再手写页头，也不要给页面加居中限宽。

## 为什么有这份约定（2027-01-01 修订）

工具、知识库、访问、CMDB、项目、事件六页曾同时出现同一个问题：

- `.page{max-width:1240px;margin:0 auto}`（工具页 1180）——1728 宽的窗口里，主栏 1672 宽，页面只占 1240，左右各空出约 216px；内容里的网格、详情卡也跟着变窄；
- 页头三行（eyebrow + 22px 标题 + 用途说明）约 93px 高，右侧大多空着；
- 没有约定也没有检查，每新增一页就复制一遍。

修订后：0.13.3 让 `.page` 铺满主栏（1728 宽下内容 1624），`PageHeader` 单行页头 43px 高（工具页带标签 53px）；0.13.4 把页头的用途说明收进标题旁问号按钮的 tooltip，页头只剩「标题 + ? + 右侧状态 / 计数 / 标签页 / 主操作」，并给六页与侧栏补上状态、口径、截断值的 tooltip。≥ 1500px 时元信息 KV 排成两对一行、知识库记忆列表两列。

## 高效前端的布局要点（2027-01-01 学习整理）

本机没有外网检索，这一节按 `ct-ui` 规范（Carbon / Material / NN/g 来源）和 Linear、GitHub、Vercel、Grafana、VS Code 这类高频工具界面的通行做法整理：

1. **界面外壳最小化**：顶部只有一行标题与操作，说明性文字不常驻，收进 tooltip / 帮助按钮；每一像素先留给内容与数据。
2. **主区铺满、主从分明**：左侧窄导航（可收起），列表定宽 + 详情吃满剩余宽度；宽屏用网格自动增列，不做居中限宽。
3. **密度与扫读**：单行工具条（筛选在左、主操作在右），表格紧凑、数字 `tabular-nums`，状态用短徽标 + tooltip 释义，颜色之外有文字。
4. **渐进披露**：术语、口径、完整 ID / 路径、通知规则这类低频信息放 tooltip；高频信息（标题、状态、数量、主操作）永远直接可见，不藏在 tooltip 里。
5. **提示要可达**：tooltip 悬停与键盘聚焦都能触发，`aria-describedby` 关联触发器，Esc 关闭，不挡点击（`pointer-events:none`）。
6. **键盘与焦点**：可交互元素可 Tab 到达，`:focus-visible` 有描边；tooltip 触发器不重复制造嵌套 Tab 停靠点。
7. **窄屏不崩**：页头右侧槽换到标题下方；tooltip 在视口内夹紧 / 翻转；无横向滚动。

> 工作区内部的原生桌面风格（线条、分栏、列表行、筛选条、检查器）：见 [desktop-style.md](desktop-style.md)（2027-01-02）。

## 内容优先：不展示无用的说明（2027-01-01 追加）

一个顺手的系统默认只展示数据、状态与动作；说明性文字只在真的需要时出现：

1. **常驻说明一律不进页面**：工具条副标题（「通过 … 安装，随后在机器人配置中绑定」）、区块副标题（「等价于 repo_map；默认 1024 tokens」）、页脚口径注（「统计口径：…」）这类整句说明，要么删掉，要么收进标题旁 `HelpTip`（`?` 按钮）的 tooltip。判断标准：这句话是不是每次打开页面都要读？不是就收起来。
2. **空状态一句话**：只留「现在是什么 + 下一步」（例：「从左侧选择一个项目」+ 空列表面板）；不再重复页面用途或整段教程。
3. **重复的信息只出现一次**：页头徽标的 tooltip 已解释的事（如内置接入注册状态），详情里不再复述一遍括号说明。
4. **零值不占位置**：零计数的状态筛选项不显示（当前选中的除外）；指标为 0 时不列出（知识库记忆卡的引用 / 注入 / 抓取 / 有效 / 失效），只留时间这类总有意义的信息。计数本身（KPI 卡、列表条数）保留。
5. **确认与代价说明保留**：删除确认、审批影响这类「点下去会发生什么」必须留在原地，不能收进 tooltip。
6. **`HelpTip`**：`web/src/components/HelpTip.tsx` 是区块标题旁的 `?` 按钮，复用 `.page-help` 样式；标题与按钮放进 `.title-with-help` 横排。它与 `PageHeader` 的问号是同一个视觉语言。

已按此清理（0.13.5）：工具页两条工具条说明与新建 MCP 弹窗说明、项目页「等价于 repo_map / repo_search_symbol / 只统计定义 / 统计口径 / 外部接入命令」五处说明与空状态教程、CMDB / 访问 / 项目的空态说明段；访问页零计数状态筛选隐藏；知识库记忆卡指标为零时不显示。

## 规则

1. **页面铺满主区**：`.page{width:100%; max-width:none; margin:0; padding:16px 24px 32px}`。不要给 `.page` 或某个 `*-page` 加小于窗口的 `max-width`，也不要 `margin:…auto` 居中留白。限制行长是文本块自己的事（约 72–80ch 或既有 `max-width`），不是把整页收窄。
2. **页头只有一行**：用 `PageHeader`，传 `title`、一句 `desc`（平时收在标题旁 `.page-help` 问号按钮的 tooltip 里，悬停 / 聚焦才显示）、可选 `right`（本页最该露出的状态 / 计数 / 标签页 / 主操作；没有就省略）。窄屏（≤ 820px）右侧槽自动换到标题下方、左对齐。不再写 `eyebrow`，不再把用途说明常驻成一行。
3. **内容自己撑开**：
   - 块状集合用 `repeat(auto-fill / auto-fit, minmax(Npx, 1fr))`，随宽度增列（`.tools-grid` 330px、`.events-sources` 220px 是现存例子）；
   - 主从页（访问 / CMDB / 项目 / 事件）用 `minmax(280px, 360px) minmax(0, 1fr)`：列表定宽，详情吃掉剩余宽度；
   - 详情里的元信息 KV 在 `@media (min-width:1500px)` 排成两对一行（`.access-kv` / `.cmdb-kv` / `.events-kv`；项目详情的 `.cmdb-kv` 同享）；
   - 多于一项的纵向列表在宽屏分两列（`.kb-memory-list` 是现存例子）；
   - 不写死 `width:50%` 这类一半宽度。
4. **补充信息优先用 tooltip**：
   - 用 `web/src/components/Tooltip.tsx`：`<Tooltip content="…">触发器</Tooltip>`，可选 `side`（默认 `top`，贴边自动翻转并在视口内夹紧）；`focusable={false}` 只用于已经可聚焦的按钮 / 列表行内部的徽标（避免嵌套 Tab 停靠点）；区块标题的说明用 `HelpTip`；
   - 说明文字能删就删；留下来的是数据（来源、路径、时间、数量）与代价提示（确认对话框）；
   - 适合放 tooltip 的：口径与定义（KPI 卡、指标数字）、状态 / 来源徽标含义、操作效果（只读 / 写入 / 破坏性）、通知规则、被省略号截断的完整值、图标按钮名称；
   - 不适合放 tooltip 的：主操作、标题、当前状态名这些关键信息本身——它们必须直接可见；tooltip 只是补充，不是唯一载体；
   - 连续重复的同类小字（如记忆卡片的 5 个指标）合成一个 tooltip 挂在整行上，不要每个数字一个；需要提示的纯文本触发器加 `.has-tip`（虚线下划线 + `cursor:help`）；不要同时留原生 `title`（会出现双气泡）。
5. **交付前量一下**：浏览器 1440×900 与 1728×1000 两档，`.page` 宽度 == `.main` 宽度；`.page-head` 高度 ≤ 56px（单行）；`.kv-grid` 等宽屏网格满宽；窄屏 820 / 480 无横向滚动。页头问号按钮悬停 / 聚焦出现 `.tip-bubble`，Esc 关闭。可以用 Playwright 的 `eval` 量 `getBoundingClientRect()`。

## 自动检查

```bash
python3 scripts/check_page_layout.py
```

CI 的 check 任务也跑这一条。它检查：

- 每个渲染 `.page` 的 `web/src/pages/*Page.tsx` 必须使用 `<PageHeader>`，不能手写 `page-head` 或 `eyebrow`；
- 任何 `.page` / `.*-page` 选择器不得带 < 1600px 的 `max-width`，也不得用 `margin: … auto` 居中；
- 基础 `.page` 规则保持 `width:100%; max-width:none`，基础 `.page-head` 规则保持可换行的横向排版（不是 column）；
- 页头说明走 `Tooltip`：`PageHeader.tsx` 必须含 `<Tooltip>`，`Tooltip.tsx` 必须有 `role="tooltip"` 与 `aria-describedby`，`styles.css` 必须有 `.tip-anchor` / `.tip-bubble`。
