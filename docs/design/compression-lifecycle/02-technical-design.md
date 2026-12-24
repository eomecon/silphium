# 压缩生命周期管理：技术设计（M1 事件式锁定 + 为 M2/M3 预留接口）

记录日期 2026-12-25。上游：`01-product-design.md`（PRD v4，759 行）、`00-sdlc.md`（阶段 3）。
状态：**技术设计 v2（按 Codex 技术评审 `reviews/codex-tech-review.md` 修订：B1/B2 必改 + M1–M5/O10/L1–L4；处理记录见文末「十、技术评审处理记录」）**。范围：M1 可实现的全部技术细节；M2（压缩缓存）/M3（回收联动）只定接口、表结构与迁移，不实现行为。

> 核对口径：行号以当前工作区 `eomecon/compress-lifecycle-design`（VERSION 0.4.0，HEAD `5fda54b`）为准，实现时以函数名为准。
> 本文所有「已验证」的 SurrealQL 片段均在本机 `surreal 4.0.2`（memory 模式）与 `surrealdb.go/v2 v2.0.1` 上实测过（v1 的验证见 §4.5；v2 新增的 B1 版本分离与 B2 legacy 补锁事务同样已实测）。

---

## 一、范围

### 1.1 本次技术设计覆盖什么

| 范围 | 内容 | 落地里程碑 |
|---|---|---|
| M1 事件式锁定（完整实现） | 迁移 `0012_context_lock.surql`（含回填）；`internal/compact` 的 `Mode`/`WatermarkPercent`、`Prepare` 事件式分支、`splitAtWatermark`、`stub_map` 冻结、`kind=stub` 锁定、失败阶梯事件式、CAS 冲突处理；`internal/store` 的 `LockedSummary` / `LockVersion` / 版本读取；`internal/transport/cli/compact.go` 事件行/横幅/`/history`/`/compact --fresh`；`cmd/silphium/main.go` 环境变量解析与装配；回放基准脚本与 `baseline.md` | M1 |
| M2 压缩缓存（只预留） | 迁移 `0013_compression_cache.surql`（最终字段与索引）；`compression_cache` 的 key 字节规格（`CacheKey` 纯函数）、表字段、store 方法签名、`compact.Store` 扩展方法签名；`Result.FromCache`、`conversation_summary.cache_key/input_hash/prompt_version` 字段与写入时机 | M2 开工即用；M1 写入这些列为 NONE 或只写 `input_hash/prompt_version` |
| M3 回收联动（只预留） | `session.compact_version*` / `last_sent_version` 字段（0012 已含）；`BumpContextVersion` / `SetLastSentVersion` 签名；`PruneResult.VersionBefore/VersionAfter` 字段；`LockVersion` 检查 `compact_version` 与回收并发 | M3 |

### 1.2 不在范围

- 不改 `internal/compress/`（网关层二次压缩）、不改 `core.wireMessages` 顺序（PRD Q4/Q5）。
- 不改 `turn` / `session` 既有字段类型，不给 `turn` 加工具调用列。
- M1 不读取、不写入 `compression_cache`（表可随 0013 提前建好，M1 代码不碰）。
- M1 不做恢复检测提示（`--resume` 只显示锁定版本横幅；版本变更提示属 M3）。

### 1.3 阅读既有代码后的三个事实（影响设计）

1. `Compactor.Store` 接口（`internal/compact/compact.go:107`）只有 `LatestSummary` / `AppendSummary`。`Prepare` 读摘要失败时按未压缩继续（`compact.go:310-317`）。事件式下读取锁定版本失败同理：按未锁定继续，不发事件写库（只读失败不能导致写坏）。
2. 现有 `store.Summary`（`internal/store/summary.go:16`）与 `compact.Summary`（`compact.go:94`）是两份镜像；`cli.SummaryStore`（`internal/transport/cli/compact.go:205-252`）做映射。新字段必须两边同步加，否则映射丢字段。
3. `TestSchemaDefinesWhatPlanRequires`（`internal/store/store_test.go:45-103`）强制每个迁移文件里的每条语句要么含 `IF NOT EXISTS`/`OVERWRITE`，要么是 `UPDATE … IS NONE`。`SplitStatements`（`internal/store/schema.go:209`）按 `;` 切分且 `make schema` 逐行喂给 surf CLI，所以**迁移里每条语句必须是单行**（注释与语句不能混在续行）。

---

## 二、数据模型

### 2.1 `conversation_summary` 新字段（迁移 0012）

现有定义在 `schema/0005_memory_pinned.surql:21-31`（`session`、`from_seq`、`to_seq`、`content`、`turns`、`focus`、`model`、`supersedes`、`created_at` + 索引 `conversation_summary_session`）。0012 只加字段和索引，不改既有字段类型。

| 字段 | 类型 | 说明 |
|---|---|---|
| `version` | `option<int>` | **摘要行序号**（只标识 `conversation_summary` 行，与 `session.compact_version` 是两套数，见 §3.4/B1）：回填旧行=1；新行=本会话已有行 `version` 的最大值 + 1（`array::max(版本非 NONE 的行) + 1`，无则为 1）。legacy 模式写的行 `version` 保持 NONE |
| `locked` | `option<bool>` | **不加 DEFAULT**：未回填旧行是 NONE，回填守卫 `locked IS NONE` 靠它。新代码写入的任何行显式给 `bool` |
| `locked_at` | `option<datetime>` | PRD 3.2.1 字段草案之外的补充（见 §9 待确认 O1）：锁定时刻，供横幅「N 轮前锁定」与排查用；与 `created_at` 冗余但语义独立 |
| `locked_slot` | `option<string>` | **技术设计新增，唯一索引载体**（§2.1 索引）：`locked=true` 时值=`<string>session`（如 `"session:abc"`），解锁时置 `NONE`。SurrealDB 唯一索引忽略 `NONE`，因此「每会话至多一条 locked」由数据库强制，而非应用约定 |
| `kind` | `option<string>` | `ASSERT $value IS NONE OR $value INSIDE ['summary','stub','legacy']`；新行必填（M1 写 `summary`/`stub`/`legacy`，M2 的缓存命中仍写 `summary`） |
| `stub_map` | `option<array<object>>` **FLEXIBLE** | `[{seq:int, text:string}, ...]`，seq 升序、唯一。**必须加 `FLEXIBLE`**：实测 SCHEMAFULL 下普通 `array<object>` 会拒绝带嵌套键的字面量（报 `Found field stub_map[0].seq`）。空则写 `NONE`（不写 `[]`） |
| `input_hash` | `option<string>` | `kind='summary'` 行：被折叠轮次规范化文本（含 files 段）的 sha256（§4.6）；**`kind='stub'` 行置 NONE**（无被折叠轮次，且避免与真实摘要缓存 key 混淆，M5/O10）；`kind='legacy'` 行 NONE |
| `cache_key` | `option<string>` | M2 命中/写入时填；M1 恒 NONE；`kind='stub'` 行恒 NONE（stub 不入缓存，M5） |
| `prompt_version` | `option<string>` | 写摘要时的 `PromptVersion` 常量；`kind=stub` 时也写（沿用上一版 content 时的 prompt 版本），M1 即写入 |
| `watermark_pct` | `option<int>` | 本次事件的安全水位百分比；`kind=legacy` 回填行恒 NONE |
| `files_hash` | `option<string>` | PRD 标「可选」：M1 不写（恒 NONE）；M2 需要时写 `sha256(files 列表规范化)`。字段先建，避免 M2 再迁移 |

索引：

- `DEFINE INDEX IF NOT EXISTS conversation_summary_locked_slot ON conversation_summary FIELDS locked_slot UNIQUE;` —— 强制每会话至多一条 locked（实测：两行同 slot 第二条被拒：`Database index … already contains 'session:a'`；`NONE` 行互不冲突）。
- 既有 `conversation_summary_session`（`FIELDS session, to_seq`）保留；锁定读取按 `session + locked=true` 过滤后走该索引前缀，数据量级（单用户、每会话几十行）不需要新索引。业务层的 `IF array::len($old) != $expectUnlock`（§4.5）仍保留，给出明确的冲突错误而不是索引报错。

### 2.2 `session` 新字段（迁移 0012）

现有定义 `schema/0001_init.surql:24-28`（`title`、`created_at`、`archived`，加 `0008`/`0009` 的 `last_active_at`、`archived_at`、`archived_summary`）。

| 字段 | 类型 | 说明 |
|---|---|---|
| `compact_version` | `int DEFAULT 0` | **上下文版本**（模型看到的历史版本；`last_sent_version` 与恢复检测比较的就是它，**不是** `conversation_summary.version`）。**带 DEFAULT 且表里已有行，必须 `MIGRATE EXISTING ROWS`**（实测不带会报 `Cannot change field compact_version … add MIGRATE EXISTING ROWS`）。增长规则：压缩事件/手动/stub → 取**当前 `compact_version` (记为 SV) + 1**（不是「新摘要行的 `version`」）；回收 → SV + 1；回填置 1（有摘要）或 0（未压缩）。不变量：有摘要的会话 `compact_version >= 锁定行.version`，回收后严格大于（B1） |
| `compact_version_at` | `option<datetime>` | 最近一次变更时刻；回填写 NONE（PRD 3.4 步骤 2 `compact_version_at = NULL/NONE`） |
| `compact_version_reason` | `option<string>` | `'compress' \| 'stub' \| 'manual' \| 'recycle' \| 'legacy'`；不加 ASSERT（`option` 兼容旧值与未来值；写入侧用常量） |
| `last_sent_version` | `option<int>` | M3 使用；M1 只建字段（恒 NONE，恢复检测不启用）。**比较对象是 `compact_version`**（上下文版本；PRD 3.3.2 规则表 `V`/`L` 中的 V = `session.compact_version`，L = `last_sent_version`）。M3 写入值取 `Result.Version`（= 本轮 `Prepare` 后的 `compact_version`，§3.1） |

### 2.3 `compression_cache`（迁移 0013，M2 使用，最终字段）

PRD 3.2.1 表格逐项落实；实测约束：`key` 唯一索引名 `compression_cache_key`；`kind` ASSERT `INSIDE ['summary']`。

```
DEFINE TABLE IF NOT EXISTS compression_cache SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key            ON compression_cache TYPE string;        -- sha256 hex
DEFINE FIELD IF NOT EXISTS scheme         ON compression_cache TYPE string;        -- 当前 "silphium-compression-key-v1"
DEFINE FIELD IF NOT EXISTS kind           ON compression_cache TYPE string ASSERT $value INSIDE ['summary'];
DEFINE FIELD IF NOT EXISTS content        ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS model          ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS prompt_version ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS limit_runes    ON compression_cache TYPE int;
DEFINE FIELD IF NOT EXISTS focus          ON compression_cache TYPE option<string>; -- 无则 NONE
DEFINE FIELD IF NOT EXISTS prev_hash      ON compression_cache TYPE option<string>; -- 无上一版 NONE
DEFINE FIELD IF NOT EXISTS input_hash     ON compression_cache TYPE string;         -- 规范化 turns+files 段 sha256
DEFINE FIELD IF NOT EXISTS files_count    ON compression_cache TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS tokens_after   ON compression_cache TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS hits           ON compression_cache TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS last_hit_at    ON compression_cache TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS created_at     ON compression_cache TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS compression_cache_key      ON compression_cache FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS compression_cache_last_hit ON compression_cache FIELDS last_hit_at;
```

说明：PRD 表里 `scheme` 写「当前 "v1"」，3.2.2 规定 `scheme` 字段值 `"silphium-compression-key-v1"`；本设计以 **`scheme = "silphium-compression-key-v1"`** 为准（字段值与 key 成分一致，避免两套版本号），见 §9 O2。不设 `session` 字段（内容寻址）；无 `stub_map`。

### 2.4 迁移 `schema/0012_context_lock.surql` 最终草案

写法对齐 `0005`/`0008`/`0009`/`0011`：文件头注释 + 单行语句；回填 `UPDATE` 都带 `IS NONE` 守卫（满足 `store_test.go:73` 的幂等检查）。**已在 SurrealDB 4.0.2 上按「旧 schema + 3 行/2 行/同 `to_seq` 同 `created_at` 数据」逐字实测本草案：首次应用结果正确、再次应用 3 条 UPDATE 均返回 `[]`（零行）**。

```surql
-- M1: event-driven context lock — locked version fields, unique lock slot, context version
--
-- 三条 4.0 规则（同 0005/0011）：
--   1. 给已有行的 SCHEMAFULL 表加非 option 字段必须 MIGRATE EXISTING ROWS。
--   2. locked 不加 DEFAULT：未回填行是 NONE，回填的 WHERE locked IS NONE 只选中它们。
--   3. 回填全体带 IS NONE 守卫，重放零行（0 行受影响）。
-- One statement per line: the surf CLI applies stdin line by line.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS version      ON conversation_summary TYPE option<int>;
DEFINE FIELD IF NOT EXISTS locked       ON conversation_summary TYPE option<bool>;
DEFINE FIELD IF NOT EXISTS locked_at    ON conversation_summary TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS locked_slot  ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS kind         ON conversation_summary TYPE option<string> ASSERT $value IS NONE OR $value INSIDE ['summary', 'stub', 'legacy'];
DEFINE FIELD IF NOT EXISTS stub_map     ON conversation_summary TYPE option<array<object>> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS input_hash   ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS cache_key    ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS prompt_version ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS watermark_pct ON conversation_summary TYPE option<int>;
DEFINE FIELD IF NOT EXISTS files_hash   ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS compact_version ON session TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS session_compact_version_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS compact_version_at ON session TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS compact_version_reason ON session TYPE option<string>;
DEFINE FIELD IF NOT EXISTS last_sent_version ON session TYPE option<int>;
UPDATE conversation_summary SET version = 1, locked = true, kind = 'legacy', locked_at = NONE, locked_slot = <string>session WHERE locked IS NONE AND [session, to_seq, created_at, id] = array::first((SELECT VALUE [session, to_seq, created_at, id] FROM conversation_summary WHERE locked IS NONE AND session = $parent.session ORDER BY to_seq DESC, created_at DESC, id DESC LIMIT 1));
UPDATE conversation_summary SET version = 1, locked = false, kind = 'legacy' WHERE locked IS NONE;
UPDATE session SET compact_version = 1, compact_version_reason = 'legacy', compact_version_at = NONE WHERE (compact_version = 0 OR compact_version IS NONE) AND array::len((SELECT VALUE id FROM conversation_summary WHERE session = $parent.id AND locked = true)) > 0;
DEFINE INDEX IF NOT EXISTS conversation_summary_locked_slot ON conversation_summary FIELDS locked_slot UNIQUE;
```

要点与实测记录：

1. **最新行选取**：`[session, to_seq, created_at, id] = array::first((SELECT VALUE [...] … ORDER BY to_seq DESC, created_at DESC, id DESC LIMIT 1))`。实测 `$parent.session` 在 `UPDATE` 的 `WHERE` 相关子查询里正确绑定到当前行（`Select` 不带 `UPDATE` 时 `id = (SELECT VALUE id …)` 不匹配，必须用 `IN` 或数组等值——这里用数组等值，实测 `UPDATE` 命中恰好每会话最新一行）。`id DESC` 作最终 tie-break：SurrealDB 里 `record id` 可排序，实测同 `to_seq=20` 两行取 `created_at` 较新者，同 `to_seq` 同 `created_at` 取 `id` 较大者。子查询里的 `WHERE locked IS NONE AND session = $parent.session` 仅用于稳定排序到「尚未回填」的最新行；因为所有行都尚未回填，等价于全会话最新行。
2. **两条 UPDATE 的顺序**：先选 locked=true 的最新行（此时所有行 `locked IS NONE`），再对剩余 `locked IS NONE` 行置 `locked=false`；第二步不会碰到已被第一步置为 `locked=true` 的行，重放时两行都不匹配。
3. **`locked_slot = <string>session`**：实测 `session` 是 `record<session>`，`<string>session` 得到 `"session:abc"`；同 UPDATE 里给 `locked_slot` 赋值与置 `locked=true` 同时完成，唯一索引定义放在回填之后，避免回填中途报索引冲突。重放时 `WHERE locked IS NONE` 零行。
4. **同 `to_seq` 多行**：实测 `s4`/`s5`（`session:b` 两行 `to_seq=5` 同 `created_at`）只有 `id` 较大者 `s5` 变 `locked=true`，另一行 `locked=false`——满足「每会话恰一条 locked」。
5. **未压缩会话**：无 summary 行，第三条 UPDATE 因 `array::len(...)=0` 不命中，`compact_version` 保持 0（实测 `session:c` 为 0）。
6. **重放零行**：第二次应用时 3 条 UPDATE 分别返回 `[]`（summary latest / summary rest / session），见 §7.2 `TestMigration0012BackfillAndReplay` 断言。
7. **`locked_slot` 唯一索引即并发约束（M3）**：`DEFINE INDEX IF NOT EXISTS conversation_summary_locked_slot ON conversation_summary FIELDS locked_slot UNIQUE` 是本迁移的最后一条语句（回填完成后建立）。数据库层强制「每会话至多一行 `locked_slot = <session>`」，任何绕过应用判断的并发插入（两终端同时 `LockVersion`）第二条会被索引拒绝并使整个事务回滚（实测同 slot 第二行报 `Database index conversation_summary_locked_slot already contains 'session:a'`）。`LockVersion` 事务内仍有 `IF array::len((SELECT … locked = true)) != 0 { THROW 'lock_conflict' }` 作为清晰的业务错误；索引是并发下的最终兜底，二者不冲突（M3 评审项）。

### 2.5 迁移 `schema/0013_compression_cache.surql` 最终草案（M2 引入；M1 可先合入，代码不读）

```surql
-- M2: compression cache — content-addressed reuse of folded summaries
--
-- key is the sha256 hex of the canonical byte string (internal/compact/cache.go).
-- Entries are append-only in value; hits/last_hit_at are the only fields updated.
-- One statement per line: the surf CLI applies stdin line by line.

USE NS silphium DB main;

DEFINE TABLE IF NOT EXISTS compression_cache SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key            ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS scheme         ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS kind           ON compression_cache TYPE string ASSERT $value INSIDE ['summary'];
DEFINE FIELD IF NOT EXISTS content        ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS model          ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS prompt_version ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS limit_runes    ON compression_cache TYPE int;
DEFINE FIELD IF NOT EXISTS focus          ON compression_cache TYPE option<string>;
DEFINE FIELD IF NOT EXISTS prev_hash      ON compression_cache TYPE option<string>;
DEFINE FIELD IF NOT EXISTS input_hash     ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS files_count    ON compression_cache TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS tokens_after   ON compression_cache TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS hits           ON compression_cache TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS last_hit_at    ON compression_cache TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS created_at     ON compression_cache TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS compression_cache_key ON compression_cache FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS compression_cache_last_hit ON compression_cache FIELDS last_hit_at;
```

实测：`key` 重复 `CREATE` 被唯一索引拒（`already contains 'abc'`）；`kind='stub'` 被 ASSERT 拒；`UPDATE … SET hits += 1, last_hit_at = time::now() WHERE key = 'abc'` 可用。`0013` 全为 `IF NOT EXISTS`，天然幂等；重放零行断言（无 UPDATE）在测试里用行数不变断言即可。

### 2.6 `store` 侧结构体与 `requiredTables/requiredFields`

- `internal/store/summary.go` 的 `Summary`（`:16`）+ `summaryRow`（`:30`）加：`Version int`、`Locked bool`、`LockedAt *time.Time`、`LockedSlot string`、`Kind string`、`StubMap []Stub`（`type Stub struct{ Seq int `json:"seq"`; Text string `json:"text"` }`）、`InputHash string`、`CacheKey string`、`PromptVersion string`、`WatermarkPct int`、`FilesHash string`。解码：`option<…>` 用指针或零值；`kind/version/locked` 为 NONE 时零值，`locked` 用 `*bool` 判 NONE→false。
- `Session`（`internal/store/store.go:62`）与 `sessionRow`（`:723`）加 `CompactVersion int`、`CompactVersionAt *time.Time`、`CompactVersionReason string`、`LastSentVersion *int`；所有 `SELECT … FROM session`（`:185`、`:216`、`:282`、`:306`、`:369` 五处）的列清单加 `compact_version, compact_version_at, compact_version_reason, last_sent_version`，`session()` 映射补齐。缺列在 SCHEMAFULL 下不会报错（NONE 解码为零值），但 `--resume`/`Session()` 需要携带这些字段供横幅/M3 使用。
- `internal/store/schema.go`：`requiredFields`（`:36`）补
  - `"conversation_summary": {"version", "locked", "locked_slot", "kind", "stub_map", "input_hash", "cache_key", "prompt_version", "watermark_pct"}`
  - `"session": {"last_active_at", "archived_at", "archived_summary", "compact_version", "compact_version_at", "compact_version_reason", "last_sent_version"}`
  - `requiredIndexes`（`:23`）补 `"conversation_summary": {"conversation_summary_locked_slot"}`；`requiredTables`（`:14`）在 M1 不必加 `compression_cache`（M2 加；或 M1 直接加，前提是 0013 同时合入）。`gapMigrations`（`cmd/silphium/update.go:599`）按文本片段识别，`DEFINE FIELD IF NOT EXISTS <name> ON <table>` 与 `DEFINE INDEX IF NOT EXISTS <name> ON <table>` 的写法已能被它识别，无需改它。
- `internal/compact/prompt.go` 顶部（`summarySections` 前）新增 `const PromptVersion = "summary-v1"`；改八段 prompt/summaryRules 时手动递增。

---

## 三、接口与签名

### 3.1 `internal/compact`：类型与配置

```go
// compact.go 常量区（:36）
const (
    DefaultWatermarkPercent = 60
    MinWatermarkPercent     = 10
    MaxWatermarkPercent     = 95
    ModeEvent  = "event"
    ModeLegacy = "legacy"
)
```

`Compactor`（`:146`）新增字段：

```go
    // WatermarkPercent is the safe watermark after an event, percent of Budget.
    // Zero means DefaultWatermarkPercent. Ignored in legacy mode.
    WatermarkPercent int
    // Mode is ModeEvent (default, "" treated as event) or ModeLegacy.
    Mode string
```

方法：

```go
// Mode resolves the compaction mode ("" -> event).
func (c *Compactor) mode() string
// watermarkPercent resolves watermark: 0 -> 60; else the value.
func (c *Compactor) watermarkPercent() int
// budget, maxSummaryRunes, toolStubRunes, toolKeepTurns, fallbackTurns: 不变
// watermark returns W = floor(budget * pct / 100).
func (c *Compactor) watermark() int { return c.budget() * c.watermarkPercent() / 100 }
```

`Result`（`:183`）新增输出只读字段（PRD 4.1）：`Version int`、`Locked bool`、`Watermark int`、`FromCache bool`、`Kind string`、`Stubbed int`；另加 `LockedRowVersion int`、`Conflict bool`、`ConflictFrom int`、`ConflictTo int`（均只读输出）。语义：

- `Version`：**本轮上下文版本 = 本轮生效的 `session.compact_version`**（不是锁定行的 `version`；二者在回收后不同，见 §3.4/B1）。`event` 模式：`Prepare` 读到的 `compact_version`（读不到/未锁定时 0；事件成功写入后为事务写入的新 `compact_version`）；`legacy` 恒 0。`last_sent_version` 将来记的就是它。
- `Locked`：本轮结果对应一个 locked 版本（`event` 模式下 `Prepare` 结束时存在生效锁定版本即 true；`legacy` 恒 false）。
- `LockedRowVersion int`：本轮生效锁定行的 `version`（仅展示/排查用；与 `Version` 在回收后不相等）；`Conflict bool`、`ConflictFrom, ConflictTo int`（§4.5 冲突提示用）。
- `Watermark`：`watermarkPercent()`（`legacy` 也填，供展示，行为不读）；`Kind`：生效版本 kind（`summary`/`stub`/`legacy`/空）；`Stubbed`：本次事件冻结进 `stub_map` 的条数；`FromCache`：M1 恒 false，M2 用。
- `Skipped`：`event` 模式下预算内直接发送时 true；`Truncated`：锁定写入失败降级按轮数截断时 true（沿用）；`History`：本轮要发送的逐字历史（`event` 下 = `to_seq` 之后的可回放轮次原文；`legacy` 不变）。

`Summary`（`compact.go:94`）新增镜像字段：

```go
    Version       int
    Locked        bool
    LockedAt      time.Time
    Kind          string      // summary | stub | legacy | ""
    StubMap       []Stub
    InputHash     string
    CacheKey      string
    PromptVersion string
    WatermarkPct  int
    FilesHash     string
```

```go
type Stub struct {
    Seq  int    `json:"seq"`
    Text string `json:"text"`
}
```

### 3.2 `compact.Store` 接口扩展

```go
type Store interface {
    // 现有（legacy 仍用 LatestSummary）
    LatestSummary(ctx context.Context, sessionID string) (Summary, bool, error)
    AppendSummary(ctx context.Context, sessionID string, s Summary) (Summary, error)

    // 新：锁定版本读取（event 模式用）；无 locked 行返回 found=false。
    // B2：以「本会话 to_seq 最大」的行为准——若存在 legacy 期间写入的
    // locked=false 且 version IS NONE 的尾行 to_seq 更大，返回尾行（Summary.LegacyTailPending=true），
    // 调用方预算内直接用它 emit、越界事件前先 AdoptLegacyTail 补锁。
    LockedSummary(ctx context.Context, sessionID string) (Summary, bool, error)

    // 新：写一条锁定版本并推进 session.compact_version（同一事务/语句组，§4.5）。
    // 新行 version = 本会话已有行 version 最大值 + 1（MaxVersion+1）；
    // session.compact_version = 读取时的 session.compact_version + 1（不是新行 version）。
    // CAS 失败返回 ErrLockConflict；compact_version 已被回收等推进（与 ExpectSessionVersion 不符）
    // 返回 ErrRecycleConflict。
    LockVersion(ctx context.Context, sessionID string, req LockRequest) (LockResult, error)

    // 新（B2）：legacy→event 补锁。若存在 legacy 尾行（locked=false 且 version IS NONE）
    // 且 to_seq 最大者大于当前 locked 行（或无 locked 行），在事务里把它补成 locked=true
    // （version = MaxVersion+1，locked_slot = session，kind='legacy' 保留），旧 locked 行解锁，
    // session.compact_version += 1（reason='legacy'）。ExpectLockedVersion/ExpectSessionVersion 做 CAS。
    // 返回 adopted=false 时不写库。
    AdoptLegacyTail(ctx context.Context, sessionID string, expectLockedVersion, expectSessionVersion int) (LockResult, bool, error)
}

// LockResult is what LockVersion/AdoptLegacyTail return: the row written and
// the session context version after the write.
type LockResult struct {
    Row            Summary
    CompactVersion int // session.compact_version after the write (SV+1)
}

type LockRequest struct {
    ExpectedVersion      int     // 读取时的锁定行 version（LockedSummary 返回的 Version；无锁定=0）
    ExpectUnlock         int     // 预期被解锁的旧行数：prev 存在=1，否则 0
    ExpectSessionVersion int     // M1 起即启用（M1 评审项）：读取时的 session.compact_version（无则 0）；与库内不一致(被回收+1)则 ErrRecycleConflict
    New                  Summary // 新行字段（Version 由 store 算 MaxVersion+1，调用方不填；FromSeq/ToSeq/Content/Turns/Focus/Model/Kind/StubMap/InputHash/CacheKey/PromptVersion/WatermarkPct/FilesHash/Supersedes）
    Reason               string  // session.compact_version_reason：compress | stub | manual
}

var (
    ErrLockConflict    = errors.New("compact: lock conflict")
    ErrRecycleConflict = errors.New("compact: recycle conflict")
)
```

`compact.Store` 接口相应扩展这三个方法（`compact` 包内的 `LockRequest`/`LockResult` 为镜像类型，字段名一致：`ExpectedVersion`/`ExpectUnlock`/`ExpectSessionVersion`）。`LockedSummary` 返回 `(Summary, bool, error)`、`LockVersion` 返回 `(LockResult, error)`、`AdoptLegacyTail` 返回 `(LockResult, bool, error)`；`cli.SummaryStore` 适配器逐字段映射（L1：§3.1/§3.2/§3.4 三处签名一致，统一为上面这一组）。

`compact` 包内还要：

```go
// splitAtWatermark chooses the cut by the safe watermark. keepBudget is the
// token share the kept tail may take (W - summary estimate). Implements the
// hard constraints in §4.4.
func splitAtWatermark(candidate []Turn, keepBudget int) (middle, keep []Turn)

// freezeStubs is the deterministic, event-time tool stub pass. It generalises
// trimTools: returns the stubbed copy and the normalized stub map (seq asc, unique).
func (c *Compactor) freezeStubs(candidate []Turn) ([]Turn, []Stub, int)

// stubText is the single pure formatter of a stub line.
func stubText(originalRunes int) string
```

`trimTools`（`:613`）保留给 `legacy` 路径（原样不动）；`freezeStubs` 复用它同一判定条件（`role=="tool"`、`rune>ToolStubRunes`、不在候选段最新 `ToolKeepTurns` 轮内），但产出是 `stub_map` 而不是只改字符串。`split`（`:643`）保留给 `legacy`；`event` 路径用 `splitAtWatermark`。`Prepare`、`fold`、`store` 内部按 `c.mode()` 分流：`legacy` 走原代码路径（可把现有 `Prepare` 函数体原样改名为 `prepareLegacy`，`Prepare` 变成三行分发——最小回归风险）。

### 3.3 `Compactor.Prepare` 事件式流程（签名不变）

签名保持 `Prepare(ctx, sessionID string, turns []Turn, force bool, focus string) (Result, error)`。`force=true` 现在只由 `/compact` 触发；`--fresh` 通过新方法：

```go
// PrepareFresh is /compact --fresh: recompact from seq 1 with no Previous.
func (c *Compactor) PrepareFresh(ctx context.Context, sessionID string, turns []Turn, focus string, noCache bool) (Result, error)
```

`PrepareFresh` 委托 `Prepare` 内部的 `prepareEvent(..., fresh=true)`；`force=true` 走 `prepareEvent(..., fresh=false)`。`noCache` 仅 M2 生效（M1 忽略）。

`Prepare` 伪代码（event）：

```
focus = strings.TrimSpace(focus)
if mode == legacy { return c.prepareLegacy(...) }
return c.prepareEvent(ctx, sessionID, turns, force, focus, fresh=false)
```

`prepareEvent`：

1. **读锁定版本**（B2）：`prev, hasPrev, err := Store.LockedSummary(sessionID)`（`Store==nil` 或 `sessionID==""` 视为无锁定）。读失败：logf 并按未锁定继续（`hasPrev=false`），**不写库**——读不到现状时不做任何变更，直接返回 `History=turns`、`Version=0`。
   - **B2 legacy 尾部补锁**：`LockedSummary`（§3.4）以「`to_seq` 最大」行为准：若存在 legacy 尾行（`locked=false` 且 `version IS NONE`，legacy 模式写入）且其 `to_seq` 大于当前 locked 行（或无 locked 行），`LockedSummary` 返回该尾行并置 `Summary.LegacyTailPending=true`（`hasPrev=true`）。**预算内（步骤 5 返回）不写库、不补锁**，直接用该尾行 `emit`（历史不倒退）。**越界事件 / `/compact`**：在步骤 6 发事件前，若 `prev.LegacyTailPending`，先调一次 `Store.AdoptLegacyTail(sessionID, expectLockedVersion=当前 locked 行 version 或 0, expectSessionVersion=sv)`（事务，§3.4）：把尾行补成 `locked=true`（`version = MaxVersion+1`，`kind='legacy'` 保留，`locked_slot = session`），旧 locked 行解锁，`session.compact_version += 1`、`reason='legacy'`；成功则 `prev = result.Row`、`sv = result.CompactVersion`，重新 `candidate = after(turns, prev.ToSeq)`、重算 `before` 后进入事件；`adopted=false`（另一终端已补）则重读 `LockedSummary` 一次。若 `AdoptLegacyTail` 冲突（`ErrLockConflict`/`ErrRecycleConflict`）：走 §4.5 冲突路径（重读当前锁定行、≤B 直接发送、否则至多一次重试），不弹「另一终端已完成压缩」以外的用户可见行。补锁成功不单独打印事件行（随后的事件行打印新版本的 `v<N>`）。
   - 说明：补锁后 `prev.Version` 可能比旧 locked 行大（`MaxVersion+1`）；`before` 用补锁行的 `ToSeq/Content/StubMap`（无 stub）。
2. **候选段**：`candidate := turns`，`hasPrev` 时 `candidate = after(turns, prev.ToSeq)`。`to_seq` 之后的世界用原文（`stub_map` 不影响 `to_seq` 之后的行；`to_seq` 之前的行不再出现在 `turns` 传参里，调用方传的是全部可回放轮次，`Prepare` 只回传 `History` = 要发的逐字尾部；摘要/stub 由 `Summary.StubMap`/`Summary.Content` 承载）。
3. **估算**：`before := estimate(prev.Content, candidate)`，其中 `candidate` 先按 §4.1 `emit(prev, turns)` 的 history 行计算（`StubMap` 命中的行用 stub 文本估）。`res := Result{Summary: prev, HasSummary: hasPrev, Version: sv, LockedRowVersion: prev.Version, Kind: prev.Kind, Locked: hasPrev, Watermark: c.watermarkPercent(), History: emitHistory(prev, turns), Before: before, After: before, CutSeq: firstSeq(candidate)}`，其中 `sv` = 读到的 `session.compact_version`（`Store.SessionVersion`，读失败或无则 0；**不是** `prev.Version`，B1）。
4. **无候选**（`len(candidate)==0`）：`Skipped=true`，`Note="会话还没有可压缩的内容"`，返回。
5. **预算内且非 force**：`before <= budget()` → `Skipped=true`，logf，返回（`History` 按 `emit`，不调 `AdoptLegacyTail`，不写库）。**不做 trimTools、不 split、不折叠**。
6. **发事件**：`eventOnce(ctx, sessionID, prev, hasPrev, sv, candidate, focus, fresh, conflictRetries)`（§4.2/§4.3/§4.5），`LockRequest{ExpectedVersion: prev.Version, ExpectUnlock: boolToInt(hasPrev), ExpectSessionVersion: sv, ...}`；返回 `res`（`Version` = 新 `compact_version` 或冲突后读到的 `compact_version`）。

### 3.4 `internal/store` 新方法签名与行为

```go
// summary.go 或新文件 context_lock.go（建议新文件，保持 summary.go 只读原有逻辑）

// LockedSummary returns the locked version of a session.
// B2: 以「to_seq 最大」行为准。若存在 legacy 尾行（locked=false 且 version IS NONE）
// 且其 to_seq 大于当前 locked 行（或无 locked 行），返回该尾行并把
// Summary.LegacyTailPending 置 true（hasPrev=true）；预算内以它直接 emit（不写库），
// 越界事件前先 AdoptLegacyTail。无 locked 且无尾行 → found=false。
func (s *Store) LockedSummary(ctx context.Context, sessionID string) (Summary, bool, error)

// LegacyTail returns the newest legacy tail row (locked=false, version IS NONE) whose
// to_seq is greater than the current locked row's to_seq (or any legacy tail row if no
// locked row exists). found=false when there is nothing to adopt.
func (s *Store) LegacyTail(ctx context.Context, sessionID string) (Summary, bool, error)

// AdoptLegacyTail atomically promotes the newest legacy tail row to locked
// (version = MaxVersion+1, locked_slot = session, kind stays 'legacy'), unlocks the old
// locked row, and bumps session.compact_version by 1 (reason 'legacy').
// expectLockedVersion = 读到的当前 locked 行 version（无锁定 0）；expectSessionVersion = 读到的 compact_version。
// adopted=false（不写库）当 LegacyTail 已无行；CAS 不符返回 ErrLockConflict/ErrRecycleConflict。
func (s *Store) AdoptLegacyTail(ctx context.Context, sessionID string, expectLockedVersion, expectSessionVersion int) (LockResult, bool, error)

// LockVersion atomically: unlock the old locked row, insert the new locked
// row, update session.compact_version. Returns ErrLockConflict / ErrRecycleConflict.
func (s *Store) LockVersion(ctx context.Context, sessionID string, req LockRequest) (LockResult, error)

// SessionVersion returns compact_version/reason/at/last_sent_version for a session.
func (s *Store) SessionVersion(ctx context.Context, sessionID string) (SessionVersion, error)

// M3 使用，M1 只定义并加测试骨架：
func (s *Store) BumpContextVersion(ctx context.Context, sessionID, reason string, expect int) (int, error) // 条件幂等（recycle）
func (s *Store) SetLastSentVersion(ctx context.Context, sessionID string, version int) error
```

`LockRequest` 定义在 `store` 包（与 `compact.LockRequest` 镜像；`cli.SummaryStore` 做映射，与现有 `Summary` 映射同处）。

`LockedSummary` SQL（**B2：以 to_seq 最大的行为准**）：

```sql
-- 先看当前 locked 行
SELECT id, session, from_seq, to_seq, content, turns, focus, model, supersedes, created_at,
       version, locked, locked_at, kind, stub_map, input_hash, cache_key, prompt_version, watermark_pct, files_hash
FROM conversation_summary
WHERE session = type::record($sid) AND locked = true
ORDER BY to_seq DESC, version DESC LIMIT 1;

-- LegacyTail：legacy 尾行（locked=false 且 version IS NONE）中 to_seq 最大者
SELECT id, session, from_seq, to_seq, content, turns, focus, model, supersedes, created_at,
       version, locked, locked_at, kind, stub_map, input_hash, cache_key, prompt_version, watermark_pct, files_hash
FROM conversation_summary
WHERE session = type::record($sid) AND locked = false AND version IS NONE
ORDER BY to_seq DESC, created_at DESC, id DESC LIMIT 1;
```

判定（`LockedSummary` 内部）：先查 locked 行、再查 legacy 尾行（上面第二条 SQL，函数名 `LegacyTail`）；若尾行存在且 `pending.ToSeq > locked.ToSeq`（或无 locked 行）→ 返回 `pending` 且 `Summary.LegacyTailPending=true`（`hasPrev=true`）。理由（B2）：PRD 5.1 要求 `legacy` 模式不写锁定字段，但 `legacy` 期间写入的 `locked=false, version NONE` 摘要行 `to_seq` 更新；切回 `event` 后若只认旧的 `locked=true` 行，模型看到的历史会**倒退**。因此：

- **预算内**（不发事件）：直接用 `LockedSummary` 返回的尾行做 `emit`（不写库、不补锁），历史不倒退；
- **越界事件 / `/compact`**：`prepareEvent` 见 `prev.LegacyTailPending==true`，先调 `AdoptLegacyTail(sessionID, expectLockedVersion=旧 locked 行的 version 或 0, expectSessionVersion=sv)` 把该尾行补成 `locked=true`（`version = MaxVersion+1`，`kind='legacy'` 保留），返回 `LockResult`；`prev = result.Row`、`sv = result.CompactVersion`，重新 `candidate = after(turns, prev.ToSeq)`、重算 `before`；随后正常进入事件。若 `adopted=false`（另一终端已补），重读 `LockedSummary` 一次（§4.5 冲突路径）；`ErrLockConflict`/`ErrRecycleConflict` 同样按冲突路径（不弹「另一终端已完成压缩」以外的行；补锁成功不计入用户可见事件行）。

`Summary` 加只读标记 `LegacyTailPending bool`（不落库，解码后由 `LockedSummary` 按上述判定置位）。

`AdoptLegacyTail` 事务（已实测：`session:adopt` 有 locked `old1` v1 与 legacy 行 `new1`(to_seq30, vNONE)、`new2`(to_seq40, vNONE)，`$adoptID=conversation_summary:new2` → `old1` locked=false、`new2` locked=true version=2 locked_slot=`session:adopt`、`compact_version` 1→2 reason=legacy；重放时 `$adopted` 长度 0 → THROW 回滚）：

```surql
BEGIN TRANSACTION;
LET $old = (UPDATE conversation_summary SET locked = false, locked_slot = NONE
            WHERE session = type::record($sid) AND locked = true RETURN BEFORE);
IF array::len($old) != $expectUnlock { THROW 'lock_conflict' };
LET $sv = (SELECT VALUE compact_version FROM type::record($sid))[0] ?? 0;
IF $sv != $expectSessionVersion { THROW 'recycle_conflict' };
LET $mx = array::max((SELECT VALUE version FROM conversation_summary WHERE session = type::record($sid) AND version != NONE) ?? []) ?? 0;
LET $newVersion = $mx + 1;
LET $adopted = (UPDATE type::record($adoptID) SET locked = true, locked_slot = $sid, version = $newVersion, locked_at = time::now()
                WHERE locked = false AND version IS NONE RETURN AFTER);
IF array::len($adopted) != 1 { THROW 'lock_conflict' };
UPDATE type::record($sid) SET compact_version = $sv + 1, compact_version_reason = 'legacy', compact_version_at = time::now();
COMMIT TRANSACTION;
RETURN $adopted;
```

（`$adoptID` = `LegacyTail` 返回的行 id；`$expectUnlock` = 有旧 locked 行 1 否则 0；`$expectSessionVersion` 传当前读到的 `compact_version`，M1 启用（M1 评审项）；`$expectLockedVersion` 由 `$old` 的长度与 `version` 校验：`IF array::len($old) > 0 AND array::first($old).version != $expectLockedVersion { THROW 'lock_conflict' }` 作为可选的额外 CAS，或直接把 `WHERE locked = true AND version = $expectLockedVersion` 写进 `$old` 的 UPDATE 条件并用 `array::len($old) != $expectUnlock` 判定——**实现取后者的写法**（与 `LockVersion` 的 `$prev` 一致）。）

> `LockedSummary` 因此最多两条 SELECT（locked + legacy tail），单用户可接受；可合成一条 `WHERE locked = true OR (locked = false AND version IS NONE) ORDER BY to_seq DESC LIMIT 1` 再判 `kind/version`——**实现取两条**（语义清晰，已知只有 legacy 期才有 tail）。`LegacyTail` 单独导出供 `AdoptLegacyTail` 取 `$adoptID` 与 `to_seq` 用。

`SessionVersion` 返回：

```go
type SessionVersion struct {
    CompactVersion int
    CompactVersionAt *time.Time
    CompactVersionReason string
    LastSentVersion *int
}
```

`LockVersion` 的 SQL 与事务方案见 §4.5。`BumpContextVersion`/`SetLastSentVersion` 在 M3 实现（PRD 3.3.1）；M1 仅在 `store` 定义或留 TODO，**不接线**。

### 3.5 `internal/transport/cli/compact.go` 调用点改动

| 位置 | 改动 |
|---|---|
| `context`（`:19-43`） | `Prepare` 返回值增加 `StubMap` 处理：`res.Summary.StubMap` 已包含 `to_seq` 之前冻结的占位；`res.History` 是逐字尾部。`digestOf(res)`（`:48`）改为 `if res.Truncated { return "" }; return res.Summary.Content`（`kind=stub` 时 content 可为空→返回空，与 `summaryMessage` 对空摘要返回 false 一致）。`reportCompact(res)` 展示。函数返回签名不变（`[]store.Turn, string, error`） |
| `reportCompact`（`:57-71`） | `event` 模式新增分支：`res.Locked && res.Turns>0` 打印 `上下文压缩：v<N> 锁定，seq <from>–<to>（本次 <turns> 轮）→ 摘要 <N> 字符，发送估算 <before> → <after> tokens（预算 <B>，水位 <W%>），切点 seq <cut><suffix>`；`res.Kind=="stub"` 打印 `上下文压缩：v<N> 锁定（工具占位），<Stubbed> 段工具输出 → stub，发送估算 <before> → <after> tokens（预算 <B>，水位 <W%>）`；`res.Truncated` 沿用 `Note` 行。`legacy` 模式原分支不变 |
| `noteSuffix`（`:74-87`） | 追加 `缓存命中`（`res.FromCache`，M2）、`高于安全水位`（由 `res.Note` 已含，不用重复）；`兜底摘要` 保留 |
| `forceCompact`（`:90-131`） | 解析 `--fresh`、`--no-cache`：`focus` 参数先经 `parseCompactArgs(line) (fresh, noCache bool, focus string)`；`fresh` 调 `PrepareFresh`，否则 `Prepare(..., true, focus)`。输出行加版本/水位（见上） |
| `focusFromLine`（`:169`） | 由 `parseCompactArgs` 取代；`/compact 聚焦认证重构` 仍得到 `focus="聚焦认证重构"`；`--fresh`/`--no-cache` 只认行首 token（`strings.Fields`） |
| `printSummaryBanner`（`:152-166`） | 取 `a.Compactor.Locked`（新增方法，见下）或 `Latest` + `res`；`event` 模式有锁定版本时打印 `锁定版本: v<N> · seq <from>–<to> · <N> 轮前锁定 · 模型 <model> · 焦点: <focus|无>`（「N 轮前锁定」用 `res.Summary.LockedAt` 与 `time.Now()` 的差 / 无 `LockedAt` 时省略该段；验收只断言 `锁定版本: v<N>`、`seq <from>–<to>`、`模型 <name>`、`焦点: …`）；`compact_version` 为 0/NONE 或 `legacy` 模式无锁定版本时不打印本行（不显示 `v0`）；`legacy` 模式保留旧文案「已有摘要: …」 |
| `compactTurns`（`:174`） | 补 `Calls` 映射：`store.Turn` 当前无 `Calls` 字段（`store.go:92-108`）；M1 保持不传（`files` 恒空）；M2 需要时在 `store.Turn` 加 `Calls`。本设计**不改** `compactTurns` 的字段（PRD 4.1 提「传 Calls」，当前持久化无数据源，见 §9 O3） |
| `SummaryStore`（`:205-252`、`:229` `AppendSummary`） | `summaryStore` 实现新增方法 `LockedSummary`、`LegacyTail`、`AdoptLegacyTail`、`LockVersion`（映射 `LockResult`）；`LatestSummary`/`AppendSummary` 映射补新字段（`Version`、`Locked`、`Kind`、`StubMap`、`InputHash`、`PromptVersion`、`WatermarkPct`、`CacheKey`、`FilesHash`、`LockedAt`）；`AppendSummary` 在 `legacy` 模式写行时显式设 `locked=false`（新 schema 有字段，旧代码不写会 NONE——见 §6.2） |

`reportCompact` 的「切点 seq」：`res.CutSeq` = 本轮逐字尾部首轮 seq（`keep[0].Seq`）；当 `keep` 为空（无尾部）时 0。

`compact.Latest`（`compact.go:281`）保留；新增：

```go
// Locked returns the locked version for the resume banner (no LatestSummary fallback).
func (c *Compactor) Locked(ctx context.Context, sessionID string) (Summary, bool, error)
```

`memory.go:581` 的 `/history` 改为 `a.Compactor.Locked`：`Ledger` 取 `Version`/`Kind`/`ToSeq`，提示文案按 PRD 3.1.5 第 3 条（`kind=stub` 时「已锁定（工具占位）」）。`/history` 的 `marker = " [已摘要]"` 保留（仅 `kind!=stub` 时）；`kind=stub` 用 `[已锁定]` 标记以区分（PRD 3.4 最后一行要求「选择查询」区分文案——见 §3.6）。

### 3.6 `/history` 与 `sessions` 的区分查询

- `/history`：`a.Compactor.Locked(ctx, sid)` 返回 `Summary{ToSeq, Version, Kind}`；`Kind=="stub"` → 尾部提示 `seq ≤ N 的轮次已锁定（工具占位），原文仍可用 search_turns 检索。`；否则 `seq ≤ N 的轮次已被锁定版本 v<N> 覆盖，原文仍可用 search_turns 检索。`。`legacy` 模式若 `Latest` 返回回填行（`kind=legacy`），按 `Kind=="legacy"` 走「摘要覆盖」文案并显示版本（`锁定版本: v1` 由横幅给；`/history` 原文案可保留）。
- `silphium sessions`（M3 可选）：`store.Sessions`（`store.go:301`）查询加 `compact_version, archived`，`SessionSummary` 加 `CompactVersion`；渲染 `vN`（0/NONE 显示 `-`）/`已回收`。M1 可不动，标记为 M3 项（PRD 4.3 标「可选」）。

### 3.7 `cmd/silphium/main.go` 接线

- `wireModel`（`:617`）中 `compactor := &compact.Compactor{...}`（`:657-666`）加：

```go
    watermark, err := watermarkFromEnv()   // 新函数，同 contextBudgetFromEnv 风格
    if err != nil { return cfg, err }
    mode, err := compactModeFromEnv()
    if err != nil { return cfg, err }
    compactor.WatermarkPercent = watermark
    compactor.Mode = mode
```

- 新函数（放在 `contextBudgetFromEnv` `:759` 旁）：

```go
// watermarkFromEnv reads SILPHIUM_COMPACT_WATERMARK: 10..95, default 60.
func watermarkFromEnv() (int, error) {
    raw := envOr("SILPHIUM_COMPACT_WATERMARK", strconv.Itoa(compact.DefaultWatermarkPercent))
    n, err := strconv.Atoi(raw)
    if err != nil || n < compact.MinWatermarkPercent || n > compact.MaxWatermarkPercent {
        return 0, fmt.Errorf("SILPHIUM_COMPACT_WATERMARK=%q 必须是 10–95 的整数", raw)
    }
    return n, nil
}
// compactModeFromEnv reads SILPHIUM_COMPACT_MODE: event | legacy, default event.
func compactModeFromEnv() (string, error) {
    raw := envOr("SILPHIUM_COMPACT_MODE", compact.ModeEvent)
    switch raw { case compact.ModeEvent, compact.ModeLegacy: return raw, nil }
    return "", fmt.Errorf("SILPHIUM_COMPACT_MODE=%q 只能是 event 或 legacy", raw)
}
```

- `usage()`（`:84-150`）环境变量表加两行说明（`SILPHIUM_COMPACT_WATERMARK`、`SILPHIUM_COMPACT_MODE`），`SILPHIUM_COMPACT_DEBUG` 已存在（`:667`），在 debug 日志里打印 `version`/`cache`/`cold-prefix`（M1：`version`）。
- 配置优先级：第一期只读环境变量（PRD 4.3 注 1）；`service.Config` 增加 `Compact CompactConfig` 属 M2 统一配置时再做（`internal/service/config.go` 当前只有 `DB`/`Gateway`）。
- `main.go` 无 `--fresh` flag：`/compact --fresh [焦点]` 是会话内斜杠命令，由 `cli.command`（`memory.go:58`）转给 `forceCompact`。
---

## 四、算法细节

### 4.1 锁定版本的发送表示

先定「一次请求里，锁定版本 V 变成什么消息」，后面的估算、切点、stub 都建立在它上面。记 V 的字段 `Content`、`ToSeq`、`StubMap`（`seq → text`），`turns` 为全部可回放轮次（`ReplayTurns`，seq 升序）。

**发送规则 `emit(V, turns) (digest string, history []Turn)`**：

```
digest = V.Content
history = []
for t in turns (seq asc):
    if s, ok := V.StubMap[t.Seq]:
        history = append(history, Turn{ID:t.ID, Seq:t.Seq, Role:t.Role, Content:s})
    else if t.Seq <= V.ToSeq:
        continue                         // covered by digest
    else:
        history = append(history, t)     // verbatim original
```

压缩历史段 = `[summaryMessage(digest) 若有] ++ history`。估算 `after = Estimate(digest) + Σ Estimate(history[i].Content)`。这就是现有 `App.context` 返回 `(history, digest)` 后 `core.wireMessages` 的拼法（`core/chat.go:468` 摘要消息在前、历史在后；`core/prompt.go:82` `summaryHeader` 不改），**`core` 不改一行**。

| 锁定行 kind | 写入字段 | 段的样子 |
|---|---|---|
| `legacy`（迁移回填） | `Content`、`ToSeq` 旧值，`StubMap` 空 | 摘要 + `seq > ToSeq` 原文（与旧行为等价） |
| `summary`（增量/手动/兜底） | `Content`=新摘要；`ToSeq`=中间段末轮 seq；`StubMap`=候选段冻结的 stub（§4.3） | 摘要 + 冻结 stub（按 seq 排在摘要后、逐字尾部前）+ `seq > ToSeq` 原文 |
| `stub`（纯工具占位） | `Content`=`prev.Content`（无 prev 则空串）；**`ToSeq` 不变**（无 prev 为 0）；`StubMap`=`prev.StubMap` ∪ 本次 stub | 上一版摘要 + `seq > ToSeq` 中 stub 行以 stub 文本出现、其余原样 |

**设计决定（PRD 3.1.3「实现细节由技术设计定」）**：`kind=stub` **不推进 `to_seq`**。`to_seq` 始终表示「`content` 摘要覆盖到的最后一个 seq」；`stub` 版本没有新摘要，`to_seq` 保持上一版值，候选段用 `stub_map` 表达（命中判断先于 `to_seq`）。这样下一次事件的候选段 `after(turns, to_seq)` 仍从真正的摘要边界起算，不会把未摘要的正文跳过去；同时满足「下一次请求用同一 `stub_map` 发送、不再重算」。

**快照单调性**：预算内直接发送时 `history` 只由 `(V, seq > ToSeq 的行)` 决定。新轮次只追加，已发出的行字节不变；不重跑 stub、不重算切点。

**`App.context` 改动**：`fromCompact(res.History)` 改走 `emit`：`res.Summary.StubMap` 对 `res.History` 做一次替换映射（`res.History` 仍是 `turns` 中 `StubMap` 命中或 `seq > ToSeq` 的行，按 seq 升序）。`digestOf(res)` 返回 `res.Summary.Content`（`res.Truncated` 时 `""`；`kind=stub` 且无 prev 时 `""`）。`Prepare` 在预算内返回的 `res.History` 也应已应用 `StubMap`（`Prepare` 自己调 `emit`），这样层边界单一、CLI 不需要知道 stub 规则。

### 4.2 事件触发逻辑

触发判定只在 `prepareEvent` 中做一次（§3.3 步骤 3–6）：

- **估算口径**：`before = Estimate(prev.Content) + Σ Estimate(emit(prev, turns) 的 history 行)`。等价于对 `turns` 中每轮：若 `StubMap` 有该 seq 用 stub 文本估、否则 `seq > ToSeq` 用原文估、`seq ≤ ToSeq` 不计。无锁定版本时 `before = Σ Estimate(turns 原文)`。
- **触发**：`!force && before <= budget()` → 不发事件（`Skipped=true`，直接返回 `emit` 结果）；`before > budget()` 或 `force` → 发一次事件。`force` 来自 `/compact`；`/compact --fresh` 强制且 `fresh=true`。
- **一轮至多一次事件**：`prepareEvent` 调 `eventOnce` 一次；事件结束（成功/冲突重试/降级）后直接返回，不递归、不循环。即使事件后 `after > budget()`（单轮超限），本轮也按事件结果发送，下一轮再判（PRD 3.1.4）。
- **安全水位**：`W = floor(B × watermarkPercent / 100)`，`watermarkPercent = Compactor.WatermarkPercent`，0 视为 60；解析范围 10–95（`cmd/silphium/main.go` `watermarkFromEnv` 拒绝其它值）。默认 B=8000 → W=4800。
- **`last_sent_version` 推进**：属 M3（`cli.App.turn` 在完整回复写回后调 `SetLastSentVersion`，值取本轮 `context` 返回的 `res.Version`）。**该值是 `session.compact_version`（上下文版本），不是锁定行 `version`（B1）**；恢复检测的 `V > L` 比较对象也是它们。M1 预留 `context` 返回值携带 `res.Version`（内部让 `App.context` 记录 `a.lastVersion = res.Version`，不写库）。

### 4.3 工具占位冻结（`freezeStubs`）

输入：候选段 `candidate`（`after(turns, prev.ToSeq)`；无 prev 为全部）。输出：`stubbed []Turn`（同长度副本，命中的内容换成 stub）、`stubs []Stub`（按 seq 升序、唯一）、`count int`。

1. 判定条件复用 `trimTools`（`compact.go:613`）：`limit := len(candidate) - c.toolKeepTurns()`；仅当 `limit > 0` 时，对 `i < limit` 且 `candidate[i].Role == "tool"` 且 `utf8.RuneCountInString(content) > c.toolStubRunes()` 的行产 stub。`toolKeepTurns()`/`toolStubRunes()` 沿用现有解析（`compact.go:247-259`，0 用默认 1500/4）。
2. 文本由单一纯函数 `stubText(n)` 生成：`fmt.Sprintf("[工具输出已省略 %d 字符，可用 search_turns 取回]", n)`（与 `compact.go:629` 现有字面量逐字一致，保留为唯一来源，`trimTools` 也改为调它——`legacy` 文本不变）。`n` 为该 turn 原文 rune 数。
3. 规范化：遍历 `i` 递增天然按 seq 升序；每个 seq 至多一条（一行只产一条）。同一配置同一候选段输出完全相同的 `[]Stub`（只有 `Seq`/`Text`，无时间戳）。
4. 与既有 `StubMap` 合并（事件组合时）：`merged = unionBySeq(prev.StubMap, stubs)`；同 seq 以**旧值**为准（已冻结的更早版本优先；正常情况下候选段与旧 `StubMap` 的 seq 不相交——旧 stub 都在 `seq ≤ prev.ToSeq`，但 `kind=stub` 的 `StubMap` 可以延伸过 `ToSeq`，所以候选段里可能出现已是 stub 的行，此时 `candidate` 的 content 是原文、`freezeStubs` 会再次判定；合并时旧值优先保证字节不变）。合并结果按 seq 升序。`--fresh` 不合并旧 `StubMap`（PRD Q2：按当时配置对全量历史重算）。
5. `stub_map` 落库：`[]Stub` 序列化进 `conversation_summary.stub_map`；**空时写空数组 `[]`，不经 NONE 哨兵**（M4 评审项；实测 `stub_map: []` 在 `FLEXIBLE` 字段上合法，解码为空切片）；`stub_map` 不入缓存、不入 key（PRD Q1/S5）。

### 4.4 `splitAtWatermark(candidate, keepBudget)` 精确算法

签名：`func splitAtWatermark(candidate []Turn, keepBudget int) (middle, keep []Turn)`。`candidate` 是已经过 `freezeStubs` 的副本（即 stub 文本已就位，估算用 stub 后的内容）。**替代** `split`（`compact.go:643`）里写死的 `budget()/2`，仅 `event` 路径使用；`split` 留给 `legacy`。

算法（从最新一轮往回累加）：

```
n := len(candidate)
if n == 0 { return nil, nil }
if keepBudget < 0 { keepBudget = 0 }
i := n                 // candidate[i:] is the kept tail
acc := 0
// 1) 累加尾部：先保证最新一轮必留（硬约束），再尽量多留但不超过 keepBudget
for i > 0 {
    w := Estimate(candidate[i-1].Content)
    if i == n {                     // 最新一轮无条件纳入尾部（即使 w > keepBudget）
        acc += w; i--
        // 最新一轮若为 tool：把它配对的前一条 assistant(call) 也纳入尾部（见 2）
        continue
    }
    if acc + w > keepBudget { break }
    acc += w; i--
}
```

**边界规则（按顺序应用）**：

1. **最新一轮必留**：`i == n` 时无条件纳入（`acc` 可 > `keepBudget`，结果 > W 但尽量 ≤ B；`Result.Note` 写「已压缩但仍高于安全水位」——由调用方判断 `after > W` 时设置）。
2. **最新一轮为 tool → 配对 call 必留**：若 `candidate[n-1].Role == "tool"`，把紧邻其前的连续 assistant（call）行纳入尾部：`i--` 直到 `i==0` 或 `candidate[i-1].Role != "assistant"` 且 `candidate[i-1].Role != "tool"`；即 keep 从这一组 tool 结果的配对 call 开始。该组不受 `keepBudget` 限制（硬约束优先）。注意 `turn` 表实际只存 `user`/`assistant`（见 §9 O3），`tool` 轮只会在测试/replay 注入 `Calls` 时出现；算法仍需满足 PRD 硬约束。
3. **tool 边界后移**：循环结束后若 `0 < i < n` 且 `candidate[i].Role == "tool"`，则 `i++` 直到 `i==n` 或 `candidate[i].Role != "tool"`（tool 结果不能作为逐字尾部首行单独出现——没有它的 call；与现有 `split` 的 `for i < len(turns) && turns[i].Role == "tool" { i++ }` 一致，`compact.go:655-658`）。若后移吃掉全部尾部（`i >= n`），回到规则 1：保最新一轮（及配对 call）为尾部，其余全进 middle（即 `i` 退回到「最新一组」的起点）。
4. **中间段为空**（`i == 0`）：`middle = nil`, `keep = candidate`。调用方按 PRD 3.1.3 选择：**锁定 `kind=stub` 版本**（不调模型；`content` 沿用 `prev.Content`，无 prev 为空串，`stub_map` 用 §4.3 的合并结果，`to_seq` 不变，`Reason="stub"`）；`after <= W` 时也可选择不写事件——本设计统一选「写 `kind=stub` 锁定」，保证版本号与锁定边界一致（见 §9 O4）。若 `middle` 为空且 `StubMap` 无新增（diff 为空），仍写 `kind=stub`（`Version+1`）以保持「越界即产生锁定版本」的语义。
5. 尾部估算 `keepEst := Σ Estimate(keep)`；`middle = candidate[:i]`、`keep = candidate[i:]`。`keep` 至少 1 行（规则 1）。
6. `keepBudget` 取值：`keepBudget = W − Estimate(summaryEst)`，其中 `summaryEst`：`prev.Content` 非空取 `Estimate(prev.Content)`，否则取 `maxSummaryRunes()` 的估算上界 `Estimate(strings.Repeat("字", maxSummaryRunes()))`（即 `ceil(maxSummaryRunes/3)`，B=8000 时 667）——PRD 3.1.3「按当前上一版 content 或预估上限」。若 `keepBudget < 0` 按 0 处理（规则 2 硬约束仍生效）。

**超限行为汇总**（PRD 3.1.4）：

- 最新一轮本身 > `keepBudget`：尾部只留最新一轮（+配对 call），`middle` 为其余；摘要后 `after` 可能仍 > W（甚至 > B 当单轮极大时）；`Result.Note = "已压缩但仍高于安全水位"`（当 `after > W` 且未截断）；`After` 如实给估算值；不循环、不再发第二次事件。
- 摘要达 `maxSummaryRunes()` 而剩余仍放不下：一次事件结束；把 `after > W` 写进 Note。摘要超过上限的收缩路径沿用现有 `fold`（`Shrink` 重写一次或硬截断，`compact.go:474-489`）；硬截断结果 `Truncated` 类标记（现有 `note="摘要超过 N 字符，已截断"`）——**仍写锁定版本**（PRD 3.1.3 第 4 条：若模型重写成功且 ≤ 上限仍写；硬截断同样写，但**不入缓存**）。摘要写入成功时 `after` 重新算为 `Estimate(newSummary) + keepEst`。
- 边界例：`n == 1`（只有最新一轮）→ `middle=nil, keep=全部`；`i=0` → 规则 4。

### 4.5 `LockVersion`：CAS、事务与冲突处理

**现有存储层事实**（核对过）：`internal/store` 全部用 `surrealdb.Query[T]` / `list[T]` / `single[T]`（`store.go:832-859`，底层 `surrealdb.Query`），仓库内**没有** `QueryRaw`、没有 `BEGIN/COMMIT`、没有 `db.Begin`（`grep` 确认）。`surrealdb.go/v2 v2.0.1` 的 `DB` 有 `Begin(ctx) (*Transaction, error)`（`transaction.go:51`），但只支持 WebSocket 且是交互式事务；`QueryRaw`（`db.go:1103`）支持 `QueryStmt` 列表，其中可写 `BEGIN TRANSACTION` / `COMMIT TRANSACTION` 作为独立语句，且同一变量名不能在不同语句给不同值。

**M1 第一步必须做的验证实验（已在本机做完，结论如下）**：

| 实验 | 结果（SurrealDB 4.0.2 / surrealdb.go v2.0.1） |
|---|---|
| `surrealdb.Query[any](ctx, db, "BEGIN TRANSACTION; UPDATE …; CANCEL TRANSACTION; SELECT …", nil)` 单字符串多语句 | **可用**：事务内 UPDATE 被回滚，事务外 SELECT 看到旧值；`res[i].Status` 分别为 OK/ERR/OK；`Query` 的 `err` 非 nil 当有语句 ERR（实测 `The query was not executed due to a cancelled transaction`） |
| `QueryRaw` + `[]QueryStmt{BEGIN, …, COMMIT}` | **可用**：回滚与提交均正确；`QueryRaw` 返回 `nil` error，需逐条检查 `queries[i].Result.Status == "OK"`，失败语句 `GetResult` 得到错误文本（实测 stale CAS 下 `[1] status=ERR err=…`） |
| `LET $old = (UPDATE … RETURN BEFORE)` + `IF array::len($old) != $expectUnlock { THROW 'lock_conflict' }` 在事务内 | **可用**：`LET` 与 `IF … THROW` 在 `BEGIN…COMMIT` 内正常执行，THROW 中止并回滚整个事务；错误文本 `lock_conflict` |
| `UPDATE … WHERE version = $prev` 零行匹配 | 事务内 UPDATE 返回 `[]`（不报错），所以**必须用 LET+IF 或 IF 子查询计数**把零行变成 THROW；仅靠 `WHERE` 不会失败 |
| 并发：两写入同 `prev` | 由唯一索引 `conversation_summary_locked_slot` 兜底：第二个事务在解锁旧行后 INSERT 新行时，若旧行尚未解锁（事务隔离下实际是先后提交，第二个事务先解锁会发现 `$old` 已解锁/已被新行占用）→ 索引报错或 IF THROW；实测事务被整体回滚，原状态不变 |
| `IF (SELECT …)[0] != 0` 在事务内 | **有坑**：空集 `[ ]` 索引 `[0]` 得 NONE，`NONE != 0` 为 true → 误 THROW。故统一用 `LET $old = (UPDATE … RETURN BEFORE)` + `array::len($old) != $expectUnlock` 与 `array::len((SELECT VALUE id …)) != 0` 的显式长度判断（实测正确） |
| 事务语句里 `$parent` 相关子查询 / 多语句 `LET` 跨语句可见 | `LET` 变量在同一事务内后续语句立即可见（实测 `$old` 在 IF 语句可用） |

**结论：`QueryRaw` 的 `BEGIN…COMMIT` 事务语句组可用，M1 按 PRD 3.3.1 第 1 条用事务语句组实现 `LockVersion`**；不采用 saga 备选。若某个 SurrealDB 部署/版本事务不可用（实验 `TestLockVersionTransaction` 失败），回退到 PRD 3.3.1 第 2 条的 saga 备选：顺序写（先 `INSERT` 新行 `locked=true` + `locked_slot=session`，索引在旧行未解锁时拒绝→先解锁旧行失败则回滚到旧状态）+ `UPDATE session SET compact_version = $sv+1, reason = … WHERE id = $sid AND compact_version = $sv`（CAS 条件；**按 B1 比较的是 `compact_version`，不是摘要行 `version`**）+ 条件 `WHERE locked = false AND version IS NONE` 的补锁（B2）；失败注入测试须覆盖「回收后 `compact_version > prev.Version`」以及「legacy 尾行补锁中途失败」两种状态。

#### 4.5.1 两套版本号（B1 必改，统一口径）

`conversation_summary.version` 与 `session.compact_version` **不是同一个数**，从 M3 起必须分开算：

| 字段 | 含义 | 增长规则 | 谁会改它 |
|---|---|---|---|
| `conversation_summary.version` | 摘要行序号（审计链里这一行的编号） | 新行 = 本会话所有行 `version` 的最大值 + 1（`MaxVersion+1`；无则 1） | 仅 `LockVersion`（写新行）与 `AdoptLegacyTail`（补锁旧尾行时赋一个序号） |
| `session.compact_version` | **上下文版本**（模型看到的历史版本；横幅/提示/`last_sent_version` 比的就是它） | 每次上下文变化 +1：压缩事件/手动/stub、迁移回填置 1、回收（M3 `BumpContextVersion`）+1、legacy 补锁 +1 | `LockVersion`、`AdoptLegacyTail`、回填、M3 回收 |

**不变量**（写入后始终成立；事务内断言）：

1. `compact_version >= 锁定行.version`：初始回填两者都是 1；压缩事件同时 `compact_version = SV+1`、新行 `version = MaxVersion+1`，因 `SV >= MaxVersion`（归纳），故 `SV+1 >= MaxVersion+1`；回收只加 `compact_version`，不变量更强。
2. `MaxVersion <= SV`：事务内 `IF $mx > $sv { THROW 'version_conflict' }` 防御（正常路径不触发；若触发说明库被外部改过，按冲突处理）。
3. **回收后 `compact_version` 可以大于 `prev.Version`**（且等于 `prev.Version + 回收次数`）。下一次压缩事件**不回退 `compact_version`、不覆盖回收增量**：新 `compact_version = SV + 1`（例如 v1 锁定 → 回收两次 `compact_version=3` → 事件后新行 `version=2`、`compact_version=4`；再事件新行 `version=3`、`compact_version=5`）。v1 草案的「`compact_version = 新行 version`」是 B1 指出的错误，**废除**；PRD 3.3.1 表格的「`compact_version` 直接取新写入行的 `version`（同一逻辑操作内）」理解为「压缩事件在无回收时两者数值恰好相等」的表述，M3 接入后以本表规则为准（见 §9 O11 提请 owner 确认 PRD 文字同步）。
4. **`last_sent_version` 比较对象是 `session.compact_version`**（`Result.Version` 即它，§3.1）；`conversation_summary.version` 不参与 `V/L` 规则（PRD 3.3.2 表中 V 的定义字段就是 `compact_version`）。
5. 展示文案：用户可见的「v<N> 锁定」/「锁定版本: v<N>」中的 N 取哪个？——**取 `conversation_summary.version`（摘要行序号）**：横幅「锁定版本: v2 · seq 1–41」描述的是锁定行本身；事件行 `v2 锁定` 指新行序号。冲突提示 `另一终端已完成压缩（版本 vX→vY）` 的 X/Y 取 **`compact_version`**（上下文版本，与 `last_sent_version`/恢复检测同口径，用户离开/回来比较的也是它）。两套数字在无回收时相等；有回收时事件行可能显示 `v3 锁定` 而 `compact_version=5`——文档化，不混用。`Result.Version` = `compact_version`（上下文版本）；`Result.LockedRowVersion` = 锁定行 `version`。见 §9 O11。

**`LockVersion` 的 SQL（v2，逐字实测：成功 / stale 冲突 / recycle 冲突 / 回收两次后不回退 四条路径）**：

```surql
BEGIN TRANSACTION;
LET $old = (UPDATE conversation_summary SET locked = false, locked_slot = NONE
            WHERE session = type::record($sid) AND locked = true AND version = $prev RETURN BEFORE);
IF array::len($old) != $expectUnlock { THROW 'lock_conflict' };
IF array::len((SELECT VALUE id FROM conversation_summary WHERE session = type::record($sid) AND locked = true)) != 0 { THROW 'lock_conflict' };
LET $sv = (SELECT VALUE compact_version FROM type::record($sid))[0] ?? 0;
IF $sv != $expectSessionVersion { THROW 'recycle_conflict' };
LET $mx = array::max((SELECT VALUE version FROM conversation_summary WHERE session = type::record($sid) AND version != NONE) ?? []) ?? 0;
IF $mx > $sv { THROW 'version_conflict' };
LET $newVersion = $mx + 1;
LET $newCompact = $sv + 1;
LET $row = (INSERT INTO conversation_summary {
  session: type::record($sid), from_seq: $from, to_seq: $to, content: $content, turns: $turns,
  focus: IF $focus = 'NONE' THEN NONE ELSE $focus END, model: $model,
  supersedes: IF $supersedes = 'NONE' THEN NONE ELSE type::record($supersedes) END,
  created_at: time::now(), version: $newVersion, locked: true, locked_at: time::now(),
  locked_slot: $sid, kind: $kind, stub_map: $stubMap,
  input_hash: IF $kind = 'stub' THEN NONE ELSE IF $inputHash = 'NONE' THEN NONE ELSE $inputHash END END,
  cache_key: IF $cacheKey = 'NONE' THEN NONE ELSE $cacheKey END,
  prompt_version: $promptVersion, watermark_pct: $watermark,
  files_hash: IF $filesHash = 'NONE' THEN NONE ELSE $filesHash END
} RETURN AFTER);
UPDATE type::record($sid) SET compact_version = $newCompact, compact_version_reason = $reason, compact_version_at = time::now();
COMMIT TRANSACTION;
RETURN $row;
```

实测记录（SurrealDB 4.0.2 + surrealdb.go v2.0.1）：

- **成功路径**：新行 `version = $mx+1`，`session.compact_version = $sv+1`，旧行解锁，`RETURN $row` 返回新行（含 `stub_map: []` 空数组、`input_hash: NONE`）。
- **stale CAS**（`$prev` 与当前 locked 行 version 不符）：`$old` 长度为 0 → `lock_conflict`，事务回滚，原状态不变。
- **recycle 冲突**（读后 `compact_version` 被回收 +1）：`$sv != $expectSessionVersion` → `recycle_conflict`，回滚。
- **回收两次后（`compact_version=3`、locked 行 `version=1`）**：`$sv=3, $mx=1` → 新行 `version=2`，`compact_version=4`（**不回退**）；再事件（`sv=4, mx=2`）→ 新行 `version=3`，`compact_version=5`。
- **`supersedes` 传值**：字符串 `"conversation_summary:xxx"` 必须 `type::record($supersedes)` 转换；直接赋值给 `option<record<…>>` 实测失败（`Could not cast`）。传 `"NONE"` 哨兵时不赋值（NONE）。
- **可空字段不能传 Go `nil`**（实测 Go `nil` 参数在 SCHEMAFULL `option<…>` 字段上会使事务回滚）：`focus`/`supersedes`/`cache_key`/`files_hash`/`input_hash` 用哨兵字符串 `"NONE"` + SQL 内 `IF $x = 'NONE' THEN NONE ELSE … END`（实测通过）。**`stub_map` 例外（M4）**：它是 `array<object> FLEXIBLE`，传**空数组 `[]` 直接赋值**（不走哨兵；实测 `stub_map: []` 正确落为空数组，`stub_map: [{seq:3,text:"stub"}]` 正确落为对象数组）。`input_hash` 在 `kind='stub'` 时由 SQL 强制置 NONE（M5/O10），不依赖调用方。
- **`if` 嵌套表达式**：`IF $kind = 'stub' THEN NONE ELSE IF … END END` 需实测确认解析器接受嵌套 IF——若某版本不接受，退化写法是在 Go 侧对 `kind='stub'` 直接传 `inputHash="NONE"`（`CacheKey/inputHash` 不在 stub 路径生成），SQL 只保留一层 `IF $inputHash = 'NONE' THEN NONE ELSE $inputHash END`。**实现时二选一，以单测覆盖**。
- `RETURN $row` 在 COMMIT 之后单独一条 `QueryStmt`，成功路径返回新行；失败路径下该语句为 ERR，调用方据前序语句的 `Status`/`GetResult` 错误文本判定冲突类型（含 `lock_conflict` → `ErrLockConflict`、`recycle_conflict` → `ErrRecycleConflict`、`version_conflict` → `ErrLockConflict`）。若某版本不支持 `RETURN` 放在 COMMIT 之后，退路是事务成功后再 `LockedSummary` 读回（一次额外往返，兜底）。

实现要点：

- `$prev = req.ExpectedVersion`（读取时 locked 行 `version`，无锁定=0）；`$expectUnlock = req.ExpectUnlock`（有 prev 1，无 0）；`$expectSessionVersion = req.ExpectSessionVersion`（**M1 起即启用**，读 `SessionVersion` 得到 `compact_version`，新会话/读不到时 0；不再有 `-1` 跳过分支，M1 评审项）。
- 参数全部经 `QueryRaw` 的 `QueryStmt.Vars` 传入，同一 `vars` map（`QueryRaw` 要求同一变量名不能在不同语句给不同值）。
- `queryRaw` 结果检查：`QueryRaw` 本身只报传输错误；遍历 `queries[1:]`，任一条 `Result.Status != "OK"` 时取 `GetResult(&msg)` 文本：含 `lock_conflict`/`version_conflict` → `ErrLockConflict`；含 `recycle_conflict` → `ErrRecycleConflict`；其它 → err（走 §5 降级）。
- 写入后行读取：`LET $row = (INSERT … RETURN AFTER)` + `COMMIT TRANSACTION; RETURN $row;`，从最后一条 `QueryStmt` 的 `GetResult(&row)` 取新行；取不到或解码失败时回退 `LockedSummary` 读回。失败事务后不要依赖 `$row`（实测 COMMIT/RETURN 均为 ERR）。
- 返回值：`LockVersion` 返回 `LockResult{Row, CompactVersion}`（§3.2）——`Row.Version = $newVersion`（行序号）、`CompactVersion = $newCompact`（上下文版本）；`prepareEvent` 据此设 `Result.LockedRowVersion = Row.Version`、`Result.Version = CompactVersion`、`Result.Summary = Row`。

返回类型见 §3.2：`LockVersion` 返回 `(LockResult, error)`（`Row.Version` 是行序号、`CompactVersion` 是上下文版本）；`AdoptLegacyTail(ctx, sessionID, expectLockedVersion, expectSessionVersion)` 返回 `(LockResult, bool, error)`。

**冲突处理（PRD Q8 + B1，逐条）**：

`eventOnce` 调用 `LockVersion` 返回 `ErrLockConflict` 时（`ErrRecycleConflict` 同路径，文案换「回收」）：

1. **重读**当前锁定行 `cur, hasCur := Store.LockedSummary(sessionID)` 与 `sv2 := Store.SessionVersion(sessionID).CompactVersion`（两数分开：`cur.Version` 是行序号，`sv2` 是上下文版本）。
2. **若 `hasCur` 且 `estimate(cur.Content, emit(cur, turns) 的 history)` ≤ budget**：放弃本次事件，直接按 `cur` 发送（`res.Summary=cur`、`History=emit(cur,turns).history`、`Version=sv2`（上下文版本）、`LockedRowVersion=cur.Version`、`Locked=true`、`Skipped=false`、`Kind=cur.Kind`、`Conflict=true`、`ConflictFrom=sv`（冲突前读到的 `compact_version`）、`ConflictTo=sv2`、`Note="另一终端已完成压缩"`），**不再调模型**；打印 `另一终端已完成压缩（版本 vX→vY），本轮跳过`（X=`CompactVersion` 读取时的值，Y=`sv2`）。`reportCompact` 在 `Conflict` 时打印该行（dim）。
3. **否则**（仍 > B，或无锁定行）：以新 `prev=cur`、`ExpectSessionVersion=sv2`、`ExpectedVersion=cur.Version`（无锁定 0/0）**至多重试一次**完整事件（重新 `freezeStubs`/`splitAtWatermark`/折叠），`conflictRetries` 到 1 即停。
4. **重试仍冲突**：以当前锁定行发送并标注跳过（同步骤 2 的发送形态；若仍无锁定行则按轮数截断 `Truncated=true`），**不写库、版本不变**。
5. `ErrRecycleConflict`：文案为回收原因（PRD 3.3.2 提示表）。M1 起 `$expectSessionVersion` 已启用，但 M1 没有回收 +1 的代码，正常不会触发；M3 接入回收后生效。
6. **版本号打印**：`vX→vY` 取 `compact_version`；无锁定（X=0）写 `v0→vY`。

**回收并发（M1 起就绪、M3 生效）**：`prepareEvent` 每轮读一次 `SessionVersion`（`Version` 初值）；`LockVersion` 的 `$expectSessionVersion` 始终传该值（M1 启用，统一 §3.4 与 O5）；回收把 `compact_version` +1 后，事务里 `$sv != $expectSessionVersion` → `recycle_conflict` → 按冲突路径重读、以当前锁定行发送、放弃本次写入（不调模型）。`AdoptLegacyTail` 同样带 `$expectSessionVersion` 检查。

### 4.6 缓存 key 字节规范化（M2 用，M1 实现纯函数 + 测试）

**纯函数位置**：`internal/compact/cache.go`（M1 建文件，M2 接入读取/写入）：

```go
// CacheInput is everything that changes the summary text for the same history.
type CacheInput struct {
    PromptVersion string    // PromptVersion 常量
    Model         string    // 摘要模型（Compactor.Model 解析后值）
    LimitRunes    int       // c.maxSummaryRunes()
    Focus         string    // Prepare 入口 TrimSpace 后（空 = none）
    Previous      string    // 上一版完整 content（原样，不做 TrimSpace；空 = none）
    Turns         []Turn    // 候选段（被折叠的中间段），按 seq 升序
    Files         []string  // mergeFiles(previousFiles(prev.Content), filesFromTurns(middle))
}

const CacheScheme = "silphium-compression-key-v1"

func CacheKey(in CacheInput) string                    // sha256 hex（小写）
func cacheCanonical(in CacheInput) string               // 供测试与排查
func inputHash(turns []Turn, files []string) string     // 仅 turns+files 段（不含 scheme/prompt/model/limit/focus/prev）
func prevHash(previous string) string                   // "" -> "none" 逻辑在编码层；非空为 sha256 hex
```

**编码规则**（与 PRD 3.2.2 逐字一致）：UTF-8 字节串；每个顶层字段一行 `名字=len(字节数):值\n`；缺失 option 写 `名字=none\n`；列表字段先 `名字=count\n`，再逐条 `  [i] len:值\n`（`i` 从 0 起）；除明确写出的 TrimSpace 外不做 trim/大小写/空白归一化；字段顺序固定：

```
scheme=<len>:silphium-compression-key-v1
prompt_version=<len>:<PromptVersion>
model=<len>:<Model>
limit_runes=<len>:<十进制>
focus=<len>:<trim 后 focus> 或 focus=none
prev_hash=<len>:<sha256hex(Previous 原样字节)> 或 prev_hash=none
turns=<count>
  [0] <len>:<seq>\t<role>\t<TrimSpace(content)>
  ...
files=<count>
  [0] <len>:<file path>
  ...
```

- `len` 是值的 UTF-8 **字节数**（`len(s)`），十进制无前导零。
- `turns` 每值：`strconv.Itoa(turn.Seq) + "\t" + turn.Role + "\t" + strings.TrimSpace(turn.Content)`；`role` 取 `turn.Role` 原值（不映射）；`content` 取 `ReplayTurns` 库内原文（含 purged 占位符）。
- `focus`：`strings.TrimSpace` 后为空则 `focus=none`（与 `Prepare` 入口一致；`Compactor` 入口已 trim，函数内再 trim 一次幂等——**函数自身也做 TrimSpace(focus)**，避免调用方漏传）。
- `prev_hash`：**不做 TrimSpace**（PRD 3.2.2 / Q1 遗留）；空串 → `none`；非空 → `sha256(Previous 原始字节)` hex。
- `files`：`mergeFiles` 的输出（去重保序）原样；空切片与 nil 等价 → `files=0\n`。
- `input_hash`（存 `conversation_summary.input_hash` 与 `compression_cache.input_hash`）：同一编码的 turns 段 + files 段（不含 scheme/prompt/model/limit/focus/prev）的 sha256 hex——具体为 `turns=…\n  …\nfiles=…\n  …\n` 这段字节的 sha256。**用途与范围（M5/O10）**：仅 `kind='summary'` 行与 `compression_cache` 条目写 `input_hash`；`kind='stub'` 行 `input_hash` 恒 NONE（不调用 `inputHash`、不入缓存）；`input_hash` 是诊断列，**不是 `CacheKey` 的成分**（PRD 3.2.2 的 key 成分固定为 scheme/prompt_version/model/limit_runes/focus/prev_hash/turns/files，`input_hash` 不参与 key 计算）。

**测试向量（已用 Python 按上述编码逐字节算出，Go 单测据此断言）**：

向量 A（无 prev、无 focus、无 files；turns 两条，第二条带首尾空白——TrimSpace 后与不带空白等价）：

```
scheme=27:silphium-compression-key-v1
prompt_version=10:summary-v1
model=19:deepseek-v4.1-flash
limit_runes=4:2000
focus=none
prev_hash=none
turns=2
  [0] 13:1\tuser\t你好
  [1] 18:2\tassistant\t好的
files=0
```

（实际字节里 `\t` 是 0x09；`13`/`18` 为字节数）→ sha256 = `3522e0f586f6b3cd1a791ea5921bcf1d4ebd12401e739211dc36b8cc94dc6846`。
断言：`content="  好的  "` 的输入与 `content="好的"` 的输入得到同一 key。

向量 B（有 focus、有真实 prev=`上一版摘要`、3 轮含 `system`、2 个 files）：

```
scheme=27:silphium-compression-key-v1
prompt_version=10:summary-v1
model=19:deepseek-v4.1-flash
limit_runes=4:2000
focus=12:认证重构
prev_hash=64:2f008a5199ce9e8cc41be0fed64c3f94713ac0451a9bdfa935b69ce6dd8a9f52
turns=3
  [0] 30:1	user	先看 internal/auth.go
  [1] 39:2	assistant	已读，准备改 token.go
  [2] 21:3	system	系统提示
files=2
  [0] 16:internal/auth.go
  [1] 17:internal/token.go
```

其中 `prev_hash = sha256("上一版摘要") = 2f008a5199ce9e8cc41be0fed64c3f94713ac0451a9bdfa935b69ce6dd8a9f52`。
（向量 A/B 只适用于 `kind=summary` 的折叠请求；`kind=stub` 事件不计算 key、不写 `input_hash`/`cache_key`，M5。）
→ `CacheKey` = `21df184e2629597ea2c1de08fa000c8d3541d4e15a6fa5bafeca242a22faaee6`。
`inputHash(turns, files)`（turns+files 段）= `7bdcc9e7b5cbec0789cee28c717955a51c9f534a9620ae3265726bfc01116e5c`。
files 顺序对调 → `ff2460b71bbfbaeb009f9a5509696dfca3797d8d37c72195cd609494b8fb4a91`（不同，顺序敏感）。

向量 C（首尾空白）：向量 A 第二条 `content="  好的  "` 与 `content="好的"` 同 key；中部空白 `好 的` 不同。
向量 D（`prev_hash` 不做 TrimSpace）：`Previous="上一版摘要 "`（尾随空格）→ `prev_hash=sha256("上一版摘要 ")`，与向量 B 不同。


---

## 五、失败路径（逐条）

以下路径全部验证「任何东西都不许打断对话」：`Prepare`（event）只在 ctx 取消时返回 error，其余返回可发送的 `Result`。

| # | 失败 | 发生点 | 行为 | Result / 用户可见 | 库状态 | 版本号 |
|---|---|---|---|---|---|---|
| F1 | 读锁定版本失败（DB 断开 / 查询错） | `prepareEvent` 步骤 1 `LockedSummary` | logf，按未锁定继续；**只读不写**，本轮直接发送 `turns` 原文（不做事件，避免在不知道当前锁定的情况下写库）；`Note="读取锁定版本失败，按未压缩处理"` | `Version=0, Locked=false, Skipped=true`（不弹版本行，debug 可见） | 不变 | 不变 |
| F1b | legacy 尾行检测/补锁失败（B2） | 步骤 1 `LegacyTail` / `AdoptLegacyTail` | 检测失败同 F1（按未锁定、只读）；补锁事务失败（非冲突）：logf，**以当前锁定行/尾行只读发送**，本轮不发事件、不写库（不留半补状态，事务已回滚）；冲突走 F6 路径 | `Skipped=true` 或 `Conflict=true`，`Note` 记失败原因 | 不变（回滚） | 不变 |
| F2 | 摘要模型失败 → 主模型重试一次 → 仍失败 | `eventFold`（复用现有 `ask`/`MainModel` 阶梯，`compact.go:448-466`） | `penalize()` 进入/延长冷却（30s 起翻倍至 300s，现有 `penalize`/`paused`）；写 `fallbackSummary(middle)` 并 **锁定**（`kind=summary`，`Reason=compress`，`Fallback=true`）；不入缓存（M2） | `Fallback=true`，`noteSuffix` 追加 `兜底摘要`，沿用现有「这次是兜底摘要」行 | 新锁定行 v+1；旧行解锁；`compact_version=新 version`，reason=`compress` | +1 |
| F3 | 冷却期内（`paused() > 0` 且非 force） | `eventFold` 入口 | **事件式下改为：仍用确定性兜底摘要锁定**（不调模型），而不是旧 `fold` 的「返回 truncated → 按轮数截断」。原因：PRD 3.1.3 第 4 条要求兜底摘要同样锁定以保住压缩历史段稳定；若直接按轮数截断会**不产生锁定版本**，下一轮仍超预算 → 每轮都「事件」却无版本，时间线抖动。故冷却期内事件 = 直接写 `fallbackSummary` 锁定（`Fallback=true`），不调模型，不延长冷却（不 `penalize`）。这是对 PRD 3.1.3 第 4 条「进入冷却（`penalize`/`paused`）」的细化（见 §9 O6） | `Fallback=true`，`Note` 含「冷却中」 | 新锁定行 v+1 | +1 |
| F4 | 摘要超 `maxSummaryRunes()` | `eventFold` 缩短期 | 沿用现有 `Shrink` 重写一次，失败则 `truncateRunes` 硬截断（`Truncated` 语义 → `Note="摘要超过 N 字符，已截断"`）；**仍写锁定版本**；不入缓存（M2） | 同现有截断提示 | 新锁定行 v+1 | 行 version +1；`compact_version` +1 |
| F5 | `LockVersion` 写库失败（非冲突：DB 断开 / 查询错误 / 事务 THROW `version_conflict` 以外的非冲突错） | `eventOnce` | 走 PRD 3.1.3 第 4 条末句：**退回旧的按轮数硬截断**（`res.History = tail(emit(prev,turns).history, fallbackTurns)`，`digest=""`，`Truncated=true`，`Note=…+「摘要写不进库，退回按轮数截断」`，沿用 `compact.go:564-577` 的文案结构）；不产生锁定版本、不递增版本号；logf 错误 | `Truncated=true`；`reportCompact` 打印 `Note` | 不变（事务回滚） | 不变（`Version` 仍旧） |
| F5b | `version_conflict`（`$mx > $sv`，库被外部改过，B1 防御） | `eventOnce` | 视同 CAS 冲突（F6）：重读 `LockedSummary` + `SessionVersion` 后按 F6 步骤处理，至多一次；不写入 | 同 F6 | 不变 | 不变 |
| F6 | `LockVersion` CAS 冲突（另一终端先写了） | `eventOnce` | §4.5：重读 `LockedSummary` + `SessionVersion`（两数分开：行 version / `compact_version`）→ 已 ≤ B 直接发送（不再调模型，`Conflict=true`）；否则以新 `prev`/`sv` 至多重试一次；再冲突则以当前锁定行发送并标注跳过 | 打印 `另一终端已完成压缩（版本 vX→vY），本轮跳过`（dim，X/Y 为 `compact_version`）；`Result.Conflict=true`、`ConflictFrom/ConflictTo`、`Skipped/Note` 相应 | 不变（对方已写） | 不变，读到对方 `compact_version` |
| F7 | 并发 prune（M3）使 `compact_version` 变化 | `LockVersion`/`AdoptLegacyTail` `$expectSessionVersion` 检查 | THROW `recycle_conflict` → 视同 F6 冲突路径：重读当前锁定行（摘要仍在、`locked` 仍 true），以当前锁定行发送并按新 `to_seq` 估算是否 ≤ B；不写库、不再调模型。**M1 起 `$expectSessionVersion` 即启用**（M1 评审项）；M1 无回收 +1 代码故正常不触发，M3 接入即生效 | debug 行 `recycle conflict`；M3 起对 `原因: 回收` 走恢复提示 | 不变 | 不变 |
| F8 | 缓存写失败（M2） | `fold` 写 `compression_cache` 后 | 锁定成功即成功；logf，不报错；下一次同输入再调一次模型（PRD US11） | 无 | 锁定行照写 | +1 |
| F9 | 缓存命中路径条目异常（M2：content 空 / limit_runes 不符） | 读缓存 | 视为 miss 重算（PRD US11） | 无 | — | +1 |
| F10 | 迁移重放 | `ApplySchema` | 每条 `DEFINE FIELD IF NOT EXISTS` / `DEFINE INDEX IF NOT EXISTS` 重放为 NONE；3 条 UPDATE 带 `IS NONE` 守卫 → 0 行；`MIGRATE EXISTING ROWS` 只在字段首次创建时填旧行，重放 no-op；`DEFINE INDEX` 已存在 no-op | — | 零变化（US10 断言） | — |
| F11 | 事件后仍 > B（单轮超限 / 摘要到上限） | 事件结束 | 不递归、不再发第二次事件；`Note="已压缩但仍高于安全水位"`；下一轮 `Prepare` 若仍 > B 再触发（一轮至多一次事件） | dim 行含 Note | 已写锁定行 | +1 |
| F12 | `/compact --fresh` 时 `from_seq=1` 而 `turns` 含无摘要历史 | `PrepareFresh` | 与普通事件同一路径，仅 `Previous=""`（`prev_hash=none`）、`from_seq=1`、`StubMap` 不合并旧图；`supersedes=prev.ID`（若有）；新行 `version = MaxVersion+1`、`compact_version = SV+1`（B1） | 同事件行 | 新锁定行 | 行 version +1；`compact_version` +1 |
| F13 | legacy 尾行补锁（B2） | 事件前 `AdoptLegacyTail` | 成功：旧 locked 行解锁、尾行变锁定（`version=MaxVersion+1`、`kind='legacy'` 保留）、`compact_version += 1`、`reason='legacy'`，随后正常事件以新 `prev` 继续；`adopted=false`：重读；冲突：F6 路径 | 补锁本身无事件行；随后事件行显示新版本 | 见左 | `compact_version` +1（补锁）+ 事件的 +1 |

补充：F2/F3 的锁定行 `Model` 记 `"fallback"`（沿用现有 `store(..., "fallback", ...)` 的调用，`compact.go:466`）；F2 重试成功记 `MainModel`（现有 `ask` 返回的 `model`）；锁定行 `PromptVersion` 照写常量。

---

## 六、回退方案

### 6.1 `SILPHIUM_COMPACT_MODE=legacy` 的切换

- 开关只在启动时读一次（`compactModeFromEnv`，错误即启动失败并含变量名）；`Compactor.Mode` 决定 `Prepare` 走 `prepareLegacy`（现有 `Prepare` 函数体原样保留）还是 `prepareEvent`。
- `legacy` 下行为逐条对照 PRD 5.1：
  - `Prepare` 走现有渐进路径（每轮 `trimTools`、`split` 的 `budget/2`、`fold` 写摘要行）；忽略 `WatermarkPercent`；
  - 不读写 `compression_cache`（M2 代码以 `mode==event` 门控）；
  - 新写摘要行显式 `locked=false`、`version` **不写（NONE）**、`kind` NONE（PRD：「`version`/`kind` 只在新建行时可不写或 null」）——因为 0012 后列存在但为 option，旧 `AppendSummary` 的 `CREATE` 不带这些字段在 SCHEMAFULL 下合法（实测新建不写 option 字段为 NONE）；
  - `session.compact_version` 不递增（`AppendSummary` 不改 session；回收 +1 属 M3，届时 `legacy` 下回收仍递增——PRD US12）；
  - `--resume`/`--session` 不打印版本变更提示、横幅保持旧「已有摘要: …」文案；`reportCompact` 走旧分支；`/compact --fresh` 在 `legacy` 下解析但按普通 `force` 处理（或报错提示仅 event 支持——建议：`legacy` 下 `--fresh` 打印「legacy 模式不支持 --fresh」并退回普通 `/compact`，见 §9 O7）。
  - `legacy` 下 `LatestSummary` 仍按旧排序（`to_seq DESC, created_at DESC`），会把回填行当最新摘要用但忽略 `locked`。
- `legacy` 写的新行 `locked=false, version=NONE` 是 B2 补锁的识别标记（`WHERE locked = false AND version IS NONE`），因此 `legacy` 下新建行**必须**显式写这两个值（不能省略成 NONE 之外的其它状态）。

### 6.2 旧数据兼容

- 迁移 0012 在 `legacy` 与 `event` 下都执行（不依赖模式）；回填行 `version=1, locked=true, kind='legacy', locked_at=NONE`；`legacy` 模式写的新摘要行 `locked=false, version=NONE`，读取走 `LatestSummary` 旧排序，行为与 0.4.0 一致（只是行里多了 `locked=false`）。
- 从 `event` 切回 `legacy`：`event` 写过的锁定行 `LatestSummary` 仍会按 `to_seq` 排序取到（锁定行就是日期最新、`to_seq` 最新的行）；`locked` 被忽略；行为回到渐进式。
- 从 `legacy` 再切回 `event`（**B2 修正**）：`legacy` 期间写入的行 `locked=false, version=NONE`，可能 `to_seq` 大于旧 locked 行。`LockedSummary` 以「本会话 `to_seq` 最大」的行为准（§3.4）：若 legacy 尾行 `to_seq` 更大，**预算内直接返回该尾行做 `emit`**（不写库，历史不倒退）；**越界事件 / `/compact` 前**由 `AdoptLegacyTail` 一次条件更新把它补成 `locked=true`（`version=MaxVersion+1`、`kind='legacy'` 保留、`locked_slot=session`），旧 locked 行解锁，`compact_version += 1`（reason=`legacy`），随后按正常事件继续（新行 `version=MaxVersion+1`、`compact_version=SV+1`）。`legacy` 模式本身仍严格按 PRD 5.1 不写锁定字段（`locked=false` 由 `AppendSummary` 显式写入）。重复切模式幂等：再次 `legacy` 写行 → 再次切 `event` → 再补锁一次，规则相同。
- `conversation_summary` 旧行 `stub_map` 为 NONE：`LockedSummary` 解码为零值切片；`emit` 无 stub 命中。

### 6.3 上线顺序

1. 合入 0012（先 `make schema` / `silphium update --schema` 由用户执行；旧数据自动回填）；此时旧二进制仍可运行（新列全 option / 有 DEFAULT）。
2. 合入 M1 代码，默认 `event`；`SILPHIUM_COMPACT_MODE=legacy` 为回退开关。
3. M1 发布 0.5.0；先跑 `legacy` 回放写 `baseline.md`（PRD 8.1 / 00-sdlc「基线先行」），再跑 `event` 回放确认稳定率 100%。
4. M2（0013 + 缓存）在 M1 发布后单独开技术设计；M3（回收联动）随后。

---

## 七、测试设计

### 7.1 单测清单（`internal/compact`）

新增/修改文件：`compact_test.go`（`fakeStore` 改造）、新 `event_test.go`、新 `cache_test.go`。

`fakeStore`（`compact_test.go:18`）加：按现有 `rows` 加 `Locked`/`Version`/`Kind`/`LockedSlot`/`InputHash` 字段与 `sessionVersion int`；实现 `LockedSummary`（取 `rows` 中 `LegacyTailPending` 规则：最终 `Locked=true` 行与 legacy 尾行 `to_seq` 取大者，置标记）、`LegacyTail`、`AdoptLegacyTail`（CAS `expectLockedVersion`/`expectSessionVersion`，成功补锁、`sessionVersion++`）、`LockVersion`（CAS：检查当前 locked 行 version == `req.ExpectedVersion`、`sessionVersion == req.ExpectSessionVersion`，不符返回 `ErrLockConflict`/`ErrRecycleConflict`；`unlockErr`/`lockErr`/`conflictOnce` 失败注入；成功时旧行 `Locked=false`，追加新行 `Version=MaxVersion+1`，`sessionVersion++`，返回 `LockResult{Row, CompactVersion}`）；`LatestSummary` 保持旧行为；`SessionVersion` 返回 `sessionVersion`。`fakeSummarizer` 已有计数（`calls`）。

| 测试 | 覆盖 | 断言要点 |
|---|---|---|
| `TestEventLockOnceThenBytesStable` | US1 | 40 轮夹具（`compact_test.go:532` 的构造，Budget=800，Watermark=60）：首次 `before>800` 时恰好 1 次摘要调用；事件后 `after ≤ 480`（最新轮超限例外）；后续每轮 `Prepare` 的 `History`+`Summary.Content` 序列化字节完全相同；行 `version=1`、`compact_version=1`（`Result.Version=1`、`LockedRowVersion=1`）、`Locked=true` |
| `TestEventStubMapFrozenAcrossConfigChanges` | US2 | 预算 2000、8 段 3000 字 `role=tool` 轮（测试直接传 `Turn{Role:"tool"}`，不走 store）：首事件 `kind=stub`（若占位后 ≤ W）或 `kind=summary` 的 `StubMap` 冻结；随后 5 轮 + 改 `ToolKeepTurns`/`ToolStubRunes` 后 `Prepare` 的 `StubMap`/`History` stub 文本与 seq 集合不变；`to_seq` 之后轮次原样发送（`kind=summary` 情形） |
| `TestEventSecondEventSupersedesAndBoundary` | US3 | 继续到再次越界：新行 `version=2, supersedes=事件1 ID`；旧行 `locked=false` 且 `supersedes` 不变；`from_seq` 沿用 prev.FromSeq；`to_seq` 是切点前最后一轮；`to_seq+1` 是尾部首轮（无缺口）；`reason=compress`；`compact_version` 1→2 |
| `TestEventAfterRecycleVersionsDoNotRegress` | B1/O11 | fakeStore 在锁定行 v1 后模拟回收一次（`sessionVersion=2`，行仍 v1）→ 再事件：新行 `version=2`、`compact_version=3`（`Result.Version=3`、`LockedRowVersion=2`）；回收两次（sv=3）→ 新行 `version=2`、`compact_version=4`；再事件 `version=3`、`compact_version=5`；`compact_version` 永不回退 |
| `TestEventLegacyTailAdoptedBeforeEvent` | B2 | 预置 locked 行（legacy，v1，to_seq=10）与 legacy 尾行（`locked=false, version=NONE, to_seq=30`）：预算内 `Prepare` → `History` 按尾行 `to_seq=30` 截断（不写库、不调 `AdoptLegacyTail`、`LockedRowVersion=1`）；越界事件 → 先补锁（尾行 `locked=true, version=2, kind=legacy`，旧行解锁，`compact_version` 1→2，reason=legacy）再走事件（新行 `version=3`，`compact_version=3`）；`LegacyTailPending` 为 true 时预算内不写库 |
| `TestSplitAtWatermarkTable` | 4.4 | 表驱动：恰好 ≤ keepBudget；+1 轮超 budget 时停止；tool 边界后移；最新轮为 tool 时配对 assistant 必留；最新轮 > keepBudget 时尾部只留它 + Note；`keepBudget<0`；`n=1`；`middle` 空 → 走 stub 分支 |
| `TestEventFallbackLocksAndCoolsDown` | US11/3.1.3 | 摘要模型与主模型都失败：写锁定行 `Fallback=true`、行 version +1、`compact_version` +1、reason=`compress`；随后冷却期内再越界：不调模型、仍写锁定行（F3）；冷却过期后恢复调模型 |
| `TestEventLockFailureDegradesToTurnCount` | US11 | `fakeStore.lockErr` 注入：`Truncated=true`、`History` 为 `tail(…, fallbackTurns)`、`digest==""`、`Version`（`compact_version`）不变、行 version 不增、无 panic |
| `TestEventCASConflictReadsAndSends` | Q8/US14 | 模拟另一终端在 `Prepare` 读 prev 后写入新锁定行（行 v2、`compact_version=2`）：`LockVersion` 返回 `ErrLockConflict` → 重读（行 v2 / `compact_version=2`），估算 ≤ B → 不再调模型（`Summarizer.calls` 不变）、返回 v2 行内容、`Conflict=true`，`ConflictFrom=1, ConflictTo=2`（`compact_version`），`Version=2`、`LockedRowVersion=2`；估算仍 > B → 以 v2 为 prev 重试一次成功写行 v3、`compact_version=3`；再次冲突停止（至多 1 次重试）；若中间回收使 `compact_version=3` 而行仍 v2，重试后行 v3、`compact_version=4`（B1） |
| `TestEventFreshFromSeqOneNoPrevious` | Q2 | `PrepareFresh`：`from_seq=1`、`req.Previous==""`、`supersedes=prev.ID`、`StubMap` 按现配置重算（不吃旧图）、reason=`manual` |
| `TestEventUnderBudgetDoesNoWork` | US1 | 预算内：Summarizer 调用 0、不写库、`Skipped=true`、`emit` 结果与上一次一字节不差；`Extractor` 不调用；`Version` = 读到的 `compact_version`（不是行 version） |
| `TestEventSkipsTruncationOfStubRows` | §4.1 | prev 有 `ToSeq=41`、`StubMap{seq:35:...}`：`turns` 含 seq 35–45 → `History` 为 35（stub 文本）、42–45 原文（36–41 被摘要覆盖剔除）；`Before/After` 估算一致 |
| `TestWatermarkBoundary` | US12 | Budget=10000、Watermark=50 → 事件后 `after ≤ 5000`（除非超限并含 Note「已压缩但仍高于安全水位」）；`WatermarkPercent=0` → 默认 60 |
| `TestLegacyModeUnchanged` | US12 | `Mode=legacy`：现有 `compact_test.go` 全部用例（原样保留并重命名为 legacy 或加 `Mode: ModeLegacy`）——渐进路径、每轮 trim、`split` 半预算、不写锁定字段、不调 `LockVersion`、`Version=0` |
| `TestCacheKeyVectors` | US5 / §4.6 | 向量 A/B/C/D；无关字段变化 key 不变、敏感字段变化 key 变；`files` 顺序；空 `files`/空 `focus`/空 `prev` 编码；编码结果逐字节对照 |
| `TestFreezeStubsDeterministic` | S5 | 同输入两次相同、seq 升序唯一、stubText 与 `trimTools` 字面量一致、合并旧图时旧值优先 |
| `TestStubKindInputHashIsNone` | M5/O10 | `kind=stub` 事件写出的行 `InputHash` 为空（store 写 NONE）、`CacheKey` 为空；`kind=summary` 行两字段有值；`StubMap` 空时传空切片 `[]`（不走哨兵） |

### 7.2 store 集成测试（`internal/store`，带 `SILPHIUM_TEST_ENDPOINT`，`store_test.go:105` 的 `testStore` 模式）

| 测试 | 覆盖 |
|---|---|
| `TestMigration0012BackfillAndReplay` | US10：用 0012 之前的语句建表+3 行 summary，应用 0012 → 最新行 `version=1, locked=true, kind=legacy, locked_slot="session:x"`，其余 `locked=false`；`session.compact_version=1, reason=legacy`；未压缩会话 0；**再次应用 0012：对 summary（两次 UPDATE）与 session 的受影响行数均为 0**；同 `to_seq` 同 `created_at` tie-break 取 id 大者 |
| `TestMigration0013Replay` | 0013 两次应用后行数不变、索引/字段存在（`SchemaStatus` `Ready()`） |
| `TestLockVersionTransaction` | M1 第一步实验固化：成功路径 → 旧行解锁、新行锁定（`version=MaxVersion+1`）、`compact_version=SV+1`、返回 `LockResult`；stale `ExpectedVersion` → `ErrLockConflict` 且库状态不变（事务回滚）；`expectSessionVersion` 不符 → `ErrRecycleConflict`；**回收两次后（`compact_version=3`、locked 行 v1）事件 → 新行 v2、`compact_version=4`、不回退（B1）**；`kind=stub` 行 `input_hash` 为 NONE、`stub_map=[]` 空数组可插入（M4/M5）；`supersedes` 经 `type::record` 转换；唯一索引冲突测试（绕过 IF 直接 INSERT 第二行 locked）被拒 |
| `TestAdoptLegacyTailTransaction` | B2：legacy 尾行（`locked=false, version IS NONE, to_seq` 更大）→ `AdoptLegacyTail` 补锁成功（旧 locked 行解锁、尾行 `locked=true, version=MaxVersion+1, kind=legacy, locked_slot=session`、`compact_version+1, reason=legacy`）；重放/无尾行时 `adopted=false` 不写库；`expectSessionVersion` 不符 → `ErrRecycleConflict`；与 `LockVersion` 并发（先补锁后事件）`version` 连续 |
| `TestLockedSummaryPrefersLargestToSeq` | B2：同会话 locked 行 to_seq=10 与 legacy 尾行 to_seq=30 → `LockedSummary` 返回尾行、`LegacyTailPending=true`；无尾行时返回 locked 行、标记 false；`LegacyTail` 返回尾行 id |
| `TestLockedSummaryUnique` | 每会话至多一条 locked（索引强制） |
| `TestSchemaStatusRequiredFields` | `requiredFields` 新字段缺失时 `SchemaStatus` 报出（`schema_test.go` 加字段清单） |
| `TestPruneBumpsVersion`（M3，接口先定） | 回收幂等 +1、失败不 +1、`VersionBefore/After`；回收后再 `LockVersion` 不回退 `compact_version`（B1）；`last_sent_version` 与 `compact_version` 比较 |

### 7.3 CLI 测试（`internal/transport/cli/compact_test.go`）

| 测试 | 覆盖 |
|---|---|
| `TestReportCompactEventLine` | 断言输出含 `v2 锁定`（N = 锁定行 `version`）、`seq`、`水位 60%`、`发送估算`、`切点 seq`、`→`；stub 行含 `（工具占位）`；`noteSuffix` 含 `兜底摘要`/`缓存命中`（M2）；`Conflict=true` 时打印 `另一终端已完成压缩（版本 vX→vY），本轮跳过`（X/Y=`compact_version`） |
| `TestBannerLockedVersion` | `printSummaryBanner`：锁定行 → `锁定版本: v2 · seq 1–41 · …`；`compact_version=0` 或 `legacy` 不打印；`kind=stub` 横幅照常 |
| `TestHistoryStubWording` | `/history` 对 `kind=summary` 与 `kind=stub` 两种尾部文案 |
| `TestForceCompactParsesFreshAndNoCache` | `parseCompactArgs`：`/compact 聚焦` → focus、`/compact --fresh 聚焦` → fresh+focus、`/compact --fresh --no-cache`、`/compact --fresh`（无焦点） |
| `TestContextEmitsStubMap` | `App.context` 对锁定版本 `StubMap` 做替换，`digestOf` 在 `kind=stub` 无 prev 时返回 `""` |
| `TestContextVersionRecorded`（M1/M3接口） | `context` 后 `a.lastVersion == res.Version`（= `compact_version` 上下文版本，B1；不写库） |
| 现有 `TestUnderBudget…` / `TestOverBudget…` 等 | `Mode=event` 下适配（fakeStore 支持 LockedSummary）；`legacy` 副本保持原样 |

### 7.4 US1–US15 对应关系

| US | 覆盖测试 | 状态 |
|---|---|---|
| US1 | `TestEventLockOnceThenBytesStable`、`TestEventUnderBudgetDoesNoWork`、回放脚本（§7.5） | M1 |
| US2 | `TestEventStubMapFrozenAcrossConfigChanges`、`TestFreezeStubsDeterministic` | M1 |
| US3 | `TestEventSecondEventSupersedesAndBoundary`、`TestLockVersionTransaction` | M1 |
| US4 / US4a / US4b | M2：`cache_test.go` + `TestEventFoldCacheHit`（M1 只写 `CacheKey` 向量测试；`FromCache` 字段已留） | M2 |
| US5 | `TestCacheKeyVectors`（M1 可先写纯函数与向量） | M1 实现函数 / M2 集成 |
| US6 | `TestEventUnderBudgetDoesNoWork` + 锁定版本预置 5 轮 `Prepare`（Summarizer 计数 0） | M1 |
| US7 / US7b | M2/M3（`--fresh` 解析在 M1：`TestForceCompactParsesFreshAndNoCache`） | M2/M3 |
| US8 / US9 / US9b | M3（`TestPruneBumpsVersion`、`SessionVersion`） | M3 |
| US10 | `TestMigration0012BackfillAndReplay`、`TestLockVersionTransaction`、`Prepare` 预算内直接发送 legacy 行（含 B2 `TestLockedSummaryPrefersLargestToSeq`/`TestEventLegacyTailAdoptedBeforeEvent`） | M1 |
| US11 | `TestEventFallbackLocksAndCoolsDown`、`TestEventLockFailureDegradesToTurnCount`、`TestEventCASConflictReadsAndSends`（M2 的缓存失败项） | M1（缓存部分 M2） |
| US12 | `TestWatermarkBoundary`、`TestLegacyModeUnchanged`、`watermarkFromEnv`/`compactModeFromEnv` 错误信息含变量名（main 测试或 cmd 小测） | M1 |
| US13 | M3（`autoPrune` 排除） | M3 |
| US14 | `TestLockVersionTransaction` 并发子测、`TestEventCASConflictReadsAndSends`、`TestEventAfterRecycleVersionsDoNotRegress`、`TestAdoptLegacyTailTransaction` | M1 冲突/版本路径 / M3 回收路径 |
| US15 | 回放脚本 + `baseline.md`（§7.5） | M1 |

### 7.5 回放基准脚本与 `baseline.md`

- **位置**：`scripts/replay-compact.sh` + `cmd/replaycompact/main.go`（参照 `cmd/evalmem` 的独立小命令，或 `testdata/compact-replay/` 的脚本；不引入新依赖）。因为回放要经过 `App.context`/`Compactor.Prepare` 与 `core.wireMessages`，最简做法是在 `internal/transport/cli` 加一个 `_test.go` 里的 `TestReplayCompact`（构建 tag 或 env 门控，默认 `t.Skip` 除非 `SILPHIUM_REPLAY_OUT` 设置），用 `fakeSummarizer` 或可选真实模型。
- **两档**：40 轮（Budget 800 / 2000）与 32k 预算长脚本（如 400 轮，每轮 300 字模拟，Budget 32000）。
- **每轮 JSONL 字段**（PRD 7）：`turn_seq`、`compact_version`（本轮 `Prepare` 后 = `Result.Version`，即 `session.compact_version` 上下文版本）、`event`（`summary`/`stub`/`recycle`/`none`）、`compressed_history_hash`（压缩历史段序列化 sha256：摘要 system 消息 + 历史消息的 `core.wireMessages` 输出切片）、`compressed_history_tokens`（该段 `Estimate` 之和）、`estimate_tokens`（完整 wire 消息 `Estimate` 之和）、`summary_model_calls`（本轮计数）、`event_version`（US15 列名；= `Result.LockedRowVersion`，锁定行序号，便于对照 `conversation_summary.version`）。
- **压缩历史段取法**：`core.wireMessages(in, bg)` 输出里从含 `summaryHeader` 的 system 消息起、到当前用户行之前的部分；无摘要时从第一条历史起。
- **指标计算**：由 JSONL 按 PRD 7 公式（组内相邻 `compressed_history_hash` 相等对数 ÷ 总对数，`event != none` 轮次不计入组内、不与前一组配对）；变更次数、计费输入比（总 `estimate_tokens` ÷ 每轮全量重发历史的 `Estimate` 之和）。
- **M1 开工第一步**：`SILPHIUM_COMPACT_MODE=legacy` 跑 40 轮与 32k 两档（真实摘要模型或截断模型；记录配置与模型名），产出 `docs/design/compression-lifecycle/baseline.md`：稳定率、变更次数、计费输入比、摘要调用次数、模型与预算；不预设数值。随后 `event` 模式同脚本跑：稳定率 100%、调用次数 = 事件数。
- `baseline.md` 同时记录 M1 `event` 结果与 legacy 对比；若 32k 档与 delbina 口径差异大（pinned/recall 占比），注明。

---

## 八、工作拆分（M1 提交序列）

每个提交可独立合并/回退；每个提交后 `make check` 通过。

| # | 提交 | 改动文件 | 内容 | 回退 |
|---|---|---|---|---|
| C0 | 基线回放与 `baseline.md` | `internal/transport/cli/replay_compact_test.go`（或 `cmd/replaycompact/main.go` + `scripts/replay-compact.sh`）、`docs/design/compression-lifecycle/baseline.md` | 只加测试/脚本，`legacy` 模式实测写基线 | 纯增文件 |
| C1 | 迁移 0012 + store 字段与 `LockedSummary`/`LegacyTail`/`SessionVersion` | `schema/0012_context_lock.surql`（新）、`internal/store/summary.go`、`internal/store/context_lock.go`（新）、`internal/store/store.go`（Session/sessionRow/5 处 SELECT）、`internal/store/schema.go`、`internal/store/store_test.go`、`internal/store/schema_test.go` | 字段、回填、`LockedSummary`（B2 `to_seq` 最大优先 + `LegacyTailPending`）、`LegacyTail`、`SessionVersion`、`requiredFields`；`AppendSummary` 保持旧行为，但 `legacy` 写行显式 `locked=false`；`Summary` 加 `LegacyTailPending` 不落库标记 | 迁移只增列；代码回到 C0 |
| C2 | `LockVersion`/`AdoptLegacyTail` 事务 + store 集成测试 | `internal/store/context_lock.go`、`internal/store/store_test.go` | 事务语句组（B1 两套版本、`$expectSessionVersion` 始终启用、`MaxVersion+1`/`SV+1`）、`AdoptLegacyTail`（B2）、CAS 冲突、`ErrLockConflict`/`ErrRecycleConflict`/`version_conflict`、`LockResult`、`TestLockVersionTransaction`、`TestAdoptLegacyTailTransaction`、`TestLockedSummaryPrefersLargestToSeq`、`TestMigration0012BackfillAndReplay` | 删方法；C1 不回退（列无用但合法） |
| C3 | `compact` 事件式核心（纯函数 + 类型 + 分流） | `internal/compact/compact.go`（常量、字段、`Result`/`Summary`+`Stub`、`Prepare` 分流、`prepareEvent`（含 B2 补锁调用）、`eventOnce`、`eventFold`、`freezeStubs`、`stubText`、`splitAtWatermark`、`emit`、`conflict` 处理）、`internal/compact/prompt.go`（`PromptVersion`）、`internal/compact/compact_test.go`（`fakeStore` 含 B1/B2）、`internal/compact/event_test.go`（新） | `Mode` 默认 event；`legacy` 走原函数体；单测（不含缓存）：B1 回收后版本不回退、B2 尾行补锁/预算内不写库、stub 行 `input_hash` 空 | 单提交回退到 C2（CLI 尚未接新字段则编译须同步——C3 同时改 `cli` 适配器最小字段，见 C4） |
| C4 | CLI 适配与 `main` 配置 | `internal/transport/cli/compact.go`、`internal/transport/cli/memory.go`（`/history`）、`cmd/silphium/main.go`（`watermarkFromEnv`/`compactModeFromEnv` + 装配 + usage）、`internal/transport/cli/compact_test.go` | `reportCompact`/`noteSuffix`/`printSummaryBanner`/`forceCompact` 解析/`SummaryStore` 新方法/`digestOf`/`emit` 应用；环境变量；CLI 测试 | 回退 C4 则回到 C3 旧 CLI（若 C3 已改 `compact.Result` 字段，旧 CLI 仍编译，因字段只增） |
| C5 | `cache.go` 纯函数与向量（M2 前置） | `internal/compact/cache.go`（新）、`internal/compact/cache_test.go`（新）、`schema/0013_compression_cache.surql`（新，可延到 M2）、`internal/store/compression_cache.go`（新，方法签名+实现可延到 M2） | `CacheInput`/`CacheKey`/`inputHash`/`prevHash`、向量 A–D；0013 可随 C5 合入（M1 不读） | 纯增文件；不接 `fold` |
| C6 | 文档与回放验证 | `docs/design/compression-lifecycle/baseline.md`（event 结果）、`README`/usage 若有 | `event` 回放 100% 稳定、legacy 回归全绿 | — |

依赖：C1 → C2 → C3 → C4；C5 可并行于 C2/C3；C0 必须最先。

---

## 九、开放问题（待 owner 决定）

以下为技术设计中发现、PRD 未定死、需要 owner 拍板的点；本设计已给出默认做法，未决前按默认实现不阻塞。

| # | 问题 | 本设计默认 | 备选 | 影响面 |
|---|---|---|---|---|
| O1 | `conversation_summary.locked_at` 是否需要？PRD 3.2.1 字段表未列（任务说明点名提到「locked_at」但 PRD 表与 3.4 片段没有该字段），而 PRD 3.1.5 横幅要求「N 轮前锁定」 | 加 `locked_at option<datetime>`，锁定行写入时 `time::now()`；回填行 NONE（横幅不显示「N 轮前」）；横幅「N 轮前锁定」= 当前可回放轮次中 `seq > toSeq` 的轮数（`len(candidate)`，无需新字段；`LockedAt` 仅用于排查/未来展示） | 不加字段，横幅只用轮次数；或加字段但回填填 `created_at` | 0012 字段、横幅文案来源 |
| O2 | `compression_cache.scheme` 与 key `scheme` 行：PRD 3.2.1 表写「当前 "v1"」，3.2.2 写 key 的 scheme 值 `"silphium-compression-key-v1"` | 字段与 key 统一为 `"silphium-compression-key-v1"`（两处一致，少一套版本号） | 表字段存 `"v1"`、key 行存全串（需在表→key 之间映射，易错） | 0013 字段值、CacheKey | 
| O3 | `files` 入 key 依赖 `Calls`，但 `turn` 表不存工具调用（PRD 4.1 提「`compactTurns` 传 `Calls`」，`store.Turn` 无该字段，`compactTurns` 无数据源） | M1 不传 `Calls`（`files` 恒空）；`CacheInput.Files` 保留接口，M2 若仍无数据源则 key 恒含 `files=0` | M1 就给 `store.Turn` 加 `Calls`（需先决定工具调用落库，范围扩大） | 缓存 key 实际内容、M2 US5 的 files 项只能单测注入 |
| O4 | 事件后 `middle` 为空（切点落在最新一组）时是否仍写 `kind=stub` 锁定行（PRD 3.1.3「锁定 kind=stub 或不出事件，由技术设计选一种」） | 仍写 `kind=stub`（版本 +1），保持「越界即产生锁定版本」与版本时间线一致 | 不出事件，直接发送（省一次写；但越界轮无版本变化，`event=none` 与 >B 并存） | US1/US3 版本号断言、回放 JSONL `event` |
| O5 | ~~M1 是否就启用 `LockVersion` 的 `$expectSessionVersion` 检查~~ **已关闭（评审 M1：M1 启用）** | M1 启用（读 `compact_version` 一并传入；**无 `-1` 跳过分支**，§3.3/§3.4/§4.5 统一）；回填会话 v1 与锁定行 v1 一致、新会话 0 一致，无额外风险，M3 接入即生效 | — | 多终端/回收并发边界、M{1,3} 交接 |
| O6 | 冷却期内（摘要模型失败后）发生事件时，是「写兜底摘要锁定」（本设计默认）还是沿用旧「按轮数截断、不写锁定」 | 写兜底摘要锁定（不调模型，不延长冷却）；保住压缩历史段稳定与「一轮最多一次事件 = 至多一次模型调用” | 旧行为截断（不产生锁定版本，下一轮仍超预算反复事件） | US11、F3、回放事件数 |
| O7 | `legacy` 模式下 `/compact --fresh` 的行为 | 提示「legacy 模式不支持 --fresh」并退回普通 `/compact`（仍强制一次） | 静默按普通 `/compact`；或报错不执行 | CLI 文案、US12 |
| O8 | ~~`legacy` 期间写入的 `locked=false` 新摘要行不更新 locked 指针，切回 `event` 时 `LockedSummary` 指向旧行~~ **已关闭（评审 B2 必改，采纳方案 b）**：`LockedSummary` 以 `to_seq` 最大行为准（发现 legacy 尾行时以尾行作为 `prev`），预算内直接用尾行 `emit`（不写库），越界事件前 `AdoptLegacyTail` 一次条件更新把尾行补成 `locked=true`（`version=MaxVersion+1`、`kind='legacy'` 保留），旧 locked 行解锁，`compact_version += 1`；`legacy` 模式本身仍不写锁定字段（仅 `locked=false, version=NONE`） | 见 §3.3/§3.4/§6.2 | 方案 a（legacy 写行时即维护锁定字段，违反 PRD 5.1）/ 不补锁（历史倒退，已否决） | 模式切换边界、US12「legacy 回归一致」 |
| O9 | PRD 3.1.5 横幅「N 轮前锁定」与「模型 <name>」在 `kind=stub` 时 `Model` 字段沿用上一版的模型还是写空/写 `"stub"` | `kind=stub` 锁定行的 `Model` 沿用 `prev.Model`（展示连续）；`kind=summary` 兜底写 `"fallback"` | 写空并在横幅显示 `模型 -` | 横幅断言字段 |
| O10 | ~~`input_hash` 在 `kind=stub` 行的值~~ **已关闭（评审 M5/O10 采纳）：置 NONE** | `kind=stub` 行 `input_hash = NONE`（SQL 里 `IF $kind = 'stub' THEN NONE …` 强制）；`kind=summary` 行仍按 §4.6 计算；M2 的 `CacheKey`/`cache_key` 只对 `kind=summary` 产生，stub 行 `cache_key` 恒 NONE、不入缓存、不入 key（`CacheInput` 不含 input_hash 之外的 stub 信息；`input_hash` 仅作诊断列，不参与 key 计算——PRD 3.2.2 的 key 成分已固定，`input_hash` 不是 key 成分，M5 说的「key 的一部分」按「缓存条目字段的一部分」理解） | — | `conversation_summary.input_hash` 字段使用、M2 cache 表 |

| O11 | PRD 3.3.1 表格「`session.compact_version` 直接取新写入行的 `version`」与 B1 的「两套版本号」口径：回收后 `compact_version` 可以大于 `conversation_summary.version`，压缩事件写 `compact_version = SV+1`（不是新行 `version`）。PRD 文字需要同步一句（「无回收时两者数值相等；回收后 `compact_version` 独立递增」），以及用户可见 `v<N>` 取行 `version`、冲突提示/恢复检测取 `compact_version` | 本设计按 §4.5.1 两套版本号执行；**PRD 文本同步待 owner/评审确认**（00-sdlc 的变更管理：PRD 定稿后范围/语义变化先在决策记录写明） | — | PRD 3.3.1 一句话、横幅/事件行语义 |

> 说明：O1–O11 均不改变 PRD 已决的 Q1–Q8 结论；O3/O4/O6 是 PRD 明说「技术设计定」或未写到的实现选择，本设计已给默认值；O5/O8/O10 已由技术评审关闭（M1/B2/M5）；O11 是 B1 修正带来的 PRD 文字同步项，待 owner/评审确认。

---

## 十、技术评审处理记录

评审文件：`docs/design/compression-lifecycle/reviews/codex-tech-review.md`（技术设计 v1，7/10，需修订，2 个必改 B1/B2）。本轮按评审逐条修订为 **v2**。

| 项 | 级别 | 评审意见 | 处理 | 修改位置 |
|---|---|---|---|---|
| **B1** | 必改 | 回收 +1 后 `LockVersion` 用 `$newVersion = prev.Version+1` 并写 `session.compact_version`，回收两次后压缩会把 `compact_version` 回退（非单调） | **已改**：明确**两套版本号**——`conversation_summary.version` 是摘要行序号（新行 = 本会话 `MaxVersion+1`），`session.compact_version` 是上下文版本（压缩事件 = 读到的 `SV+1`，回收 = `SV+1`；不变量 `compact_version >= 锁定行.version`、`MaxVersion <= SV`）。回收后 `compact_version` 可大于 `prev.Version`；事务 SQL 改 `LET $newVersion = $mx + 1; LET $newCompact = $sv + 1;` 并以 `IF $mx > $sv { THROW 'version_conflict' }` 防御；`last_sent_version` 与恢复检测比较对象为 `compact_version`；`Result.Version` = `compact_version`、新增 `Result.LockedRowVersion`；事件行/横幅的 `v<N>` 取行序号、冲突提示 `vX→vY` 取 `compact_version`。旧口径「`compact_version` 直接取新行 version」废除。已在 SurrealDB 4.0.2 实测：`sv=3`（回收两次）、locked 行 v1 → 新行 v2、`compact_version=4`；再事件 → v3、`compact_version=5`。PRD 3.3.1 一句话语义同步列为 O11 待确认 | §2.1、§2.2、§3.1（`Result`）、§3.2（`LockRequest`/`LockResult`）、§3.3、§4.2、§4.5.1（新小节）、§5 F4/F5b/F6/F12/F13、§7（`TestEventAfterRecycleVersionsDoNotRegress`、`TestLockVersionTransaction`）、§8 C2/C3、§9 O11 |
| **B2** | 必改 | O8「legacy 不写锁定字段、切回 event 后 `LockedSummary` 指向旧行（to_seq 落后）」会让历史倒退 | **已改**，采纳方案 **(b)**：`LockedSummary` 以「本会话 `to_seq` 最大」为准——存在 legacy 尾行（`locked=false` 且 `version IS NONE`）且 `to_seq` 更大时返回尾行并置 `Summary.LegacyTailPending=true`（预算内直接用尾行 `emit`，不写库、不补锁，历史不倒退）；越界事件 / `/compact` 前调一次 `AdoptLegacyTail`（事务：尾行补 `locked=true`、`version=MaxVersion+1`、`kind='legacy'` 保留、`locked_slot=session`，旧 locked 行解锁，`compact_version += 1` reason=`legacy`），随后正常事件；新增 `LegacyTail` 查询与 `AdoptLegacyTail` 签名；`legacy` 模式本身仍严格不写锁定字段（仅显式写 `locked=false, version=NONE` 作为尾行识别标记）。已实测 `AdoptLegacyTail` 事务成功与重放（幂等）两条路径。O8 行标记已关闭；§6.2/§7（`TestEventLegacyTailAdoptedBeforeEvent`、`TestAdoptLegacyTailTransaction`、`TestLockedSummaryPrefersLargestToSeq`）、§8 C1/C2、§5 F1b/F13 同步 | §2.1、§3.1（`Summary.LegacyTailPending`）、§3.2、§3.3 步骤 1、§3.4（新 SQL/事务）、§5 F1b/F13、§6.1/§6.2、§7.1/§7.2、§8 C1/C2/C3、§9 O8 |
| M1 | 中等 | `$expectSessionVersion` 在 M1 是否启用两处不一致 | **已改**：统一为 **M1 启用**——§3.3/§3.4/§4.5 一律传读到的 `SessionVersion`（无/读不到为 0），删除「M1 传 -1 跳过 / M3 再接」分支；O5 行标记已关闭 | §3.2、§3.3、§3.4、§4.5（SQL 去掉 `$expectSessionVersion >= 0` 条件与 `-1` 说明）、§5 F7、§9 O5 |
| M2 | 中等 | `$newVersion` 与 `compact_version` 语义耦合 | **已改**：§2.1/§2.2 字段表分别写明「摘要行序号」与「上下文版本」的增长规则与不变量；§3.4/§4.5.1 给出两者在回收后的关系（`compact_version = 行 version + 回收次数`）；`LockResult{Row, CompactVersion}` 明确返回两个数 | §2.1、§2.2、§3.2（`LockResult`）、§4.5.1 |
| M3 | 中等 | `locked_slot` 唯一性保证需在 0012 草案写明 | **已改**：§2.4 说明 7 明确 `DEFINE INDEX IF NOT EXISTS conversation_summary_locked_slot … UNIQUE` 是本迁移最后一条语句，数据库层强制每会话至多一条 locked，并发插入第二条被索引拒绝并整事务回滚（实测报 `Database index … already contains`），事务内 `IF array::len(SELECT … locked = true) != 0 { THROW 'lock_conflict' }` 提供业务错误；§4.5 并发验证行一致 | §2.1（`locked_slot` 行）、§2.4 第 7 点、§4.5 |
| M4 | 中等 | `stub_map` 空形态：空数组 `[]` 直接传，不经哨兵 | **已改**：`stub_map` 传空切片 `[]` 直接赋值（`FLEXIBLE` 字段实测合法，解码为空切片）；`stub_map` 移出「`"NONE"` 哨兵」列表；§4.3 第 5 点同步；测试 `TestStubKindInputHashIsNone` 断言空切片路径。同时实测并记录 `supersedes` 字符串必须 `type::record($supersedes)` 转换 | §4.3 第 5 点、§4.5 SQL 与实测记录、§7.1 |
| M5 / O10 | 中等 | `kind=stub` 行的 `input_hash` 建议 NONE | **已改**：`kind='stub'` 行 `input_hash = NONE`（SQL 里 `IF $kind = 'stub' THEN NONE …` 强制，或 Go 侧不生成传 `"NONE"`，二选一以单测覆盖）；`cache_key` 恒 NONE；`input_hash` 是诊断列、**不参与 `CacheKey` 计算**（PRD 3.2.2 key 成分固定）；`kind='summary'` 行照旧计算；O10 行标记已关闭。§2.1 字段表、§4.6、§7（`TestStubKindInputHashIsNone`）同步 | §2.1、§4.5 SQL、§4.6、§7.1、§9 O10 |
| L1 | 轻微 | `LockedSummary` 签名与 §3.2 写法核对一致 | **已改**：三处签名统一——`LockedSummary(ctx, sessionID) (Summary, bool, error)`、`LockVersion(ctx, sessionID, req LockRequest) (LockResult, error)`、`AdoptLegacyTail(ctx, sessionID, expectLockedVersion, expectSessionVersion int) (LockResult, bool, error)`；§3.3 中 `LockRequest` 字段名统一（`ExpectedVersion`/`ExpectUnlock`/`ExpectSessionVersion`）；删除 §4.5 里重复的 `LockResult` 定义，指向 §3.2 | §3.2、§3.3、§3.4、§4.5 |
| L2 | 轻微 | `Result` 新字段在 §3.1 与 §4 的命名/类型大小写一致 | **已改**：`Result` 字段清单集中一处（`Version`、`Locked`、`Watermark`、`FromCache`、`Kind`、`Stubbed`、`LockedRowVersion`、`Conflict`、`ConflictFrom`、`ConflictTo`），§4.5 冲突路径引用同一组名字 | §3.1、§4.5、§7.1（报告行）、§7.3 |
| L3 | 轻微 | `MIGRATE EXISTING ROWS` 写法与 0005/0006 一致 | 不改（评审确认已实测、保留） | §2.2、§2.4 |
| L4 | 轻微 | saga 后备方案的 `WHERE compact_version < $new` 与 B1 一致 | **已改**：后备 saga 条件改为 `WHERE compact_version = $sv`（比较 `compact_version`，非摘要行 `version`），并注明失败注入覆盖「回收后 `compact_version > prev.Version`」与「legacy 尾行补锁中途失败」；§9 O8 行 / §7 后备 saga 条件同步 | §4.5 结论段 |

**v2 新增的实测记录**（SurrealDB 4.0.2 + surrealdb.go v2.0.1）：

1. 回收两次后（`compact_version=3`、locked 行 `version=1`）执行 `LockVersion` 事务：新行 `version=2`、`compact_version=4`；再事件 `version=3`、`compact_version=5`（B1）。
2. `AdoptLegacyTail` 事务：legacy 尾行补锁成功（`version=MaxVersion+1`、`kind='legacy'`、`compact_version+1`、reason=`legacy`）；重放（`$adopted` 长度 0）THROW 回滚、幂等（B2）。
3. `stub_map: []` 空数组与 `[{seq:3,text:"stub"}]` 对象数组在 `FLEXIBLE` 字段上正确落库；`input_hash` 传 `NONE` 正确为空（M4/M5）。
4. `supersedes` 字符串需 `type::record($supersedes)`（直接赋值报 `Could not cast`）。
5. `LockVersion`/`AdoptLegacyTail` 中 `$sv != $expectSessionVersion`（不再有 `>= 0` 条件）与 `$mx > $sv` 防御抛错均已验证可触发并回滚。

**遗留**：O11（PRD 3.3.1 文字与两套版本号口径同步）为本轮 B1 修正引出的 PRD 文档同步项，待 owner/评审确认后对 `01-product-design.md` 做一句话修订（本任务范围只改 `02-technical-design.md`，未动 PRD）。其余开放问题 O1–O4、O6、O7、O9 维持 v1 默认。
