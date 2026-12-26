# Gateway 路由演进记录与后续计划

> 状态：Phase 1（意图路由 + 模型元数据）、Phase 2（健康检查与冷却降级）、Phase 4（路由审计日志）已实现；Phase 3 跨协议适配按需再议。2026-12-26 更新。
> v0.5.5 已移除对外部 xylem 的默认依赖：Gateway 直接管理 provider、虚拟模型与模型列表。本文件记录路由能力设计与当前实现。

## 当前基线

```
Agent / silphium chat ──▶ silphium gateway (:20188) ──▶ configured providers ──▶ 模型 API
                              │ 压缩 / 统计 / 仪表盘 / 鉴权 / 可选意图路由
```

- 入站端点：`/v1/chat/completions`、`/v1/messages`、`/v1/responses`，按原协议转发给 provider。
- provider 配置位于 `[[gateway.providers]]`：`name`、`base_url`、`api_key`、`api_type`（`openai` / `anthropic`）、`models`、可选 `billing` 与 `model_meta`。
- 显式路由始终保留：
  - 自动路由关闭时，虚拟模型 `silphium` 映射到 `gateway.default_model`；
  - 模型名可在 `models` 中精确匹配，或用 `<provider>/<model>` 前缀指定；
  - 单 provider 且未列 `models` 时可兜底；
  - 显式模型名、`<provider>/<model>` 与单 provider 空 `models` 永远绕过自动路由。
- 其他已有能力：`GET /v1/models`、provider 管理与 Dashboard UI、静态 token 与 device_code 登录、工具输出压缩、请求指标。

## Phase 1：已实现的意图路由（opt-in）

### 开关与生效范围

- `[gateway] auto_route = true`（默认 `false`）开启自动路由；Dashboard 的“智能路由”开关与 `PUT /api/auto-route` 可热更新。
- 自动路由**只作用于请求中的 `model == "silphium"`**；关闭时保持原有 `default_model` 行为。
- 候选来自各 provider 的 `models` 列表及对应 `model_meta`，按配置顺序枚举，并叠加运行时健康状态（延迟、冷却）。
- **不再回退 `default_model`**：没有可用候选或候选全部冷却/不可用时返回 `503`；全部候选仅因上下文窗口被拒时返回 `400`；错误信息包含意图与拒绝原因摘要。
- 只要开启自动路由且存在候选，`/v1/models` 就会暴露 `silphium`。

### 模型元数据

`model_meta` 为每个模型标记：

- `billing`：仅两个规范计价类型 —— `coding_plan` 与 `postpaid`。旧值 `token_plan`、`payg`、`pay-as-you-go`、`metered`、`on_demand` 等统一归一化为 `postpaid`；未标记或未知值在路由时也按 `postpaid` 处理。可在 provider 级别设置默认 `billing`，模型级覆盖；识别到百炼 Token Plan key/url 时 CLI 标记为 `postpaid`。
- `capabilities`：`chat`、`code`、`reasoning`、`long_context`、`vision`、`tools`（支持 `coding`、`long`、`tool`、`function_calling` 别名）。
- `context_window`：最大上下文 token 数，大于 0 时作为硬过滤条件。
- `quality`（0–5）、`cost`（0–5）、`priority`（0–100）。

零值表示“未标记”：模型仍可被选中，只是不贡献偏好分。

### 意图分类（规则引擎，`internal/router`）

按顺序判断：

1. 请求包含 `tools` / `functions` → `code`（`tools_present`）
2. 请求体 ≥ 200KB → `long`（`large_request`）
3. 最后一条用户消息含代码块围栏 → `code`（`code_fence`）
4. 含代码关键词 → `code`（`code_keyword:<kw>`）
5. 含推理关键词 → `reasoning`（`reasoning_keyword:<kw>`）
6. 否则 → `chat`（`default_chat`）

关键词匹配使用 ASCII 词边界；支持 OpenAI/Anthropic `messages`、Responses `input` 与 `prompt` 回退。估算 token 数为 `(请求体字节数+3)/4 + max_tokens`。

### 评分与过滤

- 不可用候选拒绝：运行时冷却中 → `unavailable:cooldown`；其他不可用 → `unavailable` / `unavailable:<reason>`。
- 硬过滤：`context_window > 0` 且估算 token 超过窗口 → 拒绝（`context_window`）。
- **计费分层（严格优先）**：若存在任一可用的 `coding_plan` 候选，只在 `coding_plan` 层内评分，所有 `postpaid` 候选以 `billing_tier` 拒绝；仅当所有 `coding_plan` 候选都不可用或被上下文拒绝时，才进入 `postpaid` 层，此时标记 `billing_fallback`。
- 层内评分：`billing:coding_plan +1000`；能力命中 `+200` / 不匹配 `-150`；请求带 tools 且模型有 `tools` 能力 `+50`；延迟惩罚 `-min(LatencyMs/25, 400)`（`LatencyMs > 0` 时）；`quality*20`、`-cost*10`、`priority*3`。
- 同分时保留配置顺序更早的候选；决策包含意图/理由、估算 token、逐项 `breakdown`、被拒候选原因、`BillingFallback` 标记。

## 从 xylem 学到的候选机制

| 机制 | 来源 | 核心思想 |
|------|------|----------|
| 三种入口协议 | `httpapi/handlers.go` | `/v1/chat/completions`、`/v1/messages`、`/v1/responses` 各自转成内部统一结构 |
| 意图分类 | `core/router_intent.go` | 规则化、微秒级：有 `tools` → `code`；请求体 ≥ 约 200KB → `long`；否则看最后一条用户消息关键词 |
| 候选过滤 + 评分 | `core/router.go`、`router_scorer.go` | 过滤上下文窗口不够、优先级不满足、冷却/不健康的候选，再按质量带、成本、失败惩罚排序 |
| 冷却与健康 | `core/router.go` | 记录 provider 失败并临时降级，避免连续撞坏上游 |
| 可解释结果 | `router_scorer.go` | 输出 `ScoreBreakdown`，让选择理由可审计 |

以上只作为设计参考，不引入 xylem 依赖，也不复制其代码。

## 后续阶段

### Phase 2：冷却与安全降级（已实现）

- 运行时按 `(provider, model)` 跟踪 EWMA 延迟（3/4 旧值 + 1/4 新值）、连续失败次数与冷却截止时间；指标来自每次实际向上游发起的请求（自动与显式路由都记录）。
- 结果判定：网络错误、`>=500`、`429`、`401`、`403`、`404` 计为失败；其他 `200–499`（含 `400`）计为成功。
- 冷却策略：`429` 优先使用 `Retry-After`，否则 `15s`；`401/403/404` 为 `2m`；其他失败连续 2 次后触发指数冷却 `20s << (consecutive-2)`，上限 `5m`。冷却到期后候选恢复可用（半开），成功请求重置失败与冷却；`reload` 重置健康状态。
- 不改变请求内容的盲重试逻辑；SSE 流开始后不重试。

### Phase 3：跨协议适配（按需）

- 当前 Gateway 按入站端点路径转发；若未来需要「OpenAI 入站 → Anthropic provider」等跨协议路由，再增加协议转换层。
- 先以测试覆盖请求/响应/SSE 差异，不把协议转换和评分路由绑在同一阶段。

### Phase 4：路由审计（已实现）

- 每次自动路由请求产生一条 `RouteEvent`：时间、事件 ID、端点、请求模型、意图与理由、估算 token、是否带 tools、选中 provider/model/billing/billing_class、`billing_fallback`、切换标记、上一条路由信息、得分与明细、被拒候选、上游耗时、状态码、是否上游错误。
- 切换类型 `switch_kind`：`initial`（首次）、`none`（未切换）、`coding_plan_fallback`、`coding_plan_recovery`、`billing_switch`、`model_switch`；`switched` 在后四类为 `true`。
- 存储：写入 SurrealDB `gateway_route_event` 表（`schema/0015_gateway_route_event.surql`），保留 90 天后由与用量相同的每小时清理循环删除。
- 日志写入为 best-effort，失败不会影响客户端响应；仅记录已选出候选的自动路由决策。

## 约束

- 不 import xylem，也不重新引入外部 xylem 进程作为默认依赖。
- 不破坏现有显式路由、虚拟模型 `silphium` 与 `gateway.default_model` 的语义。
- 范围控制：意图分类、基础评分和冷却先做够用版本；循环检测、账本等高级特性留后续可选。
- 与 `silphium chat` 保持兼容：chat 走 OpenAI 兼容接口，路由层不要求 chat 改动。
