# Gateway 路由演进计划（后续阶段）

> 状态：未来规划，不是当前待实现任务。2026-12-26 更新。
> v0.5.5 已移除对外部 xylem 的默认依赖：Gateway 直接管理 provider、虚拟模型与模型列表。本文件保留从 xylem 调研得到的路由能力设想，仅作为后续增强参考。

## 当前基线（v0.5.5 已实现）

```
Agent / silphium chat ──▶ silphium gateway (:20188) ──▶ configured providers ──▶ 模型 API
                              │ 压缩 / 统计 / 仪表盘 / 鉴权
```

- 入站端点：`/v1/chat/completions`、`/v1/messages`、`/v1/responses`，按原协议转发给 provider。
- provider 配置位于 `[[gateway.providers]]`：`name`、`base_url`、`api_key`、`api_type`（`openai` / `anthropic`）、`models`。
- 路由规则是显式的：
  - 虚拟模型 `silphium` 映射到 `gateway.default_model`；
  - 模型名可在 `models` 中精确匹配，或用 `<provider>/<model>` 前缀指定；
  - 单 provider 且未列 `models` 时可兜底；
  - **没有自动 provider / model 选择，也没有自动 fallback。**
- 其他已有能力：`GET /v1/models`、provider 管理与 Dashboard UI、静态 token 与 device_code 登录、工具输出压缩、请求指标。
- 仓库内没有 `internal/router/` 模块，也没有 `[gateway] mode = "router"` 配置。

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

### Phase 1：可选路由策略

- 保持当前显式路由为默认行为，新增自动路由必须是 opt-in。
- 为 provider / model 增加可选元数据（质量档位、成本、上下文窗口、优先级），先设计配置结构，不改变现有 `[[gateway.providers]]` 语义。
- 实现独立的 `internal/router` 评分器，用单元测试固定规则，例如「低于质量带的便宜模型不能胜出」「上下文不足的候选不能进入排序」。
- 只有在模型别名（如 `silphium` 之外的自动别名）启用时才进入评分路径。

### Phase 2：冷却与安全降级

- 记录 provider 的失败次数、最近失败时间和冷却截止时间。
- 仅在**请求尚未开始向下游写入响应**时允许重试/切换候选；SSE 流开始后不重试，避免重复内容。
- 指标中区分显式路由与自动路由、降级原因和候选得分。

### Phase 3：跨协议适配（按需）

- 当前 Gateway 按入站端点路径转发；若未来需要「OpenAI 入站 → Anthropic provider」等跨协议路由，再增加协议转换层。
- 先以测试覆盖请求/响应/SSE 差异，不把协议转换和评分路由绑在同一阶段。

### Phase 4：路由审计

- 记录每次路由决策：选中 provider/model、候选集、意图、得分明细、冷却状态、耗时。
- 复用现有指标与 Dashboard，不另起一套进程。

## 约束

- 不 import xylem，也不重新引入外部 xylem 进程作为默认依赖。
- 不破坏现有显式路由、虚拟模型 `silphium` 与 `gateway.default_model` 的语义。
- 范围控制：意图分类、基础评分和冷却先做够用版本；循环检测、账本等高级特性留后续可选。
- 与 `silphium chat` 保持兼容：chat 走 OpenAI 兼容接口，路由层不要求 chat 改动。

## 如果开始实施

先做 Phase 1 的独立评分器与配置模型，并用不接真实上游的单元测试覆盖；确认规则稳定后，再接入 Gateway 请求路径与 `/v1/models` 展示。
