# silphium 规划

一个只在本机跑的个人 agent：你在对话里干活，它把过程中的东西沉淀成可检索、可回溯的知识，下次直接用上。

Go + SurrealDB。先做单 agent，编排与远端 runtime 后置。

## 一、v1 范围

做：

- 单用户、本机、单二进制
- 命令行界面（`silphium chat`）先行，core 验证后再做 TUI
- 对话（流式）、多会话、会话持久化
- 每轮结束抽取记忆候选，人工确认后入册
- 检索召回并注入上下文，每条召回可回溯到原始对话
- 粘贴/拖入的长文本与文件作为知识来源

不做（v1 明确排除）：

- 工具调用（shell、文件读写、网络执行）
- web 界面（本版不做）
- 多用户、权限体系
- 编排（多角色、流程、交接）
- 远端 runtime
- IDE 集成
- 向量检索
- 插件生态

工具与编排不是放弃，是在接口和数据结构里预留位置，见第三、五节。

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

// v1 是空实现（零工具）。保留这一层是为了以后加工具时 core 不用改。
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

core 在 v1 里的循环只有三段：组装上下文（最近 N 轮 + 召回记忆 + 本轮附件）→ 流式生成 → 抽取候选。没有工具循环。

## 四、数据模型

| 表 | 关键字段 | 可变性 |
| --- | --- | --- |
| `session` | title, created_at, archived | 可改名、可归档 |
| `turn` | session, seq, role, content, model, usage, interrupted | 只追加 |
| `attach` | turn, name, mime, size, path, sha256 | 只追加 |
| `run_event` | run, seq, type, payload | 只追加 |
| `memory` | scope, type, content, status, source_turn, dedupe, superseded_by | 可 supersede，不物理删除 |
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

schema 采用编号迁移：`schema/0001_init.surql` 起，只追加不改历史，已应用记录写进 `migration` 表；要改字段发新编号或用 `OVERWRITE`。

三条不可变规则：

1. `turn` 只追加，改错靠追加新的一轮说明，不改历史。
2. `memory` 不删除，只 supersede（新条目生效，旧条目 `status=stale` 并指向新条目）。
3. 每条 `memory` 必须能回到它的 `source_turn`，否则不入册。

`run_event` 现在看着多余，但它是以后接远端 runtime 时唯一要搬出去的东西：事件流已经是可远传的形状，现在写等于免费。

## 五、一次 run 的生命周期

```
queued → running → done | failed | aborted
```

事件：`run.start`、`text.delta`、`memory.proposed`、`run.end`、`error`。

终止态只有一种正常结束：真的收到 `run.end` 且状态是 `done`。流提前关闭、ctx 取消、进程被杀都算没正常结束，按 `failed` / `aborted` 处理。core 在取消路径上要用一个短超时补发 `run.end(aborted)`，带上 `code` 和 `message`，否则 transport 只能看到一个空荡荡的 channel 关闭。

落库时序与终止态解耦：本轮只要产生过内容，就一定追加 assistant turn——正常结束是 `interrupted=false`，其余是 `interrupted=true`。中断的那条留在库里可查，但组装上下文时跳过，半截回答不能当完整回答用。用户已经看到的内容不落库，库里的历史和屏幕就会互相矛盾，下一轮模型拿到的是错上下文。

v1 没有审批状态。加工具之后会插入 `awaiting_approval`，那时它必须是落库状态而不是阻塞的 goroutine，这样进程被杀也能接着等。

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

v1 没有工具，知识几乎全部来自"你贴给它的东西"，所以 `attach` 不是附属功能，是主要入口之一。

## 七、里程碑

| | 内容 | 验收 |
| --- | --- | --- |
| M0 骨架 | `surreal start`、`schema/0001_init.surql` 幂等执行、`silphium chat` echo | 重启进程后 turn 还在 |
| M1 对话 | 模型接入（OpenAI 兼容 base_url）、流式输出、会话恢复、最近 N 轮 + 附件组装 | 50 轮后仍能答出"第一句话是什么" |
| M2 记忆 | 抽取、确认、召回注入、回溯出处 | 新开会话，它引用一条几天前的记忆并能给出出处 |
| M3 TUI | 终端界面（bubbletea），复用同一 core | 换界面时 core 一行不改 |

工具、编排、runtime 在 M3 之后另立计划。

M0 已完成并验收（afc57ea）：doctor 连上 4.0.2、schema 幂等、chat 两句后 `--resume` 读到 4 个 turn、重启进程数据仍在、`go list -deps ./internal/core` 不含 store/transport。评审出的两个 P0（assistant 落库时序、缺 `run.end` 被当成功）与 seq 冲突重试已修：中断的半截回复带 `turn.interrupted` 落库、不进上下文，schema 由 `schema/0002_turn_interrupted.surql` 补字段。

M1 对话已完成：`internal/llm` 是 OpenAI 兼容的流式客户端（只取 `delta.content`），`core.Chat` 是默认实现（echo 退成测试替身和 `--echo` 开关），CLI 默认走模型、支持 `--resume`、`SILPHIUM_MAX_TURNS` 控制回放轮数，Ctrl-C 在流式和提示符两处都能退出（退出码 130，半截回复按中断态落库）。验收：三轮对话后问项目名答出 silphium；流式中断后 `--resume` 看到中断态且下一轮上下文不含它；重启进程历史完整；网关停掉时给可读错误；离线用例覆盖 reasoning 丢弃、截断、500。

M2 记忆已完成：`internal/memory` 是 `core.Memory` 的 SurrealDB 实现（Propose 按 dedupe 幂等、同 scope+type 相近候选只留一条；Adopt 把相近的已入册条目置 stale 并写 superseded_by；Recall 用 zh analyzer 分词后 OR 检索、只返回 adopted、带来源 turn/会话/轮次），`internal/extract` 用小模型（默认 deepseek-v4.1-flash）抽候选、严格 JSON、解析失败重试一次、失败静默，`core.Chat` 把召回结果作为一条标注"不是当前指令"的 system 消息放在历史与当前输入之前。CLI 提供 /memo、/adopt n、/drop n、/mem、/mem --search。验收：约定一句话后 /memo 出现候选、/adopt 后 /mem 可查、新会话回答引用记忆 id 与会话/轮次、中文关键词检索命中、同句说两遍只出一条候选。

判断点：M2 跑完如果这个库对你没用，加编排也救不了它。

## 八、技术风险

1. SurrealDB Go SDK 是 beta（`surrealdb.go/v2`），服务端 4.0 发布不久。对策：锁版本，所有查询走 `internal/store` 一层薄封装，集成测试跑真库。
2. Go 没有嵌入式引擎，必须跑 `surreal start` 进程。对策：Makefile 或 compose 管起来，`silphium doctor` 检查连通性。不要用 CGO 嵌 Rust。
3. `segment(chinese)` 的分词质量未知（中文词典约 22MB，镜像增大 150MB 左右）。对策：动手第一件事用 `search::analyze()` 拿二十条真实句子实测，先测再定 analyzer，不要先写索引。
4. 上下文膨胀。不要把全部 turn 拼进 prompt，三十轮就爆。一开始就定"最近 N 轮 + 检索注入"。

## 九、目录

```
cmd/silphium/        # 单二进制：serve / chat / doctor
internal/core/       # agent 循环，Input → Event
internal/tools/      # v1 空注册表
internal/memory/     # Memory 接口 + SurrealDB 实现
internal/store/      # 客户端薄封装 + 迁移执行
internal/transport/  # cli/, tui/（web 不做）
schema/0001_init.surql
docs/                # 本文件、decisions/
```

## 十、已决

- 2026-12-11 名字定为 `silphium`。
- 2026-12-11 v1 不接工具，只对话。
- 2026-12-11 界面 CLI 先行，用来验证 core；本版不做 web；之后做 TUI。
