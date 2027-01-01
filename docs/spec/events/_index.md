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
- [x] IM 按会话聚合修订（2027-01-01）：IM 消息以「一段会话」为一条事件（私聊按对方、群聊按群，相邻间隔 ≤ 45 分钟同一段）；邮件 / OA 不变；旧数据清空不回溯
  - 产品说明、行为场景与图（2027-01-01；口述：「im 消息中应该按照 用户/用户组 聚合」「旧数据可以清理掉，im 消息按照群组和私聊显示」）
  - 开发设计（2027-01-01：events.md「IM 按会话聚合修订」+ events.page.md 条数与整段消息）
  - 实现与自动化验证（2027-01-01：schema/0036（event_message / event_maintenance / message_count）、IngestIMMessage、ClearLegacyLedger、详情 messages、搜索匹配段内消息；列表条数与整段消息展示；单测 + 真库集成测试（窗口归并、跨窗新段、群升级、去重、本人不入段、旧账本只清一次）全过）
  - 待做：真实新事件到来时实机核对（重启后旧账本已清空，等新消息入账看聚合与页面）

## 下期候选

- 事件研判（[triage/triage.md](../triage/triage.md)，2027-01-01 已写产品说明）：对范围内事件（私聊、群 @我、新邮件、OA 审批），依据记忆 / CMDB / 知识库起草答案或处理建议并给出依据，量化指标与验收脚本，先问人、人点才发回钉钉。依赖本篇的事件账本。自动回复（规则命中自动执行）是再下一篇 `rules`。
- 简单发布任务自动执行（未写）：把「2.1 发布」里简单的发布动作交给 agent 执行，复用 `internal/access` 人工审批与 ops 剧本。依赖本篇与 ops-orchestration。
