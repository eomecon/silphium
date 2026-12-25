# 技术设计交叉评审（Codex）

评审对象：`docs/design/compression-lifecycle/02-technical-design.md`（v1，865 行）、`docs/design/compression-lifecycle/01-product-design.md`（PRD v4，759 行）

评审日期：2026-12-25

评审人：Codex（独立 reviewer，不参与写作）。**说明**：本轮 Codex worker 的会话在写文件工具上失败（Diff 误删占位文件、Write 未落地），以下内容由编排者从 Codex 评审会话的完整 transcript 整理而来，结论与 Codex 实际输出一致；Codex 在第一轮技术评审中实际在本机 SurrealDB 4.0.2 上执行了 0012 回填与事务语句的验证。

## 一、总体评分与结论

**7 / 10 — 需修订（2 个必改项，均为正确性级；修完可进入 M1 开发）**

设计整体扎实：数据模型、迁移 0012/0013 草案、接口签名、算法与测试基本自洽；且经 SurrealDB 4.0.2 实测，0012 回填与 `BEGIN…COMMIT` 事务语句组在该版本可用（见 §四）。扣分集中在两处正确性缺陷（版本序列、O8 legacy 兼容）与少量一致性问题。

## 二、问题列表

### 严重（必改）

#### B1（必改）：recycle（回收，+1）之后的压缩事件版本号与 `compact_version` 脱节

- **问题**：设计里 `LockVersion` 的 `$newVersion = req.ExpectedVersion + 1`（`$prev.Version + 1`），且事务里 `UPDATE session SET compact_version = $newVersion`。但回收（M3，`BumpContextVersion`）会把 `session.compact_version` **独立 +1**，而**不写新的 `conversation_summary` 行**、不改变当前锁定行的 `version`。于是：
  1. 回收后 `session.compact_version = v+1`，但仍锁定行的 `version = v`；
  2. 下一次压缩事件 `ExpectedVersion = v` → `$newVersion = v+1`，同时校验 `$expectSessionVersion == compact_version`（= v+1）通过；
  3. 结果：新锁定行 `version = v+1`，`session.compact_version` 也被写为 `v+1`——**两者数值碰巧相等，掩盖了「回收 +1 被压缩覆盖」的事实**；并且如果回收连续发生两次（`compact_version = v+2`），压缩重读时 `$newVersion = v+1` 会把 `compact_version` **回退**到 `v+1`（非单调）。
- **为什么重要**：PRD 3.3 / Q6 要求「压缩/回收/手动/stub 都 +1，版本单调」；M3 一接入就会出现版本不单调、以及「回收增量被覆盖」。
- **建议**：`LockVersion` 写 `compact_version` 时必须取 `max(prev.Version, existing compact_version) + 1`，并在事务 SQL 中 `IF existing compact_version > $newVersion THEN THROW 'version_conflict'`（或直接用 `$newCompactVersion = compact_version + 1`，与 `$newVersion` 分离但同事务写：`version` 是摘要行序号，`compact_version` 是上下文版本，两者在回收后不再相等）。设计需写明：**回收后 `compact_version` 可大于 `prev.Version`**，以及 `last_sent_version` 比较对象。

#### B2（必改）：O8「`legacy` 不写锁定字段、切回 `event` 后 `LockedSummary` 指向旧行」会破坏 legacy 摘要链连续性

- **问题**：O8 的默认是「legacy 期间写入的 `locked=false` 新摘要行不更新 locked 指针；之后切回 `event` 时 `LockedSummary` 指向旧行（`to_seq` 落后）」。Codex 判定这会破坏 `legacy` 模式既有摘要链——legacy 下 `LatestSummary` 用 `to_seq DESC, created_at DESC` 取最新行；切回 event 后读 `locked=true` 的行，得到的是更旧的 `to_seq`，中间 legacy 期间产生的摘要被跳过，模型看到的历史**倒退**。
- **为什么重要**：违背「切回 event 不丢已压缩内容」的预期；也影响 US12（legacy 模式切换）的验收。
- **建议**：二选一并写死：(a) legacy 写新摘要时仍把 `locked=false`，但**同时把旧锁定行的 `locked=false`、把新行保留（不设为 locked）不改**，切回 event 时按 `to_seq DESC` 取最新行作为 `prev` 并设为锁定（一次性迁移），或 (b) 在 `LockedSummary` 读取时若发现存在 `to_seq` 更大的非锁定行，则以最新 `to_seq` 行为准并补锁。推荐 (b)：一次条件 UPDATE 在首次 event 事件前把「最新 summary 行」补 `locked=true`（`WHERE locked=false` 的最高 `to_seq` 行）。

### 中等

#### M1：`$expectSessionVersion` 在 M1 是否启用不一致
§3.4 写「M1 的 `Prepare` 需要读一次会话版本（`SessionVersion` 或并入 `LockedSummary` 返回）」；§九 O5 的备选写「M1 传 -1 跳过，M3 再接」。两处需统一（推荐按 O5 默认：M1 启用，读 `compact_version` 一并传入）。
#### M2：`$newVersion` 与 `compact_version` 语义耦合
见 B1；`version`（摘要行序号）与 `compact_version`（上下文版本）在 M3 回收后不再一一对应，设计需在 §2.1/§3.4 明确区分这两个字段的增长规则。
#### M3：`LockVersion` 事务 SQL 中 `locked_slot` 唯一性保证
`locked_slot` + 唯一索引是否真的存在（迁移 0012 草案里是否定义了 `UNIQUE` 索引？）需要核对；事务内第二条 `SELECT ... locked = true` 计数已检查 0 行，但并发插入是否被 SurrealDB 的索引约束挡住，需要设计写明。
#### M4：stub_map 传参哨兵与 `IF $x = 'NONE'` 的空 stub_map 形态
`stub_map` 是 `array<object> FLEXIBLE`，哨兵写法「`stub_map` 无 stub 时传什么（空数组还是 'NONE'）」未说清；建议空数组 `[]` 直接传，不经过哨兵。
#### M5：`input_hash` 对 `kind=stub` 行（O10）——建议 `NONE`
`stub` 没有折叠轮次，算 `input_hash` 既无意义也易与真实摘要缓存 key 混淆（M2 的 `cache_key` 列表里 `input_hash` 是 key 的一部分），建议置 NONE 并在读取时跳过。

### 轻微

- L1：§三 签名里 `LockedSummary` 返回 `(Summary, bool, error)` 与 §3.2 接口扩展的写法需核对是否一致。
- L2：`compact.Result` 新增字段（`Event`, `Note` 等）在 §3.1 与 §4 的写法的字段名/类型大小写需一致。
- L3：Doc:「`MIGRATE EXISTING ROWS`」在 SPDX/迁移中的写法与仓库现有迁移（0005/0006）一致，已实测；保留。
- L4：§7 后备 saga 方案里 `WHERE compact_version < $new` 与 B1 的修正需同步（若采用 `max+1`，后备条件也要改）。

## 三、对 O1–O10 的意见（Codex）

| # | 默认做法 | 意见 |
|---|---|---|
| O1 | 加 `locked_at` | 同意默认（PRD 3.2.1 补一个字段即可） |
| O2 | `scheme` 统一为 `silphium-compression-key-v1` | 同意默认 |
| O3 | M1 不传 `Calls`，`files` 恒空 | 同意默认（M1 范围）；M2 前需为 `turn.Calls` 落库或改用别的 `files` 来源 |
| O4 | `middle` 为空仍写 `kind=stub`（版本 +1） | 同意默认（与 B1 的 `compact_version` 修正联动） |
| O5 | M1 启用 `$expectSessionVersion` | 同意默认（与 M1 矛盾须修，见 M1） |
| O6 | 冷却期写兜底摘要并锁定 | 同意默认（保住压缩历史段稳定） |
| O7 | `legacy` 下 `--fresh` 提示不支持并退回普通 `/compact` | 同意默认 |
| O8 | legacy 不写锁定字段 | **不同意默认 → 见 B2（必改）** |
| O9 | `kind=stub` 的 `Model` 沿用 `prev.Model` | 同意默认 |
| O10 | `kind=stub` 的 `input_hash` 仍计算 | 建议改：置 NONE（见 M5） |

## 四、与 PRD v4 一致性核对（Codex）

- 字段表、迁移 0012/0013 草案、接口签名、算法口径、US1–US15 的对应关系大体一致。
- 已核对并实测的事实（SurrealDB 4.0.2）：
  - 迁移 0012 两条 `UPDATE` 回填：最新 summary 行 `locked=true`，其余 `locked=false`；`session.compact_version=1`（有摘要的会话）/ `0`（未压缩会话）；幂等、可重放零行；满足 `TestSchemaDefinesWhatPlanRequires`（每条语句含 `IF NOT EXISTS`/`OVERWRITE` 或 `UPDATE … IS NONE`）。
  - 同 `to_seq` 多行时只有 `id` 较大者变 `locked=true`（满足「每会话恰一条 locked」）。
  - `BEGIN…COMMIT` 事务语句组可用：`LET $old = UPDATE … RETURN BEFORE` + `IF array::len($old) != $expectUnlock { THROW }` 在事务内生效；`UPDATE … WHERE version = $prev` 零行匹配返回 `[]`（不报错），所以必须用 `LET+IF` 把零行变成 THROW——设计已写此点，正确。
  - 可空字段不能传 Go `nil`（会回滚），需哨兵 `"NONE"` 并在 SQL 里转换——设计已写此点，正确。
  - `compact_version` 带 DEFAULT 且表已有行，必须 `MIGRATE EXISTING ROWS`（不带会报 `Cannot change field ... add MIGRATE EXISTING ROWS`）——设计已写，正确。
- 未发现 PRD 要求被设计遗漏的项（除 B1/B2 涉及的语义修正）。

## 五、结论

**需修订（2 个必改项 B1、B2）**；修完即可进入 M1 开发。建议同时采纳 M1–M5 与 O10 的建议。
