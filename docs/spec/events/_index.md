# 事件收件箱（events）

| 计划 | 做成后干成哪一件事 | 依赖 | 本期 |
|------|-------------------|------|------|
| [events.md](events.md) | 钉钉私聊、群聊（含 @我）、待我审批的 OA、新邮件实时入账到 `/ui/events`，只积累不推送（0.13.7 起不再逐条通知本人；忽略本人发出的消息） | dws CLI（钉钉个人事件监听，本机已装已登录）、既有 gateway / Web UI | 做 |

## 本期任务清单

- [x] 产品说明与行为场景（2027-01-01）
- [x] 设计室圆桌（6 角色：视觉 / 交互 / 信息架构 / 无障碍 / 响应式 / 可用性）→ 聚合进开发设计与页面三层（2027-01-01）
- [x] 开发设计（events.md「## 开发设计」+ [events.page.md](events.page.md)；`check_design_thin.py` OK、`check_frontend_bdd.py` OK）
- [x] M1 `internal/events` 存储 + `schema/0034_events.surql`（事件 / 来源两表、去重、at-me 升级、游标分页、未读计数）
- [x] M2 dws 监听 supervisor（IM ×3 / OA ×1 / mail ×1）、归一、通知（`notify.go`）、暂停 / 恢复、退避重连
- [x] M3 gateway 接口（6 条路由 + 校验 + 503）与启动挂载（`attachEvents`、`Server.Start` 的 Run / 退出等待）、`[events]` 配置
- [x] M4 Web「事件」页 `/ui/events`（路由、侧栏导航、来源卡、工具条、列表、详情、样式）
- [x] M5 文档：CHANGELOG 0.12.0、README 中英文「事件收件箱（events）」节并重生成、`docs/events/acceptance.md`
- [x] M6 自动化验证：`make check`、单测 / 真库集成测试（假 dws 进程 + 真 SurrealDB）、`make update-local` live 冒烟、页面 Playwright 走查
- [ ] 真实 dws 实测：本机安装并 `dws auth login` 后跑 A1–A15 真事件端到端，并按实样校正 `normalize.go` 字段候选

## 下期候选

- 事件研判与自动回复（`event-reply.md`，未写）：对问题类事件，依据历史记忆 / CMDB / 知识库起草答案并给出依据；积累到一定程度后，对重复问题自动回复（同一个人反复犯的错、多个人问的相似问题——发布步骤、数据库连接地址、部署注意事项等）。依赖本篇的事件账本积累。
- 简单发布任务自动执行（未写）：把「2.1 发布」里简单的发布动作交给 agent 执行，复用 `internal/access` 人工审批与 ops 剧本。依赖本篇与 ops-orchestration。
