# 产品计划总览

## 本期

- [x] [ops-orchestration/ops-playbook.md](ops-orchestration/ops-playbook.md) — 运维编排剧本：按项目环境启动、暂停/恢复并追踪一份已确认运维剧本（依赖：无）
- [x] [cmdb/01-product-design.md](cmdb/01-product-design.md) — CMDB 配置项台账（M1）：CI / 关系 / 外部绑定 / 事件 / 上下文包 / 封存密钥（`cmdb_secret`，`cmdb://` 引用），CLI 写入与只读 MCP 查询；调研见 [cmdb/00-research.md](cmdb/00-research.md)，技术设计见 [cmdb/02-technical-design.md](cmdb/02-technical-design.md)（依赖：access 目标、kb 文档）
- [x] [repo-map/01-product-design.md](repo-map/01-product-design.md) — repo-map（仓库地图）：只读 MCP `silphium-repo`（`repo_map` / `repo_outline` / `repo_search_symbol`）+ `silphium repo` CLI + 内置注册；调研见 [repo-map/00-research.md](repo-map/00-research.md)，技术设计见 [repo-map/02-technical-design.md](repo-map/02-technical-design.md)（依赖：无）
- [x] [projects/01-product-design.md](projects/01-product-design.md) — 「项目」页（`/ui/projects`）：把 KB 项目 / 工作区 / 会话绑定 / 工作项 / 本机扫描五类来源合并去重，展示每个项目的 repo-map 摘要、地图预览、符号搜索与近 7 天调用统计（只读）；调研见 [projects/00-research.md](projects/00-research.md)，技术设计见 [projects/02-technical-design.md](projects/02-technical-design.md)（依赖：repo-map 0.9.0 内置接入）
- [x] [db-tool/db-tool.md](db-tool/db-tool.md) — 数据库工具（db）：把 [mink](https://github.com/eomecon/mink)（8 引擎 Go 库）接进「访问」（`internal/access`）的数据库通道；CMDB `database` CI 为源派生 access target/账号/默认 grant（密码引用 `cmdb_secret` 的 `cmdb://`），读直通、写与破坏走「访问」人工审批（`/ui/access` 或 `silphium access approve`），复用其既有的会话与加密录像；薄壳 `silphium tool db`（内置工具 `db`）+ MCP `silphium-db`（`db_list` / `db_query`，`silphium mcp db`）+ 内置注册与 skill；调研实测与开发设计见 [db-tool/db-tool.md](db-tool/db-tool.md)，行为场景见 [db-tool/db-tool.feature.md](db-tool/db-tool.feature.md)（依赖：CMDB `database` CI 与 `cmdb_secret` 0.10.0、access 0.8.0）
- [x] [events/events.md](events/events.md) — 事件收件箱（events）：经 `dws` 实时接入钉钉私聊、群聊（含 @我）、待我审批的 OA 与新邮件，归一去重记入事件账本，在 WebUI `/ui/events` 展示，命中默认规则的经 `dws` 发钉钉通知给本人；本期只积累、不回复、不调用模型，自动回复列入下期候选；行为场景见 [events/events.feature.md](events/events.feature.md)（依赖：dws CLI 钉钉个人事件监听，本机未装、待实测；既有 gateway / Web UI）
- [x] [integrations/integrations.md](integrations/integrations.md) — 平台集成（integrations）：设置侧栏新增「集成」页 `/ui/settings/integrations`，第一个集成是钉钉——网页上探测 dws 是否已下载 / 钉钉是否已登录，点按钮发起下载（`npm install -g dingtalk-workspace-cli`）与登录（`dws auth login` 授权链接，取消 / 超时），成功后事件收件箱监听自动重连；首页在 dws 未下载或钉钉未登录时给出分步引导；行为场景见 [integrations/integrations.feature.md](integrations/integrations.feature.md)（依赖：events 0.12.0 / dws CLI / 本机 npm）

## 下期候选

- 事件研判与自动回复：依赖 [events/events.md](events/events.md) 的事件账本积累；对重复问题（发布步骤、数据库连接地址、部署注意事项等）依据历史记忆 / CMDB / 知识库给方案并自动回复。
- 有界诊断 worker：依赖 `ops-orchestration/ops-playbook.md` 的运行账本、沙箱与证据模型。
- 运行证据生成剧本改进候选：依赖 `ops-orchestration/ops-playbook.md` 的运行账本与版本管理。
