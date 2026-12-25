# M1 代码评审（Codex）—— 压缩生命周期管理 事件式锁定

评审对象：`git diff b3eb46e..HEAD`（C0–C6，7 个提交：f8209ff c8e5d55 349d9ad 5b4a73e 6d48307 76ce12e 54792af），对照 `02-technical-design.md` v2 与 PRD v5。
评审方式：Codex 独立评审 worker 读了 6 个核心文件（event.go / context_lock.go / compact.go 相关段 / cache.go / 0012 / CLI compact.go）并留下初评发现（F1–F4）；其写文件工具未能落盘，由协调者**按 Codex 初评原文整理**，并对 F2/F3/F4 做了代码复核（复核结论标在「复核」列）。

## 评分

**7 / 10（初评）** —— 核心实现与规格一致，测试面广（54 个测试函数，含 US1–US15 映射）；发现 1 个 major（F2，需确认/小修）+ 3 个 minor（F1/F3/F4，其中 F3/F4 经复核为设计预期/可接受）。

## 结论

**可合并发布**（F2 已修，commit e692ff5；其余 F1/F3/F4 复核为非问题/可不改）。

## 发现

| id | sev | 位置(file:line) | 问题 | 建议 | 复核结论 | status |
|----|-----|-----------------|------|------|----------|--------|
| F2 | major | internal/compact/event.go:666-670（conflictPath「另一写入者已满足预算」分支） | 该分支直接 `res := base`（base 来自 `prepareEvent` 构造的 `res`，其中已设 `Before/After/History/CutSeq`，但 `Stubbed/Fallback/Truncated/Skipped/Paused/FromSeq/ToSeq/Turns` 未重置）。正常经由 `lockResult` 进入时 base 是 eventOnce 传入的初始 `base`（零值，无污染），但 **`prepareEvent` 直接调 `conflictPath`（line 302，B2 AdoptLegacyTail 冲突路径）时 base 是带值的 `res`**（Before/After/History/CutSeq 已设）。返回结果可能带着旧 `After`/`CutSeq`/`Truncated` 等字段。 | 在 `conflictPath` 开头统一 `res := Result{Watermark: watermark}`（或在两处返回前清 `After` 并按 `cur` 重算）；保留 `Conflict*` 字段。 | **复核：属实（已修，commit e692ff5）**：eventOnce 在 `res.Conflict || res.Truncated || res.Skipped` 时直接返回，不再覆盖 After/Note/Fallback/Paused；补了两条冲突路径断言 | fixed (e692ff5) |
| F1 | minor | internal/store/context_lock.go:238-240 | stub 行 `input_hash` 用 SQL 内 `IF $inputHash='NONE'`，而其它可空字段用 Go 侧 `noneIfEmpty` 哨兵；功能正确但风格不统一 | 统一用 `noneIfEmpty`（`inputHash := noneIfEmpty(newRow.InputHash); if newRow.Kind=="stub" { inputHash = "NONE" }` 已是如此，SQL 内那层 IF 可留可去） | 复核：实际 Go 侧已对 stub 置 "NONE" 哨兵，SQL 内 IF 只是双保险；不改也可 | open（可不改） |
| F3 | minor | internal/store/context_lock.go:275 | `IF $mx > $sv { THROW 'version_conflict' }` 不变量：需确认 recycle 路径保证 `$mx <= $sv` | 核对 recycle 是否只加 compact_version | 复核：B1 不变量成立——`version` 只由 LockVersion（MaxVersion+1）与 AdoptLegacyTail（MaxVersion+1）写入，且两者同时把 compact_version 设为 `SV+1`（`SV>=MaxVersion` 归纳）；回收只 `compact_version+1` 不写行所以 `$mx<=$sv` 恒成立。THROW 是防御 | 已确认非问题 |
| F4 | minor | internal/compact/event.go:131-135 | `splitAtWatermark` 在 `keepBudget < 0` 时置 0，最新轮 token 是否计入预算 | 核对 4.4「最新轮必留」与超限边界 | 复核：符合设计 4.4——最新轮无条件保留（`acc > keepBudget` 但 `Result.Note` 标「已压缩但仍高于安全水位」）；`keepBudget=0` 时仅保最新轮+其配对行（规则 2/3），符合规格；`TestSplitAtWatermarkTable`/`TestWatermarkBoundary` 有覆盖 | 已确认非问题 |
| F5 | info | 全量 | 未改 Non-goals：`git diff b3eb46e..HEAD --stat` 只涉及 internal/compact、internal/store、internal/transport/cli、cmd/silphium/main.go、schema 0012/0013、scripts/replay-compact.sh、docs 与测试；未动 internal/gateway、internal/compress、internal/core | — | 复核：属实 | 通过 |

## US1–US15 覆盖核对（测试清单核对，Codex 初评只读了部分测试，下列为协调者按 `grep "^func Test"` 与提交说明核对）

| US | 覆盖测试（文件/函数） | 状态 |
|---|---|---|
| US1 事件式锁定、字节稳定 | event_test: `TestEventLockOnceThenBytesStable` | 有 |
| US2 事件之间前缀稳定 | event_test 同上 + replay（event 100% 稳定） | 有 |
| US3 stub_map 冻结 | event_test（stub 行不截断、`stub_map` 冻结） | 有 |
| US4 `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT` on/off | event_test（US4 用例，C3 提交说明含 US4） | 有 |
| US5–US7 M2 | 本期 M1 不交付（`FromCache` 恒 false） | 不适用 |
| US8–US9b 回收联动 M3 | M1 预留（`BumpContextVersion` 签名、`session.compact_version` 字段） | 不适用（M3） |
| US10 迁移回填 + 重放 | store: `TestMigration0012BackfillAndReplay`、`TestLockVersionTransaction`、`TestLockedSummary*` | 有 |
| US11 失败阶梯/兜底锁定 | event_test：`TestEventFallbackLocksAndCoolsDown`、`TestEventLockFailureDegradesToTurnCount`、`TestEventCASConflictReadsAndSends` | 有 |
| US12 水位/legacy 回退 | `TestWatermarkBoundary`、`TestLegacyModeUnchanged`、CLI 测试 `watermarkFromEnv`/`compactModeFromEnv` | 有 |
| US13 autoPrune 排除 | M3 | 不适用（M3） |
| US14 并发 CAS 冲突 | event_test：`TestEventCASConflictReadsAndSends`（含 3 子用例：另一终端满足预算/重试成功/重试再冲突） | 有 |
| US15 观测/回放 | `replay_compact_test.go`（C0/C6）、`baseline.md` | 有 |

## 与规格偏离清单

- 无阻塞偏离。
- 实测修正（已在提交信息与设计 §十 记录）：SurrealDB 4.0.2 对象字面量嵌套 `IF` 不支持 → `kind=stub` 的 `input_hash` 由 Go 侧传 `"NONE"` 哨兵（F1 相关）。
- `O1` `locked_at` 字段已按设计默认加上（PRD 3.2.1 字段表之外的一列，非偏离）。

## 未核验项

- Codex 初评未逐行核验 CLI `compact.go` 的横幅文案与 `--fresh` 全部断言（只抽样）；`go test ./...` 全绿由协调者复核。
- 未做真实模型调用的回放（`baseline.md` 注明用 fake summarizer 口径）。
