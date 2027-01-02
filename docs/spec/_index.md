# 产品计划总览

## 本期

- [x] [ops-orchestration/ops-playbook.md](ops-orchestration/ops-playbook.md) — 运维编排剧本：按项目环境启动、暂停/恢复并追踪一份已确认运维剧本（依赖：无）
- [x] [cmdb/01-product-design.md](cmdb/01-product-design.md) — CMDB 配置项台账（M1）：CI / 关系 / 外部绑定 / 事件 / 上下文包 / 封存密钥（`cmdb_secret`，`cmdb://` 引用），CLI 写入与只读 MCP 查询；调研见 [cmdb/00-research.md](cmdb/00-research.md)，技术设计见 [cmdb/02-technical-design.md](cmdb/02-technical-design.md)（依赖：access 目标、kb 文档）
- [x] [repo-map/01-product-design.md](repo-map/01-product-design.md) — repo-map（仓库地图）：只读 MCP `silphium-repo`（`repo_map` / `repo_outline` / `repo_search_symbol`）+ `silphium repo` CLI + 内置注册；调研见 [repo-map/00-research.md](repo-map/00-research.md)，技术设计见 [repo-map/02-technical-design.md](repo-map/02-technical-design.md)（依赖：无）
- [x] [projects/01-product-design.md](projects/01-product-design.md) — 「项目」页（`/ui/projects`）：把 KB 项目 / 工作区 / 会话绑定 / 工作项 / 本机扫描五类来源合并去重，展示每个项目的 repo-map 摘要、地图预览、符号搜索与近 7 天调用统计（只读）；调研见 [projects/00-research.md](projects/00-research.md)，技术设计见 [projects/02-technical-design.md](projects/02-technical-design.md)（依赖：repo-map 0.9.0 内置接入）
- [x] [db-tool/db-tool.md](db-tool/db-tool.md) — 数据库工具（db）：把 [mink](https://github.com/eomecon/mink)（8 引擎 Go 库）接进「访问」（`internal/access`）的数据库通道；CMDB `database` CI 为源派生 access target/账号/默认 grant（密码引用 `cmdb_secret` 的 `cmdb://`），读直通、写与破坏走「访问」人工审批（`/ui/access` 或 `silphium access approve`），复用其既有的会话与加密录像；薄壳 `silphium tool db`（内置工具 `db`）+ MCP `silphium-db`（`db_list` / `db_query`，`silphium mcp db`）+ 内置注册与 skill；调研实测与开发设计见 [db-tool/db-tool.md](db-tool/db-tool.md)，行为场景见 [db-tool/db-tool.feature.md](db-tool/db-tool.feature.md)（依赖：CMDB `database` CI 与 `cmdb_secret` 0.10.0、access 0.8.0）
- [x] [events/events.md](events/events.md) — 事件收件箱（events）：经 `dws` 实时接入钉钉私聊、群聊（含 @我）、待我审批的 OA 与新邮件，归一去重记入事件账本，在 WebUI `/ui/events` 展示，命中默认规则的经 `dws` 发钉钉通知给本人；本期只积累、不回复、不调用模型，自动回复列入下期候选；行为场景见 [events/events.feature.md](events/events.feature.md)（依赖：dws CLI 钉钉个人事件监听，本机未装、待实测；既有 gateway / Web UI）
- [x] [integrations/integrations.md](integrations/integrations.md) — 平台集成（integrations）：设置侧栏新增「集成」页 `/ui/settings/integrations`，第一个集成是钉钉——网页上探测 dws 是否已下载 / 钉钉是否已登录，点按钮发起下载（`npm install -g dingtalk-workspace-cli`）与登录（`dws auth login` 授权链接，取消 / 超时），成功后事件收件箱监听自动重连；行为场景见 [integrations/integrations.feature.md](integrations/integrations.feature.md)（依赖：events 0.12.0 / dws CLI / 本机 npm；2027-01-02 首页简化修订后首页引导卡已删除，入口只剩「设置 → 集成」与事件页来源提示条）
- [x] [home/home.md](home/home.md) — 首页与侧栏导航（home）：首页 `/ui/` 只留 hello world，删除钉钉三步引导卡；左侧主菜单只保留「事件」；其余 8 个页面（工作区、任务、机器人、工具、知识库、访问、CMDB、项目）迁入「设置」并分「平台」「AI 的数据」两组；路由不变；行为场景见 [home/home.feature.md](home/home.feature.md)，页面三层见 [home/home.page.md](home/home.page.md)（依赖：既有 Web UI、integrations；0.16.0 已发布）
- [x] [usage/usage.md](usage/usage.md) — 模型用量归属（usage）：每条网关用量带来源（调用方设备 / 功能：对话 / 研判 / 周报 / 自动任务）× 厂商账号归属（个人 / 公司），设备 token 可改名并绑定默认厂商（虚拟模型 `silphium` 走绑定厂商的默认模型，显式模型可覆盖，绑定不可用报错不回退），原始明细 30 天超期滚动进永久日汇总，模型页「用量归属」按 来源 × 账号 展示并导出月度用量证明（CSV / Markdown）；行为场景见 [usage/usage.feature.md](usage/usage.feature.md)，页面三层见 [usage/usage.page.md](usage/usage.page.md)（依赖：网关转发与 `gateway_usage`、device token、厂商配置与 `usage_secret_ref`、模型页、三设备统一；0.17.0 已发布）
- [ ] [triage/triage.md](triage/triage.md) — 事件研判（triage）：范围内事件（私聊、群 @我、新邮件、OA 审批）入账后自动研判——归类、依据引用（记忆 / CMDB / 知识库）、答复草稿或处理建议、量化指标（同类计数、连续天数、上次结案、源值对比由代码查）、验收脚本五项、AI 判定 是 / 否 / 不知道；人采纳 / 纠正 / 忽略写结案账本，人点「发送答复」才经 dws 发回来源会话；无规则、不自动发送；行为场景见 [triage/triage.feature.md](triage/triage.feature.md)（依赖：events 0.13.7 事件账本与 `/ui/events`、memory / CMDB / kb、gateway 模型、dws 发消息；方向见 [positioning.md](../positioning.md)）
- [ ] [weekly-report/weekly-report.md](weekly-report/weekly-report.md) — 周报助手（weekly-report）：每周二 18:30 的 AI 专项上报与每周五 14:25 的周报共用「定时取材 → 草稿 → 人改 → 复制 / 提交」——kube 钉钉事件账本 + 办公室 Mac 客户端素材（Alma 活动记录、git 提交）+ 记忆 / CMDB / 知识库 + 手动补录，两份模板，草稿提前 1 小时生成且只引素材不编造，人确认后才发出，休眠 / 失败补跑（依赖 events、triage 的 dws 发送与 `Sources`、memory / CMDB / kb、0.17.0 用量归属的 `report` 功能标签）

## 下期候选

- 规则与信任阶梯（`rules`，未写）：结案账本 → 反思出规则候选（场景条件 + 依据来源 + 动作 + 适用范围 + 验收脚本）→ 人点头成规则；命中后脚本验收通过且依据源值未变 → 自动执行（自动回复等）；偏离 / 纠正立即退回问人；可观测指标（采纳率、自动占比、偏离次数、规则命中）。依赖 [triage/triage.md](triage/triage.md)。
- 会话管家（`steward`，未写）：事与会话两层账本，认领归属、新事开新会话、隔离并行、结案交接、过期回收。
- 工作台首页（`workbench`，未写）：四问账本——今天发生了什么 / 依据什么怎么判 / 已自动做了什么 / 哪些等你点头。依赖 triage、rules。
- 有界诊断 worker：依赖 `ops-orchestration/ops-playbook.md` 的运行账本、沙箱与证据模型。
- 运行证据生成剧本改进候选：依赖 `ops-orchestration/ops-playbook.md` 的运行账本与版本管理。
