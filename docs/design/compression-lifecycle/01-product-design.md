# 压缩生命周期管理：产品设计（PRD）

记录日期 2026-12-24。修订：2026-12-25（v5，按技术设计 O11 同步两套版本号口径：`conversation_summary.version` 为行序号、`session.compact_version` 为上下文版本；引出自技术评审 `reviews/codex-tech-review.md` B1 与 `02-technical-design.md` v2，处理记录见该文件第十节；v4，owner 批准关闭 Q4–Q8 并定死 Q8 实现细节，同时修正第三轮评审 `reviews/codex-review-round3.md` 的 5 处非阻塞残留；v3 按第二轮 `codex-review-round2.md` N1/N2 与 N3–N5 修订；v2 按第一轮 `codex-review.md` 修订；三轮处理记录见文末附 B/附 C/附 D）。状态：**产品设计稿 v5（v4 评审 9/10 可进入技术设计；v5 仅按技术设计 O11 做版本号措辞同步，不改变已决 Q 结论）**。

本文把 silphium 从「网关层压缩工具输出」的小工具，推进到「**应用层主动管理上下文缓存生命周期**」的系统：
压缩逻辑从渐进式改为事件式（第一层）、压缩结果写入 SurrealDB 成为内容寻址的可复用缓存（第二层）、
会话回收与压缩版本号显式联动（第三层）。技术方案、接口签名与迁移细节留给后续的 `02-technical-design.md`；
本文只写问题、范围、产品行为、与现有代码的映射、验收和开放问题。

**术语边界（v2 统一，全文按此用词）**：

- **压缩历史段**：应用层发给模型的消息序列中，从「摘要 system 消息（若有）」开始、到「当前用户输入之前」为止的部分，即摘要消息 + 历史 turn 消息（含冻结的 stub、回收占位符）。它由本方向的锁定版本决定，是本方向承诺字节稳定的对象。
- **完整请求前缀**：一次模型请求从第 1 个 token 起的全部内容。除压缩历史段外，还包括 `core.wireMessages` 中排在摘要之前的 pinned 记忆与每轮召回的 recall 背景、system prompt、tools 定义，以及网关层 `internal/compress` 的二次压缩。**本方向只保证压缩历史段稳定，不保证完整请求前缀**（见二、Non-goals 与 Q4/Q5）。
- 外部案例只有 owner 给的描述，仓库里没有源码，按描述引用、不展开细节：**delbina** 在 32k 预算下实测滑动窗口的计费输入是全量历史的 1.08 倍、事件式 0.57 倍（口径是完整计费输入，不是压缩历史段）；**Helios** 的「上下文生命周期信号」指应用层即使不控制上游引擎，也要在上下文变化时显式留下信号。

---

## 一、问题陈述

### 1.1 现状：渐进式压缩每轮都在改压缩历史段

查现有代码（`internal/compact/compact.go`、`internal/transport/cli/compact.go`），当前 `Compactor.Prepare` 每次请求都完整重跑一遍决策：

1. 读 `LatestSummary`（`compact.go:310`），把窗口定为 `to_seq` 之后的轮次（`after(turns, prev.ToSeq)`）。
2. 估算超预算后先 **`trimTools(window)`**（`compact.go:351`、`613`）：把「不在最新 `ToolKeepTurns` 轮内且超过 `ToolStubRunes`」的工具输出换成一行 stub。**这个结果不落库**——预算内返回 `res.History = trimmed`，下次请求重新算。而 `len(window)` 每轮都在变，今天被保留在保护窗口里的工具输出，几轮后就会被替换成 stub：**早已发出去的历史消息字节变了**。
3. 工具裁剪仍不够时 `split(trimmed)`（`compact.go:363`、`643`）：尾部按 `budget/2` 保留原文，切点随窗口增长每轮前移；中间段交给 `fold`（`compact.go:419`），请求里带 `Previous = prev.Content`（`compact.go:445`）让模型「合并上一版摘要」。模型每次重新生成措辞，**摘要文本在连续请求间不保证一致**；滚动链只保证内容连续，不保证字节连续。
4. 就算这次只走到「剪工具输出就回到预算内」，`Prepare` 直接返回、不写 `conversation_summary`；下一次请求又从头估、从头剪。

结论：**压缩历史段里任何已发送消息的字节变化，都会让基于该段的上游提示词缓存（prompt cache / prefix cache）失效**。
现状下压缩历史段在「增长到下一次触发」的整个过程中都可能漂移，上游缓存命中率天然上不去；
而每轮重算、重摘要还额外花掉摘要模型调用。delbina 的实测把这件事量化成钱：滑动窗口计费输入是全量历史的 1.08 倍，事件式只要 0.57 倍（口径是完整计费输入）。

### 1.2 压缩结果没有被当成缓存条目

`conversation_summary` 现在是摘要的**审计链**（append-only，靠 `Supersedes` 串联，`internal/store/summary.go`），不是**可复用的压缩缓存**：

- 同一段原始历史再次需要压缩时（重开会话、重建摘要链、旧会话升级后首次压缩），没有任何东西拦在 `Summarizer.Summarize` 前面，会再调一次 `SILPHIUM_EXTRACT_MODEL`。
- 模型有随机性：同一历史两次压缩文本可能不同，换一次就换一个压缩历史段。
- 恢复会话读到的只是「最新一条摘要」，没有「这份结果当时锁住了什么边界」的明确语义。

### 1.3 回收静默改写上下文

`SILPHIUM_PRUNE_AFTER=168h` 到期后 `PruneSessions` → `pruneSession`（`internal/store/store.go:388`）会把 `turn.content` 换成 `[已释放 YYYY-MM-DD，原 N 字]` 占位符并盖 `purged_at`（`purgeTurns`，`store.go:473`），会话标记 `archived`（`archiveSession`，`store.go:490`）。这改变了「模型看到的历史」：

- 回收前的压缩历史段（原始正文 + 锁定摘要）与回收后的（占位符 + 锁定摘要）不同，**旧的缓存预期必然落空**；
- 但系统里没有任何持久化信号说明「这个会话的上下文变过」。用 `--session <id>` 打开一个已回收会话（`SessionByRef` 不过滤 `archived`）时，程序不知道这是冷启动，按热会话的假定继续走，既得不到命中，也说不清为什么不命中。`--resume` 走 `LatestSession`（过滤 `archived = false`），本来就不会选中已回收会话。

### 1.4 目标

1. **事件式**：只在越过预算时一次性压缩到安全水位并**锁定**；两次事件之间，**压缩历史段**字节级稳定（完整请求前缀不在承诺内，见术语边界与 Q4/Q5）。
2. **可复用缓存**：同一段原始历史（同规范化输入、同 prompt 版本、同模型、同字数上限、同焦点、同文件列表）的压缩文本以内容哈希为 key 存在 SurrealDB，第二次直接取出，不再调摘要模型，且字节一致。
3. **生命周期显式联动**：会话回收与压缩事件递增并记录该会话的上下文版本号；打开已有会话（`--resume` 或 `--session <id>`）时检测到版本变更就明确放弃旧压缩历史段的缓存预期，提示用户。

---

## 二、范围、优先级与非目标

优先级按 owner 给定顺序：**第一层 → 第二层 → 第三层**，每层独立可发布、可回退。

| 层 | 内容 | 优先级 | In scope | Non-goals（本期不做） |
|---|---|---|---|---|
| 第一层 事件式锁定 | 越预算 → 一次压到安全水位 → 写 `conversation_summary` 锁定版本；事件间只读锁定版本与之后的新 turn | P0（先做，改动最小） | `compact` 决策流程、锁定字段 schema/迁移、`stub_map` 冻结、CLI 展示与 `/compact`、测试 | 改摘要八段式 prompt 文本、换 tokenizer、改预算估算公式 `Estimate`、改 `split` 以外的历史组装顺序 |
| 第二层 压缩缓存 | 新增 `compression_cache` 表；内容哈希 key → 压缩文本 value；命中跳过摘要模型 | P1 | 缓存表与迁移、规范化哈希（含生成参数）、读写/命中统计/GC、恢复与重建路径 | 跨用户共享、把模型原始响应（tool call 等）缓存、分布式缓存、缓存压缩前记忆抽取结果 |
| 第三层 回收联动 | 回收/压缩时维护 `session.compact_version`；打开已有会话检测变更并提示；版本号可见 | P2（长期方向的第一步） | 版本号字段与递增、prune 写入与幂等语义、`autoPrune` 排除目标会话、恢复检测与提示、测试 | 真正控制上游引擎的缓存淘汰、回收与淘汰策略自动联动（只留接口位置） |

**明确不在本项目范围**（Non-goals）：

- 不改网关层工具输出压缩（`internal/compress/`、`CompressRequest` / `CompressAnthropicRequest` / `CompressResponsesRequest`）；它与 `compact` 的关系见 `docs/requirements-review-cross.md`，本方向只管应用层历史组装。
- **不改变 `core.wireMessages` 的消息顺序**，不把每轮变化的 pinned/recall 动态注入移出压缩历史段之前，也不改 system prompt、tools 定义；完整请求前缀的稳定性不是本期目标。
- 不引入或依赖任何上游厂商的显式 cache API（只靠「压缩历史段稳定」吃到上游自动前缀缓存的部分命中）。
- 不做多用户、不做 SQL、不自动采纳记忆候选（沿用 `AGENTS.md`）。
- 不改变 `SILPHIUM_CONTEXT_BUDGET` 的含义（仍是「历史 token 预算 = 触发阈值」），不改变 `SILPHIUM_PRUNE_AFTER` 的默认值与回收动作顺序（导出 → 摘要 → 释放 → 归档）。
- 不做「从回收导出文件恢复会话」；回收后的 session 仍只能看占位符，原文在 JSONL 备份里。不改变 `--resume` 只恢复活跃会话（`archived = false`）的既有语义。

---

## 三、产品行为

### 3.1 第一层：事件式压缩与锁定版本

#### 3.1.1 名词与数据口径

- **预算 B**：沿用 `SILPHIUM_CONTEXT_BUDGET`，默认 `8000`（历史估算 tokens，`Estimate = 字符数/3`，`compact.go:64`）。
- **安全水位 W**：一次事件后希望落到的高度，`W = floor(B × watermark% / 100)`；`watermark%` 默认 **60**，可配置（范围 10–95，必须 `< 100`）。W 留出一段「增长余量」（默认 0.4B），让下一次事件不是下下轮就来。
- **可回放轮次**：与 `Store.ReplayTurns`（`internal/store/summary.go:128`）一致——`interrupted = false` 的轮次，按 `seq ASC`，**包含 `purged_at` 已被释放的占位符轮次**（它们仍是可回放的行；拦截的是 `--resume` 之外的 `interrupted`）。`turn.ID`、`session`、`created_at`、`model`、`usage`、`memories` 不进入压缩判断。
- **压缩事件**：一次上下文从「超出 B」变为「写入新的锁定版本并回到 ≤ W」的过程。**一次事件 = 至多一次摘要模型调用**（失败阶梯里的主模型重试/降级算同一事件内，沿用现有 `fold` 的阶梯，`compact.go:419`）；纯工具占位的 `kind=stub` 事件不调摘要模型。
- **锁定版本**：`conversation_summary` 上的一条记录（字段见 3.4），带会话内单调递增的 `version` 与 `locked = true`。它冻结三样东西：
  1. **摘要正文** `content`（覆盖 `from_seq..to_seq`；`kind=stub` 时沿用上一版 `content`，没有则为空串）；
  2. **工具占位符** `stub_map`：`seq → stub 文本` 的冻结快照（若有）；**它只属于锁定版本，不进入 `compression_cache`**（见 S5 与 3.2.1）；
  3. **覆盖边界** `to_seq`：`seq ≤ to_seq` 的历史此后一律用本版本的「摘要 + 冻结占位」表示；`seq > to_seq` 的轮次按原文发送，**不再每轮重新判断该不该剪**。
- **逐字尾部**：`to_seq` 之后新产生的轮次，原样发送（工具输出也不剪），直到下一次事件把它们中的一部分折进新版本。
- **占位符与原文**：`purged_at` 轮次在 `turn.content` 里已经是占位符字符串，对后续事件而言它就是原文；折叠进摘要时只作为「已释放占位符历史」参与（不再有原语义），`to_seq` 正常覆盖它们，**不跳过、不形成边界空洞**。


#### 3.1.2 何时触发

每次组装上下文（`App.context` → `Compactor.Prepare`）时：

1. 取当前会话的锁定版本（`locked = true`；没有则视为未压缩）。
2. 估算本次要发送的历史 = 锁定版本摘要估算 + `to_seq` 之后全部可回放轮次（无锁定版本时就是全部可回放轮次）的估算；已锁定轮次的占位符用 `stub_map` 中的文本计入估算。
3. **估算 ≤ B**：不发事件、不调摘要模型、不裁剪、不改历史；直接发送。这保证事件间隔内**压缩历史段**不变。
4. **估算 > B**：发一次压缩事件。
5. 例外：用户显式 `/compact` 时**强制**发一次事件（`force = true`），不看预算；仍压到 ≤ W（能压多少压多少，见 3.1.4）。

`SILPHIUM_CONTEXT_BUDGET` 仍是唯一的自动触发阈值，不新增「事件间隔」「最小轮数」之类阈值。事件式与渐进式的差别不在触发点，而在**触发后做什么、以及不触发时什么都不做**。

#### 3.1.3 事件里做什么、压到多少

事件以当前锁定版本 `prev` 为起点，**候选段 = `after(turns, prev.ToSeq)`**（没有 `prev` 时为全部可回放轮次；与现有 `Prepare` 的 `after(turns, prev.ToSeq)` 一致，避免边界空洞）。所有裁剪与切点都只作用于候选段，绝不回头改 `to_seq` 及以前的已冻结内容。一次事件在**一个逻辑步骤**里按代价从低到高完成：

1. **冻结工具占位（不花 LLM）**：对候选段按**事件发生时**的 `ToolStubRunes` / `ToolKeepTurns` 配置做一次确定性占位，产出 `stub_map` 草稿。
   - 判定沿用现有 `trimTools` 的两条件（`compact.go:613`）：`role == "tool"`、`rune 数 > ToolStubRunes`、且不在候选段最新 `ToolKeepTurns` 轮内；stub 文本由单一纯函数生成，现为 `[工具输出已省略 N 字符，可用 search_turns 取回]`（`N` 为该 turn 原文 rune 数）。
   - `stub_map` 规范化：按 `seq` 升序、每个 `seq` 至多一条，不做任何哈希；存为 `[{seq:int, text:string}, ...]`。同一配置同一候选段必须产出完全相同的数组。
   - 该快照写入锁定版本后**不再因之后的配置变化而重算**；`ToolStubRunes`/`ToolKeepTurns` 改大改小只影响下一次事件的候选段；`/compact --fresh` 按当时的配置对全量历史重新生成 `stub_map`（产生新版本 `v+1`）。
   - 若「`prev` 摘要 + 冻结占位后的候选段（估算）」已 **≤ W**，直接锁定一个 **`kind=stub` 版本**：不调摘要模型，`content` 沿用 `prev.Content`（无则为空串），`to_seq` 取候选段末轮 seq（或把全部候选段视为「已占位」边界；实现细节由技术设计定，产品要求：下一次请求必须用同一 `stub_map` 发送，且不再重算）。`kind=stub` 版本**只写 `conversation_summary`，不写 `compression_cache`**。
2. **折叠中间段（摘要模型调用）**：否则按水位选切点：
   - **草稿估算**用 `trimTools` 占位后的候选段。新增切点函数 `splitAtWatermark(trimmedCandidate, keepBudget)`，其中 `keepBudget = W − Estimate(摘要)`（摘要估算按当前上一版 `content` 或预估上限）。它替换现有 `split` 里写死的 `budget()/2`（`compact.go:643`）；边界规则保留并明确：
     - 从最新一轮往回累加，直到再加一轮会超过 `keepBudget`；
     - 切点不能落在 `role == "tool"` 的行上：若切点处的下一行是 tool 结果，向后移动到下一个 user/assistant 边界（与现有 `split` 的 `turns[i].Role == "tool"` 规则一致，`compact.go:655-658`）；
     - **硬约束：最新一轮必须留在逐字尾部**。若最新一轮本身是 tool 结果，它连同其配对的前一条 assistant（call）一起保留在尾部，不允许被 tool 边界规则推入中间段；若最新一轮的估算已超过 `keepBudget`，则尾部只保留它（及配对 call），结果允许 > W 但尽量 ≤ B，并在 `Result.Note` 说明「已压缩但仍高于安全水位」（3.1.4）。
   - 中间段 = 候选段里切点之前的部分（若为空则无摘要可写，视同已是 stub 情形，锁定 `kind=stub` 或不出事件，由技术设计选一种并保证行为一致）。
   - 折叠请求沿用现有格式：`Previous` 传上一版完整 `content` 合并、`Focus` 最高优先级、`Limit = maxSummaryRunes()`（`maxSummaryRunes` 仍按现有规则由 `budget()` 派生：`DefaultMaxSummaryRunes = 2000`、`budget*3/2`、下限 `minSummaryRunes = 200`，`compact.go:229-240`；水位不改变 `maxSummaryRunes`）、`Files` 为 `mergeFiles(previousFiles(prev.Content), filesFromTurns(middle))`（`compact.go:420`）。摘要文本**一次定型**。
3. **写锁定版本**：新增 `conversation_summary` 行：`version = 当前最高版本 + 1`、`locked = true`、`kind`（`summary` | `stub`）、`from_seq`（增量事件沿用 `prev.FromSeq`，与现有 `store` 的逻辑一致，`compact.go:545-548`；无 `prev` 时为中间段首 seq）、`to_seq`、`content`、`stub_map`、`input_hash`、`prompt_version`、`cache_key`（第二层，命中/写入时有值）、`watermark_pct`；把该会话旧的 `locked=true` 行置 `locked = false`（行保留，作审计链）。**`Supersedes` 规则**：
   - 普通增量事件：`supersedes = prev.ID`（与现有 `fold`→`store` 的 `row.Supersedes = prev.ID` 一致，`compact.go:557`）；
   - `/compact --fresh`：`supersedes = prev.ID`（当前锁定行），`from_seq = 1`，`to_seq` 为本次切点；
   - 所有旧行（含被替换的 `locked=false` 行）保留其原有 `Supersedes`，链条完整可回溯。
4. **失败阶梯不改**：摘要模型失败 → 重试主模型一次 → 仍失败写确定性兜底摘要（`fallbackSummary`）并进入冷却（`penalize`/`paused`）；**兜底摘要同样锁定**（写 `conversation_summary`、`version+1`、`compact_version+1`，确定性保住压缩历史段稳定，但不入缓存）；用户可见的 `fallback` 标记保留。摘要超过 `maxSummaryRunes()` 时的收缩路径（`Shrink` 重写或硬截断，`compact.go:471-489`）**不入缓存**（结果不是主请求的原样输出）；仍写锁定版本（若模型重写成功且 ≤ 上限）。若摘要连库都写不进（`Store` 报错，`compact.go:564`），退回旧的按轮数硬截断并提示（`compact.go:386`），**不产生锁定版本、不递增版本号**（任何东西都不许打断对话）。

#### 3.1.4 压不到水位怎么办

- 单条最新轮次本身就超过 `keepBudget`；或摘要已达字数上限（`maxSummaryRunes()`）而剩余段仍放不下：事件**只做一次**，不再循环调用模型；结果允许 **> W 但尽量 ≤ B**，`Result.Note` 说明「已压缩但仍高于安全水位」。
- 如果一次事件后仍 > B（极端情况），不立刻再发第二次事件（避免连续调用）；下一轮正常请求时若仍 > B 会再次触发——产品上接受「一轮最多一次事件」，技术设计需保证同轮内不会递归触发。
- 「最新一轮（含其配对 tool call）必须保留在尾部」是硬约束；一条都不留会导致模型看不到当前问题。

#### 3.1.5 锁定版本如何可见、如何被下一次事件更新

用户可见的四处：

1. **事件发生时**一条 dim 行（复用 `reportCompact` 的位置，`internal/transport/cli/compact.go:57`），在现有文案上加版本与水位。以下数字为**示意格式，非验收数字**（实际值随输入变化；验收断言的是「出现版本、水位、切点、估算 before→after」这些字段与 after ≤ W 的不等式，不是具体数字）：
   ```
   上下文压缩：v2 锁定，seq 1–41（本次 12 轮）→ 摘要 1450 字符，发送估算 9,200 → 4,380 tokens（预算 8000，水位 60%），切点 seq 42
   ```
   只剪工具时（`kind=stub` 的 `after = 上一版摘要估算 + 候选段占位后估算`，无模型调用）：
   ```
   上下文压缩：v1 锁定（工具占位），3 段工具输出 → stub，发送估算 9,100 → 4,700 tokens（预算 8000，水位 60%）
   ```
   兜底/缓存命中在现有 `noteSuffix`（`compact.go:74`）里追加 `兜底摘要` / `缓存命中`。
   （v5：本条的 `v<N>` 取锁定行 `conversation_summary.version`，是行序号；`session.compact_version` 在回收后可能更大，见 3.3.1 两套版本号规则。）
2. **`--resume` / `--session` 启动横幅**（`printSummaryBanner`，`compact.go:152`）：
   ```
   锁定版本: v2 · seq 1–41 · 3 轮前锁定 · 模型 deepseek-v4.1-flash · 焦点: 无
   ```
   （同样为示意，验收断言字段：`锁定版本: v<N>`、`seq <from>–<to>`、`模型 <name>`、`焦点: <focus|无>`。`v<N>` 为锁定行 `version`（行序号），见 3.3.1 两套版本号规则。）
   旧文案「已有摘要: seq …」保留语义，升级为版本文案。`compact_version` 为 0/NONE 时横幅不显示本行（会话未锁定过），**不显示 `v0`**。
3. **`/history`**：末尾提示从「seq ≤ N 的轮次已被压缩进摘要」改为「seq ≤ N 的轮次已被锁定版本 v2 覆盖，原文仍可用 search_turns 检索」。`kind=stub` 时文案为「seq ≤ N 的轮次已锁定（工具占位）」，不宣称「摘要覆盖」。现有 `/history` 取 `Compactor.Latest`（`memory.go:581`），改为取当前锁定版本。
4. **`silphium sessions`**（可选，随第三层一起）：状态列显示 `v2`（`archived` 显示 `已回收`）；`compact_version` 为 0/NONE 时显示 `-`，不显示 `v0`。

更新规则：

- 只有**下一次压缩事件或回收动作**能产生 `v+1`（修正 v1 的绝对表述：不仅是「下一次事件」，回收也会 +1，见 3.3）。压缩事件从当前锁定版本的 `to_seq` 之后取新轮次（`after(turns, prev.ToSeq)`），把上一版摘要作为 `Previous` 一并合并，写新行并把旧行 `locked=false`。
- 事件之间**没有任何东西会改锁定版本**：预算没超就一个字节都不动；不重算 `trimTools` 的适用集合；不重新 `split`；不重新摘要；改 `ToolStubRunes`/`ToolKeepTurns` 也不改已冻结的 `stub_map`。
- 版本号**按会话单调递增**（从 1 开始；0/NONE 表示从未锁定）；`LatestSummary` 的读取口径在 `event` 模式下改为「`locked = true` 的那一条」（每会话至多一条，技术设计需加唯一性保证/应用约束）；`legacy` 模式沿用旧排序（`to_seq DESC, created_at DESC`，见 5.1）。

#### 3.1.6 手动命令

- **`/compact [焦点指令]`**（已有，`forceCompact`，`compact.go:90`）：显式发一次事件，强制忽略预算；走同一套锁定流程（`kind=summary` 或 `kind=stub`），新版本 `v+1`，`compact_version_reason = 'manual'`，`focus` 记录进版本行并计入缓存 key。无焦点时 `focus = ""`（不沿用上一版焦点，保持现状语义）。
- **`/compact --fresh [焦点指令]`**（本方向新增，方案见 Q2）：丢掉锁定边界、从 `seq 1` 的**原始轮次**（可回放轮次，含占位符）重新压一个版本：`from_seq = 1`、`to_seq` 覆盖到当前切点、`supersedes = 当前锁定行`，`stub_map` 按当时配置重新生成，`compact_version_reason = 'manual'`。旧版本行保留不删。**`--fresh` 不以上一版摘要作 `Previous`（请求的 `Previous` 为空），因此缓存 key 的 `prev_hash = none`**——它从原始轮次重新生成摘要，而非与旧摘要合并。`--fresh` 默认仍查缓存（同输入同焦点同模型 → 字节一致）；`--fresh --no-cache` 跳过读取并覆盖写入。默认的 `/compact` 是**增量**的（`Previous = 上一版 content`），`--fresh` 才是**重来**。
- 不支持「解锁回到旧版本」作为第一版功能（列为后续）。

### 3.2 第二层：压缩缓存的表设计与行为

#### 3.2.1 存储位置与表草案

存在 SurrealDB 的新表 `compression_cache`（SCHEMAFULL，随 `schema/0013_compression_cache.surql` 引入；迁移编号说明见 3.4），与 `conversation_summary` 并列，不改 `turn`/`session`（`turn.role` 的 schema 允许 `user`/`assistant`/`system`，实际写入只有 `user`/`assistant`；工具输出不落 `turn` 表，见 3.2.2 的 N2 约束）。

```
compression_cache
  key            string   UNIQUE      -- sha256 hex，规范化输入的哈希（见 3.2.2）
  scheme         string               -- 哈希方案版本，当前 "v1"
  kind           string   ASSERT $value INSIDE ['summary']  -- 第一版只缓存模型摘要；stub 版无模型调用不缓存
  content        string               -- 摘要正文，字节级即压缩结果
  model          string               -- 产出该文本的摘要模型（key 的 model 成分）
  prompt_version string               -- 摘要 prompt 版本（代码常量）
  limit_runes    int                  -- 实际传给摘要请求的字数上限 = maxSummaryRunes() 的返回值
  focus          option<string>       -- 焦点指令（无则为 NONE，key 中记为 none）
  prev_hash      option<string>       -- 上一版摘要完整 content 的 sha256（无上一版为 NONE）
  input_hash     string               -- 本轮被折叠轮次规范化文本（含 Files 段）的 sha256，便于排查
  files_count    int                  -- 本次 prompt 中 Files 列表的条数（观测/排查；内容已含在 input_hash）
  tokens_after   int                  -- 产出时估算的发送 tokens（观测用）
  hits           int DEFAULT 0        -- 命中次数
  last_hit_at    option<datetime>
  created_at     datetime DEFAULT time::now()
```

- 每条缓存条目**只增不改**（命中只 `hits+1, last_hit_at=now`），确定性：同 key 的 value 永远不变。
- **`stub_map` 不在此表**。`stub_map` 是事件冻结的展示占位，由锁定版本 `conversation_summary.stub_map` 独占；缓存条目只存模型产出的 `content`。这样同 key 的 value 不受 `ToolStubRunes`/`ToolKeepTurns` 影响（见 3.2.2）。
- 不按 `session` 索引、不设 `session` 外键：key 是内容寻址的，同一段历史出现在另一个会话（复制会话、测试回放）同样命中。
- 保留策略：默认不自动过期（内容确定性使旧条目仍有效），提供容量上限（条目数与估算总字节双限）与 GC（见 3.2.5）。
- 隐私边界：条目是对话摘要的派生文本，与 `conversation_summary` 同级敏感。**不随 `prune` / `--no-export` 自动清除**（默认按内容寻址复用，回收后原文哈希已变，自然 miss）；`--no-export` 只影响 `var/archive/` 的 JSONL 导出，不删除 `conversation_summary` 与 `compression_cache`；`silphium prune --apply` 输出附一行缓存条目数（不删）。如需清空缓存可用 `silphium cache gc --all` 或 `SILPHIUM_COMPRESSION_CACHE=off`（不再写新条目）。`silphium doctor` 的 schema 检查把 `compression_cache` 及字段补进 `requiredTables`/`requiredFields`（`internal/store/schema.go`），缺失时提示 `silphium update --schema`。

#### 3.2.2 缓存 key：内容哈希怎么算

**可执行规格**：key 是下列字节串（UTF-8）的 SHA-256 十六进制小写。编码规则固定：每个顶层字段一行 `名字=len(字节数):值\n`；缺失的 `option` 写 `名字=none\n`；列表字段先写 `名字=count` 行，再逐条 `  [i] len:值\n`（`i` 从 0 起）；除下方明确写出的 `TrimSpace` 外，**任何值不做 trim、大小写或空白归一化**。**参与**的字段固定为：

```
scheme          值 "silphium-compression-key-v1"
prompt_version  摘要 prompt 常量，如 "summary-v1"
model           摘要模型名（SILPHIUM_EXTRACT_MODEL 解析结果）
limit_runes     十进制字符串，值 = 实际传给请求的 Limit = c.maxSummaryRunes() 的返回值
focus           Prepare 入口 TrimSpace 后的焦点字符串；空为 none
prev_hash       上一版完整 content（即 req.Previous）字节的 sha256 hex；无上一版为 none
turns           列表，逐轮按 seq 升序；每条值 = 十进制 seq + "\t" + role + "\t" + strings.TrimSpace(content)
                （role 取 turn.role 实际值；content 为 ReplayTurns 的库内原文，含 purged 占位符）
files           列表，与 prompt 中 Files 完全一致的有序列表（mergeFiles 的输出，去重保序）；每条值 = 文件路径字符串
```

**`turns` 字段的实际数据约束（N2）**：

- **`role` 取值来自 `turn.role` 实际持久化值集合**：`schema/0001_init.surql:35` 的 ASSERT 允许 `user`/`assistant`/`system`，但现有写入路径（`AppendTurn` 只写 `user`/`assistant`）产生的可回放轮次实际只有 **`user` 与 `assistant`**；`tool` 角色的消息**当前不写入 `turn` 表**（`compact.trimTools` 的 `role == "tool"` 分支只有当调用方传入带 tool 轮的 `Turn` 时才生效，持久化回放走 `ReplayTurns` 时不会出现）。key 规格直接使用 `turn.role` 的字符串值，**不改写、不映射**：迁移测试数据若含 `system`，它在 key 中就是 `system`，与 prompt 中 `formatTranscript` 的 `default` 分支写出的 `turn.Role` 一致。若将来把工具输出写入 `turn` 表（如 `role='tool'`），应同步递增 `prompt_version`（或在此明确新 role 的 key 表示），本期不改 schema。
- **`turns` 做 `TrimSpace`**：每条 `content` 先 `strings.TrimSpace`（与 `formatTranscript` 的现有行为一致）；仅首尾空白变化不改变 key，中部空白变化改变 key。
- **`prev_hash` 不做 `TrimSpace`**：对上一版 `content` 完整字节（即 `req.Previous`，原样拼入 prompt）取 sha256；不做 trim、不做归一化。因此上一版摘要首尾空白不同会得到不同 `prev_hash`，这与 prompt 实际收到不同 `Previous` 一致。
- **措辞说明**：key 的 `turns` 并非 `formatTranscript` 输出字节的复刻——`formatTranscript` 每条还会写出 `"用户"`/`"助手"`/`"工具"` 中文标签与 `" (seq N): "` 与 `"\n\n"` 分节，而 key 只编码 `seq`、`role`、`TrimSpace(content)`（去掉了这些固定标签与分隔，仍是确定性且与实际 prompt 内容一一对应的表示）。换句话说，key 与 prompt 共享「同一批 turn 的 `TrimSpace` 后内容与 role」，但**不声称 key 是 prompt 字节串的直接哈希**。

**明确不入 key**：`session id`、`turn.ID`、`created_at`、`turn.model`、`turn.usage`、`turn.memories`、当前 `ToolStubRunes`/`ToolKeepTurns`、`WatermarkPercent`、`SILPHIUM_CONTEXT_BUDGET`（它们不改变这次摘要请求的文本；改水位只改切点，下次事件若 inputs 相同复用同文本正是期望）；`Calls`（`ReplayTurns` 不持久化 call，真实回放时 `filesFromTurns` 为空；若将来 replay 传了 `Calls`，其产物通过 `files` 成分进入 key，因此 **`Files` 永远入 key**，见下）。

**与模型实际输入的对应（关键，S3）**：

- 现有 `formatTranscript`（`internal/compact/prompt.go:126-144`）对每个 turn 做 `strings.TrimSpace(turn.Content)` 后才拼进 prompt；`Previous` 原样拼入（`prompt.go:106-109`）；`Files` 拼入 user 消息（`prompt.go:113-116`）。为让 key 与实际 prompt 中的**内容成分**一致，**key 的 `turns` 每条内容按 `TrimSpace(content)` 计算**（与 `formatTranscript` 对 content 的处理相同；不复制其标签/分隔格式，见上「措辞说明」），并在 `conversation_summary.input_hash` / `compression_cache.input_hash` 中存同一规范化字节串的哈希。原文里首尾空白差异因此不区分 key——技术设计须在 `CacheKey` 单测里锁定这一点（「仅首尾空白变化 ⇒ key 不变」，与现有 prompt 行为一致）。
- `prev_hash` 定义为**上一版 `content` 完整字节**（即 `req.Previous`，**原样、不 TrimSpace**）的 sha256；无上一版为 none。若将来对 `Previous` 做截断，必须先改 `prompt_version` 或改写 `prev_hash` 的计算对象，二者同步。
- `limit_runes` 取**实际请求值** `c.maxSummaryRunes()`，而不是配置原值：它由 `budget`、`DefaultMaxSummaryRunes=2000`、`minSummaryRunes=200` 派生，改 budget 导致上限变化时 key 自然变化。
- `files` 取 `mergeFiles(previousFiles(prev.Content), filesFromTurns(middle))` 的结果（有序、去重）。`previousFiles` 从上一版 `content` 解析，因此一般由 `prev_hash` 间接决定；`filesFromTurns` 来自 `Calls`（当前持久化回放恒空）。为防将来 replay 或测试传入 `Calls`，明确将 `files` 列表本身入 key，并在命中时按条目 `content` 直接使用（不再经模型），不再另存 Files。

**测试向量（单测必须覆盖）**：

1. 同一输入两次 `CacheKey` 结果相同。
2. 仅 `session id` / `turn.ID` / `created_at` / `turn.model` / `usage` / `ToolStubRunes` / `ToolKeepTurns` / `watermark` 变化 → key 不变。
3. 改 `model`、`prompt_version`、`focus`、`limit_runes`、`prev_hash`、任一轮 `content` 的中部字符、`role`、轮次顺序、`files` 列表任一项 → key 变。
4. 仅 turn `content` 首尾空白变化 → key 不变（与 `TrimSpace` 后的 prompt 一致）；中部空白变化 → key 变。
5. 空 `files` 与显式 `files=[]` 编码相同（都是 `files=0\n`）；空 `focus` 与未给相同（都是 `focus=none\n`）；空 `prev` 与无上一版相同（都是 `prev_hash=none\n`）；顶层字段顺序固定，不依赖 map 遍历顺序。

哈希函数：标准库 `crypto/sha256`，输出 hex；计算纯函数放 `internal/compact/cache.go`，可单测。不设 TTL，不做空白/大小写归一化（除上述 `TrimSpace` 与 `Prepare` 已做的 `focus` trim）。

#### 3.2.3 何时读、何时写

- **读（命中）**：只在**压缩事件即将调用摘要模型之前**（`fold` 内、`paused` 检查之后、`extractPreCompress` 与 `ask` 之前），用 3.2.2 的输入算 key，`SELECT` `compression_cache`。
  - **命中**：跳过 `ask`（`Summarizer.Summarize` 与主模型重试都不发生），直接用条目 `content` 写新锁定版本（`cache_key = key`，`model` 取锁定版本时记条目 `model`，`Result.FromCache = true`，`cache_content_available` 走正常锁定流程），条目 `hits+1, last_hit_at=now`。命中的修正规则：不进入「超长收缩」路径（条目写入时已保证 `≤ limit_runes`）；若条目 `content` 为空或与 `limit_runes` 不符（旧版本数据），视为 miss 并重算。
  - **记忆抽取（`extractPreCompress`，M4）**：**默认策略（推荐）**——未命中时在调用摘要模型**之前**照常执行 `extractPreCompress`；缓存命中时**不调用** `extractPreCompress`（避免同一段历史每次重建都重复提议候选）。若技术设计评估认为漏抽风险不可接受，提供开关 `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT`（默认 off）：语义 = 缓存命中时是否仍执行 `extractPreCompress` 记忆抽取；off（默认）= 命中时不执行，`on` = 命中时仍执行。采用「命中不抽取」后，漏抽的边界只在 `compression_cache` 命中且该段从未被抽取过（例如另一会话先压过、本会话是首次折叠这段）的情况；若评审认为该漏抽不可接受，可改为「每个 `input_hash` 只抽一次、记录抽取过的 turn 范围」的去重表——列为技术设计输入项，不阻塞本 PRD。现有 `Memory.Propose` 以内容 dedupe 哈希幂等（`internal/memory/memory.go`，同内容二次提议返回已有行），但重复提议仍会产生调用与日志，因此默认不重复。写入 `conversation_summary` 的 `extractor` 侧记录本次是否抽过（可选观测）。
  - **未命中**：走模型 → 成功得到 `content`（非 `fallbackSummary`、非 `Shrink` 收缩、非硬截断、非 `Store` 失败）后**写缓存**再写锁定版本。
  - **主模型重试成功**：key 中的 `model` 固定为摘要模型的解析结果（`SILPHIUM_EXTRACT_MODEL`），主模型重试成功的结果 **不入缓存**，`conversation_summary.model` 记实际产出模型；这样避免同 key 两种来源。
- **写（未命中）**：写条目与写锁定版本**不必同事务**（产品要求）：「缓存条目存在 ⇒ 再次同输入不调模型」与「锁定版本存在 ⇒ 不再压缩」两者独立，任一缺失另一条仍能工作（缓存有 → 写锁失败 → 本轮降级截断；锁定版本在 → 直接读，根本不查缓存）。写缓存失败不阻断锁定与回复；写锁定失败不写缓存（缓存写入放在锁定写入成功之后或并列失败不影响回复）。
- **`--resume` 与 `--session` 场景**：
  1. 会话已有锁定版本 → 直接读锁定版本；**预算内不调摘要模型，也不查缓存**。启动横幅显示 `锁定版本 vN`。
  2. 恢复后继续对话增长到越预算 → 触发新事件，输入是「上一版摘要 + 新轮次」；如果这段输入以前压过（用户重放同样对话、或崩溃前写缓存成功但未写锁），缓存命中，调 0 次。
  3. 会话没有锁定版本（迁移前从未压缩、锁定写入失败降级过的会话、`legacy` 模式产生的旧摘要）→ 首次事件按 3.2.2 查缓存；跑过同样历史的会话直接复用。
  4. `/compact --fresh` 重建：输入与上次相同（同 prompt 版本、同模型、同焦点、同 limit_runes、同 files、同 `prev_hash = none`）→ 命中，**返回与旧锁定版本字节一致的文本**，压缩历史段不变；换焦点/模型/limit 则不命中，产生新文本（预期变化）。`--fresh` 不以上一版摘要作 `Previous`，`prev_hash = none`。
- **与锁定版本的关系**：锁定版本是「某会话当前生效的指针 + 覆盖边界 + 冻结占位」；缓存是「规范化输入 → 文本」的纯函数记忆。锁定版本行记录 `cache_key` 便于溯源；缓存条目可脱离任何会话存在，可被 GC；锁定版本永不因为缓存 GC 而失效（文本已复制进 `conversation_summary.content`）。

#### 3.2.4 失效条件

| 条件 | 行为 |
|---|---|
| `prompt_version` 变更（改八段 prompt/规则） | key 变化 → 旧条目不可达，不回退旧 prompt 的结果；旧条目由 GC 清 |
| 模型变更（`SILPHIUM_EXTRACT_MODEL` 改了） | key 变化 → 按新模型重压一次并写新条目；旧条目仍可被换回旧模型的会话命中 |
| `budget` 改小导致 `maxSummaryRunes()` 派生值变化 | `limit_runes` 变 → key 变化 → miss（预期：字数上限变了） |
| 原始轮次内容变了（编辑、回收占位、中断态过滤差异） | 规范化文本哈希变 → miss；不会把旧文本套在新内容上 |
| 回收置为占位符 | 示例：回收前某轮 content 的 sha 是 `a1…`，`purgeTurns` 改写为 `[已释放 2026-12-24，原 120 字]` 后 `b2…`，`turns` 成分变化 → key 变 → miss，绝不误命中；若用户日后从导出恢复原文，原 key 仍可命中（符合「同一历史同文本」） |
| 焦点不同 | key 变化 → 各自命中 |
| 摘要被截断（`truncated`）、兜底（`fallback`）、超长收缩（`Shrink`）、主模型重试成功、`Store` 写失败 | 不入缓存 |
| 缓存条目被人工/GC 删除 | 下次同输入重调模型；`/compact --fresh` 会重写锁定版本 |
| 事件配置变化（`ToolStubRunes`/`ToolKeepTurns`/水位/预算触发值但 `limit_runes` 未变） | **不使缓存失效**（key 不受影响）；已冻结的 `stub_map` 只随锁定版本走，不随缓存走 |

不设 TTL。需要「强制重算」时用 `/compact --fresh --no-cache`（或 `SILPHIUM_COMPRESSION_CACHE=off`）绕过读取并覆盖写入。

#### 3.2.5 容量与清理

- 双限：`SILPHIUM_COMPRESSION_CACHE_MAX`（默认 500 条，按条目数）+ `SILPHIUM_COMPRESSION_CACHE_MAX_BYTES`（默认 8 MiB，按 `content` + `prev` 元数据估算字节）。超出任一上限时按 `last_hit_at` 为空优先、否则 `created_at` 升序淘汰最久未用（LRU）。淘汰在写入新条目时触发（写后 GC）。
- 维护入口：`silphium cache stats`（条目数、总字节、按命中排序的 key 前缀、命中率）；`silphium cache gc [--all]`（按上限清一次 / 全部清空）。均在 `cmd/silphium/main.go` 子命令分发，与 `runPrune` 同级；可延后到 M2 后期，但 `GCCompressionCache` 必须在 M2 提供。
- 条目内容来源与 `conversation_summary` 同级敏感，沿用同一个 SurrealDB 库与访问控制，不额外导出。默认不随 `prune` 清理（见 3.2.1 隐私边界）。

### 3.3 第三层：会话回收与缓存失效显式联动

#### 3.3.1 版本号定义与递增时机

新增会话级字段（属 `session` 表，迁移 `schema/0012_context_lock.surql`）：

```
session
  compact_version          int DEFAULT 0      -- 上下文版本号：压缩事件/回收/手动都会 +1；0 表示从未锁定也从未回收
  compact_version_at       option<datetime>
  compact_version_reason   option<string>     -- 'compress' | 'stub' | 'manual' | 'recycle' | 'legacy'
  last_sent_version        option<int>        -- 上一次「回复完整写回」的请求所基于的 compact_version
```

语义：这个数字代表「**模型看到的历史版本**」，不只是摘要版本。**四条运行路径 + 一条迁移回填的取值（S4 表格化；全表共 5 行；第 4 列合并列示 `conversation_summary.version` 与 `locked` 两个字段，其余四列各对应一个字段）**：

| 路径 | `session.compact_version` | `compact_version_reason` | `conversation_summary.version` / `locked` | `last_sent_version` |
|---|---|---|---|---|
| 自动压缩事件（`kind=summary`） | +1（`compact_version = 读取时的 SV + 1`；无回收时数值等于新行 `version`） | `compress` | 新行 `version = 本会话所有行 version 最大值 + 1`（行序号），`locked=true`；旧行 `locked=false` | 本轮回复成功写回后置为当前值 |
| 自动事件纯占位（`kind=stub`） | +1（同上） | `stub` | 同上（`content` 沿用上一版或空） | 同上 |
| 手动 `/compact`（含 `--fresh`） | +1（同上） | `manual`（优先于 `compress`/`stub`） | 同上；`from_seq` 增量沿用旧值、`--fresh` 为 1；`supersedes=当前 locked 行` | 同上 |
| 回收执行（`pruneSession` apply） | +1（`compact_version` 独立递增，**此后可大于锁定行 `version`**） | `recycle` | 不写新行、不改 `locked`（锁定摘要保留用于注入） | 不动 |
| 迁移回填（旧数据） | 置 1（不 +1） | `legacy` | 每会话最新旧行 `version=1, locked=true, kind='legacy'` | 不回填（NONE） |

补充规则：

- **两套版本号（v5，技术设计 O11 / 技术评审 B1 同步）**：`conversation_summary.version` 是**摘要行序号**（只标识锁定行；新行 = 本会话所有行 `version` 最大值 + 1）；`session.compact_version` 是**上下文版本**（模型看到的历史版本，回收/压缩/手动/stub/回填都推进它）。无回收时两者数值相等；回收（M3）后 `compact_version` 独立递增，压缩事件取 `compact_version = 当前 SV + 1`（`SV` = 读取时的 `compact_version`），**不回退、不覆盖回收增量**。不变量：`compact_version ≥ 锁定行.version`。`last_sent_version`、恢复检测的 `V/L` 规则与冲突提示的 `vX→vY` 一律比较/展示 `compact_version`；用户可见事件行「v<N> 锁定」与横幅「锁定版本: v<N>」的 N 取锁定行 `version`（行序号）。
- **`compact_version` 与 `conversation_summary.version` 的同步**：对压缩类路径（前三条），无回收时 `session.compact_version` 与新写入行的 `version` 数值相等；回收后按上一条两套版本号规则：`compact_version = SV + 1`（独立递增）、行 `version = 本会话所有行 version 最大值 + 1`（同一逻辑操作内写入）。**不用「事务」一词作既成事实**：现有存储层没有事务封装（`AppendSummary` 是单条 `CREATE`，`internal/store/summary.go:112`；session 更新另一次 query；`surrealdb.go/v2` 支持 `BEGIN TRANSACTION; … COMMIT TRANSACTION;` 的单语句多语句查询，但现仓库未用）。产品要求：
  1. 技术设计**优先**把「写 `conversation_summary` 新行 + 旧行 `locked=false` + 更新 `session.compact_version`」放进一个 SurrealDB 事务语句组（SDK `QueryRaw` 支持 `BEGIN`/`COMMIT`/`CANCEL` 作为独立语句）；若可行，三者原子提交，任一失败全部回滚，本轮走 3.1.3 第 4 条的「不产生锁定版本」降级。
  2. 若事务不可行，采用**幂等 saga（顺序写 + 补偿）**：先写 `conversation_summary` 新行（带 `locked=true`，旧行暂留 `locked=true`——此时短暂两行 locked，读方取 `version` 最大者）→ 旧行 `locked=false` → `UPDATE session SET compact_version = $sv + 1, reason = … WHERE compact_version = $sv`（CAS 条件；**比较对象是 `compact_version`**，不是新行 `version`——v5 / B1 同步）。任何一步失败：已写的新行可被下一次读取按 `version` 最大识别（或由清理删除 `locked` 新行回滚）；`last_sent_version` 不回退。**若 `session.compact_version` 更新失败**，本轮仍正常发送（锁定行已存在，下次读取仍会用新行），只记日志；下一次成功事件会修正。产品验收以「最终一致且不留错误版本信号」为准，测试覆盖中途失败注入。
  3. **并发（多终端，Q8 已决）**：写入新锁定行前以 CAS 校验「当前 `locked=true` 行的 `version` == 本次读取时的 `prev.Version`」——用 SurrealDB 条件更新 `UPDATE … WHERE version = $prev`（事务不可行时如此；若 M1 验证 `QueryRaw` 事务可用则用事务语句组）。不匹配则**不重试压制对方**——重读当前锁定行：若当前估算已 ≤ B 则放弃本次事件直接发送（不再调模型）；否则以新 `prev` 重新走一次事件（最多一次）。**冲突端打印一行** `另一终端已完成压缩（版本 vX→vY），本轮跳过`（X/Y 取 `compact_version`；v5 / O11 同步）。回收与压缩并发时同理：回收把 `compact_version` +1 视为使旧事件上下文作废，压缩写新行前若发现 `session.compact_version` 已因 `recycle` 变化，则放弃本次锁定写入（不产生矛盾版本）。
- **回收路径的递增时机与失败语义（S2）**：现有 `pruneSession`（`internal/store/store.go:388-434`）顺序为 导出 → 摘要/候选（`archiveSummary`）→ `purgeTurns`（逐 turn `UPDATE`，`:473`）→ `archiveSession`（`:490`），非事务。产品要求：
  - 版本递增**放在 `purgeTurns` 全部 turn 成功之后、`archiveSession` 之前或同一收尾**，并记 `reason='recycle'`、`compact_version_at=now()`。幂等保护：`UPDATE session SET compact_version += 1 … WHERE id = $sid AND (compact_version_reason != 'recycle' OR compact_version_at < $startedAt)` 类条件，或用一个 `prune_run` 标记——技术设计定，验收要求「同一 `pruneSession` 重复执行不重复 +1」。
  - **部分失败语义**：`purgeTurns` 逐 turn 部分成功（现有代码每个 turn 一条 UPDATE，中途失败会留半清空）。产品要求技术设计把 `purgeTurns` 改为**单条多语句/事务**（同一 session 的 turns 一次性替换）或可重试幂等（`WHERE purged_at IS NONE` 已使二次执行只补剩余行）。若 `archiveSession` 失败但 `purgeTurns` 已成功：会话内容已变，**必须已递增版本**（版本写在 `archiveSession` 之前），`PruneResult.Error` 记「标记归档失败」，下次 prune 重试归档（`archived=false` 仍会被选中，但 `purged_at IS NONE` 使 `purgeTurns` 零行受影响，不会重复占位、不会重复 +1——递增以「本会话本次 `purgeTurns` 实际更新了 ≥1 行」或「`archived` 从 false 变 true 且 `compact_version_reason != 'recycle'`」为条件，二者取一，技术设计选定并测试）。若导出失败或摘要失败跳过整条会话：不 `purgeTurns`、不递增（会话没变）。
  - `PruneResult` 增加 `VersionBefore`、`VersionAfter`（int），供 `silphium prune` 与 `autoPrune` 的输出附 `vN → vN+1`；失败路径 `VersionAfter == VersionBefore`。
- **展示文案口径（v5 / O11 同步）**：PRD 3.1.5 各处「v<N> 锁定」/「锁定版本: v<N>」/ `/history` 的 vN 取锁定行 `version`（摘要行序号）；冲突提示「版本 vX→vY」、恢复检测提示「上下文版本 vX→vY」、`last_sent_version` 比较与 `silphium sessions` 的 `vN` 取 `session.compact_version`（上下文版本）。无回收时两者数值一致；有回收时可能不等，按此口径分列。
- **`last_sent_version` 写入时机（L2）**：在 `App.turn` 里，**模型回复正常完成并写回 turn 后**调用 `SetLastSentVersion(ctx, sid, version)`（最佳努力，失败不影响对话）。中途中断（`summary.outcome != outcomeDone`，现有 `interrupted` 路径，`cli.go:556-566`）**不推进** `last_sent_version`。若用户只发出请求但未拿到完整回复，下次打开时仍按旧版本判断（可能提示一次已变更，这是保守且在语义上正确的）。版本值取本轮 `context` 返回的 `Result.Version`（或打开会话时缓存的当前 `compact_version`）。
- **0 / NONE 边界（L2）**：`compact_version = 0`（或 NONE）表示从未锁定、从未回收，横幅与 `silphium sessions` 显示 `-`，不提示版本变化；`last_sent_version` 为 NONE 时：`compact_version ≤ 1`（含迁移回填的 `v1/legacy` 与新会话首次压缩 v1）不触发提示，仅把 `last_sent_version` 在首轮完整回复后补为当前值；`compact_version ≥ 2` 且 `last_sent_version` 为 NONE 视为未知，**不误报**，补值即可。
- **兜底摘要推进版本（开放改进 #7）**：`fallback` 锁定会 `version+1`、`compact_version+1`、`last_sent_version` 照常推进；不入缓存；用户可见 `兜底摘要` 标记与失败冷却提示；`--resume` 时不算「离开期间变更」（因为本端自己写过）——当次进程内的 `last_sent_version` 在回复写回时会推进到新值。

#### 3.3.2 打开已有会话时检测版本变更的行为

入口统一为 `App.Chat` 中 `openSession` 返回 `resumed = true` 后、打印横幅前（`internal/transport/cli/cli.go:289`、`:303`；`openSession` 定义在 `cli.go:503`，`Chat` 在 `cli.go:277`）。**`--resume` 与 `--session <id>` 走同一检测路径**：

- **`--resume`**：走 `LatestSession`（过滤 `archived = false`，见 `internal/store/store.go:280` 附近的查询），恢复最近活跃的**未归档**会话；已回收会话不出现在候选中（**负向用例**见 US9b）。如果离开期间会话在别处被压缩过（版本 +1），`--resume` 仍会选中它并检测到变更。
- **`--session <id>`**：走 `SessionByRef`（不过滤 `archived`），可以打开已归档/已回收会话；回收造成的版本 +1 在这里被检测到。

检测逻辑：

- 读 `session.compact_version`（记为 V，**上下文版本**；不是 `conversation_summary.version` 行序号）与 `session.last_sent_version`（记为 L，可为 NONE）。
- 规则表：

| V | L | 情况 | 输出提示 | 本轮行为 |
|---|---|---|---|---|
| 0/NONE | 任意 | 从未锁定/回收 | 无 | 正常续接 |
| 1 | NONE | 迁移回填或首次压缩后未发过回复 | 无（不打扰） | 正常续接；首轮完整回复后置 L=1 |
| V ≥ 1 | NONE | 未知 | 不提示 | 正常续接；首轮完整回复后置 L=V |
| V | L = V | 一致 | 无 | 正常续接 |
| V | L < V（原因 `recycle`） | 离开期间被回收 | 提示「回收」 | **放弃旧压缩历史段的缓存预期**，按当前存储上下文续接（见下） |
| V | L < V（原因非 `recycle`） | 离开期间被压缩/手动重压 | 提示「压缩/手动」 | 同上 |

- 提示文案（`resumed` 分支打印一次，在横幅之前）：
  ```
  注意: 会话在离开期间被回收（上下文版本 v2 → v3，原因: 回收），旧压缩历史段的缓存不再适用；已按新上下文续接。
  ```
  或（被其他终端压缩过）：
  ```
  注意: 会话的上下文版本在离开期间有变化（v3 → v4，原因: 压缩），已按最新锁定版本续接。
  ```
- **行为含义**（「主动放弃旧缓存预期，避免无效缓存写入尝试」）：
  - 不尝试按旧版本拼压缩历史段；上下文一律以当前存储行为准（锁定摘要 + 冻结占位 + 占位符轮次）。`stub_map` 用当前锁定版本冻结的；`purged_at` 轮以库内占位符为准。
  - 观测/日志把这一轮标记为 `cold-prefix`（`SILPHIUM_COMPACT_DEBUG` 多一行 `context: version changed v2->v3 (recycle), cold prefix`），后续是否命中交由上游自然发生。
  - 不基于回收前的历史写任何 `compression_cache` 条目（回收后原文已是占位符，哈希不同，天然不会写错）。
  - 不因为检测到变更就删锁定版本：锁定摘要的 `content` 仍准确描述原对话，继续用于 `digestOf` 注入；`to_seq` 之后被释放的轮次在库里本来就是占位符，下一轮事件会把占位符之后的段折叠成 `v+1`。
- **`autoPrune` 与本次打开目标会话的关系（S2）**：`autoPrune` 在 `runChat` 里、`openSession` 之前运行（`cmd/silphium/main.go:501`，定义在 `:332`）。产品要求：
  - `runChat` 在调用 `autoPrune` **之前**先解析本次的目标会话引用（`--resume` → 最近活跃未归档会话 id；`--session <id>` → 解析出的 id；`chat` 无参新会话则无目标），并把目标 id 传给 `autoPrune` 作为**排除集**：`PruneSessions` 的候选查询增加 `AND id != $exclude`（或等价 WHERE）。即：**用户这一次要打开/续接的会话，不会在启动回收里被回收**。`--session <id>` 指向一个已过期的归档会话时，回收它不产生额外伤害，但出于统一语义也排除；若目标会话已 `archived=true`，它本来就不在 `PruneSessions` 的候选（`archived = false` 条件）里。
  - 若解析目标失败（如 `--session` 前缀不唯一），排除集为空，`autoPrune` 照常运行；随后 `openSession` 报错退出。
  - `autoPrune` 输出里顺带报版本变化：`已释放 session:abc「…」（上下文版本 v2 → v3）`；被排除的会话不出现在输出里。多终端并发时，两端的 `autoPrune` 因 `archived=false` 条件与 `purgeTurns` 的 `purged_at IS NONE` 幂等，至多一方真正执行回收与版本 +1；另一方 dry-run 预览与实际不符时按「已无候选」处理。
- `silphium prune`（dry-run 与 apply）的每行结果附 `vN → vN+1`（apply 时）；dry-run 只预测不写。`silphium sessions` 在状态列显示 `已回收` 和/或 `vN`（`v0` 显示 `-`），随第三层落地。
- 迁移回填的会话（`v1/legacy`）首次以 `--resume` 打开：不提示版本变化（V=1、L=NONE 在上表不提示），横幅显示 `锁定版本: v1`。

#### 3.3.3 长期方向

第一版只做「记录 + 检测 + 提示 + 冷启动标记 + `autoPrune` 排除目标」。「长期」包括：统一生命周期事件（压缩/回收/淘汰一份记录）、缓存淘汰状态联动、旧 `legacy` 路径清理；本版在 `session` 上保留的 `compact_version*` 与 `last_sent_version` 就是最小种子。不承诺上游引擎的显式淘汰。

### 3.4 数据模型、迁移与旧数据兼容（草案）

表定义改动汇总（产品级草案，字段类型以技术设计为准）：

| 表 | 字段 | 迁移 | 说明 |
|---|---|---|---|
| `conversation_summary` | `version int`、`locked bool DEFAULT false`、`kind string`（`summary`/`stub`/`legacy`）、`stub_map option<array<object>>`、`input_hash option<string>`、`cache_key option<string>`、`prompt_version option<string>`、`watermark_pct option<int>`、`files_hash option<string>`（可选） | `schema/0012_context_lock.surql` | 锁定版本；`locked = true` 每会话至多一条（应用约束或唯一索引，技术设计定） |
| `session` | `compact_version int DEFAULT 0`、`compact_version_at option<datetime>`、`compact_version_reason option<string>`、`last_sent_version option<int>` | `schema/0012_context_lock.surql` | 上下文版本号（第三层同迁移） |
| `compression_cache` | 见 3.2.1 全表 | `schema/0013_compression_cache.surql` | 第二层，可单独延后（M2） |

迁移编号说明：现有 `schema/` 到 `0011_turn_context.surql`，**没有 `0010`**（历史留白，不补）；新迁移从 `0012` 起，按 `embed.go` 的 `schema/*.surql` 排序自动嵌入，`cmd/silphium/update.go` 的 `gapMigrations` 按文本片段识别缺失对象，新定义沿用同样写法。

**旧数据回填（L1，写成可重复执行的步骤）**：

1. 先加字段（`DEFINE FIELD IF NOT EXISTS …`，全部 `option` 或带 `DEFAULT`，不改写既有行；对照 `0008`、`0009`、`0011` 写法）：
   ```
   DEFINE FIELD IF NOT EXISTS version      ON conversation_summary TYPE option<int>;
   DEFINE FIELD IF NOT EXISTS locked       ON conversation_summary TYPE option<bool>;
   DEFINE FIELD IF NOT EXISTS kind         ON conversation_summary TYPE option<string>;
   DEFINE FIELD IF NOT EXISTS stub_map     ON conversation_summary TYPE option<array<object>>;
   DEFINE FIELD IF NOT EXISTS input_hash   ON conversation_summary TYPE option<string>;
   DEFINE FIELD IF NOT EXISTS cache_key    ON conversation_summary TYPE option<string>;
   DEFINE FIELD IF NOT EXISTS prompt_version ON conversation_summary TYPE option<string>;
   DEFINE FIELD IF NOT EXISTS watermark_pct ON conversation_summary TYPE option<int>;
   DEFINE FIELD IF NOT EXISTS compact_version ON session TYPE int DEFAULT 0;
   DEFINE FIELD IF NOT EXISTS compact_version_at ON session TYPE option<datetime>;
   DEFINE FIELD IF NOT EXISTS compact_version_reason ON session TYPE option<string>;
   DEFINE FIELD IF NOT EXISTS last_sent_version ON session TYPE option<int>;
   ```
   注意：`locked` 不加 `DEFAULT false`，这样**未迁移旧行是 NONE**，`locked IS NONE` 正好只选中「还没被回填过的旧行」；新代码写入的任何行都显式给 `locked` 值（`bool`）。`conversation_summary` 是 SCHEMAFULL 但既有代码未写这些字段。

2. 只对「存在 `conversation_summary` 行、且 `session.compact_version` 为 0/NONE」的会话做回填，按 `(session ASC, to_seq DESC, created_at DESC, id DESC)` 取每个会话最新一行：`UPDATE … SET version = 1, locked = true, kind = 'legacy', watermark_pct = NONE WHERE <该行> AND locked IS NONE`；该会话其余旧行 `SET locked = false, version = 1, kind = 'legacy' WHERE locked IS NONE`；`session SET compact_version = 1, compact_version_reason = 'legacy', compact_version_at = NULL/NONE WHERE compact_version = 0 OR compact_version IS NONE`。若同一 `to_seq` 有多行且 `created_at` 相同，用 record id 作最终 tie-break（上面 `id DESC`），保证次序稳定。
3. 回填的每一条 UPDATE 都带 `WHERE locked IS NONE`（对 summary 行）或 `WHERE compact_version = 0 OR compact_version IS NONE`（对 session）；**重放迁移时第二次零行受影响**——这是 US10 的显式断言。
4. `legacy` 行的规则：没有 `input_hash`/`prompt_version`/`cache_key`；不进入缓存读路径；只作当前锁定输入（`content` 直接注入 `digestOf`）；下一次事件以它的 `content` 作 `Previous` 正常参与合并与缓存 key；`Supersedes` 不修改（下次新行 `supersedes` 指向它）。
5. 若会话从未压缩过（无 summary 行）：不回填，`compact_version = 0`。
6. 回填后 `kind='legacy'` 的 `locked=true` 每会话恰一条（若原数据已有同 `to_seq` 多行，只有最新一行 locked，其余 locked=false）；`session` 与 summary 行的版本号在回填后均为 1。

`conversation_summary` 的 `to_seq` 语义在 `kind='stub'` 时也是「覆盖边界」，但 `/history` 提示文案需区分「已被摘要覆盖」与「已锁定工具占位」；技术设计给出选择查询。

---

## 四、与现有代码的映射表

行号为当前工作区（`eomecon/compress-lifecycle-design` 分支，VERSION 0.4.0）的行号，供实现时定位；**技术设计以函数名为准，行号在改代码后会漂移**。

### 4.1 第一层：事件式锁定

| 改动点 | 文件 / 位置 | 说明 |
|---|---|---|
| 常量与配置字段（归属明确） | `internal/compact/compact.go:36` 常量区；`Compactor` 结构 `:146` | `Compactor` 加 `WatermarkPercent int`、`Mode string`；新增 `DefaultWatermarkPercent = 60`。`Result`（`:183`）加输出只读字段 `Version int`、`Locked bool`、`Watermark int`、`FromCache bool`、`Kind string`、`Stubbed int`（不改输入配置归属） |
| 决策流程 | `Compactor.Prepare` `compact.go:304` | 改为「读锁定版本 → 预算内直接返回 → 越过预算发一次事件」；删除预算内 `trimTools` 每轮重算路径；`force` 仍走事件；`legacy` 模式保留旧路径（5.1） |
| 工具单调裁剪 | `Compactor.trimTools` `compact.go:613` | 变为确定性纯函数并**只在事件内**调用；产出 `stub_map`（`[]Stub{Seq, Text}`，按 seq 升序、seq 唯一）随锁定版本落库；不再每轮对窗口调用；快照不随配置变化重算 |
| 切点按水位 | `Compactor.split` `compact.go:643` | 新增 `splitAtWatermark(turns, keepBudget)` 替换硬编码的 `budget()/2`；保留「不落 tool 结果」边界规则；新增硬约束「最新一轮（及其配对 tool call）留在尾部」；`maxSummaryRunes()`（`:229`）规则不变 |
| 折叠与写入 | `Compactor.fold` `:419`、`Compactor.store` `:536`、`ask` `:592`、`extractPreCompress` `:514` | `fold` 内在 `ask` 前查缓存；`store` 写新字段、旧锁定行 `locked=false`、更新 `session.compact_version`（事务或幂等 saga，见 3.3.1）；`Supersedes = prev.ID` 保留；兜底/冷却/收缩逻辑保留，兜底/收缩不入缓存 |
| prompt 版本常量 | `internal/compact/prompt.go` 顶部（`summarySections`，`:14`） | 加 `PromptVersion = "summary-v1"`，改 prompt 时手动递增；进入缓存 key 与锁定行 |
| Store 结构与写入方法 | `internal/store/summary.go:16`（`Summary`）、`:30`（`summaryRow`）、`:65`（`LatestSummary`）、`:84`（`AppendSummary`） | 新字段解析/写入；`event` 模式 `LatestSummary` 按 `locked = true` 取（或新增 `LockedSummary`，`legacy` 保持旧排序）；新增 `LockVersion`（写新行 + 解锁旧行 + 更新 `session.compact_version`，尽量用 `QueryRaw` 的 `BEGIN…COMMIT`）；`compact.Store` 接口（`compact.go:107`）相应扩展 |
| CLI 适配 | `internal/transport/cli/compact.go:19`（`context`）、`:48`（`digestOf`）、`:57`（`reportCompact`）、`:74`（`noteSuffix`）、`:90`（`forceCompact`）、`:152`（`printSummaryBanner`）、`:205`（`SummaryStore` 适配器） | 预算内直接用锁定版本；事件行文案加版本/水位/`缓存命中`；`/compact --fresh` 解析；横幅显示版本；`compactTurns` 传 `Calls` 以匹配 `files` 入 key；`digestOf` 用锁定行 `content`（`kind=stub` 时可为空） |
| 会话开启与横幅 | `internal/transport/cli/cli.go:277`（`Chat`）、`:289`（`if resumed`）、`:303`（横幅调用）、`:503`（`openSession`） | 在 `Chat` 的 `resumed` 分支（`openSession` 返回后、打印横幅前）调用版本检测（3.3.2）；`wireMessages` 顺序不动 |
| prompt 注入帧 | `internal/core/chat.go:468`（`wireMessages`）、`internal/core/prompt.go:82`（`summaryHeader`） | 不改逻辑；`summaryHeader` 保持字节稳定 |
| 环境变量 | `cmd/silphium/main.go:759`（`contextBudgetFromEnv`）、`:650-672`（`compactor := &compact.Compactor{...}`） | 新增 `SILPHIUM_COMPACT_WATERMARK`、`SILPHIUM_COMPACT_MODE` 解析（与 budget 同样「写错就报错」）；装配进 `Compactor` |
| 迁移 | 新 `schema/0012_context_lock.surql` | 3.4 的字段与可重放回填语句 |
| 测试 | `internal/compact/compact_test.go`（`fakeStore` `:18` 加锁定字段与版本、`TestFortyTurnConversationStaysInsideTheBudget` `:532` 适配事件式）、`internal/transport/cli/compact_test.go`（横幅） | 新增事件式行为单测（第六节） |

### 4.2 第二层：压缩缓存

| 改动点 | 文件 / 位置 | 说明 |
|---|---|---|
| 缓存表 | 新 `schema/0013_compression_cache.surql` | 3.2.1 的字段（含 `scheme`、`files_count`）、`key` 唯一索引、`last_hit_at` 索引（GC 用） |
| 缓存读写 | 新 `internal/store/compression_cache.go` | `GetCompressionCache(ctx, key)`、`PutCompressionCache`、`TouchCacheHit`、`GCCompressionCache(max, maxBytes)`、`CacheStats`；类型 `CompressionEntry`；`requiredTables`/`requiredFields`（`internal/store/schema.go:14`、`:33`）补新表与字段 |
| 哈希与查找 | 新 `internal/compact/cache.go`；接入 `Compactor.fold` `compact.go:419`（`extractPreCompress` 与 `ask` 之间）、`Compactor.store` `:536` | `CacheKey(input)` 纯函数（3.2.2 可执行规格与测试向量）；`Compactor` 增加 `Cache CacheStore` 接口（nil 即关闭缓存）；命中不调 `ask`、默认不调 `extractPreCompress`；未命中写回；`Result.FromCache` |
| 接口与适配 | `internal/compact/compact.go:107`（`Store` 或新 `CacheStore`）；`internal/transport/cli/compact.go:205`（`SummaryStore` 适配器） | 把 `store.Store` 的缓存方法接到 `compact` 接口 |
| 配置 | `cmd/silphium/main.go:650-672` | `SILPHIUM_COMPRESSION_CACHE`（默认 on）、`SILPHIUM_COMPRESSION_CACHE_MAX`、`SILPHIUM_COMPRESSION_CACHE_MAX_BYTES`、`SILPHIUM_COMPRESSION_EXTRACT_ON_HIT`（默认 off；缓存命中时是否仍执行 `extractPreCompress` 记忆抽取） |
| 维护命令 | `cmd/silphium/main.go` 子命令分发（`runPrune` 同级） | `silphium cache stats` / `silphium cache gc [--all]`（可延后） |
| 模型请求 | `internal/llm/llm.go:25`（`Request`） | 现有 `Request` 无 `Temperature` 在摘要请求中的显式设定（`compact.go:437` 未设）——不新增，记录为风险（首次压缩随机性）；不改 `llm` 包 |
| 测试 | 新 `internal/compact/cache_test.go` | key 稳定性与测试向量、命中不调模型、字节一致、失效矩阵（prompt/model/focus/prev/内容/limit/files 变） |

### 4.3 第三层：回收联动

| 改动点 | 文件 / 位置 | 说明 |
|---|---|---|
| 迁移 | 并入 `schema/0012_context_lock.surql` | `session.compact_version*`、`last_sent_version` |
| 回收递增版本 | `internal/store/store.go:388`（`pruneSession`）、`:473`（`purgeTurns`）、`:490`（`archiveSession`）；新增 `BumpContextVersion` / `SetLastSentVersion` | `purgeTurns` 全成功后、`archiveSession` 前递增并记 reason=`recycle`（条件幂等，见 3.3.1）；`PruneResult`（`:331`）加 `VersionBefore/VersionAfter`；失败路径不递增 |
| `autoPrune` 排除目标 | `cmd/silphium/main.go:501`（`autoPrune` 调用处）、`:332`（`autoPrune` 定义）、`internal/store/store.go:363`（`PruneSessions`） | `runChat` 在 `autoPrune` 前解析目标会话 id 并传排除集；`PruneSessions` 候选查询加 `AND id != $exclude`（或新参数 `exclude []string`） |
| 记录已发送版本 | `internal/transport/cli/cli.go:529`（`turn`）、`:556-566`（中断判断） | 完整回复写回成功后最佳努力 `SetLastSentVersion(ctx, sid, version)`；中断不推进 |
| 恢复检测与提示 | `internal/transport/cli/cli.go:289`（`if resumed` 分支内）、`:303`（`printSummaryBanner` 前）；`internal/transport/cli/compact.go:152` | `--resume` 与 `--session` 共用；表驱动 V/L 规则（3.3.2）；不一致打印提示并在 debug 日志打 `cold-prefix`；`compact_version` 进横幅 |
| prune 输出 | `cmd/silphium/main.go:250`（`runPrune`）、`:332`（`autoPrune`）、`internal/transport/cli/memory.go:682`（`PrintPruneResults`） | 结果行附版本变化 `vN → vN+1`（apply）；`autoPrune` 汇总行同理 |
| 会话列表（可选） | `internal/store/store.go:301`（`Sessions`）、`:82`（`SessionSummary`）、`internal/transport/cli` 的 `silphium sessions` 渲染 | 显示 `vN`（0/NONE 显示 `-`） / `已回收` |
| 测试 | `internal/store/store_test.go`（prune 相关）、`internal/transport/cli/compact_test.go`、新恢复检测/`autoPrune` 排除测试 | 覆盖 3.3 验收与失败注入 |

> 三个现有事实会影响实现，先记在这里：
> - `--resume` 的 `LatestSession` 过滤 `archived = false`（`store.go:280` 附近），刚被回收的会话不会被 `--resume` 选中；回收后的版本变更只能经 `--session <id>`（`SessionByRef`，`store.go:201`）或「离开期间在别处被压缩」的 `--resume` 路径看到。验收用例按这两条分别写。
> - chat 目前只从环境变量读配置（`llm.FromEnv`、`contextBudgetFromEnv`、`pruneAfterFromEnv`），只有 `db`/`gateway`/`setup` 读 `~/.silphium/config.toml`（`internal/service/config.go`）。所以新配置第一期走环境变量；是否同时进 `config.toml` 见 5.2。
> - `autoPrune` 在 `runChat` 里、`openSession` 之前运行（`cmd/silphium/main.go:501`）；v2 明确先解析目标并排除（3.3.2），避免「刚想续的会话被启动回收」。

---

### 4.4 现有机制对照表（v2 新增，回应评审建议 2）

| 现有机制 | 位置 | 本 PRD 是否改变 | 如何改变 / 失败降级 | 是否入缓存 key |
|---|---|---|---|---|
| `trimTools` 保护窗口（`ToolKeepTurns`、`ToolStubRunes`） | `compact.go:613` | **改变**：只在事件内调用一次，结果冻结为 `stub_map`；事件间不重算 | 配置快照随锁定版本；改配置只影响后续事件与 `--fresh`；`trimTools` 单测保留 | 否 |
| `split` 边界规则（不落 tool 结果、大轮次入摘要、尾部 `budget/2`） | `compact.go:643` | **改变**：`keepBudget = W − 摘要估算`，新增「最新一轮及其配对 tool call 必留尾部」硬约束 | 新增 `splitAtWatermark`；边界规则保留；最新轮为 tool 时整组保留 | 否（切点影响输入段，进而改变 `turns` 成分） |
| `maxSummaryRunes()` 派生（budget / 2000 / 200） | `compact.go:229` | 不变 | 作为 `limit_runes` 入 key | 是（实际返回值） |
| `Files` 合并（`previousFiles` + `filesFromTurns`） | `compact.go:420` | 不变 | `Files` 列表入 key；`ReplayTurns` 无 `Calls` 时为空列表 | 是 |
| `formatTranscript` 的 `TrimSpace` | `prompt.go:140` | 不变 | key 的 `turns` 按 `TrimSpace` 后文本计算，与 prompt 一致 | 是（规范化文本） |
| `Supersedes` 审计链 | `compact.go:557`、`summary.go:106` | 不变，规则明确 | 增量与 `--fresh` 都指向当前 locked 行；旧行 `locked=false` 保留链 | 否（`prev_hash` 用内容哈希） |
| `conversation_summary` 只追加、`AppendSummary` 单条 `CREATE` | `summary.go:84`、`:112` | **改变**：新增 `LockVersion` 负责「新行 + 旧行解锁 + session 更新」，优先单事务语句组，否则幂等 saga | 失败降级为按轮数截断；版本号不回退 | — |
| `LatestSummary` 排序（`to_seq DESC, created_at DESC`） | `summary.go:65` | **改变**（`event` 模式按 `locked=true`；`legacy` 保留旧排序） | 每会话至多一条 locked；读取失败按未压缩处理（沿用 `Prepare` 现有容错） | — |
| `ReplayTurns` 过滤（`interrupted = false`，含 `purged_at` 占位） | `summary.go:128` | 不变，口径明确为「可回放轮次」 | 占位符轮次参与后续折叠，不跳过、不形成空洞 | `turns` 成分按库内占位符文本 |
| `purged_at` 占位符与回收顺序（导出 → 摘要 → 释放 → 归档） | `store.go:388-434`、`:473` | 顺序不变；`purgeTurns` 整批化/幂等；版本在 `purgeTurns` 成功后递增 | 部分失败见 3.3.1；`archiveSession` 失败但已释放则版本已 +1，下次重试归档不重复占位/重复 +1 | 回收后 `turns` 哈希变化 → 自然 miss |
| `autoPrune` 在 `runChat` 中、`openSession` 前运行 | `main.go:501`、`:332` | **改变**：先解析本次目标会话并排除 | 失败/解析失败按原逻辑，不阻塞对话 | — |
| `PruneResult` / `pruneSession` 分步写入 | `store.go:331`、`:388` | 增加 `VersionBefore/After`；明确部分失败语义 | 导出/摘要失败跳过整会话（不变）；释放成功归档失败：版本已增、下次重试幂等 | — |
| `--resume` 走 `LatestSession`（`archived=false`） | `store.go:280`、`cli.go:510` | 不变（负向用例 US9b 固定此语义） | 回收后只能用 `--session <id>` 看到回收版本提示 | — |
| `extractPreCompress`（`fold` 内、`ask` 前） | `compact.go:435` | 改变命中时的默认：缓存命中默认不调用；未命中照常 | 开关 `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT`（缓存命中时是否仍执行 `extractPreCompress` 记忆抽取，默认 off）；`Memory.Propose` 内容 dedupe 幂等 | 否 |
| `core.wireMessages` 顺序（pinned → recall → summary → history） | `chat.go:468` | **不变**（Non-goal，Q4） | 完整请求前缀稳定不在本期承诺 | — |
| 网关 `internal/compress`（`compress_keep=4`） | `compress.go:24` | **不变**（Non-goal，Q5） | 基准指标按应用层构造的消息测；网关按 `max_size`/`compress_keep` 字节阈值规则压缩，不读本方向的锁定版本 | — |

---

## 五、配置项草案

### 5.1 环境变量（第一期，与现有 chat 配置方式一致）

| 环境变量 | 字段 | 默认值 | 取值/校验 | 与现有关系 |
|---|---|---|---|---|
| `SILPHIUM_CONTEXT_BUDGET` | `compact.budget` | `8000` | 正整数，非法报错（现有 `contextBudgetFromEnv`） | **完全兼容**：仍是触发阈值 B，不改变默认值 |
| `SILPHIUM_COMPACT_WATERMARK` | `compact.watermark_percent` | `60` | 整数 10–95；非法或 ≥100 报错 | 新增；W = floor(B × 水位 / 100)；`legacy` 模式忽略 |
| `SILPHIUM_COMPACT_MODE` | `compact.mode` | `event` | `event` / `legacy`；`legacy` 恢复旧的渐进式路径（回退与 A/B 基准） | 新增；发布初期回退开关 |
| `SILPHIUM_COMPRESSION_CACHE` | `compact.cache` | `on` | `on` / `off`；`off` 既不读也不写 `compression_cache` | 新增，第二层 |
| `SILPHIUM_COMPRESSION_CACHE_MAX` | `compact.cache_max` | `500` | 正整数（条目数上界） | 新增，第二层 |
| `SILPHIUM_COMPRESSION_CACHE_MAX_BYTES` | `compact.cache_max_bytes` | `8388608`（8 MiB） | 正整数（估算字节上界） | 新增，第二层 |
| `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT` | `compact.extract_on_hit` | `off` | `on` / `off`；缓存命中时是否仍执行 `extractPreCompress` 记忆抽取 | 新增，第二层（M4） |
| `SILPHIUM_EXTRACT_MODEL` | 摘要/抽取模型 | 现有默认 | 不变 | 作为缓存 key 的 `model` 来源 |
| `SILPHIUM_PRUNE_AFTER` | 回收阈值 | `168h` | 不变 | 第三层只在其实际回收时递增版本 |
| `SILPHIUM_COMPACT_DEBUG` | 调试日志 | 关 | 不变；新增打印版本、缓存命中、`cold-prefix` | 诊断 |

**`legacy` 模式边界（M5，明确列全）**：`SILPHIUM_COMPACT_MODE=legacy` 时：

- `Prepare` 走 v1 的渐进式路径（`trimTools` 每轮、`split` 的 `budget/2`、`fold` 写摘要行），**忽略 `SILPHIUM_COMPACT_WATERMARK`**；不读/不写 `compression_cache`（即使 `cache=on`）；不写锁定字段（`locked` 恒为 false，`version`/`kind` 只在新建行时可不写或 null）；`session.compact_version` **不递增**（保持回填值或 0）；`--resume`/`--session` 不做版本变更提示（无新变更信号）。回退到 `legacy` 是为了让旧会话恢复旧行为，而**迁移回填已经把旧会话标成 `locked=true/version=1/kind='legacy'`**：`legacy` 模式下 `LatestSummary` 走旧排序，仍会把回填行当作最新摘要使用，但忽略 `locked` 字段（不把 legacy 行当作事件式锁定），且**不再写新 locked 行**。也就是说：回填登记（迁移）与运行模式无关，两种模式都能读回填行；`event` 模式把它当锁定输入并继续事件式，`legacy` 模式把它当普通摘要并回到渐进式。来回切换模式不破坏数据（`event` 写的 locked 行在 `legacy` 下按旧排序取最新即可）。第三层 `compact_version` 在 `legacy` 下回收仍 +1（回收联动是数据层的，不依赖压缩模式），`--resume` 仍会提示回收变更；仅「压缩事件递增」被关闭。技术设计可用 `SILPHIUM_COMPACT_MODE` 做成初始化参数，不允许会话中途切换。

### 5.2 `~/.silphium/config.toml`

建议最终在 `[compact]` 段落承载同一组配置，但**第一期不依赖它**（chat 尚未读 config.toml）：

```toml
[compact]
budget = 8000            # 对应 SILPHIUM_CONTEXT_BUDGET，兼容
watermark_percent = 60   # 安全水位，占 budget 的百分比
mode = "event"           # event | legacy
cache = true
cache_max = 500
cache_max_bytes = 8388608
extract_on_hit = false   # 缓存命中时是否仍执行 extractPreCompress 记忆抽取
```

- 落地时机：当 chat 开始统一读取 `service.Config` 时，在 `internal/service/config.go` 的 `Config` 结构加 `Compact CompactConfig \`toml:"compact"\``，优先级 **环境变量 > config.toml > 默认值**（与现有 `SILPHIUM_BASE_URL` 覆盖逻辑一致，见 `cmd/silphium/gateway_detect.go`）。
- 兼容承诺：不设 `watermark_percent` 时默认 60；旧配置只写 `budget` 或只设 `SILPHIUM_CONTEXT_BUDGET` 行为与现在一致，仅压缩改为事件式。

## 六、用户故事与可验收标准

每条都可写成自动化测试（单测用 `fakeSummarizer` 计数 + 内存 `fakeStore`；集成用 SurrealDB 测试库；回放基准用脚本构造固定对话）。**「压缩后历史段」的统一取法**：对 `core.wireMessages(in, bg)` 的输出切片中、摘要 system 消息（含 `summaryHeader` 的那条）起、到当前用户行之前止的部分；无摘要时从历史第一条起。断言用序列化后的字节相等（`reflect.DeepEqual` 或 JSON 序列化比较）。

| # | 用户故事 | 可验收标准（可测） |
|---|---|---|
| US1 | 长对话越预算后只压一次，此后每轮发出的压缩历史段不再抖 | 40 轮固定脚本、Budget=800（复用 `compact_test.go:532` 的夹具）、watermark=60：当估算首次 > 800 时发生**恰好 1 次**摘要模型调用，事件后发送估算 ≤ 480（（最新一轮本身超限的场景除外，此时 `Result.Note` 说明「已压缩但仍高于安全水位」））；之后直到下一次越界，每个请求的「压缩后历史段」与前一个请求对应段**字节完全相同**；事件轮次的估算 ≤ 上一次未越界轮的估算 + 该轮增量（事件本身是唯一边界） |
| US2 | 事件间的剪工具输出不会漂移，且不受配置变动影响 | 预算 2000、含 8 段 3000 字工具输出的脚本：事件 1 以 `kind=stub` 锁定后，随后 5 轮中工具消息的 stub 文本与 seq 集合逐字节不变；期间把 `ToolKeepTurns` 从 4 改到 8、`ToolStubRunes` 从 1500 改到 5000，再跑 `Prepare`，已冻结 `stub_map` 仍不变；若事件 1 以 `kind=summary` 锁定，则 `to_seq` 之后轮次原样发送、不再被 stub |
| US3 | 下一次事件产生新版本并正确接续 | 继续 US1 直到再次 > 预算：发生事件 2，`conversation_summary` 新增 `version=2, locked=true, supersedes=事件1 行 id`，事件1 行 `locked=false` 且 `supersedes` 不变；新行 `from_seq` 等于上一版 `from_seq`（增量）、`to_seq` 等于本次切点前最后一轮，保留尾部为切点后原文，边界无空洞（`to_seq+1` 是尾部首轮或最新一行内部无缺口）；`session.compact_version` 由 1 变 2、`reason='compress'`；事件 2 后压缩历史段相对事件 1 变化（预期，用户可见 `v2 锁定` 行） |
| US4 | 同一输入两次压缩结果字节一致（缓存层） | 构造同一段历史与同 prompt/model/limit/focus/files 输入，第一次 `Prepare` 触发事件：摘要模型调用 1 次，写 `compression_cache` 1 条（`scheme="v1"`，`hits=0`）；用第二个新会话塞入**相同可回放轮次**再次触发：模型调用 **0 次**，`Result.FromCache=true`，新锁定行 `content` 与第一次 `content` `==` 逐字节相等，`cache_key` 相同，条目 `hits=1` 且 `last_hit_at` 非空 |
| US4a | `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT=off`（默认）时命中不抽取 | 同 US4 的重放场景，计数 `Extractor`：第一次（未命中）事件 `extractPreCompress` 调用 1 次；第二次（缓存命中）事件调用 **0 次** |
| US4b | `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT=on` 时命中仍抽取 | 同一场景下环境变量设 `on`：第一次（未命中）调用 1 次；第二次（缓存命中）调用 **1 次**（摘要模型仍为 0 次，`FromCache=true`） |
| US5 | 缓存 key 对关键输入敏感、对无关字段不敏感（3.2.2 测试向量 1–5 全过） | 同 3.2.2 五条向量：换 `session id` / `turn.ID` / `created_at` / `turn.model` / `usage` / `ToolStubRunes` / `ToolKeepTurns` / `WatermarkPercent` → key 不变；改 `model`、`prompt_version`、`focus`、`limit_runes`、`prev_hash`、某轮 `content` 中部字符、`role`、轮次顺序、`files` 任一项 → key 变且 miss；仅首尾空白变化 → key 不变且命中；`Files` 为空与不传等价 |
| US6 | 恢复已有会话不重复调摘要模型 | 预置带锁定版本 v2 的会话，历史估算 ≤ 预算；以计数 `Summarizer` 对 `Prepare` 跑 5 轮（不越界）：调用次数 **0**，`Result.Skipped=true` 且 `Version=2`，压缩历史段字节不变；横幅输出含 `锁定版本: v2`；`/history` 提示含 `v2`。另构造「无锁定版本、缓存预置」的会话，首次越界触发事件：调用 **0 次**（缓存命中） |
| US7 | 手动 `/compact` 与 `/compact --fresh` | `/compact 聚焦X`：未越界也写 `v+1` 锁定行，`focus=聚焦X`，`compact_version_reason='manual'`，旧行解锁；`/compact --fresh 聚焦Y`：新行 `from_seq=1`、`to_seq` 为当前切点、`supersedes=当前 locked 行`、`stub_map` 按当前配置重算，旧行保留且 `locked=false`；`/compact --fresh` 在输入与上次相同时（同模型/prompt/焦点/limit/files）走缓存且文本字节相同；加 `--no-cache` 时调模型一次并覆盖条目 |
| US8 | 回收时记录版本变更且幂等 | `PruneSessions(apply=true, ...)` 对一个已压缩会话（v2）执行成功后：`session.compact_version=3`、`compact_version_reason='recycle'`、`compact_version_at` 非空、`archived=true`，`PruneResult.VersionBefore=2, VersionAfter=3`；dry-run 或导出失败/摘要失败跳过的会话版本不变、`VersionAfter==VersionBefore`；无摘要历史的会话（v0）回收后 `compact_version=1`、reason `recycle`。回收后再触发压缩事件：以占位符文本计算的 key 与回收前不同 → `compression_cache` 不命中（`FromCache=false`），模型被调用 1 次。**失败注入**：模拟 `archiveSession` 失败而 `purgeTurns` 成功 → 版本已 +1、`PruneResult.Error` 非空、`archived=false`；再次 `PruneSessions` → `purgeTurns` 零行受影响、版本不再 +1、归档成功。模拟 `purgeTurns` 中途失败 → 版本不变，重试后补齐剩余行并 +1 恰好一次 |
| US9 | 用 `--session <id>` 打开已回收会话时检测版本变化并提示 | 回收会话（v2→v3）后以 `--session <id>` 续接：输出含 `版本 v2 → v3`、`原因: 回收`、`旧压缩历史段的缓存不再适用`；`last_sent_version` 在恢复后首轮**完整**回复写回后更新为 3；退出再以 `--session <id>` 打开不再提示；流式中断（`interrupted`）的首轮不推进 `last_sent_version`，再次打开仍提示一次。未发生变更的 `--session` 续接不打印提示 |
| US9b | `--resume` 不选中已回收会话（负向用例） | 回收会话后，`LatestSession`/`--resume` 不会返回该已归档会话（`archived=false` 条件不变）；`--resume` 续到的是另一个未归档会话或无会话新建；若离开期间该会话在另一终端被压缩过（v3→v4，未归档），`--resume` 选中它并打印 `原因: 压缩` 提示 |
| US10 | 旧数据升级兼容与迁移可重放 | 用 0012 之前的 schema 造一个带 3 行 `conversation_summary`（`to_seq` 递增）的会话，应用 0012：最新行变 `version=1, locked=true, kind='legacy'`，其余 `locked=false, version=1, kind='legacy'`，`session.compact_version=1, reason='legacy'`；**再次应用 0012：受影响行数 0**（对 summary 与 session 各自断言）；未压缩过的会话 `compact_version` 保持 0；`Prepare` 预算内不调模型、直接发送该 `content`；下一次越界事件写 `version=2`、`supersedes=legacy 行` |
| US11 | 失败不打断对话 | 摘要模型与主模型都失败：兜底摘要锁定（`version+1`、`compact_version+1`、reason `compress`），缓存条目数不变；`Store.LockVersion` 失败：降级为旧按轮数截断，`session.compact_version` 不增，本轮正常回复；缓存写失败但锁定成功：锁定生效、下一同输入再调一次模型；命中路径条目异常（空 content）：按 miss 重算 |
| US12 | `SILPHIUM_COMPACT_WATERMARK` 与 `legacy` 模式 | Budget=10000、水位=50 → 事件后发送估算 ≤ 5000（除非单轮超限，此时 `Note` 含「高于安全水位」且仍 ≤ B）；水位 `0`/`100`/`abc` 启动报错且错误信息含变量名；`SILPHIUM_COMPACT_MODE=legacy`：`Prepare` 行为与当前版本回归一致——不写锁定字段、`compact_version` 不因压缩变、不读写 `compression_cache`、忽略水位环境变量；`legacy` 下回收仍使 `compact_version+1` |
| US13 | `autoPrune` 不回收本次要打开的目标会话 | 造两个都超过 `SILPHIUM_PRUNE_AFTER` 的未归档会话 A、B；`runChat --session <A>`：`autoPrune` 只回收 B，A 保持 `archived=false` 且版本不变；`--resume`（A 最近活跃）时同样排除 A；无目标的新会话启动时 A、B 都被回收；不传 `--session`（新会话）时排除集为空 |
| US14 | 并发写入不产生矛盾版本 | 两个 `Compactor` 对同一会话并发 `Prepare` 且都越界：至多一个成功写入新锁定行；另一个检测到 `prev.Version` 不匹配后重读，若已 ≤ B 则直接发送（不再调用模型）并打印 `另一终端已完成压缩（版本 vX→vY），本轮跳过`，否则以新 `prev` 重试至多一次；最终 `locked=true` 行恰好一条、`session.compact_version` 等于该行 `version`、相邻行 `Supersedes` 链完整。并发回收与压缩：回收先 +1 后压缩放弃本次写入（不调模型），或压缩先写后回收再 +1，两者都接受，但最终 `compact_version` 与「模型实际看到的历史版本」一致 |
| US15 | 指标可观测（口径落实） | 回放脚本（`testdata/` 新增或脚本目录）对每轮请求记录 `(turn_seq, event_version, compact_version, compressed_history_hash, estimate_tokens)` 到 JSONL；「压缩历史段稳定率」由该 JSONL 按第七节公式算出；`legacy` 模式跑出基线数值写入 `docs/design/compression-lifecycle/baseline.md` |

---

## 七、成功指标

**测量方式（v2 写清口径）**：

1. **回放脚本**：沿用 `docs/memory-redesign.md` 第六节「先有基准再谈变好」的做法。脚本构造固定对话并逐轮调用 `App.context`/`Compactor.Prepare`，把每轮实际发给模型的消息（`core.wireMessages` 的输出）估算 tokens 并记录到 JSONL。两档：40 轮脚本（Budget 800 / 2000）、32k 预算长脚本（对标 delbina 口径）。
2. **每轮记录字段**：`turn_seq`、`compact_version`（本轮 `Prepare` 后）、`event`（本轮是否发生压缩事件：`summary`/`stub`/`recycle`/`none`）、`compressed_history_hash`（压缩历史段序列化后的 sha256）、`compressed_history_tokens`（`Estimate` 之和）、`estimate_tokens`（完整 wire 消息的 `Estimate` 之和）、`summary_model_calls`（本轮摘要模型调用次数）。
3. **token 计费数据的现状**：schema 有 `turn.usage option<object> FLEXIBLE`（`schema/0001:38`），但现有代码**没有任何写入者**（`appendTurn` 不写 usage，网关 `/stats` 只统计字节），`llm` 流式响应也不暴露 provider usage。因此第一期「tokens」一律用 `Estimate()`（与预算同一保守代理）在回放中测量；若 M2 时 `llm`/gateway 能拿到 usage，再补传真实 `prompt_tokens`/`cached_tokens`。这是已知测量限制（Q7）。

| 指标 | 操作定义 | 现状基线 | 目标 |
|---|---|---|---|
| **压缩历史段稳定率** | 回放 JSONL 中，把 `event` 为 `none` 的请求按 `compact_version` 分组、组内按 `turn_seq` 排序；相邻两请求 `compressed_history_hash` 相等的对数 ÷ 总相邻对数。事件轮次（`event != none`）不计入组内，也不与前一组请求配对。**只测应用层发出的压缩历史段，不含 pinned/recall/system/tools/网关** | 由 M1 开工前用 `SILPHIUM_COMPACT_MODE=legacy` 跑 40 轮脚本实测并记录数值到 `baseline.md`（定性原因：修剪窗口滑动、切点前移、重新摘要；不预设数字） | **100%**（事件间隔内无任何压缩历史段字节变化；事件本身是唯一边界） |
| **压缩历史段变更次数** | 回放中 `compressed_history_hash` 相对上一请求发生变化的次数 | 基线同法实测（预期远大于事件数） | = 压缩事件数 + 回收次数；事件间隔内 0 次多余变更 |
| **计费输入 / 全量历史** | 回放总 `estimate_tokens` 之和 ÷ 每轮全量重发历史的 `Estimate` 之和（应用层口径；完整请求含 pinned/recall，但网关压缩前） | 参考 delbina 滑动窗口口径 **1.08×**（外链路数与本机估算口径不同，仅作方向）；本机 `legacy` 基线同法实测 | 本机实测 ≤ **0.65×**（对标事件式参考值 0.57×；以实测为准，若 pinned/recall 占比导致达不到，在 M1 基线报告注明并调整口径） |
| **摘要模型调用次数** | 回放/会话生命周期内 `summary_model_calls` 之和 | `legacy` 基线实测 | 事件数 × 1（未命中）；缓存命中 / 已锁定恢复为 **0 次**；同输入重建 **0 次**；US4 断言第一次 1 次、第二次 0 次 |
| **缓存命中率** | 压缩事件中 `Result.FromCache=true` ÷ 事件数，按「已锁定恢复（不查缓存）」「`--fresh` 重建」「普通新增长事件」分组 | 无 | 已锁定恢复 100% 不调模型（不查缓存）；同输入 `--fresh` 100% 命中；普通新增长事件以 miss 为主（允许） |
| **回收版本覆盖** | `PruneResult` 成功（`Error==""`）且 `VersionAfter == VersionBefore+1` 的比例 | 无此概念 | **100%**（US8 含失败注入用例）；恢复检测与提示覆盖 US9/US9b 全部组合 |
| **上下文正确性不回退** | 40 轮回放中「早期约定」问答、`/history` 占位显示、`search_turns` 取回原文 | 现有基准全过 | 与基线持平或更好 |

---

## 八、分阶段里程碑与风险

### 8.1 里程碑（每项准出都对应可执行命令/断言）

| 里程碑 | 范围 | 内容 | 准出（可执行） |
|---|---|---|---|
| **M1 事件式锁定（P0）** | 第一层 | 迁移 0012（锁定字段 + 回填）；`Prepare` 事件式；`splitAtWatermark`；`stub_map` 冻结；水位与 `SILPHIUM_COMPACT_MODE`；CLI 事件行/横幅/`/history`；`/compact --fresh` 解析；US1–US3、US10–US12、US15 | `go test ./internal/compact/... ./internal/store/... ./internal/transport/cli/...` 全绿且含 US1–3/US10–12 用例；`baseline.md` 写入 `legacy` 实测的压缩历史段稳定率、计费输入比；`event` 模式 40 轮回放稳定率 = 100%；`legacy` 模式回归测试全绿；可单独发布 0.5.0，`legacy` 回退开关可用 |
| **M2 压缩缓存（P1）** | 第二层 | 迁移 0013 `compression_cache`；`cache.go` 哈希与测试向量；命中/写入/统计/双限 GC；`--resume`/`--fresh` 路径校验；`SILPHIUM_COMPRESSION_EXTRACT_ON_HIT`（`compact.extract_on_hit`）开关；US4–US6、US7(fresh 部分) | `cache_test.go` 覆盖 US5 五条向量与 US4 字节一致；回放 JSONL 中同输入第二次 `summary_model_calls=0`；`cache stats`/`gc` 单测通过；基线记录摘要调用次数下降 |
| **M3 回收联动（P2 第一步）** | 第三层 | `LockVersion` 事务或 saga；`BumpContextVersion`/`SetLastSentVersion`；`pruneSession` 递增与幂等；`autoPrune` 排除目标；恢复检测与提示；US8、US9、US9b、US13、US14 | US8 失败注入两用例通过；US13 双会话排除用例通过；`--session` 打开回收会话输出含版本变化提示；`silphium prune --apply` 输出 `vN → vN+1`；`sessions` 显示 `-`/`vN`/`已回收` |
| **M4 长期（后续）** | 第三层延伸 | 统一生命周期事件、缓存淘汰状态联动、清理 `legacy` 路径、可选「回到旧锁定版本」、真实 usage 采集（Q7） | 另立设计文档，不阻塞 M1–M3 发布 |

顺序理由：M1 改动最小且直接吃压缩历史段稳定收益；M2 依赖 M1「一次事件 = 一次确定性折叠」的边界，否则缓存 key 的输入不稳定；M3 依赖 M1 的版本号载体，且回收是低频路径，排最后。

### 8.2 风险

| 风险 | 影响 | 缓解 |
|---|---|---|
| 一次事件折叠的段落比现状长（现状多次小折叠），摘要质量可能下降 | 早期事实丢失 | 水位留足尾部、`maxSummaryRunes` 不变、`Previous` 合并、焦点指令、`/compact --fresh` 重压、`search_turns` 兜底；M1 回放必须含「40 轮约定召回」 |
| 完整请求前缀仍受 pinned/recall/system/tools/网关影响，压缩历史段稳定 ≠ 完整前缀命中 | 实际缓存命中率低于预期、计费输入比达不到 0.65 | 明确指标口径为「压缩历史段」（S1）；Q4/Q5 单列；回放同时记录 `estimate_tokens` 与 `compressed_history_tokens` 两个口径并分别报告 |
| 网关层 `internal/compress` 按「最近 N 条工具消息」滑动 | 即使应用层压缩历史段稳定，网关处理后仍可能漂 | 不改网关（Q5）；指标按应用层发出消息测并注明；后续另立需求 |
| `Estimate` 粗估（字符/3）与上游真实 tokenizer 有偏差 | 水位后仍可能超真实窗口，或压缩过早 | 沿用保守方向（CJK 高估约 2×）与现有预算语义；水位 60% 留 40% 余量；不换 tokenizer；Q7 记录真实 usage 缺失 |
| 模型首次压缩有随机性（未缓存时；摘要请求未设 `Temperature`，`compact.go:437`） | 同一历史两会话首次压缩文本不同 | 缓存把「第二次」起确定化；不在本期给摘要请求加 `Temperature`（改采样会改 prompt 行为与 `prompt_version` 语义），列为后续；验收只要求同 key 缓存后一致 |
| 兜底摘要被锁定但质量低 | 用户看到低质摘要却不再自动重算 | 兜底提示保留（`Fallback` 标记），可 `/compact --fresh` 重来；失败冷却不变；不入缓存 |
| 旧数据回填误判（同 `to_seq` 多行、`to_seq` 空洞） | 锁定版本指向错行 | 按 `(session, to_seq DESC, created_at DESC, id DESC)` 稳定排序；`locked IS NONE` 只选中未回填行；重放零行断言（US10）；`kind='legacy'` 可识别 |
| 多终端并发同一会话 | 版本号/锁定行竞争 | CAS 校验 `prev.Version`，冲突重读、若已 ≤ B 则不再压、否则至多重试一次（US14）；回收与压缩并发见 3.3.1 |
| 回收分步写入部分失败 | 假版本信号或半清空 | 版本在 `purgeTurns` 整批成功后递增；`purged_at IS NONE` 幂等重试；US8 两个失败注入用例 |
| 事务能力未验证（`surrealdb.go/v2` 的 `BEGIN/COMMIT` 多语句） | `LockVersion` 不能原子 | 3.3.1 给出 saga 备选（顺序写 + `version` 最大读 + CAS 条件更新）；M1 技术设计先验证事务可用性 |
| 缓存表增长 / 敏感内容 | 库体积、隐私 | 双限（条目数 + 字节）+ LRU GC + 可关闭；`prune` 输出附缓存条目数；文档写明不随 `--no-export` 清除；`doctor` 可见 |
| `last_sent_version` 因中断未推进导致误报一次 | 用户看到一次多余提示 | 语义上保守正确；仅在 `V > L` 且 `L` 非空时提示（表 3.3.2）；流式中断不推进是明确选择 |

---

## 九、开放问题（v4 状态：Q1–Q8 全部已决）

> 规则（与 00-sdlc 对齐）：**Q1–Q8 全部已决（Q1–Q3 于 v2 决，Q4–Q8 于 v4 由 owner 批准按推荐关闭），无阻塞开放项**；结论同时写入「附 A：决策记录」。

### Q1 缓存 key 的内容 —— 已决（v2）

- **结论**：采用 3.2.2 的可执行规格（`scheme` + `prompt_version` + `model` + `limit_runes` + `focus` + `prev_hash` + `TrimSpace` 后的逐轮 `(seq, role, content)` + `Files` 有序列表），三者一致地反映在 `compression_cache` 表字段上；`stub_map` 不入缓存、不入 key。理由见 S3/S5。
- 遗留：若将来对 `Previous` 做截断，须同步改 `prompt_version` 或 `prev_hash` 对象（写入 3.2.2 规则）。

### Q2 手动重新压缩 —— 已决（v2）

- **结论**：`/compact [焦点]` 增量事件（`reason='manual'`）；新增 `/compact --fresh [焦点]` 从 `seq 1` 重压，`from_seq=1`、`supersedes=当前 locked 行`、`stub_map` 按当前配置重算、**不传 `Previous`（`prev_hash = none`）**，默认查缓存，`--no-cache` 跳过读并覆盖写；不做 `--rollback`；无焦点时不沿用上一版焦点。`--list` 版本列表可选延后。

### Q3 旧 `conversation_summary` 兼容 —— 已决（v2）

- **结论**：回填为 `version=1, locked=true, kind='legacy'`；`session.compact_version=1, reason='legacy'`；其余旧行 `locked=false`；守卫 `locked IS NONE`（`locked` 字段无默认值，未回填旧行为 NONE）；回填与运行模式无关，`legacy` 模式读回填行但忽略锁定语义（5.1）。`kind='stub'` 也写 `conversation_summary`（锁定边界同表同查询）。回填后首次 `--resume` 不弹升级提示。

### Q4 动态注入位于压缩历史段之前，怎么办？—— 已决（v4，owner 批准按推荐）

`wireMessages`（`internal/core/chat.go:468`）的顺序是：`pinned` → `recall`（每轮按当前输入检索 top 5，内容每轮可能变）→ 摘要消息 → 逐字历史 → 最新用户行。即使压缩历史段完全稳定，前面的召回段每轮变，**上游从第 1 个 token 起的前缀缓存仍可能 miss**。本方向 Non-goal，只保证压缩历史段（S1 已改口径）；是否把动态召回移到历史之后或拆成「稳定前缀 + 尾部动态段」需 owner 确认，属 `core` 改动另立需求。**owner 结论（v4）：按推荐关闭**——本期只交付压缩历史段稳定，成功指标（七、）按此口径；动态召回位于压缩历史段之前属 `core` 改动，另立需求，不在本期。

### Q5 网关层 `internal/compress` 与事件式锁定的关系 —— 已决（v4，owner 批准按推荐）

网关转发时对工具消息做规则式压缩（`compress_keep=4`，`internal/compress/compress.go:24` 起），按「从后往前数最近 N 条工具消息」决定跳过谁，集合随新工具消息到来而变，可能改动应用层锁定的较早工具消息。本方向不改网关。**owner 结论（v4）：按推荐关闭**——基准指标按「网关之前（应用层构造的消息）」测（七、测量方式已此口径）；网关层 `internal/compress` 本方向不改，是否事件式/按 seq 冻结另立需求。

### Q6 版本号语义是否需要区分「压缩版本」与「上下文版本」—— 已决（v4，owner 批准按推荐）

本文合并为一个 `session.compact_version`（压缩、回收、手动、stub 都 +1；`compact_version_reason` 区分），回收与压缩共用版本序列（S4 表格）。另一方案是 `compact_version` + `context_epoch` 分开。**owner 结论（v4）：按推荐关闭**——合并为单一 `session.compact_version`（压缩/回收/手动/stub 均 +1，`compact_version_reason` 区分），不拆分 `context_epoch`。

### Q7 token 计费数据来源 —— 已决（v4，owner 批准按推荐）

`turn.usage` 有字段无写入者，网关 `/stats` 只有字节统计，`llm` 流式响应未暴露 usage。第一期指标以 `Estimate()` 代理测量（第七节）；是否在 M1 同时让 `llm` 或网关采集 provider 的 `prompt_tokens`/`cached_tokens`（可更准确验证 delbina 口径）需 owner 决定。**owner 结论（v4）：按推荐关闭**——第一期指标用 `Estimate()` 代理；真实 provider `prompt_tokens`/`cached_tokens` 采集后置到 M2/M4。


### Q8 多终端并发写同一会话的 CAS/冲突策略 —— 已决（v4，owner 批准按推荐并定死实现细节）

第一轮评审建议 7 的残留：3.3.1 已给方向——写新锁定行前校验「当前 `locked=true` 行的 `version` == 本次读取的 `prev.Version`」，不匹配则重读、预算内放弃本次事件、否则以新 `prev` 至多重试一次；回收与压缩并发时回收 +1 使压缩放弃写入（US14）。仍未定的是实现层细节：CAS 用 SurrealDB 条件 `UPDATE … WHERE` 还是应用层比较、写冲突后是「重读后本轮不再重试」还是「至多重试一次」的最终选择、以及多终端同时 `/compact` 的用户可见提示（哪个终端的事件行生效、另一终端是否打印被跳过的说明）。**owner 结论（v4）：按推荐并定死实现细节**：

- **CAS 实现**：用 SurrealDB 条件更新 `UPDATE … WHERE version = $prev`（按 `locked=true` 且 `version == prev.Version` 为条件；事务不可行时如此）；若 M1 技术设计验证 `QueryRaw` 的 `BEGIN…COMMIT` 事务可用，则改用事务语句组（3.3.1 已有优先顺序）。
- **冲突后策略**：不重试压制对方——重读当前锁定行；若已 ≤ B 直接发送（不再调模型）；否则以新 `prev` 至多重试一次。
- **多终端可见提示**：冲突的一端打印一行 `另一终端已完成压缩（版本 vX→vY），本轮跳过`。
- **回收与压缩并发**：按 3.3.1 已有规则（回收 +1 使压缩放弃本次写入）。

---

## 附 A：决策记录（随阶段更新）

| 日期 | 问题 | 结论 | 依据 |
|---|---|---|---|
| 2026-12-24 | 优先级与三层拆分 | 按 owner 给定：事件式锁定 → 压缩缓存 → 回收联动 | 任务方向 |
| 2026-12-24 | 指标口径 | 改名「压缩历史段稳定率」，完整请求前缀不在本期承诺 | Codex 评审 S1 |
| 2026-12-24 | Q1 缓存 key | 采用 3.2.2 可执行规格；`stub_map` 不入缓存 | Codex 评审 S3/S5 |
| 2026-12-24 | Q2 手动重压 | `/compact` 增量 + `/compact --fresh` 重来；不 rollback | Codex 评审建议/Q2 |
| 2026-12-24 | Q3 旧数据兼容 | 回填 `v1/legacy/locked`，`locked IS NONE` 守卫，重放零行 | Codex 评审 L1 |
| 2026-12-24 | 恢复入口措辞 | `--resume` 只恢复活跃会话（负向 US9b）；回收后版本提示由 `--session <id>` 或「别处压缩」的 `--resume` 触发；`autoPrune` 先排除目标 | Codex 评审 S2 |
| 2026-12-24 | 回收写入原子性 | 优先事务语句组，否则幂等 saga；版本在 `purgeTurns` 整批成功后递增；失败语义见 3.3.1 | Codex 评审 S2/S4 |
| 2026-12-24 | Q4 动态注入位置 | 已决（owner 批准按推荐）：本期只交付压缩历史段稳定，指标按此口径；动态召回在压缩段之前属 `core` 改动另立需求 | owner v4 批准 |
| 2026-12-24 | Q5 网关层压缩 | 已决（owner 批准按推荐）：基准指标按网关之前（应用层构造的消息）测；网关 `internal/compress` 本方向不改、另立需求 | owner v4 批准 |
| 2026-12-24 | Q6 版本号语义 | 已决（owner 批准按推荐）：合并为单一 `session.compact_version`（压缩/回收/手动/stub 均 +1，`compact_version_reason` 区分），不拆分 `context_epoch` | owner v4 批准 |
| 2026-12-24 | Q7 token 计费来源 | 已决（owner 批准按推荐）：第一期指标用 `Estimate()` 代理，真实 provider `prompt_tokens`/`cached_tokens` 采集后置 M2/M4 | owner v4 批准 |
| 2026-12-24 | Q8 多终端并发 CAS/冲突 | 已决（owner 批准按推荐）：CAS 用条件更新 `UPDATE … WHERE version = $prev`（事务可用则事务语句组）；冲突后重读、≤ B 直接发送、否则以新 prev 至多重试一次；冲突端提示「另一终端已完成压缩（版本 vX→vY），本轮跳过」；回收并发按 3.3.1 | owner v4 批准 |
| 2026-12-25 | O11 两套版本号口径（技术评审 B1 引出的 PRD 文字同步） | 已决（owner 批准技术评审按推荐）：`conversation_summary.version` 为摘要行序号（新行 = 本会话最大 version + 1）；`session.compact_version` 为上下文版本（压缩事件 = SV + 1，回收独立 +1，不回退）；`last_sent_version`/恢复检测/冲突提示取 `compact_version`，事件行/横幅「v<N> 锁定」取行 version；无回收时两数相等 | owner 批准；技术设计 v2 §4.5.1、O11 |

---

## 附 B：交叉评审处理记录

评审文件：`docs/design/compression-lifecycle/reviews/codex-review.md`（总体 6/10，结论「需修订」）。下表逐条列出处理结果。修订后的本文为 v2。

### 必改三项

| 编号 | 评审意见摘要 | 处理 | 修订位置 |
|---|---|---|---|
| **S1** | 「前缀字节稳定」指标名实不符；完整请求前缀受 pinned/recall/system/tools/网关影响；1.4、3.1.2、七、成功指标仍用「前缀」 | **已改**：全文统一术语「压缩历史段」与「完整请求前缀」；1.1/1.4/3.1.2/3.1.5/七/八/九 改词；七、指标改名「压缩历史段稳定率」并给操作定义（按 `compact_version` 分组、事件轮次不计入）；明确完整请求前缀不在本期承诺并指向 Q4/Q5；Non-goals 增加 `core.wireMessages` 顺序不改 | 顶术语边界、1.1、1.4、二、3.1.2、3.1.5、七、8.2、Q4/Q5 |
| **S2** | 3.3.2/US9 标题仍写「`--resume` 检测」，与 4.3 注释矛盾；未定义 `autoPrune` 与打开目标会话的关系；未定义 `pruneSession` 分步写入失败的原子语义 | **已改**：3.3.2 标题改「打开已有会话时检测」，加 `--resume`（只恢复 `archived=false`，负向用例 US9b）与 `--session <id>`（可打开已回收）统一检测路径；`autoPrune` 前先解析目标会话并作为排除集传入 `PruneSessions`（US13）；3.3.1 给出 `pruneSession` 顺序（导出→摘要→`purgeTurns` 整批/幂等→递增版本→`archiveSession`）与部分失败语义、`VersionBefore/After`、US8 失败注入用例；`LockVersion` 优先事务语句组、备选 saga、并发 CAS（US14） | 3.3.1、3.3.2、4.3、US8/US9/US9b/US13/US14、8.2 |
| **S3** | 缓存 key 与表字段不一致（表缺 `scheme`、逐轮摘要、`Files`；`limit_runes` 与 `maxSummaryRunes` 派生未入 key；`stub_map` 归属冲突；`TrimSpace` 与 `Content` 不一致；`prev_hash` 语义） | **已改**：3.2.1 表补 `scheme`、`files_count`，删去 `stub_map`（明确只归 `conversation_summary`）；3.2.2 改为可执行字节规格（长度前缀编码）并写 5 条测试向量；`limit_runes` 定义为 `maxSummaryRunes()` 实际返回值；`turns` 按 `TrimSpace(content)`（与 `formatTranscript` 一致）并明确「仅首尾空白不变 key」；`prev_hash` 定义为完整 `Previous` 内容 sha256 并写变更约束；`Files` 入 key；Q1 改为已决并引用 3.2.2 | 3.2.1、3.2.2、3.2.3、3.2.4、Q1、US4/US5 |

### 严重/中等/轻微逐条

| 编号 | 评审意见摘要 | 处理 | 修订位置 / 理由 |
|---|---|---|---|
| **S4** | 版本号语义混用（`/compact` 记 manual 还是 compress）；`compact_version` 与 `summary.version` 同步未表格化；现有无事务 | **已改**：3.3.1 加「四条运行路径 + 一条迁移回填 × 五字段」表（自动事件 `compress`/`stub`、手动 `manual` 优先、回收 `recycle`；迁移回填 `legacy` 单列一行）；3.1.5 去掉「只有下一次事件」绝对表述；明确 `LockVersion` 优先 `QueryRaw` `BEGIN…COMMIT`，不可行则幂等 saga + `version` 最大读方 + CAS；并发规则单列 | 3.1.5、3.3.1、4.1、8.2、US14 |
| **S5** | `stub_map` 归属、生成时机、字节稳定未闭合 | **已改**：`stub_map` 只属于锁定版本、不入缓存表、不入 key；生成规则写明（事件时配置快照、`seq` 升序、seq 唯一、单一纯函数、`[工具输出已省略 N 字符，可用 search_turns 取回]`）；配置变更只影响后续事件与 `--fresh`；`kind=stub` 不写缓存 | 3.1.1、3.1.3、3.2.1、3.2.4、4.4、US2 |
| **M1** | `openSession` 与 `Chat` 行号混写；`Compactor`/`Result` 字段归属混写；建议以函数名为准 | **已改**：3.3.2 写「`Chat` 中 `openSession` 返回后（`cli.go:289`、`:303`），`openSession` 定义在 `:503`、`Chat` 在 `:277`」；4 节开头声明以函数名为准；4.1 分清 `Compactor` 输入与 `Result` 输出字段 | 3.3.2、四、4.1 |
| **M2** | 遗漏 `Supersedes` 链、`purged_at` 语义、`ReplayTurns` 过滤条件的复述 | **已改**：3.1.1 定义「可回放轮次 = `interrupted=false`，含 `purged_at` 占位」；3.1.3 写明 `Supersedes` 规则（增量与 `--fresh` 均指向当前 locked 行，旧行链保留）与占位符参与折叠、不跳过不空洞；4.4 对照表补齐三项 | 3.1.1、3.1.3、3.4、4.4 |
| **M3** | 事件切点与现有 `split` 规则不一致（`W` 参数、tool 边界、最新轮为 tool、候选段范围） | **已改**：3.1.3 明确候选段 `after(turns, prev.ToSeq)`；新增 `splitAtWatermark(candidate, keepBudget = W − 摘要估算)` 替换 `budget()/2`；写清 tool 边界后移规则与「最新一轮及其配对 tool call 必留尾部」硬约束及超限行为；4.4 列差异 | 3.1.3、3.1.4、4.1、4.4、US1/US2 |
| **M4** | 缓存命中与 `extractPreCompress`/记忆候选关系未说清，旁注式段落未收尾 | **已改**：删除旁注式写法；3.2.3 明确默认策略（命中不调 `extractPreCompress`、未命中照常），可选开关 ~~`SILPHIUM_COMPRESS_PRECOMPRESS_ON_HIT`~~ → v3 改名 `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT`（`compact.extract_on_hit`，默认 off），说明 `Memory.Propose` 内容 dedupe 幂等；US4 断言调用次数 | 3.2.3、5.1、4.4、US4（v3 改名见附 C 的 N1） |
| **M5** | `legacy` 模式下缓存/版本号/回填/水位等边界未写全；`maxSummaryRunes` 与水位交互 | **已改**：5.1 新增「`legacy` 模式边界」段：忽略水位、不读写缓存、不写锁定字段、压缩不递增版本、回收仍递增、回填与模式无关、读取走旧排序；3.1.3 明确 `maxSummaryRunes` 不随水位变化且作为 `limit_runes` 入 key；US12 断言 legacy 行为 | 3.1.3、3.2.2、5.1、3.4、US12 |
| **M6** | 指标与验收可测性不足（「事件间隔」无操作定义、基线无数字、里程碑准出无阈值、提示文本/日志字段不统一、`turn.usage` 未核对） | **已改**：七 给操作定义（JSONL 字段、按 `compact_version` 分组、事件轮次不计入）、说明 `turn.usage` 无写入者因此第一期用 `Estimate()` 代理并新增 Q7；基线改为「M1 开工前 `legacy` 实测记录到 `baseline.md`」不预设数字；8.1 准出写具体测试命令与断言；US 表格引用具体提示子串与 `SILPHIUM_COMPACT_DEBUG` 字段；新增 US15 指标可观测 | 六、七、八 8.1、Q7、US9/US15 |
| **L1** | 回填策略与 `LatestSummary` 排序、`locked IS NONE` 语义、幂等细节缺口 | **已改**：3.4 写 6 步可重放步骤（字段无默认使旧行 `locked=NONE`；`(session, to_seq DESC, created_at DESC, id DESC)` 稳定排序；全部 UPDATE 带守卫；重放零行断言；legacy 行规则）；US10 显式断言第二遍零行受影响 | 3.4、US10、Q3 |
| **L2** | `compact_version` 0/NONE 与 `last_sent_version` 边界语义、流式中断是否推进 | **已改**：3.3.1 写 0/NONE 显示 `-`、`last_sent_version` 仅完整回复写回后推进、中断不推进；3.3.2 加 V × L 规则表（0/NONE、1/NONE、V≥1/NONE、相等、小于且 recycle、小于且非 recycle） | 3.1.5、3.3.1、3.3.2、US9、US9b |
| **L3** | 安全与清理策略不够具体：`compression_cache` 是否随 `prune`/`--no-export` 清理、是否进归档导出、是否 `doctor` 可见；容量只有条目数无字节上限；回收后 miss 无具体哈希验证 | **已改**：3.2.1 增隐私边界段（不随 `prune --no-export` 自动清除，`prune --apply` 输出附条目数，`doctor` 校验新表/字段，不额外导出）；3.2.5 改为条目数 + 字节双限（`SILPHIUM_COMPRESSION_CACHE_MAX_BYTES`）并给出 `cache stats`/`cache gc --all`；3.2.4「回收置为占位符」一行给了 `a1…` → `b2…` 的具体哈希输入示例；US8 回收后 miss 用例与 4.4 对照表 | 3.2.1、3.2.4、3.2.5、5.1、4.4、US8 |
| **L4** | SDLC 与 PRD 的准出/里程碑不对齐（「阶段 1–3 只写文档」vs M1–M3 含代码；未知项不应进入实现） | **已改**：`00-sdlc.md` 改为「阶段 0–3（方向、PRD、交叉验证、技术设计）只写文档；阶段 4–6 是开发/测试/发布，按 M1–M3 里程碑推进」；规定 Q4–Q7（v3 起调整为 Q4–Q8）必须在 M1 技术设计前关闭，否则不得进入实现；删除「未定前按推荐做」冲突句 | `00-sdlc.md`、九、附 A |

### 改进建议 1–7

| # | 评审建议 | 处理 |
|---|---|---|
| 1 | 先修 S1/S2/S3 再写技术设计 | **已改**：三项均完成（见上），并新增决策记录；状态改为「待第二轮交叉验证」 |
| 2 | 补「现有机制对照表」 | **已改**：新增 4.4 节，覆盖 16 项机制（是否改变、如何变、失败降级、是否入 key） |
| 3 | 缓存 key 写成可执行规格 + 测试向量 | **已改**：3.2.2 字节级规格 + 5 条向量；US5 与 `cache_test.go` 对其逐条断言 |
| 4 | 字节稳定写成可观测口径；完整前缀列为 Non-goal 或单独立项 | **已改**：术语边界 + 七、操作定义 + US15 JSONL 字段；完整前缀明确 Non-goal（Q4/Q5）；delbina 对照注明口径差异 |
| 5 | 迁移回填写成可重放步骤 | **已改**：3.4 六步 + SurrealQL 片段 + 幂等断言（US10）；编号 0012/0013、0010 留白说明保留 |
| 6 | 补隐私与清理策略 | **已改**：3.2.1 隐私边界（不随 `prune --no-export` 清除、`prune` 输出条目数、`doctor` 可见）；3.2.5 双限（条目数 + 字节）；`cache gc --all` |
| 7 | 补失败与并发边界 | **已改**：3.1.3 失败阶梯（兜底锁定推进版本、不入缓存、`last_sent_version` 照常）；3.3.1 并发 CAS 与回收并发；US11、US14 |

### 未照改 / 保留的说明

| 项 | 说明 |
|---|---|
| 基线具体数字 | 评审要求「现状基线跑一遍写入数字，不写 `<100%`」。PRD 阶段只写文档不改代码、也不跑 40 轮真实模型回放（会花调用），因此 v2 写明**由 M1 开工第一步用 `legacy` 模式实测并写入 `baseline.md`**，并给出可复现的记录字段；未虚构数字。 |
| 真实 token 计费（`turn.usage`） | 评审建议核对 `turn.usage` 字段。核对结果：schema 有字段但全仓库无写入者，网关 `/stats` 只有字节统计；v2 如实写明第一期用 `Estimate()` 代理并新增 Q7，不假设已有计费字段可读。 |
| 跨域 `core.wireMessages` 顺序 | Q4 未纳入本期：属 `core` 组装顺序变更，超出 owner 给定的三层范围；v2 已按评审建议将其列为 Non-goal 并在 Q4 提请 owner 确认。 |
| 网关层 `internal/compress` | Q5 未纳入本期：维持「另立需求」建议，v2 明确指标按应用层发出消息测。 |


---

## 附 C：第二轮交叉评审（v3）处理记录

评审文件：`docs/design/compression-lifecycle/reviews/codex-review-round2.md`（总体 8/10，结论「仍需修订，修完 N1/N2 后即可进入技术设计」）。本轮为最小改动，仅处理必改两项与一致性/登记项。

| 编号 | 评审意见摘要 | 处理 | 改法与位置 |
|---|---|---|---|
| **N1（必改）** | `SILPHIUM_COMPRESS_PRECOMPRESS_ON_HIT` / `compact.precompress_on_hit` 与 `SILPHIUM_COMPRESSION_*` 前缀分裂，语义表述不一，七处不一致 | **已改**：统一改名 `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT` / `compact.extract_on_hit`，默认 `off`；语义统一为「缓存命中时是否仍执行 `extractPreCompress` 记忆抽取」；US4 拆为 US4a（off：命中 0 次）与 US4b（on：命中 1 次）两行断言；全部 8 处对齐 | 3.2.3、4.2 配置行、4.4 `extractPreCompress` 行、5.1 环境变量行、5.2 TOML（`extract_on_hit = false`）、第六节 US4/US4a/US4b、8.1 M2 行、附 B 的 M4 行（标注 v3 改名） |
| **N2（必改）** | 3.2.2 的 `turns` 规格与 schema / `formatTranscript` 实际输入不一致：`role` 集合、`TrimSpace` 是否作用于 `prev_hash`、key 是否为 prompt 字节串哈希 | **已改**：3.2.2 增「`turns` 字段的实际数据约束（N2）」四条：① `role` 取 `turn.role` 实际持久化值（`user`/`assistant`；schema 断言允许 `system`，迁移测试数据若含 `system` 原样使用；`tool` 当前不落 `turn` 表）；② `turns` 的 `content` 做 `TrimSpace`；③ `prev_hash` 对 `Previous` 原样字节取 sha256、**不做** `TrimSpace`；④ 明确 key 不是 `formatTranscript` 输出字节的复刻（key 只编码 `seq`/`role`/`TrimSpace(content)`，去掉了标签与分隔），不再声称二者同字节序列化；3.2.1 补一句本期不改 `turn.role` schema | 3.2.1、3.2.2（规格、约束段、`与模型实际输入的对应` 两条） |
| **N3** | 3.1.5 事件行/横幅示例数字像验收数字 | **已改**：3.1.5 明确标注「示意格式，非验收数字」，写明验收断言的是字段与 `after ≤ W` 不等式；横幅示例补充验收字段清单 | 3.1.5 第 1、2 条 |
| **N4** | 「四条运行路径 + 一条迁移回填」口径不统一 | **已改**：3.3.1 改为「四条运行路径 + 一条迁移回填的取值（全表共 5 行；第 4 列合并列示 `conversation_summary.version` 与 `locked`，其余四列各对应一个字段）」；附 B 的 S4 行同步改为「四条运行路径 + 一条迁移回填 × 五字段」（0 值含义为字面量，不单独成行） | 3.3.1、附 B 的 S4 行 |
| **N5** | `/compact --fresh` 不以上一版摘要作 `Previous` 时 `prev_hash` 未说明 | **已改**：3.1.6 明确「`--fresh` 不以上一版摘要作 `Previous`（请求的 `Previous` 为空），因此缓存 key 的 `prev_hash = none`」；3.2.3 第 4 条与 Q2 结论同步加入 | 3.1.6、3.2.3、Q2 |
| **开放问题登记** | 多终端并发写同一会话的 CAS/冲突策略（第一轮建议 7 残留）可登记不阻塞 | **已改**：九、新增 Q8「多终端并发写同一会话的 CAS/冲突策略」，标注「M1 技术设计前关闭；评审可登记不阻塞」；Q 关闭范围更新为 Q4–Q8（PRD 第九节规则、附 A、`00-sdlc.md` 阶段 3 与开放问题纪律） | 九、Q8、附 A、`00-sdlc.md`（v3 同步） |
| **SDLC 同步** | `00-sdlc.md` 口径需与 v3 对齐 | **已改**：状态改 v3；阶段 1/2 引用 v3 与第二轮评审；关闸条件与开放问题纪律改为 Q4–Q8 | `00-sdlc.md` |

---

## 附 D：第三轮交叉评审（v4）处理记录与 Q4–Q8 关闭

> v5 补充：本轮之后的**技术设计评审**（`reviews/codex-tech-review.md`，B1/B2 + M1–M5/O10/L1–L4）及其处理记录见 `02-technical-design.md` 第十节；本文按其中 O11 同步了两套版本号口径（3.1.5、3.3.1、3.3.2 与附 A），不改变 Q1–Q8 结论。

评审文件：`docs/design/compression-lifecycle/reviews/codex-review-round3.md`（9/10，结论「可进入技术设计」，仅剩 5 处非阻塞文档残留）。本轮同时落地 owner 对 Q4–Q8 的拍板（全部「按推荐」关闭），版本升为 v4。

### 一、Q4–Q8 关闭（owner 批准按推荐，写入附 A 决策记录）

| 问题 | 状态 | 结论 | 正文同步位置 |
|---|---|---|---|
| Q4 动态注入位于压缩历史段之前 | 已决（v4，owner 批准按推荐） | 本期只交付压缩历史段稳定，成功指标按此口径；动态召回在压缩段之前属 `core` 改动另立需求 | 九、Q4、附 A、七（口径未变） |
| Q5 网关层 `internal/compress` | 已决（v4，owner 批准按推荐） | 基准指标按「网关之前（应用层构造的消息）」测；网关层本方向不改、另立需求 | 九、Q5、附 A、七 |
| Q6 版本号语义 | 已决（v4，owner 批准按推荐） | 合并为单一 `session.compact_version`（压缩/回收/手动/stub 均 +1，`compact_version_reason` 区分），不拆分 `context_epoch` | 九、Q6、3.3.1、附 A |
| Q7 token 计费来源 | 已决（v4，owner 批准按推荐） | 第一期指标用 `Estimate()` 代理；真实 provider `prompt_tokens`/`cached_tokens` 采集后置 M2/M4 | 九、Q7、七、附 A |
| Q8 多终端并发 CAS/冲突 | 已决（v4，owner 批准按推荐并定死实现细节） | CAS 用 SurrealDB 条件更新 `UPDATE … WHERE version = $prev`（事务不可行时；若 M1 验证事务可用则用事务语句组）；冲突后不重试压制对方——重读当前锁定行，已 ≤ B 则直接发送（不再调模型），否则以新 `prev` 至多重试一次；冲突端打印 `另一终端已完成压缩（版本 vX→vY），本轮跳过`；回收与压缩并发按 3.3.1 已有规则 | 九、Q8、3.3.1 补充规则 3、US14、8.2、附 A |

### 二、第三轮评审 5 处非阻塞残留

| # | 评审意见 | 处理 | 位置 |
|---|---|---|---|
| 1 | `00-sdlc.md` 第 13 行「见 PRD 附 B」指错附录，第二轮记录在附 C | **已改**：改为「见 PRD 附 C」，并补第三轮 `codex-review-round3.md` 9/10 与 v4 处理记录 | `00-sdlc.md` 阶段 2 行 |
| 2 | `00-sdlc.md` 第 34 行「PRD 附 B」口径过时 | **已改**：改为「附 B / 附 C / 附 D」 | `00-sdlc.md` 约定「风险与评审跟踪」 |
| 3 | PRD 第九节标题「（v2 状态）」版本标签残留 | **已改**：「九、开放问题（v4 状态：Q1–Q8 全部已决）」 | 第九节标题 |
| 4 | 附 B 的 M4 行自引指针「附 B 的 N1」 | **已改**：「附 C 的 N1」 | 附 B 的 M4 行 |
| 5 | 3.2.1 措辞易误读为 `system` 会进回放轮次 | **已改**：「`turn.role` 的 schema 允许 `user`/`assistant`/`system`，实际写入只有 `user`/`assistant`；工具输出不落 `turn` 表」 | 3.2.1 首段 |

### 三、收尾

- 顶部版本 → v4；第九节规则改为「Q1–Q8 全部已决（Q4–Q8 于 v4 由 owner 批准按推荐关闭），无阻塞开放项」；附 A 的「Q4–Q8 待关闭」行替换为 5 条已决记录。
- `00-sdlc.md` 同步 v4：阶段 1 引用 v4，阶段 2 引用三轮评审，阶段 3 的关闸条件改为「Q1–Q8 全部已决（v4），无阻塞开放项」，开放问题纪律同步。
