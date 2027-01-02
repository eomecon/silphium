# 首页与侧栏导航（home）：首页只留 hello world，主菜单只留「事件」，其余页面迁入设置

记录日期 2027-01-02。行为场景见同目录 [home.feature.md](home.feature.md)，页面三层见 [home.page.md](home.page.md)，计划索引见 [_index.md](_index.md)。对应版本：**0.16.0**（2027-01-02 已发布）。方向来源：用户口述（2027-01-02）：「我想把首页做的简单些, 更清晰一些, 首先只显示"事件", 其余的都迁移到"设置"中, 从使用状态来讲, 我并不会主动关心这些数据, 这都是 ai 关心的数据, 之后可能有多次修订」「首页仍是显示 hello world, 左侧菜单只保留"事件", 1, 三步引导卡直接删掉 2, 分组」。这是首页简化的第一版，后面可能继续修订。

## 产品说明

- **用来做什么**：现在打开网页，左侧主菜单有 9 个入口：工作区、任务、机器人、工具、知识库、访问、CMDB、项目、事件。从使用状态看，我只会主动看「事件」——钉钉私聊、群聊、OA 审批、新邮件从这里进来；其余 8 个页面存的是 AI 用的数据（会话、任务、机器人、工具、知识库、访问、CMDB、项目），我不主动关心。这一版把左侧收干净：主菜单只保留「事件」，其余 8 个页面全部迁进「设置」，设置菜单分两组——「平台」（集成、模型、观测、调试）与「AI 的数据」（工作区、任务、机器人、工具、知识库、访问、CMDB、项目）。首页 `/ui/` 保持 hello world，首页上的钉钉三步引导卡删掉（钉钉接入走「设置 → 集成」；事件页未装 dws / 未登录时的来源提示条照旧指向平台集成）。
- **做成后干成哪一件事**：打开网页 → 左侧只有「事件」和底部的「设置」；点「事件」处理收件箱。要查 AI 的数据或平台配置时点「设置」，在「平台」或「AI 的数据」两组里找。
- **使用端**：仅 PC 网页，沿用现有 Web UI 侧栏（`AppShell.tsx`）与首页（`HomePage.tsx`）；不新增移动端专版。
- **范围与约束**：
  - 不改各页面内容、页头、数据与接口；不改路由：首页 `/ui/`、事件 `/ui/events`、迁入的 8 个页面（`/ui/chat`、`/ui/work`、`/ui/bots`、`/ui/tools`、`/ui/knowledge`、`/ui/access`、`/ui/cmdb`、`/ui/projects`）与 `/ui/settings/*` 全部照旧直达。
  - 首页不做事件摘要（仍是 hello world）；事件不嵌进首页。
  - 不改事件页的来源提示条（未装 dws / 未登录时仍提示并可跳到「设置 → 集成」）；不删集成页与 `/api/integrations` 后端接口。
  - 只调侧栏分组与首页，不做权限、不做多用户。
- **验收口径**：
  - R1 首页 `/ui/` 只显示 `hello world`；不再请求 `/api/integrations`，不显示钉钉引导卡与「先把钉钉接进来」三步清单。
  - R2 首页与事件页（非设置页）左侧主菜单只有「事件」一项；底部保留「设置」与主题切换。
  - R3 设置菜单分两组、顺序固定：「平台」= 集成、模型、观测、调试；「AI 的数据」= 工作区、任务、机器人、工具、知识库、访问、CMDB、项目。
  - R4 打开迁入的 8 个页面或 `/settings/*` 任一页面时，左侧显示设置菜单，且当前页高亮；侧栏页脚出现「主页」可回首页。
  - R5 路由不变：直接打开 `/ui/chat` 等旧链接照常打开该页，侧栏显示设置菜单。
  - R6 钉钉引导卡删除；后端 `/api/integrations` 与集成页功能不变。

## 开发设计

### 首页简化修订（2027-01-02）

- **侧栏归属改按「设置页集合」判断**：`isSettings` 从「路径含 `/settings`」改为「路径含 `/settings`，或去掉 `/ui` 前缀后命中 `SETTINGS_ROUTES`」；`SETTINGS_ROUTES = ["/chat", "/work", "/bots", "/tools", "/knowledge", "/access", "/cmdb", "/projects"]`。命中后侧栏显示设置菜单、页脚显示「主页」、文档标题与滚动复位沿用既有逻辑。
- **主菜单只剩事件**：`!isSettings` 时 `<nav aria-label="主菜单">` 只渲染「事件」一项（链接 `/events`、原图标与 tooltip 不变）；顶部与底部结构不变。
- **设置菜单两组**：`<nav aria-label="设置菜单">` 内两个 `<div class="side-nav-group" role="group" aria-labelledby="...">`——组一 `id="side-nav-group-platform"` 标题「平台」：集成、模型、观测、调试（原位不动）；组二 `id="side-nav-group-ai"` 标题「AI 的数据」：工作区、任务、机器人、工具、知识库、访问、CMDB、项目（从主菜单迁入，`to`、图标、tooltip、`aria-current` 判断逐项照旧）。组标题是普通 `<div class="side-nav-group-label">`，窄栏（默认 56px）与展开栏都显示。
- **首页只留 hello world**：`HomePage.tsx` 删掉 `DingTalkGuide` / `GuideStep` / `GUIDE_STATE_LABEL` 及 `listIntegrations`、`DINGTALK_ID` 引用，只返回 `<section class="home-page">` + 隐藏 `<h1 id="home-title">Silphium Gateway</h1>` + `<p class="home-hello">hello world</p>`；类名 `home-page-guide` 不再出现。
- **样式**：`styles.css` 新增 `.side-nav-group`、`.side-nav-group-label`（窄栏 12px 居中 `var(--faint)`，展开栏 12px 左对齐）与组间距；删除 `.home-page-guide`、`.home-guide*` 全部规则（含 760px 媒体查询内的 4 条）；`.home-page` / `.home-hello` 保留。
- **页脚 tooltip 文案**：「主页」tooltip 改为「主页：回到首页」；「设置」tooltip 改为「设置：平台接入与 AI 数据」。
- **文档标题补上 CMDB**：`document.title` 映射原先漏了 CMDB（`/ui/cmdb` 落到默认标题）；进入设置页集合后它会落到「模型」分支，故补 `isCMDB → "CMDB · Silphium Gateway"`（依赖数组同步）。
- **不做**：不改 `router.tsx`、不改任何迁入页与集成页、不改后端、不删 `/api/integrations`。

### 选型结论

纯前端导航与首页调整，沿用现有 `AppShell` 的「主菜单 / 设置菜单」两套 `<nav>` 与既有 `.side-nav-item`；主菜单数据减为只剩「事件」，设置菜单按两组渲染（组容器 `.side-nav-group` + 组标题 `.side-nav-group-label`）；8 个迁入页沿用原路由与原图标，路由表 `web/src/router.tsx` 不动。`HomePage` 去掉引导卡组件与请求，只渲染 `hello world`，`.home-guide*` 样式删除。不新增依赖，不改后端。

### 同域路径

| 位置 | 文件 | 改 / 不改 | 说明 |
|------|------|-----------|------|
| 全局侧栏 | `web/src/components/AppShell.tsx` | 改 | `isSettings` 判断扩到 8 个迁入路由；主菜单只剩「事件」；设置菜单两组；页脚 tooltip 文案 |
| 首页 | `web/src/pages/HomePage.tsx` | 改 | 删除引导卡组件、集成状态查询与相关导入，只留 hello world |
| 样式 | `web/src/styles.css` | 改 | 新增 `.side-nav-group` / `.side-nav-group-label`；删除 `.home-page-guide` / `.home-guide*` |
| 路由 | `web/src/router.tsx` | 不改 | 路由与 basepath `/ui` 照旧 |
| 迁入页 | `web/src/pages/{ChatPage,WorkPage,BotsPage,ToolsPage,KnowledgePage,AccessPage,CMDBPage,ProjectsPage}.tsx` | 不改 | 页面内容、页头、数据请求不变 |
| 文档标题 | `web/src/components/AppShell.tsx` `document.title` 映射 | 改 | 补上原先漏掉的 `isCMDB → "CMDB · Silphium Gateway"`（否则迁入后落到「模型」分支） |
| 集成页与接口 | `web/src/pages/IntegrationsPage.tsx`、`web/src/api/integrations.ts`、`internal/gateway/integrations_api.go` | 不改 | 引导卡删除不影响集成页与后端 |
| 规格 | `docs/spec/home/*`、`docs/spec/integrations/*`、`docs/spec/events/events.page.md`、`events.md`、`docs/spec/_index.md` | 改 | 新篇 + 集成规格去掉首页引导 + 事件入口措辞 |
| 记录 | `docs/integrations/acceptance.md`、`docs/CHANGELOG.md` | 改 | 验收记录与 0.16.0（未发布）变更段 |

命名：侧栏分组容器 `.side-nav-group`（`role="group"`）、组标题 `.side-nav-group-label`、组标题 id `side-nav-group-platform` / `side-nav-group-ai`；既有 `.side-nav-item` / `.sidebar-nav` / `.home-page` / `.home-hello` 类名不改。

### 接口轮廓

- **公司 API 标准**：不适用（本版只有前端改动，没有新增、修改或删除任何后端接口；首页不再调用 `GET /api/integrations`，该接口本身保留，集成页照常轮询）。

前端不发新请求、不删既有请求封装；`web/src/api/integrations.ts` 不动（集成页仍用 `listIntegrations` / `logoutIntegration` 等）。

### 数据模型与约束

- 数据库：无改动，无迁移。
- 侧栏归属：`isSettings = pathname.includes("/settings") || SETTINGS_ROUTES.includes(trimUiPrefix(pathname))`，其中 `trimUiPrefix` 把 `/ui/xxx` 变成 `/xxx`。
- 导航数据：`mainNav` = 事件；`platformNav` = 集成、模型、观测、调试；`aiDataNav` = 工作区、任务、机器人、工具、知识库、访问、CMDB、项目。每项 `{to, label, tip, current, icon}` 与原主菜单逐项一致（`current`：迁入页用原 `isChat` … `isProjects` 标志，模型页用 `pathname.endsWith("/settings/models")`）。
- 当前项高亮：`aria-current="page"`（既有 `.side-nav-item[aria-current="page"]` 样式）；设置页脚「设置」入口沿用 `.active`。文档标题 `document.title` 的既有映射不变，只补上原先漏掉的 CMDB 分支。
- 无障碍：两组为 `role="group"` + `aria-labelledby` 指向组标题 id；组标题始终在 DOM 且可见；窄栏（56px）内组标题 12px 不换行（左右各借 4px 占满栏宽），展开栏（200px）左对齐。
- 失败态：本版无新增请求与失败态；首页不再因 `/api/integrations` 请求失败受影响。

### 运行与部署路径

- 前端构建：`cd web && bun run build`（`tsc --noEmit && vite build`）。
- 仓库检查：`make check-ui`（含 `python3 scripts/check_page_layout.py`）。
- 本地部署：`make update-local`（构建 → 安装 → 重启 gateway → health → UI 资产比对），随后浏览器实看首页、事件页、设置菜单两组与迁入页高亮。
- 回滚：`git checkout` 回上一提交后重新 `make update-local`（无数据库与接口变更，无需数据回滚）。

### 失败态与边界

| 情况 | 表现 |
|------|------|
| 直接打开 `/ui/chat` 等 8 个迁入页 | 页面照常打开；侧栏显示设置菜单，「AI 的数据」组内当前项高亮；页脚出现「主页」 |
| 直接打开 `/ui/settings/integrations` 等既有设置页 | 侧栏显示设置菜单，「平台」组内当前项高亮；页脚出现「主页」 |
| 首页 `/ui/` | 只显示 hello world；侧栏显示主菜单（只有「事件」）+ 页脚「设置」与主题切换；不请求 `/api/integrations` |
| 窄侧栏（默认 56px） | 组标题「平台」「AI 的数据」以 12px 居中显示在各自组上方，不换行；12 项超出一屏时设置菜单区域内滚动 |
| 展开侧栏（200px） | 组标题左对齐；主菜单/设置菜单切换与原有展开态样式一致 |
| 事件页（dws 未装 / 未登录） | 来源提示条与「前往平台集成下载 / 登录」按钮不变，仍指向 `/ui/settings/integrations` |

### 验收对齐与优先级

- R1 ↔ `HomePage.tsx` 只渲染 hello world、不再引用 `listIntegrations`；样式表无 `.home-guide*`。
- R2 ↔ AppShell `!isSettings` 分支只渲染「事件」一项。
- R3 ↔ AppShell 设置菜单两个 `.side-nav-group`，组标题「平台」「AI 的数据」及各自条目顺序。
- R4 ↔ `isSettings` 命中 8 个迁入路由与 `/settings/*`；页脚「主页」在 `isSettings` 时显示。
- R5 ↔ `router.tsx` 未改，8 个路由与 basepath 照旧。
- R6 ↔ 后端与集成页文件零改动；`docs/spec/integrations/*` 去掉首页引导条目。

### 设计对说明交叉验证

- 说明「首页仍是显示 hello world」→ 设计保留 `.home-page` + `.home-hello`，只删引导卡。
- 说明「左侧菜单只保留事件」→ 主菜单只留「事件」；迁入页由设置菜单承载。
- 说明「三步引导卡直接删掉」→ `HomePage` 删引导卡与请求；集成页、事件页提示条保留（说明未要求改）。
- 说明「分组」→ 设置菜单分「平台」「AI 的数据」两组。

### 技术不做

- 不改任何页面内容、页头、数据请求与后端接口。
- 不改路由、不加 `/settings/*` 前缀、不做旧地址重定向（地址本来就有效）。
- 不做事件摘要上首页、不做可折叠分组、不做侧栏搜索、不做权限。
- 不删 `.home-page` / `.home-hello` 样式，不动全局主题与字体。
- 不做移动端专版。
