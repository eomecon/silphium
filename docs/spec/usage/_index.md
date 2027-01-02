# 模型用量归属（usage）

| 计划 | 做成后干成哪一件事 | 依赖 | 本期 |
|------|-------------------|------|------|
| [usage.md](usage.md) | 每条网关用量带「来源（调用方设备 / 功能）× 厂商账号（个人 / 公司）」归属；设备 token 可绑定默认厂商；模型页按来源 × 账号看用量并导出月度报表，证明开发主力走个人账号 | 网关转发与 `gateway_usage`、device token、厂商配置与 `usage_secret_ref`、模型页（ModelsPage）、三设备统一（kube 主库） | 已实现（0.17.0 已发布，2027-01-02） |

## 本期任务清单

- [x] 产品说明与行为场景（2027-01-02，用户口述：「主要能证明我开发主力是使用自己的模型就行」；账号边界：「开发本项目用自己（个人）百炼账号」「kube 上配置的是公司账号」「除非遇到紧急 bug，不会用公司模型开发这个项目」）
- [x] 开发设计（见 [usage.md](usage.md) `## 开发设计`）
- [x] 后端：厂商 `account` / `default_model`、usage 来源归属列、日汇总永久保留、月度报表与 CSV / Markdown 导出、token 绑定默认厂商（`tokens rename` / `tokens bind`）
- [x] 前端：模型页「用量归属」面板（月份选择、账号 × 来源表、功能拆分、导出按钮）；厂商表单可选账号归属
- [x] 自动化：`go test ./internal/gateway/... ./internal/store/... ./internal/llm/...`、`cd web && bun run typecheck`、`check_design_thin.py docs/spec/usage/usage.md`、`check_frontend_bdd.py`
- [x] kube 现网配置与实测（2027-01-02）：`token-bailian` → 个人、`ha-gateway` → 公司；设备 token 改名并绑定；导出 2027-01 报表核对；记录见 [docs/usage/acceptance.md](../../usage/acceptance.md)

## 后续修订候选

- 给 `token-bailian` 挂上百炼 AK/SK 的 `usage_secret_ref`，模型页「百炼用量」配额条与归属报表同时可用（当前返回 502）
- 网关内置网页对话（core.Chat）与记忆抽取直连入账
- 月度报表按来源看增量占比（排除 0.17.0 前的未标注历史）

