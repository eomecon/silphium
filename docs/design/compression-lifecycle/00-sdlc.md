# 压缩生命周期管理：SDLC 说明

记录日期 2026-12-24。状态：**草案 v5（PRD v5 按技术设计 O11 同步两套版本号口径；技术设计 v2 经 Codex 技术评审 `reviews/codex-tech-review.md` 修订后确认）**。

本方向按阶段推进，每个阶段有明确产出和准出，未过准出不进入下一阶段。产出全部落在 `docs/design/compression-lifecycle/` 与对应代码/测试中，不另建流程工具。

## 阶段与产出

| 阶段 | 做什么 | 产出 | 准出条件 |
|---|---|---|---|
| 0. 方向与约束 | owner 给出架构调整（事件式 → 压缩缓存 → 回收联动）与参考案例（delbina、Helios） | 任务说明（口头/工单） | 三层优先级与不可变约束（不碰网关压缩、不改多用户/SQL 等）清晰 |
| 1. 产品设计（PRD） | 问题、范围、产品行为、代码映射、配置、验收、指标、风险、开放问题 | `01-product-design.md`（v5；v4 经三轮评审可进入技术设计，v5 按技术设计 O11 同步两套版本号口径）、`00-sdlc.md` | 三层范围与非目标明确；每层有可测的验收标准；开放问题全部列出（Q1–Q8 全部已决，O11 已决，无阻塞开放项） |
| 2. 交叉验证 | 独立 reviewer 对照现有代码与文档查一致性、可测性、遗漏（参照 `docs/requirements-review-cross.md` 的做法） | 评审报告 `reviews/*.md` + 修订后的 PRD（第一轮 `reviews/codex-review.md` 6/10 → v2 逐条处理，见 PRD 附 B；第二轮 `reviews/codex-review-round2.md` 8/10，N1/N2 与 N3–N5 于 v3 处理，见附 C；第三轮 `reviews/codex-review-round3.md` 9/10「可进入技术设计」，5 处非阻塞残留与 Q4–Q8 关闭于 v4 处理，见附 D；技术设计评审 `reviews/codex-tech-review.md` 7/10 → 技术设计 v2 逐条处理 B1/B2 与 M1–M5/O10/L1–L4，处理记录见 `02-technical-design.md` 第十节） | 评审「必改项」全部在 PRD 中已改或有明确不改理由；复审通过（评分与结论回写评审文件或新评审文件） |
| 3. 技术设计 | 把产品行为落成接口、schema 迁移、事务/并发边界、算法细节（hash 规范化、水位切点、缓存读写时机）、回退方案 | `02-technical-design.md`（v2，含迁移 0012/0013 最终字段、`compact` 包改动签名、测试设计、`QueryRaw` 事务可行性验证、两套版本号口径与 legacy 尾行补锁；第十节为技术评审处理记录） | **Q1–Q8 全部已决（v4），O11 已决（v5），无阻塞开放项**（结论见 PRD 附 A 决策记录）；技术评审 B1/B2 必改项已改并实测；每张表/每个字段/每个函数改动可映射到 PRD 第四节的映射表；失败路径逐条有定义；迁移含可重放回填与幂等验证；未关闭的开放问题不得进入实现 |
| 4. 开发 | 按里程碑 M1 → M2 → M3 分提交实现；每层可独立合并与回退（`SILPHIUM_COMPACT_MODE=legacy`） | 代码 + 单元测试 + 迁移文件；每个里程碑一个可审阅的变更集 | 编译通过、`make check` 绿；改动只覆盖技术设计列出的点；不在本方向内的文件（网关压缩、`core` 顺序等）未改，或已按新决策回写 PRD |
| 5. 测试 | 单测（`compact_test.go` / `cache_test.go` / store 集成 / cli 测试）+ 回放基准（40 轮 & 32k 预算脚本，记录到 `baseline.md`） | 测试报告：US1–US15（含 US9b）逐条结果；第七节指标前后对比 | PRD 第六节验收全过；指标达到第七节目标或记录偏差与原因；`legacy` 模式回归不退化；迁移重放零行断言通过；无已知阻塞缺陷 |
| 6. 发布 | 更新版本号、`CHANGELOG.md`、README / README.zh-CN 的环境变量说明、迁移提示（`silphium update --schema`） | 发布提交与说明；默认配置（M1 `event`，M2 缓存 on，M3 回收联动默认生效） | 迁移可重复应用；老库升级路径（US10）验证通过；回退开关可用；指标可观测（`SILPHIUM_COMPACT_DEBUG`、回放 JSONL、`/stats`） |

## 与里程碑的对应关系

- **阶段 0–3（方向、PRD、交叉验证、技术设计）= 只写文档，不改代码、不提交代码**。
- **阶段 4–6（开发、测试、发布）= 代码阶段**，按里程碑推进；PRD 的 M1–M3 是**开发里程碑**，每个里程碑内部再走「技术设计 → 开发 → 测试 → 发布」的循环：
  - M1 事件式锁定（第一层）= 阶段 3 的一部分 + 阶段 4/5/6；
  - M2 压缩缓存（第二层）在 M1 发布后开技术设计；
  - M3 回收联动（第三层第一步）在 M2 发布后开技术设计；
  - M4 长期方向另立设计文档。
- 不要把「阶段 1–3」理解成包含代码实现。

## 约定

- **每阶段只改自己产出**：阶段 0–3 只写文档；开发期新增的决策回写 `01-product-design.md` 的「决策记录」或技术设计，不留在聊天记录里。
- **开放问题纪律**：**Q1–Q8 全部已决（v4），O11 已决（v5），无阻塞开放项**（Q1–Q3 于 v2 决，Q4–Q8 于 v4 由 owner 批准按推荐关闭并写入附 A 决策记录；O11「两套版本号口径」由技术评审 B1 引出，owner 批准技术设计按推荐，见 PRD 附 A）；技术设计中 O1–O4、O6、O7、O9 已给默认值（`02-technical-design.md` 第九节），O5/O8/O10 已由技术评审关闭；后续若出现新的开放问题，新登记并在对应里程碑技术设计前关闭，未关闭不得进入实现。
- **变更管理**：PRD 定稿后若范围变化，先在开放问题/决策记录中写明并重新过交叉验证，再改技术设计与代码。
- **风险与评审跟踪**：PRD 第八节风险与第九节开放问题在每阶段评审时逐条勾销；交叉评审的每条意见在 PRD 附 B / 附 C / 附 D「交叉评审处理记录」中有处理结果（已改/不改+理由）；技术设计评审意见记录在 `02-technical-design.md` 第十节「技术评审处理记录」。
- **基线先行**：任何「变好」的声明以 `baseline.md` 的实测数据为准；M1 开工第一步先用 `legacy` 模式跑 40 轮回放记录基线，不预设数字。

## 结构化输出原则（owner 2026-12-25 批准）

按消费方选格式，不统一一种；目标是**可校验、可 diff、可确定性比较**：

| 产出 | 形态 | 原因 |
|---|---|---|
| 程序消费的机器结果（清单/账目/状态/指标/路由决策/事件记录） | **JSON / JSONL**，字段固定、可校验 | 程序解析与断言；事件记录用 JSONL 便于回放与回归对比 |
| 声明式配置 | **YAML / TOML** | 人读 + 程序读（`~/.silphium/config.toml` 已如此） |
| 代码/文档改动 | **结构化 patch**（文件编辑工具或 unified diff）+ `git apply --check` / 编译 / 测试闸门，不靠模型口述或整篇重写 |
| 给模型读的上下文（八节摘要 `conversation_summary.content`、记忆条目） | **固定小标题的 Markdown**（`## 当前任务` …），不转 JSON/YAML | 模型读自然文本更省 token 更准；标题本身即结构，程序可按 heading 解析分节 |

具体落在本方向：

- **已经是结构化的（保持）**：`stub_map` `[{seq,text}]`、`cache_key`/`input_hash`/`files_hash`、`compact.Result`、`compression_cache` 条目、`/stats` 指标。
- **摘要正文保持八节 Markdown**；需要程序读的元数据放表字段（`from_seq/to_seq/version/locked/focus/stub_map/input_hash/prompt_version`），不在正文里。可选派生解析（按 heading 切 `Sections []Section{Name,Body}`）只作观测/校验，不改模型输出格式、不改 `prompt_version`。
- **事件记录**：除 `conversation_summary` 字段外，事件级指标（`event_kind`、`before/after` token、`version`、`compact_version`、`stub_count`、`cache_hit`）用结构化字段/JSONL 落（`Result.Note` 只作人读备注），供回放与验收断言。
- **LLM 只做分类/选择的决策点**（若后续引入）：要求严格 JSON + enum 输出并校验；**LLM 生成的自然语言内容**（摘要、报告）用固定小标题。
- **代码改动**：worker 一律用文件编辑/结构化 diff，只允许改 spec 列出的文件；每步 build/test 绿才继续；大改不让模型手抄 unified diff 文本。
