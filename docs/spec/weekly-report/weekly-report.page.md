# 周报页（/ui/reports）— 页面三层

产品说明与开发设计见 [weekly-report.md](weekly-report.md)。使用端：仅 PC 网页，新增路由 `/ui/reports`（`ReportsPage.tsx`）；侧栏主菜单在「事件」下面加第二项「周报」（tip：周报：周二 AI 上报与周五周报的草稿、补录与提交）。外壳沿用事件页的一体化桌面布局（`docs/design/desktop-style.md`）：整窗 Flex 纵向容器（`height:100dvh; overflow:hidden`），窗口工具栏 `.reports-topbar` 贴窗口顶，下面两栏 `.reports-layout`（左期次列表 + 右期次工作区）各自内部滚动，整页不滚。

## 结构层

```mermaid
flowchart LR
  subgraph PAGE["周报页 /ui/reports（整窗一体化）"]
    direction TB
    TOP["窗口工具栏 .reports-topbar<br/>左：周报 h1 + ? 口径 tooltip<br/>中：分段筛选 全部 · 周二 AI 上报 · 周五周报<br/>右：下一期 周二 AI 上报 · 1 月 5 日 18:30（草稿 17:30 生成）"]
    TOP --> LAYOUT
    subgraph LAYOUT["两栏 .reports-layout"]
      direction LR
      LIST["左栏 .reports-list-col<br/>列表头「期次 · N」<br/>整幅密集行：类型徽标（周二 / 周五）+ 标题<br/>+ 状态徽标（生成中 / 待确认 / 已提交 / 生成失败）+ 截止时间"]
      DETAIL["右栏 .reports-detail<br/>吸顶头栏：标题 + 状态徽标 + 已人改｜操作组<br/>元信息行：取材窗口 · 素材计数 · 依据数 · 生成时间<br/>草稿编辑区 textarea<br/>本期素材列表（依据标记 · 手动补录 改 / 删）<br/>补录表单（点「补录一条」展开）"]
    end
    DETAIL --> EMPTYW["空周提示条：本周没有记录到素材，草稿留空（没有编造内容）"]
    DETAIL --> FAIL["生成失败提示条：生成失败：<原因> + 重试生成"]
    DETAIL --> SENDERR["发送失败提示条：发送失败：<原因>，可再点「发送到钉钉」重试"]
    DETAIL --> NOSEL["未选中期次：从左侧选一期查看草稿"]
    PAGE --> DISABLED["页面级提示条：周报助手未启用（[weekly_report].enabled = false）"]
    PAGE --> LOADERR["页面级提示条：加载周报失败：<原因> + 重试"]
  end
```

### 页面外壳与导航

- 路由 `/reports` 注册进现有 `router.tsx`（basepath `/ui`）；`AppShell.tsx` 的 `mainNav` 在「事件」项后加 `{ to: "/reports", label: "周报", tip: "周报：周二 AI 上报与周五周报的草稿、补录与提交" }`，`current` 判 `/ui/reports` 与 `/reports`。
- 页面根 `<section class="page reports-page">`：`padding:0`、`height:100dvh; overflow:hidden`、Flex 纵向；不画外框、不加圆角。桌面端沿用侧栏样式，窄屏沿用既有外壳规则。

### 窗口工具栏 `.reports-topbar`

- 左侧：`<h1>周报</h1>`（16px / 650）+ `.page-help` 问号按钮，悬停或聚焦弹 tooltip：口径「周二 AI 专项上报截止 18:30 · 周五周报截止 14:25；各自提前 1 小时生成草稿；只复制或发送你确认的版本」。
- 中间：分段筛选 `.reports-tabs`，`role="group" aria-label="按期次类型筛选"`，三枚 `<button>`：全部 / 周二 AI 上报 / 周五周报；选中项 `aria-pressed="true"`（只筛左栏列表，不重取数据）。
- 右侧 `.reports-topbar-right`：下一期文字「下一期 周二 AI 上报 · 1 月 5 日 18:30（草稿 17:30 生成）」，来自接口 `next`；没有下一期（极少）时只显示「—」。
- 控件同高 28px、同圆角 8px、12px 字；宽了自然换行，不吸顶（页面本来就不滚）。

### 左栏：期次列表

- 列表头 `.reports-list-head`：「期次 · N」（按当前筛选后的条数）。
- `<ol class="reports-list">`，每行一个全宽 `<button class="reports-item">`（可键盘操作，选中行 `aria-current="true"`）：
  - 第一行：类型徽标 `.reports-kind`（`周二` / `周五`）+ 标题 `.reports-item-title`（取自接口 `title`，如「AI 专项上报 · 1 月 5 日」「周报 · 1 月 8 日」）；
  - 第二行 `.reports-item-meta`：状态徽标 `.reports-badge`（生成中 / 待确认 / 已提交 / 生成失败）+ 截止时间（`M 月 D 日 18:30 截止`）。
- 默认选中最新一期（`deadline_at` 最大）；切换筛选时若选中项被筛掉，自动选筛选后第一条。
- 空态：列表区显示「还没有周报期次」+ 一行说明「每周二 17:30 与周五 13:25 会自动生成草稿」。

### 右栏：期次工作区

- 未选中期次时显示空态「从左侧选一期查看草稿」。
- **吸顶头栏 `.reports-detail-head`**：标题 `.reports-detail-title`（`<h2>`，16px / 650）+ 状态徽标 `.reports-badge` + 可选小标「已人改」；右侧操作组 `.reports-actions`：
  - 「重新生成」`.btn`：待确认 / 生成失败时显示；生成中、已提交不显示；
  - 「复制全文」`.btn`：草稿有正文且不在生成中时显示（已提交也显示）；
  - 「发送到钉钉」`.btn.btn-primary`：**仅 `send_configured` 为真** 且状态为待确认时显示；
  - 「标记已提交」：状态为待确认时显示（未配置钉钉收件人时是主按钮 `.btn.btn-primary`；配置了钉钉收件人时降为次按钮 `.btn`，与主按钮「发送到钉钉」并列——复制路径仍然可用）。
- **元信息行 `.reports-meta`**：`取材窗口 12 月 29 日 18:30 ~ 1 月 5 日 18:30 · 素材 9 条（事件 5 · 活动记录 2 · git 提交 1 · 补录 1）· 依据 6 条 · 生成于 17:30`；`edited` 为真时追加「· 已人改」；`counts.truncated` 为真时末尾追加「· 素材超出上限，只取最近 300 条」；`empty_week` 为真时素材段写「素材 0 条」。
- **草稿编辑区 `.reports-editor`**（`<label>` 视觉隐藏标题「草稿正文」+ `<textarea>`）：
  - 待确认 / 生成失败有正文时：可编辑，等宽文本，停 1 秒（debounce 1000ms）`PUT body` 自动保存；保存成功头栏出现「已保存 HH:MM」小字（3 秒后淡出）；保存失败用吐司「保存失败：<原因>」并保留本地文字，下一次输入再重试保存。
  - 生成中：编辑区换成等宽文字「正在生成草稿…」（`aria-live="polite"`），不可编辑；每 3 秒刷新一次明细，状态不再是生成中即停。生成失败且没有正文时编辑区不渲染，只显示失败提示条。
  - 已提交：同一 `<textarea>` 设 `readOnly`，下方小字「已提交于 <时间> · 只可复制」。
- **本期素材 `.reports-materials`**：
  - 标题行 `.reports-materials-head`：「本期素材（N）」+ 右侧「补录一条」`.btn`（`aria-expanded`、`aria-controls` 指向补录表单；已提交期次不显示该按钮）。
  - 列表 `.reports-material-list`，每行 `.reports-material`：来源徽标（来源 `event` 按事件类型显示：IM 私聊 / 群聊 / 群 @我 / OA 审批 / 邮件；`alma_activity` = 活动记录；`git_commit` = git 提交；`manual` = 补录）+ 标题 + 元信息 `.reports-material-meta`（时间 · 设备「办公室 Mac」或「手动补录」）+ 被 `evidence` 引用到的行带「依据」标记 `.reports-cited`；`manual` 行尾「改」「删」两个文字按钮（已提交期次不显示）。
  - 素材为空时：列表区一行「本期取材窗口内没有素材」。
  - 点「改」：该行原位换成补录表单（预填日期与内容），保存即 `PATCH /api/reports/materials/{id}`，取消恢复原行。
  - 点「删」：浏览器确认框「删除这条补录？」确认后 `DELETE /api/reports/materials/{id}`，成功从列表移除并吐司「已删除」。
- **补录表单 `.reports-manual-form`**（点「补录一条」后出现在素材列表下方；同一时刻只开一个表单）：
  - 日期 `<input type="date">`：默认今天（今天不在本期窗口的日期范围内时默认窗口最后一天），`min` / `max` 取取材窗口的起止日期；
  - 内容 `<textarea rows="3">`，placeholder「写成一条素材，例如：和 XX 讨论了…」；
  - 「保存」`.btn.btn-primary`、「取消」`.btn`；行内错误 `.reports-form-error`：日期不在窗口 →「日期需在取材窗口（M 月 D 日 ~ M 月 D 日）内」；内容为空 →「写点内容再保存」；超过 2000 字 →「内容最多 2000 字」；
  - 保存成功：表单收起、素材列表刷新、素材计数 +1，吐司「已补录；重新生成草稿时才会写进正文」。**不自动改草稿正文**。

### 操作与反馈

- 「重新生成」：弹确认「重新生成会用最新素材重写正文，你的修改会被覆盖。继续？」→ 确认后 `POST regenerate`，返回 202 即切到生成中态并开始 3 秒轮询；取消不发请求。
- 「复制全文」：`navigator.clipboard.writeText(body)` 成功吐司「已复制全文」；失败吐司「复制失败，请手动全选复制」。
- 「标记已提交」：弹确认「确认已经提交了这期草稿？」→ `POST submit {"via":"copy"}` → 成功后该期变已提交只读、列表行状态更新、吐司「已标记已提交」。
- 「发送到钉钉」：弹确认「发送到钉钉：<收件人>？」（收件人取接口 `send_configured` 对应的展示文字：`user:<id>` 显示「个人 <id>」、`group:<id>` 显示「群 <id>」）→ 确认后 `POST send`；成功变已提交（钉钉）、吐司「已发送」；失败（502）显示发送失败提示条，期次仍待确认，可再点「发送到钉钉」重试。
- 「重试生成」：失败提示条里的 `.btn`，`POST regenerate` → 生成中。
- 吐司沿用 `Toasts.tsx`（`role="alert"`，内容带服务端 `error` 文本）。

### 空态与失败态文案

| 场景 | 文案 |
|------|------|
| 列表还没有任何期次 | 「还没有周报期次」+ 说明「每周二 17:30 与周五 13:25 会自动生成草稿」 |
| 未选中期次 | 「从左侧选一期查看草稿」 |
| 生成中 | 「正在生成草稿…」（编辑区），头栏状态徽标「生成中」 |
| 生成失败 | 提示条「生成失败：<原因>」+「重试生成」按钮 |
| 空周 | 提示条「本周没有记录到素材，草稿留空（没有编造内容）」；草稿只有模板标题与小节标题 |
| 发送失败 | 提示条「发送失败：<原因>，可再点「发送到钉钉」重试」；dws 未安装 / 未登录时附链接「去设置 → 集成」（`/settings/integrations`） |
| 已提交 | 输入区只读；只留「复制全文」；下方小字「已提交于 <时间> · 只可复制」 |
| 本期没有素材 | 素材列表区「本期取材窗口内没有素材」+「补录一条」按钮 |
| 补录日期不在窗口 | 行内「日期需在取材窗口（M 月 D 日 ~ M 月 D 日）内」 |
| 服务未启用 | 页面级提示条「周报助手未启用（[weekly_report].enabled = false）」 |
| 加载列表失败 | 页面级提示条「加载周报失败：<原因>」+「重试」按钮 |
| 加载明细失败 | 右栏「加载这期周报失败：<原因>」+「重试」按钮 |

## 样式层

数值只取既有令牌或 4/8 基线刻度（2 / 4 / 8 / 12 / 16 / 24 / 32 / 48）；字号只取 12 / 14 / 16；新增类统一 `.reports-*` 前缀，颜色取既有变量（`var(--panel)` / `var(--panel-2)` / `var(--pane-list)` / `var(--border)` / `var(--bg)` / `var(--fg)` / `var(--muted)` / `var(--accent)` / `var(--accent-soft)` / `var(--good)` / `var(--good-soft)` / `var(--bad)` / `var(--bad-soft)`）。

| 用途 | 选择器 | 值 |
|------|--------|-----|
| 整页容器 | `.page.reports-page` | `padding:0; height:100dvh; overflow:hidden; display:flex; flex-direction:column` |
| 窗口工具栏 | `.reports-topbar` | `display:flex; align-items:center; gap:8px; flex-wrap:wrap; padding:12px 16px; border-bottom:1px solid var(--border); background:var(--panel)` |
| 工具栏标题 | `.reports-topbar h1` | `font-size:16px; font-weight:650; margin:0` |
| 分段筛选 | `.reports-tabs` | `display:flex; gap:2px; padding:2px; border-radius:8px; background:var(--panel-2)`；按钮 `height:24px; padding:0 8px; font-size:12px; border:0; border-radius:6px; background:transparent; color:var(--muted)`；`aria-pressed="true"`：`background:var(--panel); color:var(--fg)` |
| 工具栏右侧 | `.reports-topbar-right` | `margin-inline-start:auto; font-size:12px; color:var(--muted)` |
| 两栏 | `.reports-layout` | `flex:1; min-height:0; display:grid; grid-template-columns:minmax(240px,300px) minmax(0,1fr); overflow:hidden` |
| 左栏 | `.reports-list-col` | `display:flex; flex-direction:column; min-height:0; background:var(--pane-list); border-inline-end:1px solid var(--border)` |
| 列表头 | `.reports-list-head` | `padding:8px 16px; border-bottom:1px solid var(--border); font-size:12px; color:var(--muted)` |
| 列表 | `.reports-list` | `flex:1; min-height:0; overflow-y:auto; margin:0; padding:0; list-style:none` |
| 期次行 | `.reports-item` | `display:block; width:100%; text-align:start; padding:12px 16px; border:0; border-bottom:1px solid var(--border); background:transparent; cursor:pointer`；hover `background:var(--hover)`；选中 `background:var(--accent-soft); box-shadow:inset 2px 0 0 var(--accent)` |
| 行标题 | `.reports-item-title` | `font-size:14px; font-weight:600; color:var(--fg);` |
| 行元信息 | `.reports-item-meta` | `display:flex; align-items:center; gap:8px; margin-top:4px; font-size:12px; color:var(--muted)` |
| 类型徽标 | `.reports-kind` | `font-size:12px; padding:2px 8px; border-radius:6px; background:var(--panel-2); color:var(--muted)` |
| 状态徽标 | `.reports-badge` | `font-size:12px; padding:2px 8px; border-radius:6px; border:1px solid var(--border)`；生成中 / 待确认 `color:var(--accent); background:var(--accent-soft)`；已提交 `color:var(--good); background:var(--good-soft)`；生成失败 `color:var(--bad); background:var(--bad-soft)` |
| 右栏 | `.reports-detail` | `min-height:0; overflow-y:auto; padding:0 24px 24px; background:var(--panel)` |
| 吸顶头栏 | `.reports-detail-head` | `position:sticky; top:0; z-index:2; display:flex; align-items:center; gap:8px; flex-wrap:wrap; margin:0 -24px; padding:16px 24px 12px; background:var(--panel); border-bottom:1px solid var(--border)` |
| 头栏标题 | `.reports-detail-title` | `font-size:16px; font-weight:650; margin:0` |
| 操作组 | `.reports-actions` | `margin-inline-start:auto; display:flex; align-items:center; gap:8px; flex-wrap:wrap`；按钮复用 `.btn`（高 28px、圆角 8px、12px 字），主按钮 `.btn-primary` |
| 元信息行 | `.reports-meta` | `margin:12px 0 16px; font-size:12px; color:var(--muted)` |
| 草稿编辑区 | `.reports-editor` | `width:100%; min-height:320px; resize:vertical; padding:12px 16px; border:1px solid var(--border); border-radius:8px; background:var(--bg); color:var(--fg); font-size:14px; line-height:1.6; font-family:var(--font-mono);` |
| 提示条 | `.reports-notice` | `margin:0 0 12px; padding:8px 12px; border-radius:8px; font-size:12px`；空周 / 一般提示 `background:var(--accent-soft)`；生成失败 / 发送失败 `color:var(--bad); background:var(--bad-soft)` |
| 素材区标题行 | `.reports-materials-head` | `display:flex; align-items:center; gap:8px; margin:24px 0 8px;` 标题 `font-size:14px; font-weight:600;` |
| 素材行 | `.reports-material` | `display:flex; align-items:center; gap:8px; padding:8px 0; border-top:1px solid var(--border); font-size:14px;` |
| 素材元信息 | `.reports-material-meta` | `font-size:12px; color:var(--muted);` |
| 「依据」标记 | `.reports-cited` | `font-size:12px; padding:2px 8px; border-radius:6px; background:var(--accent-soft); color:var(--accent);` |
| 补录表单 | `.reports-manual-form` | `display:flex; flex-direction:column; gap:8px; margin-top:8px; padding:12px 16px; border:1px solid var(--border); border-radius:8px; background:var(--panel-2)` |
| 表单控件 | `.reports-manual-form input, .reports-manual-form textarea` | `font-size:14px; padding:8px 12px; border:1px solid var(--border); border-radius:8px; background:var(--bg); color:var(--fg);` |
| 行内错误 | `.reports-form-error` | `margin:0; font-size:12px; color:var(--bad);` |
| 页面级提示条 | `.reports-page-notice` | `padding:8px 16px; border-bottom:1px solid var(--bad-border); background:var(--bad-soft); color:var(--bad); font-size:12px;` |
| 窄屏 ≤ 960px | `.reports-layout` | 单列 `grid-template-columns:minmax(0,1fr); grid-template-rows:auto minmax(0,1fr)`；左栏 `border-inline-end:0; border-bottom:1px solid var(--border); max-height:min(320px,40dvh)` 内部滚动；右栏照旧内部滚动 |
