# 首页与侧栏导航（home）

| 计划 | 做成后干成哪一件事 | 依赖 | 本期 |
|------|-------------------|------|------|
| [home.md](home.md) | 首页 `/ui/` 只留 hello world，删掉钉钉三步引导卡；左侧主菜单只保留「事件」；其余 8 个页面（工作区、任务、机器人、工具、知识库、访问、CMDB、项目）迁入「设置」，设置菜单分「平台」「AI 的数据」两组；路由不变 | 既有 Web UI（AppShell / HomePage / 各页面）、integrations（首页引导删除） | 已实现（0.16.0 已发布，2027-01-02） |

## 本期任务清单

- [x] 产品说明与行为场景（2027-01-02，用户口述：「我想把首页做的简单些……首先只显示"事件"，其余的都迁移到"设置"中……这都是 ai 关心的数据，之后可能有多次修订」；补充确认：「首页仍是显示 hello world，左侧菜单只保留"事件"」「三步引导卡直接删掉」「分组」）
- [x] 开发设计（2027-01-02：home.md「## 开发设计」+ [home.page.md](home.page.md)）
- [x] 实现：`AppShell.tsx`（`isSettings` 扩到 8 个迁入路由；主菜单只剩「事件」；设置菜单两组 + 组标题；页脚 tooltip 文案）、`HomePage.tsx`（只留 hello world）、`styles.css`（新增 `.side-nav-group*`，删除 `.home-page-guide` / `.home-guide*`）
- [x] 规格同步：integrations 三层去掉首页引导、`docs/spec/_index.md`、events 入口措辞、`docs/CHANGELOG.md` 0.16.0（未发布）
- [x] 自动化：`bun run typecheck`、`make check-ui`（`scripts/check_page_layout.py`）、`check_design_thin.py`
- [x] 本机部署与实看（2027-01-02）：`make update-local`（pid 3739 → 4944）；Playwright 1440×900 核对首页、事件页、设置两组、8 个迁入页与 4 个既有设置页高亮、窄栏/展开栏组标题、页面标题；记录见 [docs/home/acceptance.md](../../home/acceptance.md)

## 后续修订候选

- 首页放事件摘要（未读数量等）而非 hello world（用户说「之后可能有多次修订」）
- 分组折叠 / 记忆上次展开状态
- 迁入页页头 eyebrow 统一为「设置」
