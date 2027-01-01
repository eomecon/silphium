# 产品计划总览

## 本期

- [x] [ops-orchestration/ops-playbook.md](ops-orchestration/ops-playbook.md) — 运维编排剧本：按项目环境启动、暂停/恢复并追踪一份已确认运维剧本（依赖：无）
- [x] [cmdb/01-product-design.md](cmdb/01-product-design.md) — CMDB 配置项台账（M1）：CI / 关系 / 外部绑定 / 事件 / 上下文包 / 封存密钥（`cmdb_secret`，`cmdb://` 引用），CLI 写入与只读 MCP 查询；调研见 [cmdb/00-research.md](cmdb/00-research.md)，技术设计见 [cmdb/02-technical-design.md](cmdb/02-technical-design.md)（依赖：access 目标、kb 文档）
- [x] [repo-map/01-product-design.md](repo-map/01-product-design.md) — repo-map（仓库地图）：只读 MCP `silphium-repo`（`repo_map` / `repo_outline` / `repo_search_symbol`）+ `silphium repo` CLI + 内置注册；调研见 [repo-map/00-research.md](repo-map/00-research.md)，技术设计见 [repo-map/02-technical-design.md](repo-map/02-technical-design.md)（依赖：无）
- [x] [projects/01-product-design.md](projects/01-product-design.md) — 「项目」页（`/ui/projects`）：把 KB 项目 / 工作区 / 会话绑定 / 工作项 / 本机扫描五类来源合并去重，展示每个项目的 repo-map 摘要、地图预览、符号搜索与近 7 天调用统计（只读）；调研见 [projects/00-research.md](projects/00-research.md)，技术设计见 [projects/02-technical-design.md](projects/02-technical-design.md)（依赖：repo-map 0.9.0 内置接入）
- [ ] [db-tool/db-tool.md](db-tool/db-tool.md) — 数据库工具（db）：把 [mink](https://github.com/eomecon/mink)（8 引擎 Go 库）接进「访问」（`internal/access`）的数据库通道；CMDB `database` CI 为源派生 access target/账号/默认 grant（密码引用 `cmdb_secret` 的 `cmdb://`），读直通、写与破坏走「访问」人工审批（`/ui/access` 或 `silphium access approve`），复用其既有的会话与加密录像；薄壳 `silphium tool db`（内置工具 `db`）+ MCP `silphium-db`（`db_list` / `db_query`，`silphium mcp db`）+ 内置注册与 skill；调研实测与开发设计见 [db-tool/db-tool.md](db-tool/db-tool.md)，行为场景见 [db-tool/db-tool.feature.md](db-tool/db-tool.feature.md)（依赖：CMDB `database` CI 与 `cmdb_secret` 0.10.0、access 0.8.0）

## 下期候选

- 有界诊断 worker：依赖 `ops-orchestration/ops-playbook.md` 的运行账本、沙箱与证据模型。
- 运行证据生成剧本改进候选：依赖 `ops-orchestration/ops-playbook.md` 的运行账本与版本管理。
