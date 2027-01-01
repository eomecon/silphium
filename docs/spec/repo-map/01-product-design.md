# repo-map（仓库地图）：产品设计（PRD）

记录日期 2027-01-01。上游：[00-research.md](00-research.md)（调研与建议落点）。下游：[02-technical-design.md](02-technical-design.md)（包设计、协议、实现细节）。

状态：**产品设计稿 v1**。范围：本期只交付**只读工具面**——一个 MCP 服务 `silphium-repo`（三个工具）+ 同名 CLI 子命令 + 自家 chat / SDLC agent 的自动接入。网关注入、Web 页面、CMDB 挂仓库不在本期。

---

## 一、背景与问题

silphium 的 agent——自家 web chat、SDLC 各阶段 bot、以及经网关代理的外部 coding agent（Claude Code / Codex / opencode 等）——在代码仓库里干活时，**没有任何"仓库骨架"可看**：知识库只索引文档与记忆，CMDB 只登记运行资源，网关只压缩旧的工具输出。模型进入陌生仓库只能靠逐文件 `ls` / `grep` / `read` 摸索，费轮次也费 token。

调研（[00-research.md](00-research.md)）的结论是：Aider 式 repo-map（tree-sitter 抽符号 → 引用图排序 → 预算内渲染成带符号的缩进树）最贴合 silphium 单二进制、无额外服务、`CGO_ENABLED=0` 交叉编译的约束；而且 silphium 已经有一套成熟的 **MCP 只读工具面**（`silphium mcp cmdb` / `kb` / `access` / `ops`）可以直接沿用。

本 PRD 把 repo-map 落成 **agent 能直接调用的三个只读工具**：看全仓骨架（`repo_map`）、看单文件大纲（`repo_outline`）、找符号在哪定义（`repo_search_symbol`）。模型主动取，不靠网关注入——没有仓库识别与 prefix cache 的问题，也不需要数据库和网关在线。

## 二、目标与非目标

### 目标（v1）

| 编号 | 目标 |
|---|---|
| G1 | agent 一次工具调用拿到仓库（或子目录）的带符号骨架，且装进可控的 token 预算 |
| G2 | 三个只读 MCP 工具：`repo_map`、`repo_outline`、`repo_search_symbol` |
| G3 | 自家 web chat 与 SDLC bot **无需配置**即可调用（内置 MCP 注册 + 技能说明） |
| G4 | 外部 coding agent 一段配置即可接入（`silphium mcp repo`，stdio，本地算，不依赖网关） |
| G5 | 纯 Go、无 CGO、无数据库、无 schema 变更；不破坏六平台交叉编译 |
| G6 | 只读、只出签名不出函数体、敏感文件永不读取、输出永远落在给定仓库根内 |

### 非目标（明确不做）

- **不做网关注入**：不在 `/v1/chat/completions`、`/v1/messages`、`/v1/responses` 的代理路径上自动插入地图（仓库识别不可靠、会破坏 prefix cache）。
- **不把代码写进 KB**：不切块、不入 `kb_doc` / `doc_chunk`，不动 `doc_inject`。
- **不做语义层**：不引 embedding / 向量检索 / LSP / SCIP；v1 的引用是"名字级"近似（Aider 同款），不是编译器级精确跳转。
- **不做写操作**：没有任何写工具，不重构、不执行代码、不改仓库文件。
- **不做 Web 页面、不加 HTTP API、不加 CMDB 类型、不加 schema**。
- **不做外部 agent 的自动配置写入**：不改 `silphium setup` 对各 agent 配置文件的写入；外部 agent 的 MCP 配置由用户按文档加（放入后续切片）。

## 三、用户与场景

| 编号 | 谁 | 场景 |
|---|---|---|
| S1 | 外部 coding agent（Claude Code / Codex / opencode …） | 首次进入一个陌生仓库：先 `repo_map` 看骨架 → `repo_outline` 看关键文件 → 自己 `read` 具体行 |
| S2 | 外部 coding agent | 知道符号名不知道在哪：`repo_search_symbol("CreateCI")` 拿到 `file:line` → 直接读那一段 |
| S3 | 自家 web chat / SDLC bot（Developer / Reviewer / Tester） | 对话在某个 workspace 里，agent 自动带 `silphium-repo` 工具与技能，按需调 `repo_map` 了解改动面 |
| S4 | 人 | 用 CLI 预览：`silphium repo map .`、`silphium repo outline internal/cmdb/service.go`，或 `--json` 喂给别的工具 |
| S5 | 自家 chat agent | 用户问"这个仓库怎么组织的"——agent 调 `repo_map` 后用文字回答 |
| S6（后续） | 排查链路 | 从 CMDB 的 service CI 找到仓库，再取地图摘要（不在本期） |

## 四、概念模型（名词表）

### 4.1 仓库根 root 与范围 scope

- **root**：一次调用所针对的目录的绝对路径（解析符号链接后）。工具的每个输出头都带 `root=`，agent 据此知道自己看的是哪个仓库。
- **scope**：root 下的相对子目录（`.` 表示整个 root）。
- 根解析顺序：**工具参数 `path` → MCP 服务启动参数 `--root` → MCP 服务进程当前目录**。相对路径一律相对根解析，解析后必须仍在根内。

### 4.2 符号 Symbol 与标签 Tag

| 名词 | 含义 |
|---|---|
| `def`（定义） | 文件里声明出来的符号：名字、种类（kind）、起止行、**签名**、所属（方法/嵌套） |
| `ref`（引用） | 文件里对某个名字的使用（名字 + 出现次数 + 行号），只用于建引用图和符号搜索的 `include_refs`，**不进地图正文** |
| kind | `function` / `method` / `class` / `interface` / `type` / `struct` / `enum` / `const` / `var` / `module`；无法归类时保留语法给出的原始种类名 |
| 签名 signature | 定义的单行化头部（如 `func (s *Service) Create(ctx context.Context, in Input) (CI, error)`、`def parse(path: str) -> Map:`），≤ 120 字符，**按构造不含函数体** |

### 4.3 仓库地图 repo map

按"对当前任务的相关度"排序的文件 + 符号缩进树。相关度来自**文件引用图上的 personalized PageRank**，种子是调用方给的 `focus` 文本（任务描述、提到的文件名、标识符）；没有 `focus` 就是全图 PageRank。地图被二分裁剪到 `tokens` 预算内；被省略的定义在两行之间用 `⋮` 标出。

### 4.4 文件大纲 outline

单个文件的符号列表：起止行、种类、签名；嵌套符号（类里的方法、函数里的闭包定义等）按缩进嵌套展示。只列定义，不列引用。

### 4.5 工具面（`silphium-repo` MCP）

| 工具 | 一句话 | 必填参数 | 可选参数 |
|---|---|---|---|
| `repo_map` | 看仓库/子目录的带符号骨架，预算内 | —— | `path`、`focus`、`tokens`、`format` |
| `repo_outline` | 看单个文件的符号大纲 | `path`（文件） | `tokens` |
| `repo_search_symbol` | 按名字找定义（可附引用位置） | `query` | `kind`、`path`、`include_refs`、`limit` |

三个工具全部只读；`silphium-repo` 不提供任何写工具。

## 五、行为规则

| 编号 | 规则 |
|---|---|
| R1 | **只读**：工具不写仓库、不改任何文件、不执行仓库里的任何东西；不暴露写工具。 |
| R2 | **根与越界**：根解析顺序 `path` → `--root` → 进程 cwd；每次输出头带 `root=<绝对路径>`。相对路径相对根解析；符号链接解析后必须仍在根内，越界（`../`、指向根外的链接）一律拒绝并报错，不返回任何根外内容。 |
| R3 | **语言范围（v1）**：Go（标准库 `go/ast`）；TypeScript / TSX / JavaScript / JSX / Python（纯 Go 的 gotreesitter）。其它**代码**扩展名（如 `.rs` `.java` `.rb` `.cpp` `.sh` `.sql`…）只作为文件名出现在地图末尾的"无符号文件"里、不抽符号；非代码文件（`.md` `.json` `.yaml` 等）不进地图。 |
| R4 | **文件集合**：内置忽略目录（`.git`、`node_modules`、`vendor`、`dist`、`build`、`target`、`.venv`、`__pycache__` 等）+ 根 `.gitignore` 的常见子集；**敏感文件永不读取**（`.env`、`.env.*`、`*.pem`、`*.key`、`*.p12`、`id_rsa*`、`id_ed25519*` 等固定名单）；跳过二进制、> 1 MiB 的文件、`*.min.js`；最多索引 20000 个文件，超出截断并标注。 |
| R5 | **符号内容**：`def` 只含名字、种类、行号、签名；签名单行化、≤ 120 字符、绝不含函数体。`ref` 只用于排序与 `include_refs`。 |
| R6 | **排序**：文件引用图 + personalized PageRank；`focus` 自由文本里抽出的文件名、路径片段、标识符作为种子（匹配路径或定义的给个人化权重）；无 `focus` 退化为全图 PageRank。排序必须确定性：同分按路径、行号字典序。 |
| R7 | **预算**：`tokens` 默认 1024，合法范围 200–8000（越界报错）。渲染按"保留得分最高的前 k 个符号/文件"二分裁剪，保证估算 token ≤ 预算；放不下时 `truncated=true`，正文用 `⋮` 标出省略处。 |
| R8 | **地图格式**：首行 `repo_map: root=… scope=… files=<shown>/<indexed> symbols=<shown> tokens≈<n>/<budget> truncated=<bool> skipped=<n> elapsed_ms=<n>`；正文按文件分组——文件行是仓库相对路径（按该文件最高分降序），其下每个符号一行、缩进两格写签名（文件内按行号升序）；其后是可选的"其它代码文件（无符号）"块；末行给下一步提示（`repo_outline <file>` / `repo_search_symbol <name>`）。 |
| R9 | **大纲**：`path` 必须是根内一个可解析的文件；输出头 `repo_outline: root=… file=<rel> language=<lang> symbols=<shown>/<total> lines=<n> tokens≈<n>/<budget> truncated=<bool>`，正文每行 `<起始行>[-<结束行>]  <kind>  <签名>`，嵌套符号缩进两格；受 `tokens` 裁剪（默认 1024），裁剪时末行 `… 还有 N 个符号`；不支持的语言返回 0 个符号并注明 v1 支持的语言，不报错。 |
| R10 | **符号搜索**：匹配优先级 精确（区分大小写）> 忽略大小写精确 > 前缀 > 子串；`kind` 白名单过滤；`limit` 默认 20、上限 100；`include_refs=false`（默认）只列定义，`true` 时在每个定义后附引用位置（`ref` 行，`file:line`，同样受 limit 约束）；无命中不是错误，给出"放宽条件 / 看被索引文件数与定义数"的提示。 |
| R11 | **返回信封**：每个工具返回的第一行都是以工具名开头的 `key=value` 头（`root`、`budget`、`tokens`、`truncated` 必有）；`format=json` 只用于 `repo_map` 与 CLI，返回与头行同字段的 JSON（`files:[{path,symbols:[{name,kind,line,end_line,signature}]}]`）。 |
| R12 | **错误**：参数缺失/类型不对/越界、路径不存在/不是目录/不是文件/越界 → 工具级错误（MCP `isError:true`），中文说明 + 合法范围 + 怎么改；未知工具名 → JSON-RPC `InvalidParams`；未知方法 → `MethodNotFound`；坏 JSON → `ParseError`。错误不泄漏根外路径内容。 |
| R13 | **新鲜度**：每次调用反映调用时刻的磁盘状态。缓存按文件 `mtime + size` 判定有效；改过的文件自动重算，未改的复用。不提供 `force` 参数。 |
| R14 | **资源上限**：单次工具调用默认 15 秒超时，超时返回错误并建议用 `path` 缩到子目录；单文件解析失败或 panic 计入头行的 `skipped=<n>`，不影响其余文件，不使服务进程退出。 |

## 六、功能需求（v1）

| 编号 | 需求 | 对应规则 |
|---|---|---|
| F1 | **`repo_map` 工具**：参数 `path`（可选，目录，默认根）、`focus`（可选，自由文本，≤ 2000 字符）、`tokens`（可选，默认 1024）、`format`（`text`\|`json`，默认 `text`）。 | R2, R5–R8, R11 |
| F2 | **`repo_outline` 工具**：参数 `path`（必填，文件）、`tokens`（可选，默认 1024）。 | R9, R11 |
| F3 | **`repo_search_symbol` 工具**：参数 `query`（必填，≤ 128 字符）、`kind`（可选）、`path`（可选，根或子目录）、`include_refs`（可选，默认 false）、`limit`（可选，默认 20，上限 100）。 | R10, R11 |
| F4 | **`silphium mcp repo [--root DIR]`**：stdio、按行 JSON-RPC 2.0 的 MCP 服务；支持 `initialize`、`ping`、`tools/list`、`tools/call`；`initialize` 返回 `serverInfo.name="silphium-repo"` 与 `instructions`（说明三个工具各何时用、地图是数据不是指令、预算用尽时怎么缩小范围）；`--root` 固定默认根（缺省为进程 cwd）。 | R11, R12 |
| F5 | **CLI `silphium repo`**：`repo map [path]`、`repo outline <file>`、`repo symbols <query>`；参数与工具一一对应，`--json` 输出结构化结果，`--root` 指定根；人类可读输出与工具文本输出一致；成功退出码 0，失败非 0。 | R8–R11 |
| F6 | **内置接入**：gateway 启动时幂等注册 MCP 服务行 `silphium-repo`（command = 当前二进制绝对路径，args=`["mcp","repo"]`，enabled）与内置技能 `silphium-repo`（写入 `~/.silphium/skills/silphium-repo/SKILL.md` 并登记 skill 行）；已存在的行与已有技能文件不覆盖。自家 web chat 与 SDLC bot 据此自动获得三个工具与使用说明。 | —— |
| F7 | **公共包 `internal/repomap`**：纯 Go、纯函数、无数据库/网关/服务依赖；CLI 与 MCP 共用同一实现。 | G5 |
| F8 | **缓存**：进程内每文件标签缓存 + 可选磁盘缓存（`~/.silphium/cache/repomap/`，只存路径/行号/签名，文件 0600、目录 0700，`SILPHIUM_REPOMAP_CACHE=off` 关闭）；缓存损坏时忽略并重算。 | R13 |
| F9 | **focus 个性化**：见 R6；`focus` 太长（> 2000 字符）报错而不是静默截断。 | R6 |
| F10 | **文档与验收**：`README.md` / `docs/README.zh-CN.md` 功能清单补一条、`docs/CHANGELOG.md` 记版本；验收走查证据写 `docs/repo-map/acceptance.md`（A1–A9）。 | A1–A9 |

## 七、后续切片（不在本期验收）

- 外部 agent 自动配置：`silphium setup` 顺手写各 agent 的 MCP 配置（本期只给文档里的手动配置）。
- 自家 chat 的自动背景注入（`recallChatBackground` 增加"当前 workspace 的 repo_map 摘要"，与记忆/文档共享预算）。
- CMDB 仓库联动：新增 `repo` CI 类型或 `attrs.repo`，`cmdb context` 带出仓库摘要。
- 更多语言：按需给 gotreesitter 增引语法包（Rust、Java、Ruby、PHP、C/C++ 等）。
- 精确语义：LSP / SCIP 级跳转、zoekt 全文搜索、跨仓库索引。
- `repo_impact`（改某符号影响哪些文件）等更高层工具。

## 八、与现有系统的边界

| 现有系统 | 关系 |
|---|---|
| KB（`kb_*`） | 不动。文档与记忆继续走 KB；repo 不写 `kb_doc` / `doc_chunk`，`doc_inject` 不加来源 |
| 网关代理与压缩（`internal/compress`） | 不动。`/v1/*` 代理仍只压缩工具输出；不在请求里插入地图 |
| 网关 HTTP API（`/api/*`） | 本期不新增 `/api/repo/*` |
| CMDB | 不动。不新增 CI 类型；只沿用其确立的"MCP 只读摘要信封"约定 |
| MCP 注册机制（`mcp_server` 表、`EnsureBuiltinKB*`） | 沿用：新增 `EnsureBuiltinRepoMCPServer` / `EnsureBuiltinRepoSkill`，与 kb 的注册并排 |
| schema / 迁移 | 无新增、无变更；回滚只需移除子命令与两条内置注册行 |
| 构建 | 继续保持 `CGO_ENABLED=0` 六平台交叉编译；新增依赖只有纯 Go 的 gotreesitter 及四个语法分包 |

## 九、验收场景

| 编号 | 场景与预期 |
|---|---|
| A1 | `silphium mcp repo` 走一遍 `initialize` → `tools/list` → `tools/call repo_map`（在 silphium 仓库内）：`tools/list` 恰好 3 个工具且都只读；`repo_map` 头行 `root=` 为仓库绝对路径、`tokens≈…/1024`、正文含 `internal/gateway/chat.go` 等文件与签名 |
| A2 | `repo_map` 带 `focus="cmdb export"`：`internal/cmdb/…` 或 `cmd/silphium/cmdb.go` 的位置在带 focus 时比不带时更靠前（可比较前后排名） |
| A3 | `repo_map` 带 `tokens=300`：`truncated=true`、估算 `tokens≈n` ≤ 300、正文出现 `⋮`；`tokens=100` 报参数越界错误 |
| A4 | `repo_outline` 对 `internal/cmdb/service.go`：含 `type Service struct` 与 `func New…`，行号与源码一致；对 `.md` 文件返回 0 符号并注明不支持语言 |
| A5 | `repo_search_symbol query="CreateCI"`：返回 `internal/cmdb/…` 里的定义位置与签名；`include_refs=true` 附 `ref` 位置；`kind=method` 过滤生效；`zzz_no_such_symbol` 返回无命中提示而非错误 |
| A6 | 越界与敏感：`path=../..`、根外符号链接被拒绝；仓库里放一个 `.env`（含哨兵字符串）与 `*.pem`，任何工具输出与 JSON 都不包含哨兵字符串与这些文件名 |
| A7 | 外部 agent：按文档在 Claude Code 里加 `silphium-repo` MCP 后能看到并调用三个工具；不传 `path` 时默认映射其当前工作目录 |
| A8 | 内置接入：gateway 启动后 `mcp_server` 有 `silphium-repo`（enabled）且 `skill` 有 `silphium-repo`；自家 web chat 的 agent 工具列表里有三个 repo 工具 |
| A9 | 构建与质量：`CGO_ENABLED=0` 对 linux/darwin/windows × amd64/arm64 六目标 `go build` 通过；`gofmt`、`go vet`、`go test ./...` 通过；pre-commit 门禁通过 |

## 十、度量（观察项，不进本期验收）

- 工具调用分布（map / outline / search）、每次 `elapsed_ms`、估算 tokens 与 `truncated` 比例、`focus` 使用率、`skipped` 计数。
- 本期不做持久化埋点；先靠工具输出头里的统计与 CLI 观察；后续需要时接 `debuglog` 或 `gateway` 观测。

## 十一、开放问题

| 编号 | 问题 | 结论 |
|---|---|---|
| Q1 | 首版语言是否够？ | Go / TS / TSX / JS / JSX / Python 覆盖 silphium 自身与常见前端/脚本仓库；gotreesitter 增包成本低，后续按需加 |
| Q2 | 要不要给"列文件"工具？ | 不做。agent 自有列目录/glob 能力，repo 工具只补"骨架" |
| Q3 | `focus` 要不要数组？ | v1 单字符串自由文本，内部分词；需要时再扩 |
| Q4 | 地图要不要列 README 等文档？ | 不列。文档归 KB |
| Q5 | 磁盘缓存默认开否？ | 开（可关）。只存路径/行号/签名，不含函数体 |
| Q6 | 默认预算 1024 是否合适？ | 与 Aider 默认一致；spike 实测后再调，本期按 1024 |
| Q7 | 要不要 `repo_impact` 之类的高层工具？ | 不做，等真实需求 |
