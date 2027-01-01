# 平台集成页（/ui/settings/integrations）与首页引导（/ui/）— 页面三层

产品说明与开发设计见 [integrations.md](integrations.md)。使用端：仅 PC 网页。设置页：左侧栏设置菜单新增「集成」，路由 `/ui/settings/integrations`；首页：现有 `/ui/` 页面，在 dws 未下载或钉钉未登录时多出一张引导卡。

宽屏（> 960px）：设置页与首页引导都是单列窄栏，内容最大宽度沿用 `.page-desc` 的既有列宽（与页头说明同宽），左对齐；≤ 960px 时同列自然折行，按钮区换行；≤ 760px 仍为单列，不另做移动端专版。

## 结构层

### 集成页 `/ui/settings/integrations`

```mermaid
flowchart TB
  P["平台集成页 /ui/settings/integrations"] --> H["页头：eyebrow「设置」 + 标题「平台集成」 + 一句说明"]
  P --> C["钉钉集成卡（本期唯一一张）"]
  P --> M["页脚一句：其他平台集成后续加入"]
  C --> CS["顶部行：集成名「钉钉」 + 状态徽标组（已下载/未下载、已登录/未登录、任务进行中）"]
  C --> CD["说明：接入的事件范围（私聊、群聊、OA 审批、新邮件）"]
  C --> CI["信息行：dws 版本与路径 · 登录账号（姓名 / 企业）"]
  C --> CA["操作区：下载区 / 登录区 / 已登录区 三选一"]
  CA --> A1["未下载：说明 + 「下载 dws」按钮 + 下载输出"]
  CA --> A2["已下载未登录：说明 + 「登录钉钉」按钮 + 授权链接 / 授权码 / 取消登录"]
  CA --> A3["已登录：账号一行 + 「打开事件收件箱」链接 + 「退出登录」按钮"]
  CA --> D["退出确认框（modal）：标题「退出钉钉登录」 + 说明 + 「取消」/「确认退出」"]
```

### 首页引导 `/ui/`

```mermaid
flowchart TB
  P["首页 /ui/"] --> G["钉钉接入引导卡（仅 dws 未下载或未登录时出现）"]
  P --> T["既有：hello world"]
  G --> GH["引导头：eyebrow「平台集成 · 钉钉」 + 标题「先把钉钉接进来」 + 一句说明"]
  G --> GS["三步清单（有序列表）：1 下载 dws → 2 登录钉钉 → 3 查看事件收件箱"]
  G --> GA["主按钮：前往下载 dws / 前往登录钉钉（跳转集成页）"]
```

### 交互表

| 可点控件 | 效果 | 哪里变 |
|----------|------|--------|
| 设置侧栏「集成」 | 切换路由 | 进入 `/ui/settings/integrations`，菜单项 `aria-current="page"` |
| 集成页「下载 dws」/「重试下载」 | 发起安装任务 | 操作区换成「正在下载 dws…」+ 安装输出；按钮不可点击；顶部徽标加「下载中」 |
| 下载进行中轮询到成功 | 原位替换 | 徽标变「已下载」，信息行出现版本与路径，操作区换成登录区 |
| 下载进行中轮询到失败 | 原位替换 | 操作区显示失败原因与「重试下载」按钮 |
| 集成页「登录钉钉」/「重新登录」 | 发起登录任务 | 操作区换成等待授权面板（「打开钉钉授权页」链接、授权码、取消登录） |
| 「打开钉钉授权页」 | 新窗口打开钉钉授权链接 | `target="_blank"` + `rel="noopener noreferrer"`；本页不变 |
| 等待授权中轮询到已登录 | 原位替换 | 徽标变「已登录」，信息行出现账号，操作区换成「打开事件收件箱」链接；右下角吐司「钉钉已登录」 |
| 「取消登录」 | 终止登录任务 | 等待授权面板消失，操作区回到「登录钉钉」按钮；吐司「已取消登录」 |
| 等待授权中轮询到超时 / 失败 | 原位替换 | 显示原因与「重新登录」按钮 |
| 「打开事件收件箱」 | 切换路由 | 进入 `/ui/events` |
| 已登录区「退出登录」 | 打开退出确认框 | 屏幕中央弹出 modal，焦点落到确认框内；不立刻调接口 |
| 退出确认框「取消」/ 点遮罩 / Esc | 关闭确认框 | 什么都不变，仍为已登录 |
| 退出确认框「确认退出」 | 调退出登录接口（按钮变「退出中…」不可点击） | 成功后确认框关闭：徽标变「未登录」，登录账号变回「未登录」，操作区换成登录区，「退出登录」按钮消失；右下角吐司「已退出钉钉登录」 |
| 退出登录失败 | 确认框内显示原因 | 确认框保留，`role="alert"` 提示「退出登录失败：原因」；页面数据不变 |
| 首页引导主按钮 | 切换路由 | 进入 `/ui/settings/integrations` |
| 事件页来源提示条的「前往平台集成下载」/「前往平台集成登录」 | 切换路由 | 进入 `/ui/settings/integrations` |

- 任何请求失败：右下角吐司（沿用 `Toasts.tsx`，`role="alert"`），页面保留上一次成功的数据；首页引导请求失败时静默不显示。
- 不做的控件：卸载 dws、升级 dws、版本号选择、代理设置、其他平台卡片。

### 窄屏

- ≤ 960px：集成卡头部状态徽标组换行到集成名下一行；信息行 key-value 折成上下两行；按钮区换行。
- ≤ 760px：首页引导卡 padding 收窄到 16px，三步清单步骤号与文字左右排布不变；主按钮占满一行。
- 不做移动端专版。

## 组件层

| 区域 | 有什么 | 关键约束 |
|------|--------|----------|
| 集成页页头 | eyebrow「设置」、标题「平台集成」、说明「把 silphium 接到你在用的平台。第一个是钉钉：装好 dws 并登录后，事件收件箱就能收到钉钉消息。」 | 沿用 `.page-head` / `.eyebrow` / `.page-desc`；h1 是页面唯一一级标题 |
| 钉钉集成卡 | 积分名「钉钉」、状态徽标组、说明、信息行（dws 版本、dws 路径、登录账号）、操作区 | 用 `<article>` + `aria-labelledby` 指向集成名；状态不只靠颜色：每个徽标都有文字（已下载 / 未下载 / 已登录 / 未登录 / 下载中 / 等待授权）；版本与路径用等宽字体；行内放不下的长路径 `overflow-wrap:anywhere` |
| 信息行 | key-value 行：dws 版本（vX.Y.Z 或「—」）、dws 路径（未下载时显示「未下载」）、登录账号（姓名 · 企业；取不到时显示「—」） | 用 `<dl>`；键 `var(--faint)`、值 `var(--fg)`；未下载时不显示版本与路径行 |
| 下载区（未下载） | 说明「需要先下载 dws（钉钉命令行工具，约 150 MB，通过 npm 安装到本机）。」、主按钮「下载 dws」、下载中状态文字、安装输出块、失败提示 | 下载中按钮 `disabled`，状态文字 `role="status"`；输出块是 `<pre aria-label="安装输出">`，只显示尾部、限高可滚；失败提示用 `.notice` 样式并带错误文本 |
| 登录区（已下载未登录） | 说明「dws 已就绪。点击登录后，在打开的钉钉授权页确认，完成后本页自动更新。」、主按钮「登录钉钉」、等待授权面板、失败 / 超时提示 | 等待授权面板含状态文字「等待钉钉授权…」（`role="status"`）；有授权链接时显示 `<a>` 按钮「打开钉钉授权页」；没有链接时显示「正在生成授权链接…」不显示空链接；有授权码时显示等宽授权码与说明「在授权页输入此授权码」；「取消登录」是次按钮；失败 / 超时用 `.notice` + 原因文案 + 「重新登录」（超时）或「登录钉钉」（失败 / 已取消） |
| 已登录区 | 账号一行（例「已登录：张小明 · 某某科技」）、说明「事件收件箱已经可以使用。」、链接按钮「打开事件收件箱」、次按钮「退出登录」 | 链接用 `<Link to="/events">`，样式同 `.btn`；账号信息缺失时显示「已登录」；「退出登录」是 `.btn` 次按钮（非危险实心），点了只打开确认框 |
| 退出确认框 | modal：标题「退出钉钉登录」、说明「退出后本机不再接收钉钉消息，事件收件箱已有的消息不会被清理。」、按钮「取消」与「确认退出」 | `role="dialog"` + `aria-modal="true"` + `aria-labelledby`；「确认退出」用 `.btn.danger`，提交中变「退出中…」且两按钮都不可点；Esc / 点遮罩 /「取消」关闭；失败原因显示在框内 `.notice`（`role="alert"`） |
| 页脚说明 | 一句「其他平台集成会在后续版本加入。」 | 12px `var(--faint)` |
| 首页引导卡 | 引导头（eyebrow「平台集成 · 钉钉」、标题「先把钉钉接进来」、说明「装好 dws 并登录钉钉后，私聊、群聊、OA 审批和新邮件会实时进入事件收件箱。」）、三步清单、主按钮 | 引导卡是 `<section aria-labelledby="home-guide-title">`；三步用 `<ol>`：每步有步骤号、步骤名、说明、状态徽标（已完成 / 当前步骤 / 未开始）；当前步骤徽标用强调色文字 + 边框，未开始用中性色，已完成用 good 色，三态都有文字；主按钮是 `<Link>` 到 `/settings/integrations`，文案随状态变化 |
| 吐司 | 「dws 下载完成」「下载失败：…」「钉钉已登录」「已取消登录」「已退出钉钉登录」与请求失败提示（沿用 `Toasts.tsx`） | `role="alert"`；失败内容带服务端 `error` 或任务 `message` 文本 |

### 空态与失败态文案

| 场景 | 文案 |
|------|------|
| 集成列表为空（服务返回空数组） | 标题「还没有平台集成」；说明「平台集成会出现在这里。」 |
| 未下载 dws | 状态徽标「未下载」；说明「需要先下载 dws（钉钉命令行工具，约 150 MB，通过 npm 安装到本机）。」；按钮「下载 dws」 |
| 找不到 npm | 「未找到 npm：请先安装 Node.js（自带 npm）」 |
| 下载进行中 | 「正在下载 dws，可能需要一两分钟…」 |
| 下载失败 | 「下载失败：」+ 原因；按钮「重试下载」 |
| 已下载未登录 | 状态徽标「未登录」；按钮「登录钉钉」 |
| 下载已装、dws 报已登录但登录态失效（`reauth_required`） | 状态徽标「需要重新登录」（warn 色）；登录账号后标「（登录已失效）」；警示「事件收件箱提示钉钉登录已失效：本机保存的登录态无法再自动刷新，消息监听已暂停。请重新登录钉钉恢复接收。」；说明「点击重新登录，在打开的钉钉授权页确认，完成后事件收件箱会自动恢复接收。」；按钮「重新登录」「退出登录」；不显示「事件收件箱已经可以使用。」 |
| 登录准备中 | 「正在生成授权链接…」 |
| 等待授权 | 「等待钉钉授权…」；链接按钮「打开钉钉授权页」；次按钮「取消登录」 |
| 登录失败 | 「登录失败：」+ 原因；按钮「登录钉钉」 |
| 登录超时 | 「授权链接已过期，请重新发起登录」；按钮「重新登录」 |
| 退出确认框 | 标题「退出钉钉登录」；说明「退出后本机不再接收钉钉消息，事件收件箱已有的消息不会被清理。」；按钮「取消」「确认退出」 |
| 退出失败 | 确认框内「退出登录失败：」+ 原因 |
| 登录已取消 | 「已取消登录」；按钮「登录钉钉」 |
| 服务未启用 | 页头下方提示「平台集成服务未启用（gateway 未挂载集成服务）」 |
| 请求失败 | 吐司显示服务端 `error` 文本，如「加载平台集成失败：…」 |
| 首页 · dws 未下载 | 引导第 1 步当前：「下载 dws」+ 说明「钉钉命令行工具，约 150 MB，在网页上一键下载」；第 2 步未开始；按钮「前往下载 dws」 |
| 首页 · 已下载未登录 | 第 1 步已完成「已下载」；第 2 步当前：「登录钉钉」+ 说明「在集成页点「登录钉钉」，打开钉钉授权页确认」；第 3 步未开始；按钮「前往登录钉钉」 |
| 首页 · 登录态失效 | 第 1 步已完成；第 2 步当前：「登录钉钉」+ 说明「登录已失效，需要重新登录钉钉恢复接收」；按钮「前往重新登录」 |

## 样式层

数值只取既有令牌或 4px 基线刻度（4 / 8 / 12 / 16 / 24）；不发明中间值。新增类统一 `.integrations-*` 与 `.home-guide*` 前缀，`:root` 与 `body.light` 两套变量都继承。

| 用途 | 值 |
|------|----|
| 页面外边距 | 沿用 `.page` 既有 padding（与 `.events-page` / 设置页同款） |
| 页头 | 沿用 `.page-head` / `.eyebrow` / `.page-desc` 既有类（标题沿用 `.page-head h1` 的 22px / 650，eyebrow 11px，说明 `var(--muted)`） |
| 内容列宽 | `.integrations-body`: `max-width` 沿用 `.page-desc` 的既有列宽；`display:flex; flex-direction:column; gap:16px; margin-top:16px` |
| 集成卡 | 背景 `var(--panel)`、边框 `1px solid var(--border)`、圆角 12px、padding `16px 24px`；卡片间距 16px |
| 卡片顶部行 | 集成名 16px / 600 `var(--fg)`；状态徽标组 `display:flex; flex-wrap:wrap; gap:8px`，与集成名同行时右对齐 |
| 状态徽标 | 沿用 `.badge` 基础样式（既有字号与圆角、描边 `var(--border)`、字 `var(--muted)`）；已下载 / 已登录用 `.badge.good`（字 `var(--good)` + 边 `var(--good-border)`）；未下载 / 未登录用默认中性色；下载中 / 等待授权 / 需要重新登录用 `.badge.warn`（字 `var(--warn)` + 边 `var(--warn-border)`） |
| 说明与信息行 | 说明 12px `var(--muted)`、`line-height:1.6`；信息行用两列网格（键列 96px、值自适应），12px，键 `var(--faint)`、值 `var(--fg)`，路径与版本用 `var(--mono)`，`overflow-wrap:anywhere` |
| 操作区 | 顶部 8px 细分割线（`1px solid var(--border)`），padding-top 12px；按钮组 `display:flex; flex-wrap:wrap; align-items:center; gap:8px`；状态文字 12px `var(--muted)` |
| 按钮 | 沿用既有 `.btn` / `.btn.primary` / `.btn.ghost`（最小高度沿用既有样式）；聚焦 `:focus-visible` 2px `var(--accent)` 描边（全局既有） |
| 安装输出块 | 背景 `var(--input)`、边框 `1px solid var(--border)`、圆角 8px、padding 8px 12px、12px `var(--mono)`、`color:var(--muted)`、`max-height:160px`、`overflow:auto`、`white-space:pre-wrap`、`overflow-wrap:anywhere` |
| 授权链接按钮 | 沿用 `.btn.primary` 的 `<a>` 形态：`text-decoration:none`、`display:inline-flex`、`align-items:center` |
| 授权码 | 等宽 16px `var(--fg)`、底色 `var(--panel-2)`、圆角 8px、padding `4px 12px`、`letter-spacing:.08em` |
| 失败 / 超时提示 | 沿用 `.notice`（背景 `var(--panel-2)`、边框 `1px solid var(--border)`、圆角 8px、padding `8px 12px`）；失败用 `var(--bad)` 字 + `var(--bad-border)` 边，超时用 `var(--warn)` 字 + `var(--warn-border)` 边 |
| 首页引导卡 | `.home-guide`: `max-width` 沿用 `.page-desc` 的既有列宽；`margin-top:24px; background:var(--panel); border:1px solid var(--border); border-radius:12px; padding:24px` |
| 引导标题与说明 | `.home-page-guide`: `flex-direction:column; gap:24px`（引导卡在上、hello world 在下）；标题 16px / 600 `var(--fg)`；说明 12px `var(--muted)`、`line-height:1.6` |
| 三步清单 | `<ol>` 去默认序号（`list-style:none; margin:0; padding:0`）；每步 `display:grid; grid-template-columns:24px minmax(0,1fr) auto; gap:12px; align-items:start`，行间 `border-top:1px solid var(--border)`、padding `12px 0`；步骤号 12px、圆形 24px、底色 `var(--panel-2)`、边框 `1px solid var(--border)` |
| 步骤状态徽标 | 沿用 `.badge`：已完成 good 色（同状态徽标）、当前步骤字 `var(--accent)` + 边 `var(--accent-border)` + 底 `var(--accent-soft)`、未开始字 `var(--faint)` + 边 `var(--border)` |
| 首页主按钮 | 沿用 `.btn.primary`，`text-decoration:none`；位于清单下方，`margin-top:16px` |
| 退出确认框 | 沿用 `.modal-overlay` / `.modal-content` / `.modal-head` / `.modal-actions` 既有类与既有宽度（同设置页其他确认框），不新增类；「确认退出」沿用 `.btn.danger`；失败提示沿用 `.notice`（`var(--bad)` 字 + `var(--bad-border)` 边）；不新增颜色与刻度 |
| 窄屏 | 集成卡 padding 收到 `16px`；信息行改单列（键在上、值在下）；三步清单状态徽标折到说明下一行（`grid-template-columns:24px minmax(0,1fr)`，徽标 `grid-column:2`）；断点见上文「窄屏」 |
