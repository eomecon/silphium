# 前端页面布局约定（/ui 页面）

所有 `/ui/*` 页面共用一套页面外壳：`web/src/components/PageHeader.tsx`（页头）+ `web/src/styles.css` 里的 `.page` / `.page-head`。新页面照这套来，不要再手写页头，也不要给页面加居中限宽。

## 为什么有这份约定（2027-01-01 修订）

工具、知识库、访问、CMDB、项目、事件六页曾同时出现同一个问题：

- `.page{max-width:1240px;margin:0 auto}`（工具页 1180）——1728 宽的窗口里，主栏 1672 宽，页面只占 1240，左右各空出约 216px；内容里的网格、详情卡也跟着变窄；
- 页头三行（eyebrow + 22px 标题 + 用途说明）约 93px 高，右侧大多空着；
- 没有约定也没有检查，每新增一页就复制一遍。

修订后（0.13.3）：`.page` 铺满主栏（1728 宽下内容 1624）；`PageHeader` 单行页头 43px 高（工具页带标签 53px），标题与用途说明同一行，右侧槽放状态 / 计数 / 标签页 / 主操作；≥ 1500px 时元信息 KV 排成两对一行、知识库记忆列表两列。

## 规则

1. **页面铺满主区**：`.page{width:100%; max-width:none; margin:0; padding:16px 24px 32px}`。不要给 `.page` 或某个 `*-page` 加小于窗口的 `max-width`，也不要 `margin:…auto` 居中留白。限制行长是文本块自己的事（约 72–80ch 或既有 `max-width`），不是把整页收窄。
2. **页头只有一行**：用 `PageHeader`，传 `title`、一句 `desc`、可选 `right`（本页最该露出的状态 / 计数 / 标签页 / 主操作；没有就省略）。标题 20px 与说明 12px 同基线；窄屏（≤ 820px）右侧槽自动换到标题下方、左对齐。不再写 `eyebrow`。
3. **内容自己撑开**：
   - 块状集合用 `repeat(auto-fill / auto-fit, minmax(Npx, 1fr))`，随宽度增列（`.tools-grid` 330px、`.events-sources` 220px 是现存例子）；
   - 主从页（访问 / CMDB / 项目 / 事件）用 `minmax(280px, 360px) minmax(0, 1fr)`：列表定宽，详情吃掉剩余宽度；
   - 详情里的元信息 KV 在 `@media (min-width:1500px)` 排成两对一行（`.access-kv` / `.cmdb-kv` / `.events-kv`；项目详情的 `.cmdb-kv` 同享）；
   - 多于一项的纵向列表在宽屏分两列（`.kb-memory-list` 是现存例子）；
   - 不写死 `width:50%` 这类一半宽度。
4. **交付前量一下**：浏览器 1440×900 与 1728×1000 两档，`.page` 宽度 == `.main` 宽度；`.page-head` 高度 ≤ 56px（单行）；`.kv-grid` 等宽屏网格满宽；窄屏 820 / 480 无横向滚动。可以用 Playwright 的 `eval` 量 `getBoundingClientRect()`。

## 自动检查

```bash
python3 scripts/check_page_layout.py
```

CI 的 check 任务也跑这一条。它检查：

- 每个渲染 `.page` 的 `web/src/pages/*Page.tsx` 必须使用 `<PageHeader>`，不能手写 `page-head` 或 `eyebrow`；
- 任何 `.page` / `.*-page` 选择器不得带 < 1600px 的 `max-width`，也不得用 `margin: … auto` 居中；
- 基础 `.page` 规则保持 `width:100%; max-width:none`，基础 `.page-head` 规则保持可换行的横向排版（不是 column）。
