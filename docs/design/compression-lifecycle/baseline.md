# 压缩生命周期管理：回放基线与对比（M1）

记录日期 2026-12-25。上游：`01-product-design.md` §七（成功指标）与 `02-technical-design.md` §7.5（回放基准脚本）。
工具：`scripts/replay-compact.sh`（内部 `SILPHIUM_REPLAY_OUT=<dir> go test ./internal/transport/cli/ -run TestReplayCompact -v`）。

## 口径声明（重要）

- **未接真实模型，估算口径**：回放使用确定性的 fake summarizer（保留 transcript 中带「约定」的行、保留上一版摘要）与固定的聊天回复「收到。」，**没有调用任何 provider**，因此没有真实 token usage、计费与 provider 侧缓存命中率。`estimate_tokens` 全部用 `compact.Estimate()`（与预算同一保守代理，1 token ≈ 3 runes）计算。这些数字描述的是**应用层压缩历史段**的行为，不是账单。
- **两套稳定率读数**（PRD 与 US1 的写法在此处有一处口径冲突，如实记录，不改设计文档）：
  - `stability_rate`（PRD §七字面公式）：同一 `compact_version` 组内、相邻两个 `event=none` 请求的 `compressed_history_hash`（整段序列化 sha256）**相等**的对数 ÷ 总相邻对数。由于 `event=none` 的轮次也会追加新的逐字尾部行，整段哈希每轮都变 → 字面读数恒为 0%（legacy 与 M1 的 event 模式都一样，见 §三 C6 结果）。
  - `stability_prefix_rate`（US1 的措辞「与前一个请求对应段**字节完全相同**」）：把前一个请求的序列化压缩历史段作为字节前缀，判断当前段是否以它开头（即**已发出的字节一个都没变，只有新轮次追加在尾部**）。这个口径衡量「事件间隔内已发送内容不被重写/重切/重新 stub」，是事件式锁定承诺的直接可观测形式。
  - 两个口径在 M1 C6 阶段一并给出；PRD §七公式若坚持用整段哈希相等，需 owner 确认是否改成前缀口径（建议回写 PRD/设计，本任务未改）。
- **计费输入比** = 总 `estimate_tokens`（整条 wire 消息：摘要 system 消息 + 历史消息 + 当前用户行） ÷ 每轮全量重发历史的 `Estimate` 之和。回放无 pinned/recall 背景，所以它等于应用层历史占比，不含 system prompt、tools、网关压缩；32k 档与 delbina 口径（完整计费输入）不可直接对比，差异主要来自 pinned/recall 与网关层，本回放未计入。

## 场景

| 场景 | 轮数 | 每轮正文 | Budget | 说明 |
|---|---|---|---|---|
| `40-b800` | 40 | 240 字（CJK） | 800 | 与 PRD US1 同一夹具（`compact_test.go` 的 40 轮构造，Budget 800） |
| `40-b2000` | 40 | 240 字 | 2000 | 同夹具，较宽预算 |
| `40-tools-b800` | 40 | 240 字 + 每轮 1 条 3000 字 `tool` 结果 | 800 | 工具输出密集，观察 legacy 的 trim 窗口滑动与重摘要 |
| `32k` | 400 | 300 字 | 32000 | 32k 预算长脚本 |

## C0 基线：legacy 模式（当前渐进式实现，HEAD `b3eb46e`）

命令：`SILPHIUM_REPLAY_OUT=/tmp/silphium-replay-legacy scripts/replay-compact.sh`（`SILPHIUM_COMPACT_MODE` 尚未接入，代码只有 legacy 路径）。

| 场景 | 事件数 | 摘要模型调用 | 稳定率（整段哈希相等，字面） | 已发送字节保持率（前缀） | 变更次数（整段） | 已发送字节被改写次数（前缀破坏） | 计费输入比 |
|---|---|---|---|---|---|---|---|
| `40-b800` | 5 | 5 | 0.0%（0/29） | 100.0%（29/29） | 39 | 5 | 0.372× |
| `40-b2000` | 2 | 2 | 0.0%（0/35） | 100.0%（35/35） | 39 | 2 | 0.727× |
| `40-tools-b800` | 39 | 39 | 0.0%（0/0，无相邻配对） | 0.0%（0/0，无相邻配对） | 39 | 38 | 0.735× |
| `32k` | 1 | 1 | 0.0%（0/397） | 100.0%（397/397） | 399 | 1 | 0.824× |

观察（legacy，不预设数值的定性结论在此得到数字支撑）：

- 无工具输出时，legacy 在事件间隔内也保持已发送字节不变（摘要和窗口在预算内不变，只有新尾部追加），但**整段哈希每轮都变**（尾部追加）；按 PRD 字面公式，legacy 的稳定率是 0%。
- 工具输出密集时（`40-tools-b800`），legacy **每轮都触发**：`trimTools` 的结果不落库，保护窗口每轮滑动导致旧 tool 输出被新 stub、已发送内容被改写；39 轮触发 39 次摘要模型调用、38 次已发送字节被改写、事件间隔内无稳定配对。这正是事件式锁定要消除的抖动。
- 计费输入比随预算变宽而上升（0.372× @800 → 0.727× @2000 → 0.824× @32k）：legacy 只保留 `to_seq` 之后全部轮次，预算越大越接近全量重发；事件式应把事件后估算压到安全水位 W（默认 60% B），使 32k 档显著低于 1.0×（见 C6 结果）。

原始 JSONL 与 metrics 未入库（可由脚本复现）；C0 提交只含测试/脚本与本文档。

## C6：M1 event 模式对比

（待 C2–C4 落地后填充：同一脚本在 `SILPHIUM_COMPACT_MODE=event` 下的读数；预期已发送字节保持率 100%、摘要模型调用数 = 事件数。）

## 备注

- `32k` 档与 delbina 口径差异：本回放不含 pinned/recall（无记忆库）、无 system prompt/tools 与网关二次压缩，所以计费输入比只反映压缩历史段本身；`40-b800` 与 `40-b2000` 可直接对照 PRD US1 的 40 轮夹具。
- 回放的 `compact_version` 与 `event_version` 在 C0（legacy）恒为 0：legacy 行没有 `version`（NONE），也没有 `session.compact_version` 递增；C6 的 event 档会填实际值。
