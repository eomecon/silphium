# 第二轮交叉验证评审（Codex）：压缩生命周期管理 PRD v2

评审对象：`docs/design/compression-lifecycle/01-product-design.md`（v2，690 行）
对照材料：`docs/design/compression-lifecycle/reviews/codex-review.md`（第一轮，6/10）、`docs/design/compression-lifecycle/00-sdlc.md`
评审日期：2026-12-24
评审人：Codex（独立 reviewer，不参与写作）
核对范围：PRD 全文 + 第一轮问题清单 + `schema/0001_init.surql`、`internal/compact/compact.go`、`internal/compact/prompt.go`、`internal/store/store.go`、`internal/store/summary.go`（共 7 个文件）

## 总体评分

**8 / 10**

结论：**仍需修订（两处必改，均为定义级自洽问题，不需重写大段）**。

v2 的修订质量明显高于 v1：第一轮 S1–S5 中已有四项实质落地（术语边界与指标口径、回收入口与 `autoPrune` 顺序、缓存 key 规范输入与生成参数、`stub_map` 归属），M1–M6、L1–L4 逐条补齐了行号、迁移、回填、SDLC 对齐与非目标。剩余问题集中在两处 v2 新引入的定义不一致（配置项命名/语义与方法名绑定、缓存 key 的 turn 字段与 schema/`formatTranscript` 实际输入），另有三处次要回归。这两处不修，技术设计会分叉出两套实现。

## 逐条核对表

### 严重项（S1–S5）

| 编号 | 第一轮问题 | 状态 | 依据 |
|---|---|---|---|
| S1 | 「前缀字节稳定」指标名实不符，完整请求前缀受 pinned/recall/system/tools/网关影响 | **已解决** | 术语栏区分「完整请求前缀」与「压缩历史段」；1.4 已改为承诺压缩历史段稳定并指向 Q4/Q5；七、成功指标改名为「压缩历史段稳定率」并给操作定义；2. Non-goals 增列 `core.wireMessages` 顺序不改、网关压缩不纳入 |
| S2 | 回收联动入口措辞不一致；`autoPrune` 是否会回收正续会话、`pruneSession` 分步写失败版本一致性未定义 | **已解决** | 3.3.2 改为打开已有会话先解析目标并排除（明确 `autoPrune` 在 `openSession` 前运行、先排除目标）；区分 `--resume`（过滤 `archived=false`）与 `--session <id>` 两条验收路径；4.3 与 US9/US9b 列全 V×L 组合；回收/压缩并发接受「先 +1 后放弃」或「先写后 +1」并写清最终一致性约束 |
| S3 | 缓存 key 在 3.2.1/3.2.2/Q1 之间不一致，遗漏生成参数 | **部分** | 3.2.2 已把 `scheme`/`prompt_version`/`model`/`limit_runes`/`focus`/`prev_hash`/`turns`/`files` 固定为可执行字节规格，表 3.2.1 也补了 `scheme`/`input_hash`/`prev_hash`/`content_hash`；但 `turns` 规格本身与现有 turn 渲染不一致，见新问题 N2（本轮必改） |
| S4 | 第三层版本号语义混用，`compact_version`/`conversation_summary.version` 与回收写入不具事务语义 | **已解决** | 3.3.1 用写入表定死 `compress`/`stub`/`manual`/`recycle`/`legacy` 五条路径的 `compact_version`、`reason`、`last_sent_version` 行为；补充规则 2/3 给事务不可行时的幂等 saga 与多终端 CAS 重试；明确 `last_sent_version` 仅完整回复写回后推进、流式中断不推进；4.1 给出 `LockVersion` 方向；US8 有失败注入用例 |
| S5 | `stub_map` 归属、生成时机与字节稳定未闭合 | **已解决** | 3.1.3 明确摘要模型看原始 transcript、stub 是事件内冻结占位；3.2.1 明确 `stub_map` 只属于锁定版本、不进入 `compression_cache`；3.1.1 规定 `seq → stub 文本` 冻结快照语义；4.4 对照表列「事件间不重算」；字节稳定由冻结快照 + `stub_map` 序列化覆盖 |

### 中等项（M1–M6）

| 编号 | 第一轮问题 | 状态 | 依据 |
|---|---|---|---|
| M1 | `openSession` 行号误导实现、`Compactor`/`Result` 字段归属不清 | **已解决** | 4.1 以函数名为主并给出字段归属；`compact.Store` 接口扩展、`LockedSummary` 新增均列在映射表 |
| M2 | 遗漏 `Supersedes` 链、`purged_at` 语义与 `ReplayTurns` 过滤条件 | **已解决** | 3.1.1 明确 `purged_at` 占位符按原文参与、后续事件正常覆盖不跳洞；3.1.3 写清 `Supersedes` 规则；3.2.2 明确 `turns` 来自 `ReplayTurns`（`interrupted = false` 且含 purged 占位符）；4.4 增现有机制对照表 |
| M3 | 事件切点与现有 `split` 规则不一致（W、tool 边界、最新轮为 tool、候选段范围） | **已解决** | 3.1.3 新增 `splitAtWatermark(candidate, keepBudget = W − 摘要估算)`；候选段 `after(turns, prev.ToSeq)`；写清 tool 边界后移与「最新一轮及其配对 tool call 必留尾部」硬约束；3.1.4 写压不到水位的行为；4.4 列差异 |
| M4 | 缓存命中与 `extractPreCompress`/记忆候选关系未说清 | **部分** | 3.2.3 已写默认策略（命中不调 `extractPreCompress`、未命中照常）并说明 `Memory.Propose` 内容 dedupe 幂等；但开关名 `SILPHIUM_COMPRESS_PRECOMPRESS_ON_HIT` 存在命名/语义不一致，见 N1（本轮必改） |
| M5 | `legacy` 模式边界未列全 | **已解决** | 5.1 末尾专段列全：忽略 `WATERMARK`、不读写 `compression_cache`、不写锁定字段、`compact_version` 不因压缩递增、`--resume` 不做版本提示、回填登记与模式无关、第三层回收仍 +1；明确不做会话中途切换 |
| M6 | 真实 token 计费口径与实测基线 | **已解决** | 七、成功指标写清第一期用 `Estimate()` 代理（`turn.usage` schema 有字段但全仓库无写入者），新增 Q7；8.1 要求 M1 第一步用 `legacy` 跑 40 轮回放写入 `baseline.md`，未虚构数字 |

### 轻微项（L1–L4）

| 编号 | 第一轮问题 | 状态 | 依据 |
|---|---|---|---|
| L1 | 迁移 `0012`/`0013` 编号、回填顺序、幂等守卫、`locked IS NONE` 语义 | **已解决** | 3.4 写 6 步可重放迁移（旧行 `locked=NONE`、稳定排序 `(session, to_seq DESC, created_at DESC, id DESC)`、UPDATE 带守卫、重放零行断言、legacy 行规则）；US10 断言第二遍零行受影响；迁移编号说明 `0010` 留白、`0012` 起 |
| L2 | `compact_version` 0/NONE 与 `last_sent_version` 边界语义、流式中断是否推进 | **已解决** | 3.1.5 规定 0/NONE 显示 `-`，不显示 `v0`；3.3.1 规定 `last_sent_version` 仅完整回复写回后推进、中断不推进；3.3.2 有 V×L 规则表（0/NONE、1/NONE、V≥1/NONE、相等、小于且 recycle、小于且非 recycle） |
| L3 | 安全与清理策略、容量字节上限、回收后 miss 哈希验证 | **已解决** | 3.2.1 隐私边界段（不随 `prune --no-export` 自动清除、`prune --apply` 输出附条目数、`doctor` 校验新表字段、不额外导出）；3.2.5 条目数 + 字节双限与 `cache stats`/`cache gc`；3.2.4 给出回收占位符哈希输入示例；US8 有回收后 miss 用例 |
| L4 | SDLC 与 PRD 准出/里程碑对齐 | **已解决** | `00-sdlc.md` 状态改为「草案 v2（按 Codex 评审 L4 对齐）」；Q4–Q7 必须关闭并写入决策记录方可进入实现，取消「未定前按推荐实现」；风险/评审逐条勾销；基线先行 |

### 改进建议（1–7）

| 建议 | 状态 | 依据 |
|---|---|---|
| 1. 先修 S1/S2/S3 再写技术设计 | **部分** | S1/S2 已修；S3 的 key 规格仍有 N2 的字段不一致 |
| 2. 现有机制对照表 | **已解决** | 4.4 新增 8 行对照表（`trimTools`、`split`、`fold`、`formatTranscript`、`ReplayTurns`、`purged_at`、`filesFromTurns`、`LatestSummary`） |
| 3. Q1–Q6 在 M1 前明确结论 | **已解决** | 九、Q1–Q3 标「已决（v2）」；Q4–Q7 标「待关闭」且 SDLC 规定 M1 前必须关闭 |
| 4. 迁移脚本细到可重放 | **已解决** | 3.4 六步 + 幂等 + 重放零行 |
| 5. 补隐私与清理策略 | **已解决** | 3.2.1 隐私边界 + 3.2.5 双限 + `cache stats`/`gc` |
| 6. 补失败与并发边界 | **已解决** | 3.3.1 补充规则 2 给事务不可行时的幂等 saga（`version` 最大读方 + CAS + 失败只记日志）；补充规则 3 明确多终端并发：写前校验当前 `locked=true` 行 `version == prev.Version`，不匹配则重读、预算内放弃、否则至多重试一次；回收并行使 `compact_version` +1 时压缩放弃写入。兜底摘要路径与 US14 覆盖 |
| 7. 补隐私与清理（与 5 合并项） | **已解决** | 见 3.2.1 / 3.2.5 |

## 新问题列表（v2 引入）

### N1（必改）`SILPHIUM_COMPRESS_PRECOMPRESS_ON_HIT` 命名/语义不一致

- **位置**：3.2.3（第 238 行）、4.2 配置映射（第 425 行）、4.4 对照表（第 467 行）、5.1 环境变量表（第 485 行）、5.2 TOML（第 506 行）、US4（第 521 行）、阶段 M2（第 564 行）、附 B 的 M4 行。
- **问题**：
  1. **前缀分裂**：同属第二层的其余三个配置是 `SILPHIUM_COMPRESSION_CACHE`、`SILPHIUM_COMPRESSION_CACHE_MAX`、`SILPHIUM_COMPRESSION_CACHE_MAX_BYTES`（前缀 `SILPHIUM_COMPRESSION_`，字段 `compact.cache*`）；本项却用 `SILPHIUM_COMPRESS_PRECOMPRESS_ON_HIT` / `compact.precompress_on_hit`。仓库现有环境变量以组件命名、没有 `SILPHIUM_COMPRESS_` 前缀（现有是 `SILPHIUM_CONTEXT_BUDGET`、`SILPHIUM_EXTRACT_MODEL`、`SILPHIUM_COMPACT_DEBUG` 等）。同组第二层配置混用两套前缀，实现者无法判断该按缓存组还是压缩组归类。
  2. **语义反向**：开关默认 `off`，含义是「缓存命中时**不**跑记忆抽取」，`on` 才「命中仍抽取」。名字 `PRECOMPRESS_ON_HIT` 读起来是「命中时预压缩」，而 PRD 自己把它描述为「命中缓存时是否仍跑记忆抽取」（5.1 取值列），且 PRD 3.2.3 引用的函数名是 `extractPreCompress`（记忆抽取，不是压缩）。直译会误导实现者把它接到 compress 而不是 extract 路径。
  3. **US4 断言与开关未按配置分支对齐**：US4（第 521 行）写「未命中时 `extractPreCompress` 调 1 次，命中时默认再调 0 次（`PRECOMPRESS_ON_HIT=on` 时为 1）」，实际断言的是抽取调用次数；而 5.1 把该开关的语义写成「命中缓存时是否仍跑记忆抽取」，但 4.4/4.2 的行里没有任何位置说明它控制的是 `extractPreCompress`，只写「命中时是否仍跑记忆抽取」。同一语义在 5 处用了 3 种措辞。
- **为什么重要**：配置名、字段名与开关语义一旦进代码就很难改（用户配置、文档、日志都会依赖）；而且这是 M4 从「部分解决」到「完全解决」的唯一缺口。
- **建议改法**：改名 `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT` / `compact.extract_on_hit`（默认 `off`），取值列写「缓存命中时是否仍执行 `extractPreCompress` 记忆抽取（默认 off）」，并在 US4 中把开关 on/off 两种断言拆成两行；或若坚持保留 precompress 命名，则至少统一到 `SILPHIUM_COMPRESSION_PRECOMPRESS_ON_HIT` 并同步修正 5.1 的语义描述。

### N2（必改）缓存 key 的 `turns` 规格与 schema / `formatTranscript` 实际输入不一致

- **位置**：3.2.2 `turns` 一行（第 210–211 行）；对照 `schema/0001_init.surql:35`、`internal/compact/prompt.go:130-142`、`internal/store/summary.go:128-140`、`internal/compact/compact.go:78`。
- **问题**：
  1. **`role` 取值与 schema 冲突**：`schema/0001_init.surql:35` 规定 `turn.role` 只能取 `['user', 'assistant', 'system']`，并不含 `'tool'`；而 `internal/compact/compact.go:78` 的 `compact.Turn.Role` 注释写 `user | assistant | tool`，`prompt.go` 的 `formatTranscript` 也保留 `case "tool"`，`internal/core/chat.go:107` 的 llm 消息确实有 `role:"tool"`，但 `internal/transport/cli/cli.go:530,576` 只把 `user`/`assistant` 写进 turn 表。PRD 3.2.2 直接把 `role` 写进 key 却没说明库里实际只有 `user`/`assistant`（外加迁移/测试可能塞入的 `system`），工具输出到底以何种 role 落库、还是在 turn 表里消失，技术设计照 `compact.Turn` 实现就会造出 `tool` 这个进不了 schema 的值——而 3.2.1 又明确「不改 `turn`/`session`」，形成 PRD 内部矛盾。
  2. **`content` 的序列化与 `formatTranscript` 不是同一字节序列化**：PRD 声称「`content` 为 `ReplayTurns` 的库内原文，仅做与 `formatTranscript` 相同的 `TrimSpace`」，但 `prompt.go:130-142` 实际把 role 映射成中文（用户/助手/工具）并用 `fmt.Fprintf(" (seq %d): ")` 拼接，而 key 的 `turns` 用 `seq + "\t" + role + "\t" + TrimSpace(content)`。两者是函数关系，对 key 稳定性无害，但 PRD 的措辞会让实现者误以为两者字节一致；真正的风险在 (1)：`role` 的来源在 `ReplayTurns` 链路上只有 `user`/`assistant`，PRD 却按 `user | assistant | tool` 三值描述，且 `system` 是否入 key 未说明。
  3. **`prev_hash` 的 `TrimSpace` 不对称未言明**：`prompt.go:106-109` 将 `Previous` 原样拼入，PRD 3.2.2 的 `prev_hash` 写「上一版完整 `content` 字节的 sha256」，对；但 `turns` 做 `TrimSpace`，而 `prev_hash` 不做，PRD 未说明这一显式不对称，实现者若统一规范化会破坏与现有 prompt 的一致性。
- **为什么重要**：key 是缓存的唯一寻址依据，key 字段的取值集合必须来自实际落库数据，否则要么永远算不出含 tool 的 key，要么要改本期明确不动的 `turn` schema。这是第一轮 S3 残留未闭的部分。
- **建议改法**：3.2.2 明确「`role` 取 `turn.role` 实际值集合：`user` / `assistant`（迁移测试数据可能含 `system`）；工具输出当前不落 `turn` 表」，或若第一期确实需要 tool 轮次，则改 `turn.role` 断言（显式写进 3.2.1 的 schema 变更，不能再说「不改 `turn`」）；同时把「`content` 与 `formatTranscript` 相同的 `TrimSpace`」改为「`turns` 做 `TrimSpace`，`prev_hash` 不做（与 prompt 的 `Previous` 原样拼入一致）」。

### N3（次要，建议在本轮或技术设计前修）事件行示例与 `W` 定义不一致

- **位置**：3.1.5 事件行示例（第 143–146 行）与 3.1.1 W 定义（第 84 行）。
- **问题**：示例写「发送估算 9,200 → 4,380 tokens（预算 8000，水位 60%）」，但 60% × 8000 = 4800，4,380 不是任何由 W 直接推出的值；3.1.4 只给「压不到水位」的规则，没有说明示例数字是否来自「摘要估算 + 逐字尾部」的实测。示例数字与定义放在一起会被当作验收基准。
- **建议改法**：把示例改成可推导数字（例如 8000 × 60% = 4800 附近并注明因保留尾部/摘要估算不能整除），或标注「示意，非验收数字」。

### N4（次要）`compact_version` 写入表的「四路径」口径与表行数不符

- **位置**：3.3.1 写入表（第 288–296 行）与附 B 的 S4 行（第 655 行）。
- **问题**：附 B 与 3.3.1 表头都写「四个写入路径」，但表中实际有五行（四条运行路径 + 迁移回填 `legacy`）；「五字段」若按 `compact_version`、`compact_version_reason`、`version`、`locked`、`last_sent_version` 拆分则成立，只是列头把 `version`/`locked` 合并成一列，读者容易数错。属于文档自洽的小问题，不影响语义。
- **建议改法**：把附 B 与 3.3.1 的口径统一为「四条运行路径 + 一条迁移回填」，并把 `version`/`locked` 拆成两列或注明是合并列。

### N5（次要）`--fresh` 与缓存 key 的 `prev_hash` / `from_seq` 关系未闭合

- **位置**：3.1.6 `/compact --fresh`（第 162–166 行）、3.2.2 `prev_hash`、3.2.3 第 4 条（第 246 行）。
- **问题**：`--fresh` 写 `from_seq = 1`、`supersedes = 当前锁定行`，并说「默认仍查缓存（同输入同焦点同模型 → 字节一致）」。但 `--fresh` 从 seq 1 重压时 `req.Previous` 应为空（无上一版），即 `prev_hash = none`；而当前锁定行存在。PRD 没写 `--fresh` 重建时 `prev_hash` 是否清空、缓存 key 是否因此与增量事件不同；如果实现者拿当前锁定行 `content` 当 `Previous`，同一段历史经 `--fresh` 与经首次事件会算出两个 key，破坏「同输入字节一致」的承诺。
- **建议改法**：3.1.6 或 3.2.3 补一句「`--fresh` 不以上一版摘要作 `Previous`，`prev_hash = none`」。

## 必改项（进入技术设计前）

1. **N1 配置命名/语义统一**：确定 `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT`（或统一前缀后的等价名）与 `compact.extract_on_hit`，并把 3.2.3 / 4.2 / 4.4 / 5.1 / 5.2 / US4 / M2 七处措辞改为同一语义，US4 拆 on/off 两条断言。
2. **N2 缓存 key 的 turn 字段对齐实际数据**：3.2.2 明确 `role` 取值集合来自 `turn.role` 实际值（`user`/`assistant`，说明 tool 不落库或显式改 schema），并写清 `turns` 做 `TrimSpace`、`prev_hash` 不做。

## 可进技术设计的保留项（不阻塞，但需在 Q 列表登记）

- 无新增阻塞性开放项；N3–N5 为文档一致性修正，可与本轮 N1/N2 一并改，不单独阻塞。

## 结论

**仍需修订**：修完 N1、N2 两项必改后即可进入技术设计；第一轮 S1–S5、M1–M6、L1–L4 与改进建议 1–7 均已实质处理（仅 S3/M4 分别因 N2/N1 残留为「部分」），没有发现逻辑倒退或方向偏移。
