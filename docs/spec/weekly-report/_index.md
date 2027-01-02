# 周报助手（weekly-report）

| 计划 | 做成后干成哪一件事 | 依赖 | 本期 |
|------|-------------------|------|------|
| [weekly-report.md](weekly-report.md) | 每周二 18:30 的 AI 专项上报与每周五 14:25 的周报共用「定时取材 → 草稿 → 人改 → 复制 / 提交」：四类素材（事件账本、办公室 Mac 的 Alma 活动记录与 git 提交、记忆 / CMDB / 知识库作背景、手动补录）、两份模板、提前 1 小时生成草稿且只引素材不编造、人确认才发出、休眠 / 失败补跑 | 事件账本（`event_item`）、triage 的 dws 发送与 `Sources` 三接口、memory / CMDB / kb、0.17.0 用量归属的 `report` 功能标签（`FeatureReport`）、远程模式 `X-Silphium-Token`、kube 主库 | 规格已写（0.18.0 待实现，2027-01-02）；三层规格通过仓库检查 |

## 本期任务清单

- [x] 产品说明与行为场景（2027-01-02，用户口述：「每周二 18:30 下班后要上报：本周做了哪些和 AI 相关的内容、开发了哪些 AI 相关项目、项目进度如何，不限于技能、MCP」「每周五 14:25 左右生成周报」；口径：「家里的 macos 就不用上报了, 家里的 macos 主要只是为了开发自己的一些小工具」）
- [x] 开发设计（见 [weekly-report.md](weekly-report.md) `## 开发设计`）
- [x] 页面三层（[weekly-report.page.md](weekly-report.page.md)）
- [ ] 说明确认（`weekly-report.md` 的「说明补全」5 条：窗口口径、提前量、两份默认模板版式、默认出口与钉钉收件人、周报页放主菜单）
- [ ] 后端：`internal/weeklyreport`（schedule / template / sources / prompt / service / store）、`schema/0040_weekly_report.surql`、`/api/reports/*`、gateway 挂载与调度（`attachWeeklyReport`）
- [ ] 前端：周报页 `/ui/reports`（`ReportsPage.tsx`）、路由、主菜单第二项「周报」、`.reports-*` 样式
- [ ] 客户端：`silphium report collect [--date] [--since] [--dry-run]`（Alma 活动记录 + git 提交 + 游标）；办公室 Mac 升级与 LaunchAgent `com.silphium.report-collect.plist`
- [ ] 自动化：`go test ./internal/weeklyreport/... ./internal/gateway/... ./cmd/silphium/...`、`cd web && bun run typecheck`、`make check`、`make check-ui`、`scripts/check_page_layout.py`、`check_design_thin.py docs/spec/weekly-report/weekly-report.md`、`check_frontend_bdd.py docs/spec/weekly-report/weekly-report.feature.md --page docs/spec/weekly-report/weekly-report.page.md --project .`
- [ ] kube 配置与实机核对（`[weekly_report]`：`model = "ha-gateway/qwen/deepseek-v4.1-flash"`、`material_clients = ["办公室 Mac"]`）；真生成一期草稿（不自动发送）；办公室 Mac 真跑一次 collect；家里 Mac 上传 403

## 后续修订候选

- 本周用量证据块：把 0.17.0 用量归属的周段（按来源设备 × 账号）做成可选证据块放进草稿（需先定家里 Mac 的用量算不算上报素材）
- 模板在页面里改版式（当前只认文件覆盖 `~/.silphium/weekly-report/templates/*.md`）
- 钉钉收件人配置面板（当前改 `[weekly_report].send_target` 并重启）
