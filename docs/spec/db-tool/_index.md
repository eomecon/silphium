# 数据库工具（db）

| 计划 | 做成后干成哪一件事 | 依赖 | 本期 |
|------|-------------------|------|------|
| [db-tool.md](db-tool.md) | 给出一个 CMDB `database` CI 的 key 和一条语句，经「访问」的授权、人工审批、会话与录像执行并拿到结构化结果 | CMDB `database` CI 与 `cmdb_secret`（0.10.0）、`internal/access`（0.8.0） | 做 |

## 本期任务清单

- [x] 调研与开发设计（mink v0.4.0 六平台实测、访问能力盘点、CMDB 调研入口；2027-01-01 定稿）
- [ ] M1 `internal/sqlpolicy` 抽包 + 8 引擎方言
- [ ] M2 `internal/access` 引擎扩展 + mink 执行器 + schema 0033
- [ ] M3 gateway 派生与接口（`/api/access/databases`、`/api/access/exec` 的 `ci`、`cmdb seed` 跳过）
- [ ] M4 薄壳 CLI `silphium tool db`
- [ ] M5 MCP `silphium mcp db` 与内置注册
- [ ] M6 文档与验收
