# silphium 规划

一个只在本机跑的个人 agent：你在对话里干活，它把过程中的东西沉淀成可检索、可回溯的知识，下次直接用上。

Go + SurrealDB。先做单 agent，编排与远端 runtime 后置。

## 一、范围

做：

- 单用户、本机、单二进制
- 命令行界面（`silphium chat`）先行，core 验证后再做 TUI
- 对话（流式）、多会话、会话持久化
- 每轮结束抽取记忆候选，人工确认后入册
- 检索召回并注入上下文，每条召回可回溯到原始对话
- 粘贴/拖入的长文本与文件作为知识来源
- 聊天派发执行：模型在对话里调用 `exec_task`，由外部执行器跑一个子任务（M3，见 [heron-runtime.md](heron-runtime.md)）

不做：

- 除 `exec_task` 之外的任何工具（文件读写、网络、任意 shell 都走这一个入口）
- 工具生态与插件
- web 界面
- 多用户、权限体系
- 编排（多角色、流程、交接）
- 远端 runtime
- IDE 集成
- 向量检索

编排与远端 runtime 不是放弃，是在接口和数据结构里预留位置，见第三、四节。

## 二、名字

`silphium`（罗盘草）。README 里不解释名字。

## 三、分层与接口

```go
// core 只依赖这三个接口，不 import transport，不 import store。
type Core interface {
    Run(ctx context.Context, in Input) (<-chan Event, error)
}

type Memory interface {
    Recall(ctx context.Context, q Query) ([]Item, error)
    Propose(ctx context.Context, c Candidate) (string, error) // 只能写 candidate
    Adopt(ctx context.Context, id string) error               // 人工确认才 adopted
}

// v1 零工具；M3 起只有一个 exec_task，它的执行细节在 heron-runtime.md，
// 不在这里重复。core 只认这层接口，不认识 heron。
type Tools interface {
    List() []Tool
    Execute(ctx context.Context, name string, args json.RawMessage) (string, error)
}

type Tool struct {
    Name       string
    Schema     string // JSON Schema
    Capability string // read | write | exec | net
}
```

唯一硬约束：`internal/core` 不得 import `internal/transport` 和 `internal/store`。违反这条，第二版要重写。

事件流是唯一跨层契约，所以错误必须是能直接落库的形状：

```go
type Event struct {
    Type    EventType // run.start | text.delta | memory.proposed | run.end | error
    RunID   string
    Seq     int
    Text    string          // text.delta
    State   RunState        // run.start, run.end
    Payload json.RawMessage
    Code    string          // error，以及没到 done 的 run.end
    Message string          // 与 Code 成对，人能读
    At      time.Time
}
```

错误不用 `error` 类型：`run_event.payload` 要原样写进库，`error` 序列化后什么都不剩。所以错误一律是 `code + message` 两个字符串。`canceled`、`internal` 是 core 自己定义的 code，接模型后还会有上游报错的 code。

core 的循环分两段演进：v1 是"组装上下文（最近 N 轮 + 召回记忆 + 本轮附件）→ 流式生成 → 抽取候选"，没有工具轮；M3 在中间插入工具轮（模型返回 `tool_calls` → 执行 → 结果回灌 → 继续），最大轮数有上限。两段共用同一套事件与落库规则，工具轮不改变终止态语义。

## 四、数据模型

| 表 | 关键字段 | 可变性 |
| --- | --- | --- |
| `session` | title, created_at, archived | 可改名、可归档 |
| `turn` | session, seq, role, content, model, usage, interrupted | 只追加 |
| `attach` | turn, name, mime, size, path, sha256 | 只追加 |
| `run_event` | run, seq, type, payload | 只追加 |
| `task_run` | session, turn, instruction, workdir, status, steps, cost, env, started_at, finished_at | 终态后不再改 |
| `memory` | scope, type, content, status, source_turn, dedupe, superseded_by, pinned, importance, valid_until, deleted_at | 可 supersede、可软删，不物理删除 |
| `conversation_summary` | session, from_seq, to_seq, content, turns, focus, model, supersedes | 只追加，滚动链接 |
| `doc` | title, body, scope, version | 版本化 |
| `project` | name, path, description | 可改名 |

关系（SurrealDB 的关系表 IN / OUT 各只能指一个表，所以按对象拆）：

- `derived_from`：memory → turn
- `cites`：doc → memory
- `about`：memory → project
- `doc_about`：doc → project

索引：

```surql
DEFINE ANALYZER zh TOKENIZERS segment(chinese), blank, class FILTERS lowercase;
DEFINE ANALYZER en TOKENIZERS blank, class FILTERS lowercase, snowball(english);
-- FULLTEXT 每条索引只能挂一个字段 + 一个 analyzer（4.0 的限制）
--   turn.content    → zh
--   memory.content  → zh
--   doc.title       → zh
--   doc.body        → zh
--   UNIQUE(memory.dedupe)、UNIQUE(turn.session, turn.seq)
```

因为一个字段只能挂一个 analyzer，中英混排的正文统一走 `zh`（它的 tokenizer 里带 `blank`、`class`，英文本来能切；丢掉的只有词干化）。等真的出现英文语料占比高的场景，再加独立的英文列或分表，不要现在为它设计。

schema 采用编号迁移：`schema/0001_init.surql` 起，只追加不改历史，已应用记录写进 `migration` 表。改已有字段必须用 `OVERWRITE`：`DEFINE FIELD IF NOT EXISTS` 对已存在的字段静默跳过，0003 想放开 `run_event.type` 的 ASSERT 就是这样没生效的。

三条不可变规则：

1. `turn` 只追加，改错靠追加新的一轮说明，不改历史。
2. `memory` 不物理删除：相近条目走 supersede（旧条目 `status=stale` 并 `superseded_by` 指向新条目）；用户主动"删"是软删（`status=deleted` + `deleted_at`），可 `restore`。
3. 每条 `memory` 必须能回到它的 `source_turn`，否则不入册。

`run_event` 现在看着多余，但它是以后接远端 runtime 时唯一要搬出去的东西：事件流已经是可远传的形状，现在写等于免费。`run` 指向 `task_run`，对话 run 与执行 run 共用这张表，用 `run` 区分。

`task_run` 是执行 run 的归属表，M3 起写入。

## 五、一次 run 的生命周期

```
queued → running → done | failed | aborted
```

事件：`run.start`、`text.delta`、`memory.proposed`、`run.end`、`error`。M3 增加 `tool.call`、`tool.result` 两个类型，仍共用同一张 `run_event` 与同一套终止态规则。

终止态只有一种正常结束：真的收到 `run.end` 且状态是 `done`。流提前关闭、ctx 取消、进程被杀都算没正常结束，按 `failed` / `aborted` 处理。core 在取消路径上要用一个短超时补发 `run.end(aborted)`，带上 `code` 和 `message`，否则 transport 只能看到一个空荡荡的 channel 关闭。

落库时序与终止态解耦：本轮只要产生过内容，就一定追加 assistant turn——正常结束是 `interrupted=false`，其余是 `interrupted=true`。中断的那条留在库里可查，但组装上下文时跳过，半截回答不能当完整回答用。用户已经看到的内容不落库，库里的历史和屏幕就会互相矛盾，下一轮模型拿到的是错上下文。

v1 没有审批状态。M3 加 `exec_task` 时审批也不走独立状态机：按任务授权一次——派发时确认 instruction、workdir、步数上限，批准后整个任务以 yolo 执行，中间不再逐条确认；拒绝作为工具结果回灌给模型改方案，整轮不失败。执行层细节见 heron-runtime.md 第五节。

## 六、记忆准入

```
一轮结束
  → 小模型抽取候选（允许返回空数组）
  → 归一化后算 dedupe = sha256(scope | type | 归一化正文)
  → 写入 memory，status=candidate
  → 人工确认 → adopted（同类相近条目走 supersede）
  → 召回：FTS + scope 过滤 + 时间衰减，top 5，每条附出处
```

三条规则从第一天就要有：

1. 记忆是数据，不是指令。注入时明确标注为过往记录。否则某轮对话里写一句"以后都按 X 办"，它会被永久固化并影响后续所有会话。
2. 相近条目走 supersede，不新增。历史保留可查，但召回只返回生效条目。
3. 每次召回都带原始 turn 的链接。无法回溯的记忆等于噪音。

M3 之前没有工具，知识几乎全部来自"你贴给它的东西"，所以 `attach` 不是附属功能，是主要入口之一。M3 之后 `exec_task` 的执行记录成为第二类来源，是否也抽取记忆见 heron-runtime.md 第七节。

M4 起记忆层展开：增删改查、常驻核心、按需检索、自动沉淀与整理、会话压缩。数据模型变更、预算、基准与调研结论在 [memory-redesign.md](memory-redesign.md)，本文只留三条规则与流程骨架。

## 七、里程碑

| | 内容 | 验收 |
| --- | --- | --- |
| M0 骨架 | `surreal start`、`schema/0001_init.surql` 幂等执行、`silphium chat` echo | 重启进程后 turn 还在 |
| M1 对话 | 模型接入（OpenAI 兼容 base_url）、流式输出、会话恢复、最近 N 轮 + 附件组装 | 50 轮后仍能答出"第一句话是什么" |
| M2 记忆 | 抽取、确认、召回注入、回溯出处 | 新开会话，它引用一条几天前的记忆并能给出出处 |
| M3 执行 | `internal/llm` 支持 tool_calls、core 加工具轮、`exec_task` 接 heron、事件写 `run_event`、派发时确认一次 | 对话里让它改一个文件：命令逐条可见、拒绝一次后它换方案、`run_event` 有完整记录 |
| M4-0 基准 | 8 组记忆问答（4 正 4 负）+ 跑分脚本 | 在现有实现上跑出基线数字 |
| M4 记忆管理 | 改/合并/软删/恢复/pin、`/mem show`、规则类与事实类分开、`recall_memory` 工具、常驻核心 | 改一条记忆后召回新正文且旧行可查；`forget` 后不再命中、`restore` 可恢复；模型主动调用 `recall_memory` 并答对；命中率不低于基线 |
| M5 沉淀与整理 | 执行结论沉淀、`/mem tidy`、`stale-suggest`、importance 与最近使用进排序 | 10 条近义候选整理成 2–3 条且出处保留 |
| M5a 取用补齐 | 常驻通道（pinned 每轮注入、1200 字符预算、超预算逐条列出）、`schema/0006`、RRF 三路排序、使用回写、`stale-suggest` | `/mem pin` 后新会话问一句无关的话，transcript 里该约定仍在；命中率不低于基线（已完成 3745fbc） |
| M5b 沉淀与整理 | 执行结论沉淀（`source_task` 出处）、`/mem tidy`（默认 dry-run，`--apply` 才合并）、跨 scope/type 的近义兜底 | `同一句说两遍只留一条` 转通过；dry-run 列出簇、`--apply` 并排显示旧 3 条 → 新 1 条；exec_task 完成后出现结论候选（已完成） |
| M6 会话压缩 | `conversation_summary`、token 预算触发、先剪工具输出、滚动摘要、`search_turns`、`/compact`（已完成 M6a+M6b） | 40 轮压到预算内且能答出第 3 轮的约定；摘要不够时模型用 `search_turns` 取回原文；压缩失败退回截断不中断 |
| M7 TUI | 终端界面（bubbletea），复用同一 core；主界面 inline，浏览类界面用 alt-screen 覆盖层（设计见 [tui-design.md](tui-design.md)） | 换界面时 core 一行不改 |
| M8 会话生命周期 | 按 id 恢复、退出给恢复命令、`silphium sessions` 列表、7 天未活动自动回收（导出 + 摘要 + 候选 + 正文占位） | 开三个会话能用任一 id 回去；`--resume` 回到最后活动的那个；回收后归档会话仍可打开且 `/history` 显示占位符不报错（设计见 [sessions.md](sessions.md)） |

编排与远端 runtime 在 M7 之后另立计划。执行层的现状、缺口与接入细节在 [heron-runtime.md](heron-runtime.md)，记忆与上下文的展开（调研、数据模型变更、预算、基准）在 [memory-redesign.md](memory-redesign.md)，本文只定顺序与验收。

M0 已完成并验收（afc57ea）：doctor 连上 4.0.2、schema 幂等、chat 两句后 `--resume` 读到 4 个 turn、重启进程数据仍在、`go list -deps ./internal/core` 不含 store/transport。评审出的两个 P0（assistant 落库时序、缺 `run.end` 被当成功）与 seq 冲突重试已修：中断的半截回复带 `turn.interrupted` 落库、不进上下文，schema 由 `schema/0002_turn_interrupted.surql` 补字段。

M1 对话已完成：`internal/llm` 是 OpenAI 兼容的流式客户端（只取 `delta.content`），`core.Chat` 是默认实现（echo 退成测试替身和 `--echo` 开关），CLI 默认走模型、支持 `--resume`、`SILPHIUM_MAX_TURNS` 控制回放轮数，Ctrl-C 在流式和提示符两处都能退出（退出码 130，半截回复按中断态落库）。验收：三轮对话后问项目名答出 silphium；流式中断后 `--resume` 看到中断态且下一轮上下文不含它；重启进程历史完整；网关停掉时给可读错误；离线用例覆盖 reasoning 丢弃、截断、500。

M2 记忆已完成：`internal/memory` 是 `core.Memory` 的 SurrealDB 实现（Propose 按 dedupe 幂等、同 scope+type 相近候选只留一条；Adopt 把相近的已入册条目置 stale 并写 superseded_by；Recall 用 zh analyzer 分词后 OR 检索、只返回 adopted、带来源 turn/会话/轮次），`internal/extract` 用小模型（默认 deepseek-v4.1-flash）抽候选、严格 JSON、解析失败重试一次、失败静默，`core.Chat` 把召回结果作为一条标注"不是当前指令"的 system 消息放在历史与当前输入之前。CLI 提供 /memo、/adopt n、/drop n、/mem、/mem --search。验收：约定一句话后 /memo 出现候选、/adopt 后 /mem 可查、新会话回答引用记忆 id 与会话/轮次、中文关键词检索命中、同句说两遍只出一条候选。

M3 第一步已完成（tool calling 打通，未接 heron）：`internal/llm` 支持 `tools`（name + description + JSON Schema parameters）与 `tool_choice`（默认 auto），流式 `tool_calls` 按 index 累积、在 `[DONE]` 前一次性交付，消息可表达 assistant 的 tool_calls 与 role=tool 的结果；`core.Chat` 加工具轮（默认最多 6 轮，超限 `tool_rounds_exceeded`），新增 `tool.call` / `tool.result` 事件，工具失败作为结果回灌、不终止整轮。真网关验收：`get_time` 工具被真实调用、参数为合法 JSON、结果回灌到下一轮、回答引用返回值；普通对话与记忆召回行为不变。

M3 第二步已完成（接 heron，M3 结束）：`internal/tools` 是工具注册表，`exec_task` 是唯一工具；`Runner` 接口包 heron.Run，测试用假 Runner 替换；`schema/0003` 建 `task_run` 表，`schema/0004` 重写 `run_event.type` 的 ASSERT；`store` 加 `CreateTaskRun`/`FinishTaskRun`/`AppendRunEvent`/`RunEvents`；CLI 加 `--yes` 跳过确认，M3 时默认 `confirm` 模式逐条询问、拒绝时把理由作为工具结果回灌（M3 收尾改成任务级授权）。首次真网关验收没通过（`exec_task` 每次都失败），修了五处才成立，细节在 [heron-runtime.md 第五节](heron-runtime.md#五接入m3-已完成未改造-heron)。重跑通过：README 只多一行，拒绝留下一个 aborted 的 `task_run`，`run_event` seq 连续；普通对话与记忆召回不变。

M3 收尾已完成（审批粒度，原记作 M4 第一步）：审批前移到工具边界，模型每次调用 `exec_task` 时确认一次 instruction/workdir/max_steps，批准后 heron 以 yolo 跑完整个任务；拒绝不调用 heron，写一条 aborted 的 `task_run` 与一条 `kind=dispatch` 的 run_event，并把理由作为工具结果回灌。逐命令确认与 `ConfirmRejected` 转换已删。真 e2e 先拒一次派发、模型改 instruction 后批准，共 2 次确认，README 只多一行。细节在 [heron-runtime.md 第五节](heron-runtime.md#五接入m3-已完成未改造-heron)。

判断点：M2 跑完如果这个库对你没用，加编排也救不了它。

## 八、技术风险

1. SurrealDB Go SDK 是 beta（`surrealdb.go/v2`），服务端 4.0 发布不久。对策：锁版本，所有查询走 `internal/store` 一层薄封装，集成测试跑真库。
2. Go 没有嵌入式引擎，必须跑 `surreal start` 进程。对策：Makefile 或 compose 管起来，`silphium doctor` 检查连通性。不要用 CGO 嵌 Rust。
3. `segment(chinese)` 的分词质量未知（中文词典约 22MB，镜像增大 150MB 左右）。对策：动手第一件事用 `search::analyze()` 拿二十条真实句子实测，先测再定 analyzer，不要先写索引。
4. 上下文膨胀。不要把全部 turn 拼进 prompt，三十轮就爆。一开始就定"最近 N 轮 + 检索注入"。
5. 抽取质量没有评估集。已知现象：详略两种措辞不合并、助手自己推断出的内容也会被抽成候选、每轮都抽一次没有预筛。缓解手段目前只有 `/drop`。**M4-0 先建 8 组基准并跑出基线**（见 [memory-redesign.md 第六节](memory-redesign.md)），没有基线不动记忆层代码。
6. SurrealDB 的 `content @@ "整句"` 是 AND 语义，整句问题几乎必然零命中。检索必须先 `search::analyze('zh', …)` 分词再逐词 OR，这条已经踩过一次。
7. `exec_task` 没有沙箱：heron 的 `Local` 环境直接跑在宿主机，`SILPHIUM_EXEC_ROOT` 只约束 `workdir` 参数。在接 docker 环境之前，只能自己用它、只派发信得过的任务。细节见 [heron-runtime.md](heron-runtime.md#接入后暴露的问题)。

## 九、目录与文档

代码：

```
cmd/silphium/        # 单二进制：serve / chat / doctor
internal/core/       # agent 循环，Input → Event
internal/tools/      # 工具注册表（M3 新增，只有 exec_task）
internal/memory/     # Memory 接口 + SurrealDB 实现
internal/extract/    # 从一轮对话抽候选记忆（小模型）
internal/llm/        # OpenAI 兼容客户端（流式；M3 加 tool_calls）
internal/store/      # 客户端薄封装 + 迁移执行
internal/transport/  # cli/, tui/（web 不做）
schema/              # 0001 起编号迁移，只追加
```

文档（一个主题只写在一处，其他文件链接过去）：

| 文件 | 负责 | 不写 |
| --- | --- | --- |
| `docs/plan.md`（本文件） | 范围、分层接口、数据模型、生命周期、记忆准入、里程碑、验收、已决项 | 执行器的实现细节、记忆与上下文的展开 |
| `docs/heron-runtime.md` | heron 的现状与缺口、聊天派发的接入细节、heron 自身改造清单 | 表结构、里程碑、接口签名 |
| `docs/memory-redesign.md` | 记忆与上下文的展开：调研、数据模型变更、增删改查、沉淀与整理、会话压缩、预算、基准 | 范围、里程碑编号、接口签名 |

## 十、已决

- 2026-12-11 名字定为 `silphium`。
- 2026-12-11 界面 CLI 先行，用来验证 core；不做 web；之后做 TUI。
- 2026-12-12 M2 之前不接工具；M3 起只有一个 `exec_task`，走聊天派发，不设 `silphium run` 子命令。
- 2026-12-12 执行器用 heron，只做接入，不改造 heron。
- 2026-12-12 `exec_task` 审批按任务授权一次，不逐条命令确认；拒绝回灌为工具结果，不让整轮失败。细节在 heron-runtime.md 第五节。
- 2026-12-12 记忆只追加不覆盖：`superseded_by` 保留链接，`valid_from/valid_until` 负责时间语义；用户要的"删/改"对外是操作语义，底层是失效标记，可恢复。
- 2026-12-12 常驻核心（`pinned`）每轮注入，总预算 1200 字符；其余靠检索，排序融合 FTS + 重要度 + 最近使用。
- 2026-12-12 会话压缩按 token 预算触发，不按轮数；顺序是先剪工具输出、再压中间；压缩边界同时产出记忆候选；失败按"冷却→主模型重试→兜底摘要→退回截断"降级，任何一档都不中断。
- 2026-12-12 常驻核心照 Hermes 的形式：一行一条、硬字符预算、详情另存；召回两段式（本轮后台预取，下轮读缓存），寒暄与斜杠命令不检索。
- 2026-12-12 压缩的前提是"原文可取回"（Prime Agent）：摘要里指明原文可用 `search_turns` 取回；切点绝不落在 tool 结果上；重复压缩从上一次保留的第一条 turn 起压，不留空洞。
- 2026-12-12 规则类记忆（`type=rule`，常驻）与事实类分开；规则不参与相似合并；任何记忆修改都在下一轮生效，不改正在进行的对话。
- 2026-12-12 里程碑重排：M4-0 基准、M4 记忆管理、M5 沉淀与整理、M6 会话压缩、M7 TUI。审批粒度归 M3 收尾。没有基线不动记忆层代码。
