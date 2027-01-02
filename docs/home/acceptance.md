# 首页与侧栏导航（home）验收记录

日期 2027-01-02；版本 **0.16.0**（未发布）；环境 macOS/arm64，gateway `127.0.0.1:20188`（pid 4944，`make update-local` 由 3739 切到 4944），前端资产 `assets/index-BxSMIIqO.css`、`assets/index-psB4-tZ6.js`。实看用 Playwright 无头浏览器（1440×900），含窄栏（56px）与展开栏（200px）两种侧栏状态。

## 自动化验证（全部 PASS）

| 命令 | 结果 |
|------|------|
| `cd web && bun run typecheck` | PASS（`tsc --noEmit` 无输出） |
| `python3 scripts/check_page_layout.py`（`make check-ui`） | `OK: 页面外壳符合布局约定（铺满主区 + 单行 PageHeader）` |
| `python3 ~/.agents/skills/ct-indie/scripts/check_design_thin.py docs/spec/home/home.md` | `OK: 开发设计非薄（1 个文件）` |
| `python3 ~/.agents/skills/ct-indie/scripts/check_design_thin.py docs/spec/integrations/integrations.md` | `OK: 开发设计非薄（1 个文件）` |
| `python3 ~/.agents/skills/ct-ui/scripts/check_frontend_bdd.py docs/spec/home/home.feature.md --page docs/spec/home/home.page.md --project . --run` | `OK: 前端 BDD 断言可判定（机器判定已过）` |
| `make update-local` | 5 步全 OK，health `status=ok`，`2/2 assets match web/dist` |

## 场景对照

| 场景 | 结论 | 证据 |
|------|------|------|
| 首页只显示 hello world | 通过 | `/ui/`：`.home-hello` 文本 `hello world`；`.home-guide` 不存在；`performance` 资源里没有任何 `/api/` 请求（只有既有侧栏在线状态的 `/stats`） |
| 首页的左侧主菜单只有事件 | 通过 | `/ui/`：`nav[aria-label]="主菜单"`，`.side-nav-label` 列表 = `["事件"]`；页脚有「设置」「暗色」「在线」 |
| 事件页仍从主菜单进入 | 通过 | `/ui/events`：标题「事件 · Silphium Gateway」，侧栏为「主菜单」，当前项「事件」，无页脚「主页」 |
| 进入设置后看到两组菜单 | 通过 | `/ui/settings/integrations`：`nav[aria-label]="设置菜单"`；无障碍树两组 `group "平台"`（集成 / 模型 / 观测 / 调试）、`group "AI 的数据"`（工作区 / 任务 / 机器人 / 工具 / 知识库 / 访问 / CMDB / 项目）；当前项「集成」；页脚「主页」链接到 `/ui/` |
| 打开迁入的页面时侧栏归到设置（8 条） | 通过 | 逐个直达 `/ui/chat`、`/ui/work`、`/ui/bots`、`/ui/tools`、`/ui/knowledge`、`/ui/access`、`/ui/cmdb`、`/ui/projects`：`nav=设置菜单`，`aria-current="page"` 分别为 工作区 / 任务 / 机器人 / 工具 / 知识库 / 访问 / CMDB / 项目，页脚「主页」存在，地址不变 |
| 既有设置页留在平台组（4 条） | 通过 | `/ui/settings/integrations|models|observability|debug`：`nav=设置菜单`，当前项分别为 集成 / 模型 / 观测 / 调试 |
| 页面标题 | 通过 | chat→「工作区 · Silphium Gateway」，cmdb→「CMDB · Silphium Gateway」，integrations→「集成 · Silphium Gateway」，`/ui/`→「Silphium Gateway」（其余路由逐一核对一致） |
| 窄侧栏显示两个组标题 | 通过 | 收起侧栏后 `.sidebar` 宽 56px；两个 `.side-nav-group-label` 盒宽 56px，`scrollWidth == clientWidth == 56`（「AI 的数据」不换行不溢出），截图见实看记录；分组之间 8px 间距 |
| 展开侧栏显示两个组标题 | 通过 | 展开后 `.sidebar` 宽 200px；组标题左对齐（与菜单项图标左缘对齐），组内条目沿用既有行式布局 |
| 集成页功能不受首页引导删除影响 | 通过 | 后端与 `IntegrationsPage.tsx` / `api/integrations.ts` 零改动；`/ui/settings/integrations` 正常显示集成卡与操作区（实看截图） |

## 偏差记录

- **`document.title` 补上 CMDB 分支**：原映射漏了 CMDB（迁入前 `/ui/cmdb` 落默认标题「Silphium Gateway」）；迁入设置页集合后若不补会落到「模型」分支，故补 `isCMDB → "CMDB · Silphium Gateway"`，已在规格与验收中写明。
- **组标题字号按设计令牌取 12px**（窄栏左右各借 4px 占满 56px 栏宽以容纳「AI 的数据」），未用 10px / 11px；`check_frontend_bdd.py` 通过。

## 未做 / 待用户实看

- 只在无头浏览器（Playwright，1440×900）实看并截图；等用户在常用浏览器里看实物后按「之后可能有多次修订」继续调整。
- 未改任何迁入页页头 eyebrow（仍为各页原样）；是否统一为「设置」留待后续修订。
- 窄栏高度不足 900px 时设置菜单在栏内滚动（`overflow-y:auto` 既有行为），未单独截短屏图。
