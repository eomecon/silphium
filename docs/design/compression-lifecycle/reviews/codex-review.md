# 独立交叉验证评审：压缩生命周期管理产品设计

评审对象：`docs/design/compression-lifecycle/01-product-design.md`、`docs/design/compression-lifecycle/00-sdlc.md`
评审日期：2026-12-24
评审人：Codex（独立 reviewer，不参与写作）
评审基准：当前工作区代码与 schema、`AGENTS.md`、任务中给出的 owner 方向

## 总体评分

**6 / 10**

方向正确，对现有实现的诊断大体准确，三层拆分和优先级与 owner 方向一致。表结构、配置项、迁移和测试的颗粒度明显超过一般 PRD。扣分集中在三类：第一层“前缀字节稳定”实际只保证了压缩历史段，但目标/指标仍用“前缀”这个更宽的词（网关压缩与动态注入已被 PRD 列为 Non-goals/Q4/Q5，边界本身合理，问题在指标命名）；第二层缓存 key 的构成、缓存表字段和 `stub_map` 归属有多处互相矛盾；第三层回收联动的标题/验收措辞与自身已写明的 `--session <id>` 路径不一致，且未覆盖现有 `pruneSession` 非事务写入流程。若干现有机制被简化或遗漏（`Supersedes` 审计链、`purged_at` 在上下文里的语义、`ReplayTurns` 只过滤 `interrupted`、`autoPrune` 在打开会话前运行），导致验收标准还不能直接进入技术设计。

## 结论

**需修订，不可直接进入技术设计。**

修订后重新交叉验证，再写 `02-technical-design.md`。下面“必改项 Top 3”之外的严重项也应在进入技术设计前消解，或在技术设计中明确列为输入和待决项。PRD 已明确网关压缩、`core` 顺序不在本期范围（2. Non-goals、Q4/Q5），这些边界本身合理；问题在于指标口径不应再叫“前缀稳定率”。

## 必改项 Top 3

1. **第一层必须把“压缩历史段稳定”和“完整请求前缀稳定”分开定义，避免指标名实不符**（严重 S1）：PRD 已将网关压缩、`core` 顺序、`wireMessages` 动态注入列为 Non-goals/Q4/Q5（合理），但 1.4、3.1.2 和七、成功指标仍把“前缀稳定率”定义为“压缩历史段字节完全相同”。需要把目标/指标统一改名为“压缩历史段稳定率”，并明确完整请求前缀仍受 pinned/recall/system/tools/网关影响是已知范围外风险；否则 delbina 的“计费输入”口径和本 PRD 的指标口径不是一回事。
2. **第三层回收联动的验收路径和原子写入边界需要定死**（严重 S2）：PRD 已正确说明 `--resume` 走 `LatestSession`（过滤 `archived=false`）、回收后只能 `--session <id>`（4.3 与 US9），但 3.3.2 标题/US9 标题仍写“`--resume` 检测并提示”；更关键的是 `autoPrune` 在 `openSession` 之前运行（`cmd/silphium/main.go:487-501`），PRD 没有定义它是否会回收用户正要续的会话，也没有定义 `pruneSession`（`internal/store/store.go:388-434`）分步写库（`purgeTurns` → `archiveSession`）失败时版本号如何保持一致。
3. **缓存 key、缓存表 schema、`stub_map` 归属和生成参数先自洽**（严重 S3、S5）：3.2.1 表字段与 3.2.2/Q1 的 key 组成不一致（表里没有 scheme 版本，表里也没有逐轮内容摘要/`Files`；`limit_runes` 与 `maxSummaryRunes` 的 budget/watermark 派生关系未进 key）；3.2.1 又把 `stub_map` 放进 `compression_cache`，但 3.1.3/3.2.2 说摘要模型看原始 transcript、stub 是事件内冻结占位，二者归属互相冲突，且没有定义 `stub_map` 的排序/序列化确定性。

---

## 问题列表

### 严重

#### S1. “前缀字节稳定”指标名实不符，完整请求前缀仍有范围外变量

- **问题**：3.1.2 与七、成功指标把“前缀稳定率”定义为“压缩历史段字节完全相同”。但真实请求前缀还包括 `wireMessages` 里的 pinned memory、recall memory（`internal/core/chat.go:462-487`）和 `llm.Request` 的 system prompt、tools（`internal/core/chat.go:80-85,127-129`），以及网关层 `internal/compress` 的二次压缩。PRD 已在 2. Non-goals（第 66 行）把网关压缩排除、在 Q4（482-484 行）和 8.2 风险（443 行）承认 `wireMessages` 在摘要之前还有按轮变化的召回背景，这是合理的范围划分；问题在于 1.4、3.1.2 和七、成功指标仍使用“前缀”/“前缀稳定率”这个更宽的词，容易被读成“完整请求前缀 100% 稳定”。
- **为什么重要**：第一层要解决的是“每轮改前缀导致 prompt cache 失效”（PRD 1.1 和 1.4）。如果指标叫“前缀稳定率”但只测“压缩历史段”，会出现名字和目标不一致；owner 给的 delbina 数据是“计费输入 1.08x / 0.57x”，口径是完整计费输入，不是压缩段。指标必须让人一眼知道它测的是哪一层。
- **建议改法**：
  - 七、成功指标把“前缀稳定率”改名为“压缩历史段稳定率”，并加一句“完整请求前缀（含 pinned/recall/system/tools/网关）不在本期保证范围，另见 Q4/Q5”。
  - 3.1.2 第 95 行“这保证事件间隔内前缀不变”改为“这保证事件间隔内压缩历史段不变”；1.4 目标同样写明“压缩历史段字节级稳定”。
  - 如果希望第一层对完整请求前缀也设目标，则需另立需求把 pinned/recall/system/tools 与网关压缩纳入，而不是在本 PRD 里用“前缀”一词隐含承诺。

#### S2. 回收联动的入口措辞不一致，`autoPrune` 与回收写入的原子性没有定义

- **问题**：
  - PRD 3.3.2（254-275 行）和 US9（402 行）标题仍写“`--resume` 检测到版本变更”，但正文和 4.3 注释（349-350 行）已正确说明：`--resume` 走 `LatestSession`（过滤 `archived=false`），刚回收的会话不会被 `--resume` 选中，只能用 `--session <id>`。内部措辞不一致会让实现者在“改 `LatestSession`”和“只改 `--session` 路径”之间做错选择。
  - `autoPrune` 在 `cmd/silphium/main.go:487-501` 的 chat 启动流程中、`openSession` 之前运行（`autoPrune` 定义在 `:332-350`，先 dry-run 再 apply；`autoPrune` 内部按 `PruneSessions(..., apply=false)` 预览，再 `apply=true` 执行）。PRD 3.3.2 第 274 行只说“回收发生在 chat 启动的 `autoPrune` 里时……”，没有定义：如果用户要续的会话恰好刚过 `SILPHIUM_PRUNE_AFTER`，`autoPrune` 是否应先排除本次目标会话；多终端并发时哪个终端负责回收；回收后版本号在本次启动前已变化时，提示应在 `--resume` 还是 `--session` 路径输出。
  - `pruneSession` 当前顺序执行 `purgeTurns`（`store.go:424`）→ `archiveSession`（`store.go:428`），不是单事务；`purgeTurns` 内部逐 turn 更新（`store.go:475-483`），`archiveSession` 是另一次 query。PRD 3.3.1 要求“在 `purgeTurns` + `archiveSession` 成功后递增并记 reason=`recycle`；同一事务”，但没有说明如何把现有分步写入改造成事务，也没有定义部分失败（turns 已清空但归档失败，或归档成功但版本未写）的补偿/幂等策略。
- **为什么重要**：US8/US9 是第三层唯一的核心验收。内部措辞不统一会诱导错误改动 `LatestSession`，改变“`--resume` 续最近活跃会话”的既有语义；“用户刚想续的会话被 `autoPrune` 回收”则是无声的版本变化。版本号与 turn 清空不同步会直接破坏“显式生命周期信号”。
- **建议改法**：
  - 统一 3.3.2 和 US9 的标题/措辞为“`--session <id>` 打开已回收会话时检测版本变更；`--resume` 只恢复活跃会话”，并加一条“归档会话不出现在 `--resume` 候选中”的负向用例；如果希望 `--resume` 也能回退到归档会话，必须单列行为变更并更新 `docs/sessions.md`，不要混在措辞里。
  - 明确 `autoPrune` 与本次打开会话的关系：建议在 `autoPrune` 前先确定本次 `openSession` 的目标，排除该 session；或者在回收后由 `openSession` 比较“打开前快照版本”，避免静默回收用户刚打开的会话。
  - 明确回收写入的原子性：要么把 `purgeTurns` + `archiveSession` + `BumpContextVersion` 改成 SurrealDB 事务；要么定义 saga 顺序（先标记归档/版本，再清 turns）和幂等重试规则。至少要把 `PruneResult` 的版本前后值与失败语义写清。

#### S3. 缓存 key 的构成在 3.2.1 / 3.2.2 / Q1 之间不一致，且遗漏关键生成参数

- **问题**：
  - 3.2.1 表字段（155-170 行）只有 `key/kind/content/stub_map/model/prompt_version/limit_runes/focus/prev_hash/input_hash/tokens_after/hits/last_hit_at/created_at`。3.2.2（178-197 行）说规范化输入包含“哈希方案版本 `v1`、prompt_version、model、limit_runes、focus、prev_hash、逐轮 (seq, role, content)”，但表里没有方案版本字段，也没有逐轮内容摘要/规范化输入的可校验材料。
  - Q1（459-462 行）选项 A 的 key 是 `sha256(方案版本 + prompt_version + model + limit_runes + focus + prev_hash + 逐轮 (seq, role, content))`；3.2.2 还提到 `limit_runes` 与 `maxSummaryRunes` 的派生关系，但 `maxSummaryRunes` 实际由 budget/`DefaultMaxSummaryRunes`/`minSummaryRunes` 共同决定（`internal/compact/compact.go:229-240`），而 prompt 实际传入的是 `Limit: c.maxSummaryRunes()`（`compact.go:442`）。如果 watermark 或 budget 改了而 `maxSummaryRunes` 不变，key 不变但切点/发送 token 数可能不同；PRD 需要明确 key 里的 `limit_runes` 是“实际 `maxSummaryRunes()` 返回值”还是“配置/请求原值”。
  - 现有 `fold` 在 `compact.go:420` 计算 `Files := mergeFiles(previousFiles(prev.Content), filesFromTurns(middle))`，`messages` 在 `prompt.go:113-116` 把 `Files` 拼进 prompt；但 3.2.2 的 key 只包含逐轮 `(seq, role, content)`，没有 `Files`/`Calls`。虽然 `turnRow`（`store.go:778-787`）不持久化 `Calls`、当前 `filesFromTurns` 在真实回放路径可能为空，但 `Compactor` 类型允许 `Calls`（`compact.go:80-90`），测试/未来 replay 可能传非空；技术设计要么明确 `Calls` 不入 key 且 `Files` 不进入摘要 prompt，要么把 `Files` 纳入 key 并写进表元数据。
  - 3.2.2 第 195 行说“不做空白归一化：直接用存储的 `content` 原文”，但现有 `formatTranscript` 在 `compact.go:140` 对每个 turn 做 `strings.TrimSpace(turn.Content)`；如果用原始 `content` 计算 `input_hash` 而实际传给模型的是 TrimSpace 后的文本，key 与“模型实际输入”不一致。
  - 3.2.2 说 `prev_hash` 取上一版 `content` 的 SHA-256（196 行），但又把 `prev_hash` 描述成“上一版摘要内容哈希（滚动合并输入）”。现有 `fold` 把完整 `prev.Content` 赋给 `req.Previous`（`compact.go:444-446`），`messages` 又把完整 `req.Previous` 拼进 prompt（`prompt.go:106-109`）；这条路径本身没有截断，但 PRD 仍需明确 `prev_hash` 是对“完整上一版摘要”还是“任何未来裁剪后的 Previous”取哈希，避免以后加截断时语义漂移。
  - 没有定义 `fresh`、`--no-cache`、fallback（`fallbackSummary`）、`truncated` 是否写入缓存；3.2.4 只写“摘要被截断（`truncated`）或兜底 → 不入缓存”，但没有覆盖 `/compact --fresh` 默认绕过与否（Q2 第 470-471 行说推荐不绕过）以及缓存命中后 `stub_map`/切点是否复用。
- **为什么重要**：缓存 key 是第二层的正确性核心。少一个会影响模型输出的参数会命中错误文本；多一个不影响生成的参数会降低命中率；`prev_hash` 截断口径不一致会导致“同一历史永远 miss”或“不同输入错误命中”。此外，缓存表不能解释命中/miss 的原因，审计和回填会困难。
- **建议改法**：
  - 定义单一规范：`cache_key = sha256(canonical_input)`，`canonical_input` 只包含真正进入摘要模型请求的字段：方案版本、prompt_version、model、实际传给模型的 `limit_runes`（即 `maxSummaryRunes()` 返回值）、focus、实际喂给 prompt 的 `Previous` 文本哈希、逐轮 `(seq, role, content)`。不要用“完整上一版摘要哈希”和“截断后 Previous”混称 `prev_hash`，明确选一个。
  - 在 `compression_cache` 表补 `key_scheme_version`，并把 `input_hash` 定义为“仅逐轮内容的哈希”，`cache_key` 定义为完整规范输入的哈希；表里保留 `prompt_version/model/limit_runes/focus/prev_hash` 作为可读元数据，且与 key 材料一一对应。若 `Files` 仍进入 prompt，则把 `files` 或 `calls` 纳入 key 和表元数据。
  - 用表格列清 `fresh/--no-cache/fallback/truncated/kind=stub` 的读写规则，并与 Q2、3.2.4 的结论统一。

#### S4. 第三层版本号语义混用，`compact_version`/`conversation_summary.version` 与回收写入不具备事务语义

- **问题**：3.3.1（234-252 行）把 `compact_version` 定义成“模型看到的历史长什么样”的版本，压缩/回收/手动/stub 都 +1；3.1.5 第 143 行又说“只有下一次事件能产生 v+1”，而 3.3.1 第 248 行又说“`/compact` 记 manual”。`/compact` 是 `force=true` 的事件，`reason` 应该记 `manual` 还是 `compress`，与 `compact_version` 和 `conversation_summary.version` 的同步规则没有表格化。第 249 行说“版本号与 `conversation_summary.version` 同步取同一值，两个字段永远一致（技术设计保证同一事务）”，但 `conversation_summary` 现有写入是 `AppendSummary` 单条 `CREATE`（`internal/store/summary.go:112`），session 更新是另一条 query；现有代码没有事务包裹。
- **为什么重要**：版本号是第三层唯一可观测信号。`/compact` 的 reason 不清楚会导致 `--resume` 提示“压缩”还是“手动”不稳定；`compact_version` 与 summary.version 不同步会导致 UI 显示 v2、实际锁定行 v1 或反之；回收失败时版本号如果已加会留下假信号。PRD 把“技术设计保证同一事务”当作兜底，但现有存储层没有事务能力，技术设计可能需要新增 SurrealDB 事务 API，属于范围/风险，应提前暴露。
- **建议改法**：
  - 用一张表列出四种路径（自动事件、`/compact`、`/compact --fresh`、回收）下：`session.compact_version`、`compact_version_reason`、`conversation_summary.version`、`locked`、`last_sent_version` 的取值与写入时机。
  - 明确 `/compact` 的 reason 优先级（建议 `manual`，自动事件 `compress`，纯 stub `stub`，回收 `recycle`），并修正 3.1.5 “只有下一次事件能产生 v+1”的绝对表述，改为“只有下一次压缩/回收动作能产生 v+1”。
  - 在技术设计前确认 SurrealDB Go SDK 事务需求；如不可行，定义分步写入的幂等补偿，不要把“同一事务”当既成事实。

#### S5. `stub_map` 归属、生成时机与字节稳定未闭合

- **问题**：3.1.1 说锁定版本冻结 `stub_map`；3.1.3 说事件里先做工具占位，若“锁定摘要 + 占位后候选段”≤ W 就锁 `kind=stub`（`content` 沿用上一版摘要，若无则为空）。但现有 `trimTools` 的 stub 文本只是“一行占位 + 原文长度/提示”（`compact.go:607-640`），且 `stub_map` 按事件当时的 `ToolStubRunes`/`ToolKeepTurns` 生成。PRD 3.1.3 说“沿用 `trimTools` 的两条件”，3.1.2 又说事件间“不重新判断该不该剪”；如果用户之后调大 `ToolKeepTurns` 或改 `ToolStubRunes`，已锁定的 stub 是否恢复、下一事件会不会按新配置重算旧 seq，PRD 没有说明。另外，3.2.1 的 `compression_cache.stub_map` 只在 `kind=summary` 时存在，但 `stub_map` 是事件冻结的上下文占位，不是模型输出；若缓存条目携带它，必须让它由 key 材料唯一决定（目前 key 不含 `ToolStubRunes`/`ToolKeepTurns`），否则同 key 在不同配置下会产出不同占位符，违反“同 key 同字节”；若不能由 key 决定，就应只把 `stub_map` 留在锁定版本 `conversation_summary`，不写进缓存条目。PRD 也没有定义 `stub_map` 数组的排序/去重/序列化规则。
- **为什么重要**：第一层承诺“事件间隔内前缀字节稳定”，`stub_map` 是前缀的一部分；如果它随配置或时间重算，稳定性就会破。第二层承诺“同 key 同字节”，如果把 `stub_map` 写进缓存条目，cache value 就多了与模型生成无关的字段，且需要保证数组顺序稳定；否则同一逻辑值可能因顺序不同而字节不同。
- **建议改法**：
  - 明确 `stub_map` 的归属：要么只属于锁定版本（`conversation_summary`）、不进入 `compression_cache`；要么把影响 stub 的配置纳入 key 并定义 `stub_map` 的规范化序列化。不要两边都存又不在 key 中体现，导致缓存命中时占位符与当前配置不一致。
  - 定义事件锁定时 stub 的生成规则：以事件发生时的配置为不可变快照，写入 `stub_map` 后不再因配置变化重算；同时定义 `/compact --fresh` 或配置变更后是否允许重新生成 stub（以及会如何改变版本号）。
  - 规定 `stub_map` 按 `seq` 升序、每个 seq 唯一、stub 文本由单一纯函数生成；若 `kind=stub` 无模型调用，直接写 `conversation_summary`，不写 `compression_cache`。

### 中等

#### M1. 代码引用总体准确，但 `openSession` 行号仍会误导实现

- **问题**：已核对 4.1/4.2/4.3 的多数引用是对的（`compact.go:36` 常量、`:146` `Compactor`、`:183` `Result`、`:304` `Prepare`、`:419` `fold`、`:536` `store`、`:613` `trimTools`；`store.go:331` `PruneResult`、`:388` `pruneSession`、`:473` `purgeTurns`、`:490` `archiveSession`；`compact.go:107` `Store`；`cli.go:503` `openSession`；`cli.go:282-303` 的 `resumed`/`printSummaryBanner` 调用；`compact.go:205` `SummaryStore` 适配器）。需要注意的偏差是：3.3.2 第 256 行写“在 `openSession` 返回后、打印横幅前（`internal/transport/cli/cli.go:289`、`cli.go:303`）”，这里的实际上下文是 `Chat` 中 `resumed` 分支（`cli.go:282-303`），而 `openSession` 定义在 `cli.go:503`；文字上把两者混成一段，建议改成“`Chat` 在 `openSession` 返回后、打印横幅前（`cli.go:289`、`cli.go:303`）”。4.1 的 `Result` 在 `:183` 正确，但 `Mode/WatermarkPercent` 加在 `Compactor` 还是 `Result` 在表里混写，需在技术设计明确字段归属。另 `schema/0012_context_lock.surql` 与 `schema/0013_compression_cache.surql` 的编号在 3.2.1/3.4 中已说明“从 0012 起、0010 留白”，这一条没有问题。
- **为什么重要**：PRD 声明“行号为当前工作区行号，供实现时定位”；把 `openSession` 与 `Chat` 的行号混写会让实现者定位错函数。字段归属不清会导致 `Result`/`Compactor` 的改动面估计偏差。
- **建议改法**：技术设计前用函数名替代易漂移行号，或重新核对；把 `Compactor` vs `Result` 的新字段归属列成一行；保留“0012/0013 编号 + 0010 留白”的说明即可。

#### M2. 遗漏现有 `Supersedes` 链、`purged_at` 语义与 `ReplayTurns` 过滤条件

- **问题**：
  - PRD 3.1.3 说旧版本行 `locked=false`、保留“作为审计链，`Supersedes` 仍指向旧行”。现有 `Summary` 有 `Supersedes` 字段（`internal/store/summary.go:16-58`），`AppendSummary` 在 `Supersedes != \"\"` 时写入 `supersedes = type::record(...)`（`summary.go:106-108`），`LatestSummary` 按 `to_seq DESC, created_at DESC LIMIT 1` 取最新（`summary.go:65-71`）。PRD 没有明确普通增量事件是否也设置 `Supersedes`（`/compact --fresh` 明确指向旧版本），也没有定义旧 `legacy` 行没有 `Supersedes` 时如何回填/展示。
  - PRD 3.3.2 第 272 行说“它覆盖的逐字尾部如果已被释放，行里本来就是占位符，下一轮事件会把占位符之后/之前的段重新折叠成 `v+1`”。但现有 `ReplayTurns` 只过滤 `interrupted=false`（`internal/store/summary.go:128-134`），不过滤 `purged_at`；`purgeTurns` 会把 `turn.content` 改成占位符并设 `purged_at`（`store.go:475-483`），`ContextTurns` 也只过滤 `interrupted=false`（`store.go:681-702`）。PRD 没有说明事件折叠时如何处理 `purged_at` 轮次：是把占位符当普通文本计入哈希/发送，还是跳过/单独处理。
- **为什么重要**：`Supersedes` 是现有摘要审计链的唯一链路，遗漏会导致旧版本不可追踪；`purged_at` 是回收后上下文的核心，若事件把占位符当普通文本折叠，摘要会充满回收占位，缓存 key 也会把占位符文本纳入；若跳过占位符，`to_seq` 覆盖边界又会出现空洞。`interrupted` 轮次的排除是现有语义，PRD 未复述容易被实现者忽略。
- **建议改法**：
  - 在 3.1.3/3.4 明确新锁定行的 `Supersedes` 规则：普通增量事件是否指向当前 locked 行；`--fresh` 指向当前 locked 行或上一摘要行；旧行 `locked=false` 但 `Supersedes` 链保持完整。
  - 在 3.1.2/3.3.2 定义 `purged_at` 轮次的处理：推荐把它们视为“已释放占位符历史”，明确是否参与新摘要的语义内容，并说明 `to_seq` 边界如何避免空洞。
  - 明确“可回放轮次”= `interrupted=false` 的轮次（含 `purged_at` 占位符），与 `ReplayTurns` 保持一致。

#### M3. 事件切点与现有 `split` 边界规则不一致

- **问题**：3.1.3 第 106 行说“切点按 `W` 选：使「摘要 + 保留的逐字尾部」估算 ≤ W，保留尾部至少保留最新一轮（不设轮数下限，沿用 `split` 的边界规则：不切在 tool 结果上）”。但现有 `split` 按 `c.budget()/2` 保留尾部（`compact.go:643-654`），并在 `turns[i].Role == \"tool\"` 时向后移动到下一个边界（`compact.go:655-658`），它没有 `W` 参数；`maxSummaryRunes` 也由 budget 派生（`compact.go:229-240`）。PRD 没有说明新的 `split` 是否替换现有 `split`，还是新增按 `W` 选择的切点函数；也没有定义“保留尾部至少最新一轮”与现有 `split` 在最新一轮是 tool 结果时的交互（`split` 的 tool 边界规则会不会把最新 tool 结果推进 middle？）。另外 3.1.3 第 105 行说“对越过边界的候选段做一次确定性的工具占位”，但“越过边界”具体是 `> B` 的窗口，还是 `to_seq` 之后？`trimTools` 的作用范围与 `split` 的 middle/keep 边界没有对齐。
- **为什么重要**：第一层的核心是“事件后 ≤ W 且保留最新轮次”；如果 `split` 的 tool 边界规则与“至少保留最新一轮”冲突，可能把最新工具结果折进摘要，模型看不到当前工具输出；`W` 与 `split` 的预算公式不一致也会导致事件后实际估算仍 > W。
- **建议改法**：在 3.1.3 明确：候选段 = `after(turns, prev.ToSeq)`；先按 `ToolStubRunes`/`ToolKeepTurns` 对候选段做 stub；再用“从最新往回累加 ≤ W - 摘要估算”的新 `splitAtWatermark` 选择 keep 尾部；若最新一轮是 tool 结果，硬约束保留它（或至少保留其配对的 tool call），并列出与现有 `split` 的差异。若复用现有 `split`，则明确它如何接受 `W` 参数。

#### M4. 缓存命中与 `extractPreCompress`/记忆候选的关系未说清

- **问题**：3.2.3 第 201-202 行在“命中跳过 `Summarizer.Summarize`”后插入了问答式旁注“**不调用** `extractPreCompress`？——不：压缩前抽取仍照常执行……但同一段历史重复抽取是否去重属……”；这条旁注夹在正式规范中间且未收尾，也没有说明重复抽取的去重策略。现有 `extractPreCompress` 在 `fold` 内、`ask` 之前调用（`compact.go:432-435`），会调用 `Propose` 产生记忆候选。如果缓存命中发生在 `fold` 更早位置，`extractPreCompress` 是否仍执行、是否对同一段历史重复产生候选、是否写入 `memory` 表，PRD 没有定义；而 `memory` 候选去重（`memory.dedupe`）是现有机制。
- **为什么重要**：命中缓存的目标是“不重复调 `SILPHIUM_EXTRACT_MODEL`”，但 `extractPreCompress` 往往也是模型调用/记忆候选来源；如果缓存命中绕过它，会丢失记忆候选；如果仍执行，缓存节省的模型调用可能打折扣，且重复候选会污染记忆库。PRD 需要明确“缓存命中只省摘要模型调用，不省记忆抽取”，并处理重复候选。
- **建议改法**：在 3.2.3 明确命中路径：`extractPreCompress` 是否执行；若执行，是否以 `input_hash` 做去重/幂等；若跳过，如何保证记忆候选不丢。把“缓存命中不调摘要模型”与“记忆抽取是否调模型”分开描述。

#### M5. 配置项与 `maxSummaryRunes`/`watermark` 的交互、`legacy` 模式边界未写全

- **问题**：5.1 表说 `SILPHIUM_COMPACT_WATERMARK` 默认 60、`SILPHIUM_COMPACT_MODE` 默认 `event`；US12 说 `SILPHIUM_COMPACT_MODE=legacy` 时行为与当前版本逐项回归一致。但 PRD 没有说明 legacy 模式下：`compression_cache` 是否读写、`session.compact_version` 是否递增、`locked` 行是否写、`SILPHIUM_COMPACT_WATERMARK` 是否忽略、旧 `conversation_summary` 回填是否仍执行（3.4 推荐回填会把旧行标 `locked=true/version=1`，legacy 模式是否跳过）。如果 legacy 模式仍走 3.4 回填，旧会话会被标记 locked，和“legacy 渐进式路径”语义冲突。
- **为什么重要**：`SILPHIUM_COMPACT_MODE=legacy` 是回退开关，必须保证切换后行为可预测；如果 legacy 模式仍写缓存/版本号，回退就不干净；如果 3.4 迁移无条件回填 locked，legacy 路径会在启动后看到锁定版本，破坏回退对比。
- **建议改法**：在 5.1/3.4 增加模式矩阵：`event` vs `legacy` 下的触发、stub、摘要、缓存读写、版本号、迁移回填行为；明确 legacy 模式不读写 `compression_cache`、不递增 `compact_version`、跳过回填 locked 或只迁移字段。明确 `limit_runes` 在 key 中取实际 `maxSummaryRunes()` 值，而不是配置项原始值。

#### M6. 指标与验收标准的可测性不足，存在不可判定项

- **问题**：
  - 七、成功指标“前缀稳定率”定义是“事件间隔内，相邻两次请求的压缩历史段字节完全相同的比例”，但“事件间隔”没有操作定义（如何从日志/DB 判断一个请求属于哪个 interval？事件发生轮次是否排除？“相邻两次请求”在工具调用多轮/中断/错误时如何配对？）；“现状基线 < 100%”没有给出可复现基线数据，只给了定性原因。
  - 八、里程碑 8.1（427-434 行）的准出条件如“M1 基准通过”“M2 缓存命中率”等未给出阈值/脚本；US1-US12 有些验收条目是“提示含……”，但提示文本、`SILPHIUM_COMPACT_DEBUG` 日志字段、`/history` 输出位置未统一。
  - 七、测量方式引用 `docs/memory-redesign.md` 第六节「先有基准再谈变好」；该节标题确实存在（`docs/memory-redesign.md:321`），但内容主要是记忆基准而不是压缩回放基准，PRD 需要说明复用的是“基准方法”还是具体脚本。`turn.usage` 字段在 `schema/0001_init.surql:38` 是 `option<object> FLEXIBLE`，PRD 说要用它计算“计费输入”，但未核对现有写入/读取路径和字段结构。
- **为什么重要**：PRD 的主要价值是让技术设计和验收可执行；指标定义不清会导致实现后无法判定成功，尤其是 delbina 的 1.08x/0.57x 是对标目标，必须给出同样的预算/脚本/计费口径。
- **建议改法**：为“前缀稳定率”写出唯一操作定义：给定固定回放脚本，记录每次请求的 `(session, turn, event_version, wire_prefix_hash, compressed_history_hash, prompt_tokens, cached_tokens)`，按 `event_version` 分组计算相邻请求 `compressed_history` 相同的比例；事件轮次不计入“间隔内”。把现状基线跑一遍并写入数字，不写“<100%”。核对 `turn.usage` 现有字段（或说明需要新增），把 US/里程碑的通过标准落到具体命令/断言。

### 轻微

#### L1. 3.4 回填策略与 `LatestSummary` 排序/历史数据边界有细节缺口

- **问题**：3.4 第 296 行推荐“按 `LatestSummary` 同样的排序（`to_seq DESC, created_at DESC`）取最新一行，置 `version=1, locked=true, kind='legacy'`；其余旧行 `locked=false`”，并说“加守卫（`WHERE locked IS NONE` 之类）保证迁移幂等重放”。但旧行没有 `locked` 字段时，`WHERE locked IS NONE` 与 `locked = false` 的语义不同；如果第一次迁移把某行设为 `locked=false`，第二次迁移用 `WHERE locked IS NONE` 可能重复选中；如果同一 `to_seq` 有多行（`created_at` 相同），排序仍不稳定。PRD 自己在 Q3 第 480 行也提到“回填时 `to_seq` 相同行的稳定排序”待决。
- **为什么重要**：回填错行会导致锁定版本指向旧摘要，`Prepare` 从错误的 `to_seq` 之后取轮次，出现上下文空洞/重复；“幂等”声称不成立会让升级重放改坏数据。
- **建议改法**：给出幂等回填的具体 SurrealQL（或伪代码）：先按 `(session, to_seq DESC, created_at DESC, id DESC)` 选每会话最新一行；用 `locked IS NONE` 定位未迁移行；更新 latest 为 `locked=true, version=1, kind='legacy'`，其余该 session 的旧行 `locked=false`；记录迁移标记（如 `schema_migration` 表或 session 字段）保证只跑一次。

#### L2. `session.compact_version` 默认 0 与 `last_sent_version` 的边界语义需要明确

- **问题**：3.3.1 定义 `compact_version int DEFAULT 0`，3.3.2 第 273 行说 `compact_version == 0`（从未压缩也从未回收）无提示。但新会话从 0 开始，第一次压缩后 v1；旧会话若从未压缩也 0。PRD 没有说明 `compact_version_reason` 在 v0/v1/legacy 下的展示，也没有说明 `silphium sessions` 对 v0 是否显示 `-` 或 `v0`。另外 `last_sent_version` 为空时“首次成功回复后补齐”（451 行），但“成功”指请求发出还是拿到响应、流式中断如何算，未定义。
- **为什么重要**：边界值会导致 UI 误读或 `--resume` 漏报；流式中断是现有实现会写入 `interrupted` turn 的路径（`cli.go:524-528`），如果不定义 `last_sent_version` 是否推进，恢复后可能误报或漏报。
- **建议改法**：明确 `compact_version` 从 0 开始、首次压缩为 1；`silphium sessions` 对 0 显示 `-`；`last_sent_version` 在请求成功发出并拿到首个响应/结束时写入（推荐完成后写，中断不推进），并在 3.3.2 用表格列 0/空/v>0 三种组合的提示行为。

#### L3. 安全与存储/清理策略可以更具体

- **问题**：3.2.5 说“条目内容来源与 `conversation_summary` 同级敏感，沿用同一个 SurrealDB 库与访问控制，不额外导出”，但没有说明 `compression_cache` 是否参与 `silphium prune`/导出/备份；3.2.4 说回收“不主动删缓存：回收后原文哈希已是占位符，旧条目自然 miss”，但 `purgeTurns` 把 `content` 改成占位符、`purged_at` 设置后，如果事件以后把占位符当普通文本参与哈希，旧缓存键是否真的 miss 取决于 M2 的处理；另外 500 条 LRU 只按条目数，没有估算字节上限，长摘要/工具文本可能让实际库增长超过预期。
- **为什么重要**：缓存含对话摘要，属于敏感数据；如果用户执行 `prune --no-export` 期望释放内容，但 `compression_cache` 仍保留派生摘要，会被误认为“已清空”；容量只按条目数也可能造成不可控增长。
- **建议改法**：明确 `compression_cache` 的隐私边界：是否随 `prune` 清理、是否进入 `archive` 导出、是否在 `silphium doctor`/`prune` 中可见；GC 同时限制条目数和总字节（或至少记录 `content` 长度并给上限）；在 3.2.4 用具体哈希输入验证“回收后 miss”的断言。

#### L4. SDLC 文档与 PRD 的准出/里程碑可以对齐得更紧

- **问题**：`00-sdlc.md` 第 21 行说“阶段 1–3 只写文档，不提交代码”，但 PRD 的 M1–M3 已包含开发/测试/发布，且 8.1 的里程碑横跨“技术设计 → 开发 → 测试 → 发布”；两者口径需要对齐，否则团队会疑惑“阶段 1–3”是否包含代码。`00-sdlc.md` 第 24 行“风险跟踪：PRD 第八节风险与第九节开放问题随阶段勾销”与 PRD 9 节 Q1–Q6 中“未定前实现按推荐做”也有冲突（未定项不应直接进入实现）。
- **为什么重要**：这是多阶段交付，准出条件不一致会造成阶段评审歧义。
- **建议改法**：把 SDLC 的“阶段 1–3 只写文档”改为“阶段 1（PRD/技术设计）只写文档；M1–M3 是开发里程碑”，或明确两者的对应关系；规定 Q1–Q6 必须在 M1 技术设计前有结论，否则不得进入实现。

---

## 改进建议（按优先级）

1. **先修 S1/S2/S3 三个“定义级”问题，再写技术设计**：把“完整请求前缀 vs 压缩历史段”的边界、`--resume`/`--session` 语义、缓存 key canonical input 与 `compression_cache` schema 定死。这三项决定了第一层和第二层的正确性，后面再改会牵动代码和迁移。
2. **补一份“现有机制对照表”**：至少覆盖 `trimTools` 保护窗口（`ToolKeepTurns`）、`split` 边界规则、`Supersedes` 链、`purged_at`、`interrupted`、`autoPrune` 启动顺序、`ReplayTurns` 过滤、`LatestSummary` 排序、`AppendSummary` 单条写入、`PruneResult`/`pruneSession` 分步写入。每个机制写“PRD 是否改变、如何改变、失败降级是什么”。
3. **把缓存 key 写成可执行规格**：给出一段伪代码/单测向量（同一输入多次哈希一致；改 model/prompt/focus/prev/内容任一字段 key 变化；改 `ToolStubRunes`/`ToolKeepTurns` key 不变；`fresh`/`truncated`/fallback 的规则），而不是只列字段名。
4. **把“字节稳定”写成可观测的明确口径**：至少为“压缩历史段稳定率”（应用层）给出唯一操作定义；完整请求前缀（含 pinned/recall/system/tools/网关）要么明确列为 Non-goal，要么单独立项并给出观测方式；delbina 对标使用完整计费输入口径。
5. **把迁移和回填写成可重放 SQL/步骤**：明确 `schema/0012_*.surql` 与 `0013_*.surql` 的编号、回填顺序、幂等守卫、`locked IS NONE` 语义、旧行 `Supersedes` 与 `kind='legacy'` 的处理；补一条“迁移重放零行受影响”的验收用例。
6. **补隐私与清理策略**：明确 `compression_cache` 是否随 `prune`/`--no-export` 清理、是否影响归档导出、容量按条目还是字节、GC 时机与 `silphium doctor` 可见性。
7. **补失败与并发边界**：摘要失败后“兜底摘要仍锁定”会推进版本号，需明确是否影响缓存/`last_sent_version`/用户提示；多终端并发同一会话用 CAS 还是单写者，冲突后是重试、重读还是放弃本轮锁定。

## 对 owner 方向与外部案例的核对

- **第一层（渐进式 → 事件式锁定）**：PRD 3.1 准确表达了“越预算 → 一次压到安全水位（默认 60%）→ 锁定压缩历史段稳定”；与 owner 方向一致。未发现对 delbina 细节的编造：PRD 只引用“32k 预算下滑动窗口 1.08x 全量、事件式 0.57x”这一 owner 给出的数字，并明确说明“仓库里没有源码，按描述引用，不展开细节”（PRD 10-12 行）。不过七、成功指标把“压缩历史段稳定率”当成“前缀稳定率”，与 delbina 的“计费输入”口径仍有偏差（见 S1）。
- **第二层（压缩结果写 SurrealDB 持久化缓存，内容哈希 key）**：PRD 3.2 覆盖了内容寻址、同 key 不重复调 `SILPHIUM_EXTRACT_MODEL`、确定性、缓存失效条件和容量清理，方向一致。主要问题不是方向，而是 key 的规范输入、`maxSummaryRunes` 派生参数、`stub_map` 归属和 `prev_hash` 口径没有自洽（见 S3/S5）。
- **第三层（会话回收与缓存失效显式联动）**：PRD 3.3 引入了 `session.compact_version`、`compact_version_reason`、`last_sent_version`，并在 `--resume` 检测到版本变更时提示“旧前缀缓存不再适用”，与 owner 的“回收改变上下文 → 记录版本号变更；`--resume` 检测到变更放弃旧缓存预期”一致。需要指出的是 PRD 自己在 4.3 和 3.3.2 已限定：`--resume` 走 `LatestSession`（过滤 `archived=false`），回收后实际用 `--session <id>` 检测；这与 owner 描述中的“`--resume` 检测”有入口差异，但 PRD 已意识到，属于实现路径/验收措辞问题（见 S2），不是对 owner 方向的曲解。
- **优先级**：PRD 二、范围和 8.1 明确 P0 第一层 → P1 第二层 → P2 第三层，与 owner 的“先第一层，再第二层，第三层长期”一致，未发现颠倒。

## 评审方法说明

本评审只读不写：读取了 PRD、SDLC、`internal/compact/compact.go`、`internal/compact/prompt.go`、`internal/transport/cli/compact.go`、`internal/transport/cli/cli.go`、`internal/store/summary.go`、`internal/store/store.go`、`schema/*.surql`、`cmd/silphium/main.go`、`internal/store/schema.go`、`internal/transport/cli/memory.go`、`internal/core/chat.go` 等。未修改 PRD 本身。
