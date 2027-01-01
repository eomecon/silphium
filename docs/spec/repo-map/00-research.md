# repo-map 方向：调研

记录日期 2027-01-01。上游：对话中"repo-map 调研支持"。

> 调研口径：本次用 `curl` 直接抓取了 aider 的 repomap 文档与 `aider/repomap.py` 源码、repomix / Serena / SCIP 的 README，并通过 `proxy.golang.org` 核对了候选 Go 库的可用版本；联网搜索接口本身没有返回结果。外部产品的描述以抓到的源码和 README 为准，版本号只写核对当时的值。

## 一、这份调研要回答什么

1. repo-map 到底是什么，业界有哪些做法，各自解决什么问题；
2. silphium 现在离"支持 repo-map"差什么——已有的 KB、注入、网关、MCP、CMDB 哪些能复用；
3. 如果要在 silphium 里支持 repo-map，放在哪一层、用什么解析器（构建约束是不允许 CGO）、先做什么。

## 二、repo-map 是什么

**一句话**：把整个代码仓库压缩成一张"带符号的目录地图"——文件名 + 关键定义（函数 / 类 / 方法 / 签名）的缩进树，按"对当前任务有多相关"排序，并裁剪到固定 token 预算内，放进模型的上下文。

它要解决的问题是：仓库放不进上下文，而让模型自己一个个 `ls` / `grep` / `read` 文件去摸索，既费轮次又费 token，且容易在无关文件上打转。repo-map 是**先验的结构压缩**：模型第一眼就知道仓库有哪些文件、每个文件里定义了哪些关键符号。

### 2.1 代表实现：Aider 的 repo map

从 `aider/repomap.py` 源码核对到的构造流程（`main` 分支，核对日期 2027-01-01）：

1. **抽标签（tags）**：对每个源码文件用 tree-sitter 解析，靠各语言的查询语法抽出两类标签——**定义**（def）和**引用**（ref），后者带行号。单个文件的标签按**文件 mtime** 缓存在 `.aider.tags.cache.v4` 里（cache version 4），只有改过的文件重新解析。
2. **建图**：顶点是文件。文件 A 里的引用指向文件 B 里的定义，就在 A→B 之间加一条边，权重 ≈ `sqrt(A 中该符号的引用次数) × 乘子`；乘子按"这个标识符在多少个文件里有定义"调整（越独特、越像专有名词的符号权重越高），文件内引用自身记 0.1。
3. **排序**：对图跑 **personalized PageRank**。personalization 来自当前对话：对话里已打开的文件、被提到的文件名、以及被提到的标识符（与文件路径的各级名字比对）各加一份种子权重；然后是"每条边的排名按边权分摊到定义"，得到 `(文件, 标识符)` 的排序。
4. **渲染成树**：按文件组织成缩进树，同文件内按行号列定义；太长时用省略号折叠中间部分（只保留最重要的行）。对话里已加入上下文的文件本身不再展开。
5. **装进预算**：默认 `map_tokens = 1024`（`--map-tokens` 可调）。当对话里还没有任何文件时，预算按 `map_mul_no_files` 放大（文档原话：通常会保持在设定值附近，但会显著扩展，尤其是还没加文件、需要尽力理解整个仓库时）。裁剪不是从头截断，而是对"渲染多少个 tag 节点"做**二分**，找能装进预算的最大版图。每次请求都重新生成——底层的 tags 缓存和 tree 缓存让重复生成很便宜。

文档里点明了取舍：地图**不包含**每个类、方法和函数，只包含**被其他部分引用最多的那批标识符**——即理解整个代码库最关键的骨架。

### 2.2 其它流派（一并核对过 README）

| 流派 | 代表 | 做法 | 优点 | 代价 / 局限 |
|---|---|---|---|---|
| **结构压缩 + 图排序** | Aider repo map | tree-sitter 标签 → PageRank → 预算内树 | 小预算、零额外调用、按任务相关性排序 | 只有骨架，没有函数体；依赖 tree-sitter 多语言语法 |
| **整仓打包 + 签名压缩** | repomix（`--compress` 用 tree-sitter 抽取关键代码元素）、code2prompt、gitingest | 一次把仓库拼成一份文档，可再压缩成签名级 | 实现简单，可离线交付给人或模型 | 一次性灌入，不按任务排序，大仓库装不下 |
| **符号级按需工具** | Serena（"IDE-backed semantic tools"，基于 LSP 做符号检索、引用查找、重构）、gopls、各语言 LSP | 不预先生成地图，模型调用工具按符号查定义 / 引用 / 概览 | 精确、跨文件语义准 | 模型要知道该查什么；要跑语言服务器，多语言覆盖不均、启动重 |
| **代码智能索引** | SCIP（Sourcegraph 的代码智能协议，含 Go/Rust 绑定与 indexer 规范） | 预先产出"跳转定义 / 引用 / 实现"级的精确索引 | 精确到符号级、可跨仓库 | 每种语言要一个 indexer，产品级工程量大 |
| **向量 / 语义索引** | Cursor、Continue 等编辑器类工具的 codebase indexing | 代码切块做 embedding，按语义召回片段 | 适合"这段逻辑在哪" | 需要 embedding 服务；代码改后要增量重算；召回的是片段不是骨架 |
| **纯 agentic 搜索** | Claude Code、Codex 一类终端 agent | 不建持久地图，靠 glob / grep / read 逐步探索 | 零索引维护，永远新鲜 | 吃轮次和 token，进陌生大仓库时探索成本高 |
| **三元组搜索索引** | Sourcegraph zoekt（Go） | 把代码做成 n-gram 倒排，支持正则搜索 | 秒级全文搜，纯 Go | 是搜索不是地图，不解决"先看骨架" |

**判断**：这几派不是替代关系，而是互补。对 silphium 来说，最贴合其"轻量、单二进制、无额外服务"气质的是 **Aider 式 repo-map（骨架先验）**；符号按需查询（Serena 派）和搜索（zoekt 派）是它可以衔接的下一层，而不是首个目标。

## 三、silphium 现状盘点

### 3.1 已经有的可复用底座

| 能力 | 位置 | 与 repo-map 的关系 |
|---|---|---|
| KB 文档与切块 | `internal/kb`（`kb_doc` / `doc_chunk`，FTS BM25 + embedding RRF 融合，`docs/CHANGELOG.md` 0.7.0）、`internal/kbchunk/chunk.go`（纯文本逻辑、无 DB 依赖） | 切块是**文本结构优先**；代码不适合按段落切块当文档用，但 `kbchunk` 的"纯函数包、可被 store 与 service 共用"是 repo-map 包应该照抄的形态 |
| 对话自动注入 | `internal/gateway/chat_inject.go`：`recallChatBackground` 每轮召回记忆 + 最多 3 条 KB 文档片段（`chatBackgroundDocLimit = 3`，`kb.doc_inject` 开关），调用方是自家 chat（`chat.go:488,593`）与 agent chat（`chat_agent.go:92`） | 注入管道现成；repo-map 需要一个"按会话所在仓库取地图"的新来源，并和记忆 / 文档**共享预算** |
| 外部 coding agent 代理 | `internal/gateway/server.go:939-950`：`/v1/chat/completions`、`/v1/messages`、`/v1/responses` 透传；唯一改动请求体的是 `internal/compress`（压缩旧的工具输出，保留最近 `keepRecent` 条；对依赖 prefix cache 的厂商用 `Stable()` 量化边界保持历史字节一致） | 代理路径目前**不知道**请求来自哪个仓库；compress 只压工具输出，不补充结构信息。repo-map 可以作为"补齐上下文"的另一半——但见 3.3 的难点 |
| 工作区 / 仓库路径 | `schema/0017_workspace.surql`：`workspace.name / path / session.workspace / session.path`；SDLC 的 `Workspace` 字段（`internal/sdlc/types.go`）；`chat.go` 的 `listDirectory` | 自家 chat 和 agent chat 知道当前绑定的目录——这是 repo-map 最可靠的"仓库从哪来" |
| MCP 工具面 | `silphium mcp cmdb`（4 个只读工具）、`silphium mcp kb`、`mcp access`、`mcp ops`；`cmd/silphium/*_mcp.go` | 新增 `silphium mcp repo` 的形态与只读约定（cmdb 已确立"AI 只读摘要，写操作留给人"）可直接沿用 |
| CMDB | `schema/0031_cmdb.surql`：CI 类型 `service/host/database/kube_cluster/kube_namespace/workload/domain`，`cmdb_link.ref_kind` 为 `access_target/doc/ops_profile/ops_playbook` | 目前**没有仓库概念**：服务 CI 挂不到代码仓。这是 repo-map 与排查链路衔接的缺口 |

### 3.2 缺什么

- **没有任何代码解析或符号索引**：仓库里搜不到 `tree-sitter`、`go/ast`、`go/parser` 的使用；也没有 `repo-map` / `repomap` 字样。
- 没有"仓库"实体：既不是 CI 类型，也不是 KB 文档类型。
- 外部 agent 走网关代理时，silphium 只看到一个 HTTP 请求体，没有会话 / 工作目录的概念可以挂地图。
- 没有面向代码的只读工具（`kb_search` 搜的是文档与记忆）。

### 3.3 一个必须先想清楚的约束：构建不允许 CGO

`scripts/build-release.sh:46` 与 `.github/workflows/release.yml:63` 都是 `CGO_ENABLED=0 GOOS=… GOARCH=…` 交叉编译六个平台；仓库现有的二进制是单文件、可 `go install`。这意味着：

- 主流的 Go tree-sitter 绑定 **都不能直接用**：官方 `github.com/tree-sitter/go-tree-sitter`（核对时 v0.24.0）和 `github.com/smacker/go-tree-sitter`（核对时最新还是 2024-08 的快照）都包 C 运行时，需要 CGo 和每目标平台的 C 交叉工具链；
- 要么找**纯 Go 的 tree-sitter 运行时**，要么退回"标准库解析器 + 每语言规则"。

## 四、技术选型：纯 Go 怎么抽符号

| 方案 | 核对到的事实 | 评估 |
|---|---|---|
| **gotreesitter**（`github.com/odvcencio/gotreesitter`） | 纯 Go 的 tree-sitter 运行时：解析器、词法器、查询引擎、增量重解析、arena 分配器、外部扫描器全在 Go 里，**无 CGo**，可交叉编译到任意 `GOOS/GOARCH`；grammars 目录按语言**分包**（可只 import 需要的语言，不必全带）；核对时版本 v0.59.0（2026-09），最新 tag 是 v1.0.0-rc.4（预发布）；README 说自带 206 个语法，全部合计约 7.57 MiB | **首选候选**。API 贴近 tree-sitter（能用现成的 `tags.scm` 查询），无 CGO 约束完全满足。风险：还在 0.x / RC，需要先 spike 验证 Go / TS / Python 的提取质量和二进制增量；只引需要的语法包即可控制体积 |
| 标准库 `go/ast` + `go/parser` | 零依赖 | Go 仓库（包括 silphium 自己）最稳、最快、零风险；但只覆盖 Go 一门语言。适合做适配层的"Go 专用后端"或兜底 |
| `github.com/alexaandru/go-sitter-forest` + `go-tree-sitter-bare` | 核对时 v1.9.163 / v1.11.0（2025 年中）；bare 是 `go-tree-sitter` 绑定去掉了多余的 C 部分，**仍是 CGo** | 受 CGO_ENABLED=0 约束，不选 |
| 语言识别 | `github.com/go-enry/go-enry/v2` v2.9.6；`github.com/boyter/scc` 核对时最新 tag 停在 2018 | enry 可用；也可以先按扩展名表（几十行）起步，不急着引依赖 |
| 正则 / ctags 风格兜底 | — | 对未知语言给出"文件 + 顶部注释 / 一级定义"的最小骨架，宁可少列不列错 |

**建议**：做一层很薄的 `tagger` 接口（`Tags(path, src) []Tag`），Go 用 `go/ast`，其它语言用 gotreesitter + 各语言 `tags.scm`；没语法包的语言只出文件名、不做符号。这样核心排序 / 裁剪 / 渲染逻辑与解析器解耦，将来换实现不影响上层。

**追记（2027-01-01，写技术设计时核对源码后的修正）**：v0.59.0 的按语言语法包只导出 `Language()`，自己的 tags 查询要经会拉入全量语法的 `grammars` 包；`v1.0.0-rc.4` 的按语言包直接导出 `Language()` / `TagsQuery()`，并且 `NewTagger(lang, query)` / `TagStrict` / `NewOutliner(lang, query)` / `OutlineTree` 在该版本已具备。因此 [02-technical-design.md](02-technical-design.md) §2.2 改为**锁 `v1.0.0-rc.4`**（预发布，用 `tagger` 接口隔离，T1 spike 验证），并只引 `grammars/typescript`、`grammars/tsx`、`grammars/javascript`、`grammars/python` 四个语法分包。

## 五、repo-map 在 silphium 里能落在哪

### 5.1 四个候选落点

| 落点 | 谁消费 | 仓库从哪来 | 评价 |
|---|---|---|---|
| **A. 网关注入（外部 coding agent）** | 经 `/v1/*` 代理的 Claude Code、Codex、opencode 等 | 代理路径没有会话与目录；只能从请求体的 system prompt / 工具结果里猜"工作目录"字样，脆弱 | 覆盖面最大（外部 agent 是主要流量），但**定位与缓存两个问题都难**：注入进 system 前缀会破坏厂商 prefix cache（compress 已经为此做了 `Stable()` 量化边界）；且"什么时候注入、注哪份"缺可靠信号。**不宜作为第一版** |
| **B. 自家 chat / SDLC 注入** | gateway_chat、gateway_agent、SDLC 各阶段 bot | `session.workspace / session.path`、SDLC `Workspace` 字段——**明确、可信** | 复用 `recallChatBackground` 管道即可：按会话绑定的目录生成 / 取缓存的地图，作为背景块注入。与记忆、文档共享预算。**适合首发** |
| **C. CLI + MCP 工具面** | 任何能配 MCP 的 agent（包括 Claude Code / Codex 自己接 `silphium mcp repo`） | 工具参数 `path`（默认当前仓库根） | 照搬 `silphium mcp cmdb` 形态，只读、摘要信封：`repo_map`（预算内地图）、`repo_outline`（单文件符号）、可选 `repo_search_symbol`。**适合首发，且不依赖注入正确性**——模型主动取 |
| **D. 索引进 KB** | 现有 `kb_search` / doc_inject | — | 不推荐：代码改一次就要重切重嵌入，FTS/embedding 面向自然语言文本，召回的片段不如地图的骨架有用。KB 仍留给文档（README、设计稿） |
| **E. CMDB 挂仓库** | 排查链路、AI 会话 | 服务 CI 的 `attrs.repo` 或新 CI 类型 `repo` | 后续联动：先有 repo-map 生成能力，再把 repo 作为 CI 类型 / link 目标挂到 service 上，`cmdb context` 就能带出仓库地图摘要。不阻塞首发 |

### 5.2 推荐组合

**第一版 = 一个纯 Go 的 `internal/repomap` 生成包 + CLI + 只读 MCP（C）+ 自家 chat 注入（B）**；外部 agent 代理（A）与 CMDB 联动（E）留到第二版。这样一来，即使注入路径一时没接，外部 agent 也能通过 MCP 按需拿到地图；而自家 chat / SDLC 则不用模型主动调就能看到骨架。

## 六、设计要点（落地前需要在技术设计里定下来的）

1. **包形态**：`internal/repomap` 仿照 `internal/kbchunk`——纯函数、无 DB / 服务依赖。输入是仓库根目录 + 选项（token 预算、语言过滤、忽略规则），输出是地图文本 + 结构化摘要（文件数、符号数、截断标记、估算 token）。CLI (`silphium repo map [path] [--tokens N] [--json]`)、MCP、注入三处共用。
2. **文件集合**：尊重 `.gitignore`（仓库里若没有现成解析器，先支持 `.gitignore` 常见子集 + 内置忽略 `.git`、`node_modules`、`dist`、`vendor`、构建产物、二进制 / 大文件）。只读文本源码，按扩展名 / 语言识别，单文件大小上限。
3. **标签**：`def` 与 `ref` 两类，带文件、行号、名字、种类（函数 / 方法 / 类 / 类型 / 常量 / 变量 / 模块）。Go 用 `go/ast` 可得签名与接收者；其他语言用 gotreesitter 的标签查询。**只出签名与名字，不出函数体**——从源头避免把凭据、硬编码密钥带进上下文；再加一遍敏感文件排除（`.env*`、`*.pem`、`id_rsa*` 等）。
4. **排序**：Aider 式建图 + personalized PageRank 足够。Go 里不需要 `networkx`：百来行幂迭代即可（顶点数 = 文件数，边数万级，毫秒到秒级）。personalization 种子来自当前对话文本里命中的文件名与标识符（**可复用 `chat_inject.go` 里已有的分词过滤思路**）。也可以先做更简单的 TF-IDF / 被引用次数排序，把 PageRank 作为第二步——但字段与接口按 PageRank 设计。
5. **预算与裁剪**：默认 1k tokens 量级（与 Aider 一致），对"渲染多少个节点"二分到装进预算为止；对话里尚未出现任何文件时可放大预算（`map_mul_no_files` 的对应物）。token 估算先用轻量近似（字符数 / rune 分类），不引分词器；对 ASCII 为主的代码误差可接受，在输出里标注"估算"。与记忆 / 文档注入共享同一份背景预算上限。
6. **缓存与新鲜度**：按**文件 mtime + 大小**的 per-file tags 缓存 + 整体 map 缓存（键：仓库根 + 预算 + 排序种子哈希）。缓存放内存（gateway 进程内 LRU）还是落盘（`var/` 或用户缓存目录）要在技术设计里定；**无数据库时也必须可用**（CLI 直接跑）。
7. **注入位置与 prefix cache**：自家 chat 注入走 `chat_inject.go` 已有的背景块位置（动态上下文，不在静态 system 前缀里）；外部代理若将来做，要遵守 compress 已确立的原则——不破坏可缓存前缀、只在明确的边界加块。
8. **MCP 只读约定**：照 cmdb 先例——`silphium mcp repo` 只给只读工具，返回摘要信封（`truncated: true`、估算 token、文件数）；不提供任何写工具。
9. **命名**：命令与工具面统一用 `repo`（`silphium repo map`、`silphium mcp repo`、工具 `repo_map` / `repo_outline`），与仓库名 "repo-map" 区分开。
10. **观测**：记录每次生成 / 注入的仓库、文件数、符号数、token、耗时、是否截断；后续可以加"地图是否被用到"的弱信号（比如模型是否引用过地图里的文件名）。

## 七、风险与开放问题

1. **解析器依赖仍在 RC**：gotreesitter v1.0.0-rc 之前要不要进主依赖，需要 spike 后再定；备选是"Go 用 `go/ast`，其它语言等稳定"或先把 gotreesitter 放 `third_party/`（仓库已有 `third_party/heron` 的先例）。
2. **首版支持哪些语言**：silphium 自身是 Go + TypeScript/TSX（`web/`）；用户其它仓库的语言分布未知。建议 Go 必选，TS/JS、Python 次之，其余语言只出文件名。
3. **注入预算**：与记忆、文档注入共用多少 token（默认 1k 从谁的额度里出）需要实测对话质量与成本后再定。
4. **外部 agent 代理是否值得做**：需求最大但仓库识别最难。可选思路：只在请求里已出现明确目录线索且配置了"目录→项目"映射时才注入；或干脆不做自动注入，只提供 MCP 工具让外部 agent 主动调（C 方案已经覆盖）。
5. **大仓库 / monorepo**：文件数万级时抽标签耗时与内存；需要单仓库文件上限、按子目录限定、以及"地图被截断"的显式标记。
6. **地图质量没有评估集**：参照 `docs/plan.md` 对记忆层的做法（"没有基线不动代码"），先挑 3–5 个不同语言的仓库（含 silphium 自己），记录地图样例与 token 数，作为后续调排序 / 预算的基线。

## 八、结论

- **repo-map 在 silphium 里值得做，且第一版成本可控**：它是一个纯 Go 的离线生成包（抽符号 → 建图排序 → 预算内渲染成缩进树），不需要 embedding、不需要额外服务、不需要数据库；仓库的 CGO_ENABLED=0 单二进制约束可以用 gotreesitter（纯 Go 运行时，按语言分包）或 `go/ast` 满足。
- **首发落点**：CLI + 只读 MCP（`silphium mcp repo`）+ 自家 chat 按 `workspace.path` 注入；**不做**外部 coding agent 代理的自动注入，也**不动** KB 切块；CMDB 挂仓库留作后续联动。
- **下一步**（如果确认推进）：先做 `internal/repomap` 的 spike——在 silphium 自己（Go）和一个 TS/Python 仓库上跑通标签提取与地图渲染，量出 token 与耗时基线；再据此写产品设计与技术设计（`outputs/repo-map/01-product-design.md`、`02-technical-design.md`）。

## 参考入口

- Aider 仓库地图文档：https://aider.chat/docs/repomap.html ；源码：https://github.com/Aider-AI/aider/blob/main/aider/repomap.py （标签查询见 `aider/queries/tree-sitter-language-pack/`）
- repomix：https://github.com/yamadashy/repomix （`--compress` 用 Tree-sitter 抽取关键代码元素）
- Serena（基于 LSP 的符号级工具）：https://github.com/oraios/serena
- SCIP：https://github.com/sourcegraph/scip ；zoekt：https://github.com/sourcegraph/zoekt
- gotreesitter（纯 Go tree-sitter 运行时）：https://github.com/odvcencio/gotreesitter
- 仓库内对照：`internal/kbchunk/chunk.go`、`internal/kb/inject.go`、`internal/gateway/chat_inject.go`、`internal/compress/compress.go`、`internal/gateway/server.go`、`schema/0017_workspace.surql`、`schema/0031_cmdb.surql`、`scripts/build-release.sh`
