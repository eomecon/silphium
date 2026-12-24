# 第三轮交叉验证评审（Codex）：压缩生命周期管理 PRD v3

评审对象：`docs/design/compression-lifecycle/01-product-design.md`（v3，719 行）
对照材料：`docs/design/compression-lifecycle/reviews/codex-review-round2.md`（第二轮，8/10）、`docs/design/compression-lifecycle/00-sdlc.md`
评审日期：2026-12-24
评审人：Codex（独立 reviewer，不参与写作）
核对范围：N1–N5、Q8 登记、SDLC 同步，以及 v3 改名/改号是否引入新的不一致

## 评分

**9 / 10**

## 结论

**可进入技术设计**。第二轮两项必改（N1、N2）与 N3–N5、Q8 登记、SDLC 同步均已落实，正文无旧配置名残留，语义与断言自洽。仅剩若干非阻塞的文档指针/标签残留（见「残留问题」），不改变产品行为，可在技术设计开工时顺手修正。

## 逐条核对

### N1（必改）配置命名与语义统一 —— 已落实

- 正文七处统一为 `SILPHIUM_COMPRESSION_EXTRACT_ON_HIT` / `compact.extract_on_hit`，默认 `off`，语义统一为「缓存命中时是否仍执行 `extractPreCompress` 记忆抽取」：3.2.3（第 246 行）、4.2 配置行（第 433 行）、4.4 `extractPreCompress` 行（第 475 行）、5.1 环境变量行（第 493 行）、5.2 TOML `extract_on_hit = false`（第 514 行）、US4a/US4b（第 530–531 行）、8.1 M2 行（第 574 行）。
- 旧名 `SILPHIUM_COMPRESS_PRECOMPRESS_ON_HIT` / `compact.precompress_on_hit` 只出现在附 B 的 M4 历史行（第 675 行，删除线标注「v3 改名」）与附 C 的 N1 处理记录（第 713 行，作为评审意见摘录引用），属合理的历史留痕；正文无旧名残留。
- US4 已拆为 US4a（`off`：命中 0 次）与 US4b（`on`：命中 1 次，摘要模型仍 0 次、`FromCache=true`），两条断言可独立自动化；3.2.3 的「读（命中）」路径与「记忆抽取」段语义一致。

### N2（必改）缓存 key 的 turn 字段对齐实际数据 —— 已落实

- `role` 取值：3.2.2「`turns` 字段的实际数据约束（N2）」第 1 条写明来自 `turn.role` 实际持久化值，现有写入路径只有 `user`/`assistant`；`tool` 不落 `turn` 表；schema 断言允许 `system`，迁移测试数据含 `system` 时原样使用、不改写不映射。3.2.1（第 173 行）同步写明本期不改 `turn.role` schema。
- `TrimSpace` 作用范围：`turns` 每条 `content` 做 `strings.TrimSpace`（与 `formatTranscript` 对 content 的处理一致），并明确 `prev_hash` 对 `Previous` 完整字节原样取 sha256、**不做** `TrimSpace`。两个方向都有单测向量锁定（首尾空白不变 key、中部空白变 key）。
- `formatTranscript` 措辞：已明确 key 不是 `formatTranscript` 输出字节的复刻，key 只编码 `seq`/`role`/`TrimSpace(content)`，不再声称二者同字节序列化。措辞准确，消除了「key 是 prompt 字节串哈希」的误读。

### N3 事件行/横幅示例数字 —— 已落实

- 3.1.5 第 1 条（第 139 行）标注「示意格式，非验收数字」，并写明验收断言的是字段（版本、水位、切点、估算 before→after）与 `after ≤ W` 不等式；第 2 条横幅补充验收字段清单。示例数字不再被当作验收基准。

### N4 版本写入表「四路径」口径 —— 已落实

- 3.3.1（第 293 行）统一为「四条运行路径 + 一条迁移回填的取值（全表共 5 行；第 4 列合并列示 `conversation_summary.version` 与 `locked`，其余四列各对应一个字段）」。附 B 的 S4 行同步为「四条运行路径 + 一条迁移回填 × 五字段」。表头、行数与字段列示一致。

### N5 `--fresh` 与 `prev_hash` —— 已落实

- 3.1.6（第 166 行）明确「`--fresh` 不以上一版摘要作 `Previous`（请求的 `Previous` 为空），因此缓存 key 的 `prev_hash = none`」；3.2.3 第 4 条与 Q2 结论同步加入。缓存 key 与增量事件的区分闭合。

### Q8 开放问题登记 —— 已登记

- 九节 Q8（第 633–635 行）登记「多终端并发写同一会话的 CAS/冲突策略」，标明「M1 技术设计前关闭；评审可登记不阻塞」，并写清已定方向与待定实现细节。
- 关闭范围已从 Q4–Q7 更新为 Q4–Q8：PRD 第九节规则（第 601 行）、附 A（第 650 行）、`00-sdlc.md` 阶段 1/3 与开放问题纪律（第 12、32 行）。Q1–Q8 编号连续，无错位。

### SDLC 同步 —— 基本同步

- `00-sdlc.md` 状态改为 v3；阶段 1 引用 `01-product-design.md`（v3）；阶段 2 记录第二轮 8/10 与 N1/N2/N3–N5 已在 v3 处理；关闸条件与开放问题纪律改为 Q4–Q8。与 PRD v3 口径一致。

## 残留问题（均非阻塞）

1. **`00-sdlc.md` 第 13 行指错附录**：写「第二轮 `codex-review-round2.md` 8/10，必改 N1/N2 与 N3–N5 已在 v3 处理，见 PRD 附 B」，但第二轮（v3）处理记录在附 C；附 B 是第一轮记录。建议改为「见 PRD 附 C」。
2. **`00-sdlc.md` 第 34 行附录口径过时**：仍写「交叉评审的每条意见在 PRD 附 B……有处理结果」，现有附 B（第一轮）+ 附 C（第二轮）两个记录，建议改为「附 B / 附 C」。
3. **PRD 第 599 行标题写「九、开放问题（v2 状态）」**：v3 下应改为「v3 状态」，属版本标签残留。
4. **附 B 的 M4 行（第 675 行）自引指针**：写「US4（v3 见附 B 的 N1）」，但 N1 的处理记录在附 C，建议改为「附 C 的 N1」。
5. **3.2.1 第 173 行措辞略易误读**：写「`turn.role` 仍只取 schema 断言内的 `user`/`assistant`/`system`」，与 3.2.2「实际持久化只有 `user`/`assistant`」在字面上容易让实现者以为 `system` 会出现在回放轮次。3.2.2 已澄清，建议 3.2.1 改成「schema 允许 `user`/`assistant`/`system`，实际写入只有 `user`/`assistant`」以彻底消除歧义。

以上 5 点为文档指针/标签/措辞层面的小问题，不影响产品行为、接口或验收口径，不构成进入技术设计的阻塞项。

## 结论复述

第二轮 N1–N5、Q8 登记与 SDLC 同步均已实质落实，未发现新的语义冲突或逻辑倒退。**可进入技术设计**；建议在开写 `02-technical-design.md` 时一并修正上述 5 处非阻塞残留。
