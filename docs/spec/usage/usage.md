# 模型用量归属（usage）

## 产品说明

**背景**：个人开发只用个人百炼账号；公司账号（kube 上的 `ha-gateway`）只用于公司效果校验（事件研判）与公司工作事件，除非紧急 bug。目标：能拿出可核对的数据，证明「开发主力用个人模型」。

用户原话：「主要能证明我开发主力是使用自己的模型就行」（2027-01-02 15:20）；「开发本项目用自己（个人）百炼账号」「kube 上配置的是公司账号」「除非遇到紧急 bug，不会用公司模型开发这个项目」（2027-01-02 15:16）。

**做成后能做什么**

1. **两个厂商账号各自标注**：厂商（provider）配置新增 `account`（账号归属）：`personal` 个人 / `company` 公司 / 不填＝未标注。kube 上 `token-bailian` = 个人、`ha-gateway` = 公司；网关默认模型仍指向个人账号（`token-bailian/deepseek-v4.1-flash-1214`）。每个厂商仍可用自己的 `usage_secret_ref` 查百炼用量（既有能力）。
2. **每条用量带来源归属**：`gateway_usage` 每条记录新增四个字段——调用方（`caller`：设备 token 名称，如「家里 Mac」「办公室 Mac」；本机回环记 `local`；静态 token 记 `token`）、功能（`feature`：`chat` 对话 / `triage` 研判 / `report` 周报 / `auto` 自动任务）、厂商名（`provider`）、账号归属（`account`，落库当时的值）。
   - 调用方由鉴权凭据决定：设备 token → 该 token 的名称；本机回环（kube 自己、SSH 隧道浏览器）→ `local`。
   - 功能：经 `/v1/messages` 等代理转发的请求默认记 `chat`，可用请求头 `X-Silphium-Feature` 显式声明（白名单 `chat|triage|report|auto`，其他值忽略按 `chat`）；后台任务（研判等）在构建模型客户端时按功能打标。
3. **保留期**：原始明细仍保留 30 天；每小时清理时先把超期明细按「天 × 账号 × 厂商 × 模型 × 来源 × 功能」汇总进永久表 `gateway_usage_daily`，再删明细。月度报表 = 已汇总的天（日汇总）+ 尚未汇总的原始明细，按天去重，不重不漏。
4. **设备默认厂商绑定**：设备 token 可改名（`silphium gateway tokens rename <id> <name>`）并绑定默认厂商（`silphium gateway tokens bind <id> <provider|->`）。
   - 客户端请求虚拟模型 `silphium` 或空模型时：该 token 绑定了厂商 → 走该厂商的默认模型（厂商 `default_model`，未设取该厂商第一个启用模型）；未绑定 → 仍走网关 `default_model`。
   - 单次显式选模型可覆盖绑定：请求 `<厂商>/<模型>` 或精确模型名照旧直达该模型，不受绑定影响。
   - 绑定的厂商不存在、已禁用或没有可用模型 → 返回明确错误（不静默改走别的厂商，防忘切）。
   - 开启 `auto_route` 时虚拟模型仍按智能路由，不受绑定影响。
5. **模型页「用量归属」面板**：选月份（默认当月），按 账号 × 来源 × 功能 展示请求数、prompt / completion / total tokens 与账号占比；并按 账号 × 来源 × 功能 × 厂商 × 模型 列明细；提供「导出 CSV」「导出 Markdown」两个下载按钮。
6. **月度用量证明（导出）**：一个月一张报表，包含：
   - 标题与范围（月份、生成时间、按网关本机时区自然日出账的说明）；
   - 账号汇总：个人账号 / 公司账号 / 未标注 的请求数、tokens、占比；
   - 一句话结论：个人账号占全部 tokens 的百分比；公司账号 tokens 及其去向（按功能）；有旧记录时补一句「未标注占 X%（0.17.0 之前的历史记录，无来源字段）」；
   - 明细行：账号 × 来源 × 功能 × 厂商 × 模型 → 请求数、prompt / completion / total tokens、缓存命中 tokens；
   - 脚注：不含网关内置网页对话与记忆抽取等直连调用（不走代理、暂不入账）；0.17.0 之前的历史记录没有来源字段，归入「未标注」。

**验收**：能导出 2027-01 或任意月份的用量报表，清楚显示开发主力走的是个人账号，公司账号只用于办公室校验 / 公司工作事件；报表里每行可核对到账号、来源、功能、厂商、模型与 tokens。

**已知限制与边界**

- 网页内置对话（core.Chat 直连）与记忆抽取暂不入账，报表脚注说明。
- 0.17.0 上线前的 `gateway_usage` 行没有 `caller / feature / provider / account`，报表归为「未标注」，不猜测补写。
- 时区：自然日与自然月按网关所运行机器的本地时区（kube 为 Asia/Shanghai）切分。

## 开发设计

### 选型结论

- **在现有 `gateway_usage` 上加列**，不另起埋点系统：代理转发已有统一的 `RequestRecord → persistUsage` 落库点；只在鉴权 guard 里把「谁在调用」放进请求上下文，在代理里把「功能」定下来。
- **日汇总永久保留**：`gateway_usage_daily`（按天 + 维度唯一）。滚动汇总按「整天的原始明细 → 覆盖写日汇总 → 删该天明细」顺序进行，覆盖写是绝对值求和，重复执行幂等；报表按天优先取日汇总、没有日汇总的天才取原始明细，崩溃窗口也不会重不漏。
- **直接客户端（诊断研判 / 未来周报 / 自动任务）走包装的 llm.Completer**：`llm.Reply` 增加 `Usage`（解析上游响应的 `usage` 字段），网关包装一层在每次 `Complete` 后写一条 `GatewayUsage`（caller=`local`，feature 由构建时传入）。
- **账号归属记在厂商配置上**（`account`），落库时把当时的账号快照进用量行，之后改配置不影响历史。
- **老项目沿用旧约定**：新增接口挂在现有 `/api/` 前缀，`writeAPIJSON` / `writeAPIError` 直接返回 JSON，不引入公司 API 标准 envelope / errno；前端沿用 `api()` + `useQuery`。

### 同域路径

| 位置 | 改动 |
|------|------|
| `internal/service/config.go` | `ProviderConfig` 新增 `Account`（`personal` / `company` / 空）与 `DefaultModel`；校验账号枚举与默认模型属于该厂商 models |
| `internal/gateway/tokens.go` | `TokenRecord` 新增 `DefaultProvider`；`Valid` 改为返回身份（名称 / 默认厂商）；新增 `Rename`、`BindDefaultProvider`、`Identity` 查找 |
| `internal/gateway/server.go` | guard 解析凭据身份并放入请求上下文；虚拟模型解析按绑定厂商默认模型；代理读取 `X-Silphium-Feature`；`RequestRecord` / `GatewayUsage` 带 caller / feature / provider / account；`BuildCompleter` 改为打标并记录用量（`BuildFeatureCompleter(feature, model, timeout)`，旧 `BuildCompleter` 保留为 `feature=triage` 的别名或被调用方替换） |
| `internal/gateway/usage_store.go` | 落库新字段；清理时先滚动汇总再删明细 |
| `internal/gateway/usage_report.go`（新） | 月度报表聚合、CSV / Markdown 渲染、两个 API 处理函数 |
| `internal/gateway/providers_api.go` | 厂商视图 / 创建 / 更新透传 `account`、`default_model`；校验 |
| `internal/store/gateway_usage.go` | `GatewayUsage` 新字段；`RollupGatewayUsage`（滚动汇总）；`GatewayUsageMonth`（月度明细：日汇总 + 原始明细，按天去重） |
| `internal/llm/complete.go` | `Reply.Usage` 并解析 `completeResponse.Usage` |
| `cmd/silphium/gateway.go` | `gateway tokens rename <id> <name>`、`gateway tokens bind <id> <provider|->`；研判客户端改用带 `triage` 标签的构建函数 |
| `schema/0039_usage_attribution.surql` | `gateway_usage` 加 4 列；新表 `gateway_usage_daily` 与唯一索引 |
| `web/src/pages/ModelsPage.tsx`、`web/src/types.ts`、`web/src/styles.css` | 模型页「用量归属」面板与厂商账号归属字段 |

### 接口轮廓

- `GET /api/usage/report?month=YYYY-MM` → JSON：
  ```json
  {
    "month": "2027-01",
    "generated_at": "2027-01-02T10:00:00Z",
    "timezone": "Asia/Shanghai",
    "totals": {"requests": 0, "prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0, "cached_tokens": 0},
    "accounts": [{"account": "personal", "label": "个人账号", "requests": 0, "prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0, "cached_tokens": 0, "share": 0.93}],
    "conclusion": "个人账号占全部 tokens 的 93.0%；公司账号占 7.0%，去向：研判 100.0%。",
    "rows": [{"account": "personal", "provider": "token-bailian", "vendor": "bailian", "model": "deepseek-v4.1-flash-1214", "caller": "家里 Mac", "feature": "chat", "requests": 1, "prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 1, "cached_tokens": 0, "cache_write_tokens": 0}]
  }
  ```
  账期字段取 `month`，缺省为当月；格式不是 `YYYY-MM` 或月份非法 → 400。
- `GET /api/usage/export?month=YYYY-MM&format=csv|md` → 附件下载：`Content-Disposition: attachment; filename="silphium-usage-2027-01.csv"`（或 `.md`），`Content-Type: text/csv; charset=utf-8` / `text/markdown; charset=utf-8`；`format` 缺省 `md`，其他值 → 400。
- 既有 `/api/usage/summary` 不新增；月度聚合只用上面两个端点。
- 鉴权：与 `/api/*` 同一 guard（回环免 token，远程需设备 token）。
- 本版接口遵循「老项目沿用旧约定」：挂在现有 `/api/` 前缀、直接 JSON / 附件响应，不引入公司 API 标准 envelope。

### 数据模型与约束

- `gateway_usage` 新增列（`DEFINE FIELD IF NOT EXISTS`，默认空串，旧行自动为空）：
  - `caller` string DEFAULT ''；`feature` string DEFAULT ''；`provider` string DEFAULT ''；`account` string DEFAULT ''。
- 新表 `gateway_usage_daily`（SCHEMAFULL，永久）：
  - `day` string（`YYYY-MM-DD`，本机时区）、`account`、`provider`、`vendor`、`model`、`caller`、`feature`、`requests` int、`prompt_tokens`、`completion_tokens`、`total_tokens`、`cached_tokens`、`cache_write_tokens` int、`updated_at` datetime；
  - 唯一索引 `(day, account, provider, vendor, model, caller, feature)`；`day` 普通索引。
- 滚动汇总：`RollupGatewayUsage(ctx, cutoff)` 取 `created_at < cutoff` 的全部原始行，在 Go 里按（本机时区的天 + 维度）求和；对涉及的每一天在一个事务里：删该天旧日汇总 → 写新日汇总 → 删该天原始明细。无超期明细时为 no-op。
- 月度读取：`GatewayUsageMonth(ctx, start, end)` 取 `[start, end)` 的日汇总行与原始明细行；若某天已有日汇总行，丢弃该天的原始明细（按天去重），返回合并后的聚合行。
- 功能标签 `feature` 取值集合 `chat | triage | report | auto`：代理请求默认 `chat`，请求头 `X-Silphium-Feature` 命中白名单时取该值（未知值按 `chat` 记录，不报错）；后台 completer 构建时传入 `triage`。
- `account` 取值集合 `personal | company | ""`；报表展示映射：`personal` → 个人账号，`company` → 公司账号，空 → 未标注；`local` → 本机，`token` → 静态 token；`chat` → 对话，`triage` → 研判，`report` → 周报，`auto` → 自动任务。
- 保留：`gateway_usage` 30 天 TTL（`store.GatewayUsageTTL`）不变；`gateway_usage_daily` 不清理。
- tokens.json：`default_provider` 省略时不落盘；`rename` / `bind` 与 `revoke` 一样做前缀匹配并要求唯一。

### 运行与部署路径

- 本机：`go test ./internal/...`、`cd web && bun run typecheck`；`make check`。
- kube：`/data/home/kube/.silphium/config.toml` 给 `token-bailian` 加 `account = "personal"`、`default_model = "deepseek-v4.1-flash-1214"`，给 `ha-gateway` 加 `account = "company"`、`default_model = "qwen/deepseek-v4.1-flash"`（备份后改）；`silphium gateway tokens rename/bind` 把两个设备 token 改成「家里 Mac」「办公室 Mac」并分别绑定 `token-bailian` / `ha-gateway`；升级 kube 二进制并 `gateway restart --host 0.0.0.0 --port 20188`；重启后 `GET /api/usage/report`、`GET /api/usage/export?format=csv` 与库里 `gateway_usage` 新列核对。
- 两台 Mac 无需改配置：Claude Code 的 `ANTHROPIC_MODEL=silphium` 走虚拟模型，绑定在网关侧生效。

### 失败态与边界

- 绑定厂商不存在 / 被禁用 / 无可用模型：代理返回 503，错误信息以 `gateway: bound provider "<name>"` 开头（`is disabled` / `has no available model` / `is not configured`），不转发上游、不写用量。
- 绑定到不存在的厂商名：`tokens bind` 直接报错并列出可用厂商（令牌文件仍在 kube 上，校验读本机 config）。
- 月份非法 / 参数格式错误：400 JSON 错误；当月无数据：200，零值，结论写「本月暂无用量记录」。
- 旧行 `account` 为空：计入「未标注」，不并入个人或公司。
- 用量落库失败：沿用现有 `persistUsage` 的告警日志，不影响转发响应。

### 验收对齐与优先级

- P0：用量来源归属（caller / feature / provider / account）落库与旧行兼容；月度报表与 CSV / Markdown 导出；虚拟模型按绑定厂商解析；模型页面板与导出。
- P0：kube 现网配置标注账号、设备 token 改名与绑定、升级后实测导出。
- P1：`tokens rename` / `tokens bind` CLI；厂商表单的账号归属字段。
- 验收证据：单元测试（归属落库、绑定解析、滚动汇总、报表渲染、CSV 列头）、kube 实测导出文件内容。

### 设计对说明交叉验证

- 说明第 1 条（两厂商账号 + `usage_secret_ref` + 默认个人）→ 配置 `account` / `default_model` 与 kube 配置；`usage_secret_ref` 为既有字段，不改。
- 说明第 2 条（来源归属 + 保留期）→ `caller / feature / provider / account` 列 + `gateway_usage_daily` 永久日汇总。
- 说明第 3 条（设备绑定默认厂商、显式覆盖）→ 虚拟模型解析 + `X-Silphium-Feature` 之外的单次显式 `<厂商>/<模型>` 覆盖；绑定校验失败不静默切换。
- 说明第 4 条（模型页按来源 × 厂商展示 + 月度可导出证明）→ 模型页「用量归属」面板 + `/api/usage/report` + `/api/usage/export`。

### 技术不做

- 不做图表（折线 / 饼图）、不做实时推送刷新。
- 不给网页内置对话（core.Chat）与记忆抽取直连补埋点（报表脚注说明）。
- 不回填 0.17.0 之前历史行的来源（归「未标注」）。
- 不按 token 数估算金额（上游计费口径以百炼账单为准；本报表证明的是用量归属）。
- 不做多用户 / 多租户权限，不新增写接口到「项目」页。
