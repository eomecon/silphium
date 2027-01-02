# 首页（/ui/）与全局侧栏（AppShell）— 页面三层

产品说明与开发设计见 [home.md](home.md)。使用端：仅 PC 网页（现有 Web UI 的首页 `HomePage.tsx` 与全局侧栏 `AppShell.tsx`）。路由不变：首页 `/ui/`，事件 `/ui/events`，8 个迁入页 `/ui/chat`、`/ui/work`、`/ui/bots`、`/ui/tools`、`/ui/knowledge`、`/ui/access`、`/ui/cmdb`、`/ui/projects`，既有设置页 `/ui/settings/*`。

宽屏与窄屏：首页沿用既有 `.home-page` 居中铺满；侧栏默认窄栏 56px，点顶部折叠按钮展开为 200px；≤ 760px 沿用既有侧栏行为，不另做移动端专版。

## 结构层

```mermaid
flowchart LR
  subgraph 侧栏["左侧栏（AppShell）"]
    direction TB
    HEAD["品牌 S / Silphium Gateway + 折叠按钮"] --> NAV
    subgraph NAV["导航区（二选一）"]
      direction TB
      MAIN["主菜单 aria-label=主菜单（首页 / 事件页）<br/>事件"]
      SET["设置菜单 aria-label=设置菜单（设置页与 8 个迁入页）<br/>组「平台」：集成 · 模型 · 观测 · 调试<br/>组「AI 的数据」：工作区 · 任务 · 机器人 · 工具 · 知识库 · 访问 · CMDB · 项目"]
    end
    NAV --> FOOT["页脚：主页（仅设置页/迁入页显示）· 设置 · 主题切换 · 在线状态"]
  end
  侧栏 --> MAINAREA["主区：当前页面（首页 / 事件 / 迁入页 / 设置页）"]
```

### 首页 `/ui/`

- 一个 `<section class="home-page">`，内含视觉隐藏的一级标题 `<h1 id="home-title" class="sr-only">Silphium Gateway</h1>` 与 `<p class="home-hello">hello world</p>`。
- 不渲染钉钉引导卡、三步清单、主按钮；不发起 `/api/integrations` 请求。

### 侧栏导航

- 主菜单（`!isSettings`）：一个 `<nav class="sidebar-nav" aria-label="主菜单">`，只含一项——事件（`to="/events"`，tooltip「事件：钉钉私聊、群聊、OA 审批与新邮件收件箱」，`aria-current` 判断 `isEvents`）。
- 设置菜单（`isSettings`）：一个 `<nav class="sidebar-nav" aria-label="设置菜单">`，内有两组：
  - `<div class="side-nav-group" role="group" aria-labelledby="side-nav-group-platform">`，组标题 `<div class="side-nav-group-label" id="side-nav-group-platform">平台</div>`，依次：集成（`/settings/integrations`）、模型（`/settings/models`）、观测（`/settings/observability`）、调试（`/settings/debug`）。
  - `<div class="side-nav-group" role="group" aria-labelledby="side-nav-group-ai">`，组标题 `<div class="side-nav-group-label" id="side-nav-group-ai">AI 的数据</div>`，依次：工作区（`/chat`）、任务（`/work`）、机器人（`/bots`）、工具（`/tools`）、知识库（`/knowledge`）、访问（`/access`）、CMDB（`/cmdb`）、项目（`/projects`）。
- 每项沿用 `<Tooltip content="…" side="right"><Link class="side-nav-item" aria-current={…}>svg + <span class="side-nav-label">…</span></Link></Tooltip>`；图标、tooltip 文案与原主菜单逐项一致。
- 侧栏页脚：`isSettings` 时出现「主页」（`to="/"`，tooltip「主页：回到首页」）；随后「设置」（`to="/settings/models"`，`isSettings` 时带 `.active`，tooltip「设置：平台接入与 AI 数据」）、主题切换与在线状态，均沿用既有结构。

### 交互表

| 触发 | 操作 | 结果 |
|------|------|------|
| 首页 `/ui/` | 打开 | 只显示 hello world；侧栏为主菜单（只有「事件」）+ 页脚设置 / 主题切换；不请求 `/api/integrations` |
| 主菜单「事件」 | 点击 | 进入 `/ui/events`，侧栏仍是主菜单且「事件」高亮 |
| 侧栏页脚「设置」 | 点击 | 进入 `/ui/settings/models`，侧栏切换为设置菜单，「平台」组「模型」高亮，页脚出现「主页」 |
| 设置菜单「平台」组任一项 | 点击 | 打开对应设置页，当前项高亮 |
| 设置菜单「AI 的数据」组任一项 | 点击 | 打开对应页面（如「工作区」→ `/ui/chat`），地址为原路由；侧栏仍是设置菜单，当前项高亮 |
| 直接打开 `/ui/chat` 等 8 个迁入地址 | 地址栏输入 / 书签 | 页面照常打开，侧栏显示设置菜单且当前项高亮 |
| 设置页脚「主页」 | 点击 | 回到 `/ui/`，侧栏切回主菜单 |
| 顶部折叠按钮 | 点击 | 窄栏（56px）↔ 展开栏（200px）；两组组标题在两种状态下都可见（窄栏居中、展开栏左对齐） |
| 悬停 / 聚焦任一菜单项 | — | 右侧弹出既有 tooltip（文案不变） |

## 组件层

- 复用：`Tooltip`、`Link`（TanStack Router）、既有 `.sidebar-nav` / `.side-nav-item` / `.side-nav-label`。
- 新增：`.side-nav-group`（分组容器）、`.side-nav-group-label`（组标题）。
- 首页不含任何交互组件、空态与失败态；页面无新增请求，不出现加载 / 失败提示。

## 样式层

数值只取既有令牌或 4px 基线刻度（4 / 8 / 12 / 16 / 24）；不发明中间值。新增类统一 `.side-nav-group*` 前缀，颜色取既有变量。

| 用途 | 值 |
|------|----|
| 分组容器 `.side-nav-group` | `display:flex; flex-direction:column; gap:4px`；相邻两组 `.side-nav-group + .side-nav-group{margin-top:8px}` |
| 组标题 `.side-nav-group-label`（窄栏） | `margin:0 -4px; padding:4px 0; font-size:12px; line-height:1.2; letter-spacing:.02em; color:var(--faint); text-align:center; white-space:nowrap`（左右各借 4px 后占满 56px 栏宽，「AI 的数据」不换行） |
| 组标题（展开栏） | `.app.sidebar-expanded .side-nav-group-label{margin:0 0 0 2px; padding:8px 8px 4px; font-size:12px; text-align:start}`（与展开栏菜单项图标左缘对齐） |
| 菜单项 | 沿用既有 `.side-nav-item`（窄栏竖排图标 + 小字标签、最小高度 48px；展开栏行式布局，均为既有样式）与 `.side-nav-item[aria-current="page"]` / `.active` 高亮 |
| 页脚「主页」 | 沿用既有 `.side-nav-item` 与页脚内边距，不新增类 |
| 首页 | 沿用既有 `.home-page`（居中铺满、padding 32px；≤ 760px 改为 20px）与 `.home-hello`（等宽字体、`clamp(32px,5vw,58px)`、`var(--fg)`）；不新增样式 |
| 删除 | `.home-page-guide` 与全部 `.home-guide*` 规则（含 760px 媒体查询内的 4 条） |
