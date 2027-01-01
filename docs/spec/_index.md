# 产品计划总览

## 本期

- [x] [ops-orchestration/ops-playbook.md](ops-orchestration/ops-playbook.md) — 运维编排剧本：按项目环境启动、暂停/恢复并追踪一份已确认运维剧本（依赖：无）
- [x] [cmdb/01-product-design.md](cmdb/01-product-design.md) — CMDB 配置项台账（M1）：CI / 关系 / 外部绑定 / 事件 / 上下文包，CLI 写入与只读 MCP 查询；调研见 [cmdb/00-research.md](cmdb/00-research.md)，技术设计见 [cmdb/02-technical-design.md](cmdb/02-technical-design.md)（依赖：access 目标、kb 文档）
- [x] [repo-map/01-product-design.md](repo-map/01-product-design.md) — repo-map（仓库地图）：只读 MCP `silphium-repo`（`repo_map` / `repo_outline` / `repo_search_symbol`）+ `silphium repo` CLI + 内置注册；调研见 [repo-map/00-research.md](repo-map/00-research.md)，技术设计见 [repo-map/02-technical-design.md](repo-map/02-technical-design.md)（依赖：无）

## 下期候选

- 有界诊断 worker：依赖 `ops-orchestration/ops-playbook.md` 的运行账本、沙箱与证据模型。
- 运行证据生成剧本改进候选：依赖 `ops-orchestration/ops-playbook.md` 的运行账本与版本管理。
