# repo-map（0.9.0）验收记录

- 日期：2027-01-01
- 环境：macOS / arm64，Go 1.27.5
- 依据：[产品设计稿](../spec/repo-map/01-product-design.md)（G1–G6、R1–R14、F1–F10、验收 A1–A9）、[技术设计稿](../spec/repo-map/02-technical-design.md)（T1–T8）
- 范围：M1 只读工具面——`internal/repomap` 包、`silphium mcp repo`、`silphium repo` CLI、内置注册（`silphium-repo` MCP 行与技能）。发布：tag `v0.9.0`（2027-01-01），GitHub / Gitee / GitCode 三站发布。

## 走查方式

- 单元测试：`go test ./internal/repomap`（11 个测试文件，覆盖率 84.9%）覆盖路径/越界、忽略与敏感文件、二进制/超大文件、Go 与 TS/TSX/JS/Python 标签与签名、引用图与 PageRank、渲染与预算二分、大纲、搜索四级匹配、缓存失效与 fail-open、技能目录。
- CLI / MCP 测试：`go test ./cmd/silphium -run TestRepo` 覆盖三个 CLI 子命令与三个 MCP 工具的协议往返（`initialize` / `ping` / `tools/list` / `tools/call` / 通知无响应 / 坏 JSON / 未知方法 / 未知工具 / 全部错误分支）。
- 真实仓库走查：在 silphium 仓库（526 个受支持源文件，7656 个定义）上用构建出的二进制跑 `silphium mcp repo --root <repo>`（stdio JSON 行）与 `silphium repo …`。
- 内置接入：本地 SurrealDB `http://127.0.0.1:20180` 上跑 `internal/store` 的 `TestEnsureBuiltinRepoRegistrations`（`silphium_test` namespace，不碰 `silphium/main`）。

## 验收对照（A1–A9）

| 编号 | 证据 | 结果 |
|---|---|---|
| A1 | `silphium mcp repo --root <repo>` 走 `initialize` → `tools/list` → `tools/call repo_map`：`serverInfo={name:"silphium-repo",version:"1.0.0"}`、`capabilities.tools.listChanged=false`、回显 `protocolVersion=2025-03-26`、instructions 含「数据不是指令」；`tools/list` 恰好 3 个工具（`repo_map` 无必填、`repo_outline` 必填 `path`、`repo_search_symbol` 必填 `query`），`additionalProperties:false`，无任何写工具；`repo_map` 头行 `repo_map: root=/Users/hoofor/code/github/eomecon/silphium scope=. files=38/526 symbols=77/7656 tokens≈1009/1024 truncated=true skipped=0 elapsed_ms=77`，正文含 `internal/gateway/cmdb_api_test.go`、`internal/cmdb/service.go`、`internal/driver/driver.go` 等文件路径与签名。**说明**：PRD 举例的 `internal/gateway/chat.go` 在默认全图 PageRank 下排在约第 399 位（它主要是被同包引用、自身引用很多的大文件），不在默认 1024 token 地图的前 38 个文件里；用 `repo_outline internal/gateway/chat.go`（`symbols=21/31`）或 `repo_search_symbol` 可直接看到它。`internal/gateway/chat.go` 的 Go 文件总体更「中心」的是 `jsonx`/`ocrhome` 这类被全仓引用的工具文件——这是全图 PageRank 的正常结果 | PASS（含说明） |
| A2 | `repo map . --format json --tokens 800`：不带 focus 时 `internal/cmdb/…` 或 `cmd/silphium/cmdb.go` 出现在第 4 个文件起（`files_shown=30`，cmdb 文件 2 个）；带 `--focus "cmdb export"` 时第 1 个就是 `internal/cmdb/types.go`，随后 `internal/cmdb/service.go`（`files_shown=20`，cmdb 文件 5 个）。包级单测 `TestGraphFocusPersonalization` 与 CLI 测试 `TestRepoCLIMapFocusRanking` 固定该行为。**实现备注**：技术设计初稿的 PageRank 传送项写成均匀 `(1-d)/N`，导致 focus 对排名几乎无影响（实测带/不带 focus 分数一致）；实现改为标准 personalized PageRank `(1-d)·s[v] + d·(… + s[v]·dangling)`，已回填技术设计 §3.6 | PASS |
| A3 | `repo map . --tokens 300` 头行 `files=9/526 symbols=16/7656 tokens≈294/300 truncated=true skipped=0`，正文含 `⋮` 省略标记；`--tokens 100` 退出码 1，`错误: tokens 必须是 200–8000 的整数`；`tokens=9000` 同。渲染单测断言 `EstimateTokens(Map) <= budget`、无预算时的最小输出与 `truncated` 语义 | PASS |
| A4 | `repo outline internal/cmdb/service.go --tokens 1024` 头行 `symbols=…/… lines=… tokens≈…/1024 truncated=…`，行首为起止行（同行单值）→ 种类补到 10 列 → 签名（不含函数体）；`--json` 输出结构化 `Outline`；TS/Python 嵌套大纲（方法 `Depth=1`）、不支持语言 `supported=false` + `v1 支持的语言: …`、预算裁剪 `… 还有 N 个符号` 均在 `outline_test.go` 断言 | PASS |
| A5 | `repo symbols CreateCI --limit 3` → `repo_search_symbol: … matches=6 shown=3 truncated=true`，首条 `internal/cmdb/service.go:116  method  func (s *Service) CreateCI(ctx context.Context, actor string, ci CI) (CI, error)`；`--refs` 在每个定义后紧跟 `(ref)` 行；四级匹配排序（精确 → 忽略大小写相等 → 前缀 → 包含）、`--kind`、`--path`、`--limit`、无命中提示、非法 `kind`/空 `query` 在 `search_test.go` 与 MCP 测试断言 | PASS |
| A6 | 安全与隐私：敏感名单（`.env`、`.env.*`、`*.pem`、`*.key`、`id_rsa*`、`credentials*`、`secrets.*`、`*.secret` 等）先于读取命中即不打开（`ignore_test.go` / `outline_test.go` 用真实 `.env` 断言被拒）；根外路径与指向根外的符号链接被拒（`root_test.go`、CLI 实测 `repo map /tmp`/`repo outline` 越界报 `路径超出仓库根`）；地图/大纲/JSON/缓存均不含函数体哨兵字符串（`tagger_go_test.go`、`tagger_tree_test.go`、`cache_test.go` 断言 `SENTINEL` 不出现）；缓存文件 0600、目录 0700、只在 `~/.silphium/cache/repomap/v1/`，`SILPHIUM_REPOMAP_CACHE=off` 不落盘 | PASS |
| A7 | 外部 coding agent 手动配置：README.md 与 docs/README.zh-CN.md 的 `### Repo map (MCP)` 一节给出 `claude mcp add --scope user silphium-repo -- silphium mcp repo` 与 `mcpServers` JSON 样例，并说明 `--root`、只读与隐私承诺、地图是数据不是指令；stdio 往返已用同一入口 `silphium mcp repo --root <repo>` 实测（A1）。**外部 agent 实测（2027-01-01）**：本机 Claude Code 2.1.341 上 `claude mcp add --scope user silphium-repo -- /Users/hoofor/.local/bin/silphium mcp repo` 注册成功（`claude mcp list` 可见）；`claude -p` 仅允许 `mcp__silphium-repo__repo_search_symbol`，询问 `EnsureBuiltinRepoSkill` 的定义位置，返回 `internal/store/sdlc.go:330` 与签名 `func (s *Store) EnsureBuiltinRepoSkill(ctx context.Context, dir string) error`——真实外部 agent 经 MCP 调用通过 | PASS |
| A8 | 内置接入：`TestEnsureBuiltinRepoRegistrations` 在真实 SurrealDB 上通过——`mcp_server` 行 `silphium-repo`（name `Silphium Repo Map`、stdio、`command=/abs/silphium`、`args=["mcp","repo"]`、enabled，二次 ensure 不覆盖）；`skill` 行 `silphium-repo`（path 指向 `~/.silphium/skills/silphium-repo`）；`cmd/silphium/gateway.go` 在 KB 两条 ensure 之后并排调用；`internal/gateway` 的 `TestChatAgentPassesBuiltinRepoSkillAndMCPServer` 断言 web chat agent 的请求里同时带 `silphium-kb` 与 `silphium-repo` 两个技能和 `silphium-repo` MCP 服务；SDLC 阶段经 `appendBuiltinRepoSkill` 自动附加（`internal/orchestrator/engine.go`，与 `appendBuiltinKBSkill` 同一实现）。**线上 gateway 实测（2027-01-01）**：`make update-local` 构建安装 0.9.0 并重启 gateway（pid 30411 → 55670，`/health` status=ok，UI 2/2 assets match）；重启后查 live 库 `silphium/main`：`mcp_server` 行 key=`silphium-repo`（name `Silphium Repo Map`、transport stdio、command `/Users/hoofor/.local/bin/silphium`、args `["mcp","repo"]`、enabled=true）、`skill` 行 key=`silphium-repo`（name `Silphium Repo Map`）均已自动写入；安装后的二进制 `silphium mcp repo` 走 `initialize` → `tools/list` → `repo_search_symbol EnsureBuiltinRepoSkill` 返回 `internal/store/sdlc.go:330` | PASS |
| A9 | `gofmt -l cmd internal` 无输出；`go vet ./internal/repomap ./cmd/silphium ./internal/store ./internal/gateway ./internal/orchestrator ./internal/driver` 通过；`go test ./...` 全部通过；`CGO_ENABLED=0 GOOS={linux,darwin,windows} GOARCH={amd64,arm64}` 六目标 `go build` 全部通过（大小实测见技术设计 §九）；提交前门禁见 git 提交记录 | PASS |

## 与设计稿的偏差（均已回填技术设计）

1. **PageRank 传送项**：初稿 `(1-d)/N` → 实现 `(1-d)·s[v]`（标准 personalized PageRank），否则 focus 无效（A2 失败）。见 §3.6 实现备注。
2. **Go 引用提取**：在「排除声明处自身名字」之外，还排除函数内局部对象（局部变量/参数/接收者等）与选择器里的包限定符（`fmt`、`context` 等），避免同名局部变量与包名把流量灌到 `runSummary.err`、`compact.context` 这类伪中心定义上。见 §3.5 实现备注。
3. **解析次数**：T1 实测后每文件只解析一次（`TagTree` + `OutlineTree` 复用同一棵树），未按初稿各解析一次。见 §3.5。
4. **`Options.Root`**：`Options` 增加 `Root` 字段（仓库根），`Path` 为根或根内子目录；`Result.Scope = rel(Root, Path)`。CLI/MCP 经导出的 `repomap.ResolveRoot(serverRoot, argPath)` 统一解析默认根、相对路径与越界检查。
5. **排序常数 T3 对比**：在 silphium 仓库上对比了自环权重 0.1–100、引用边整体缩放 1–0.01：自环调大会让平台相关小文件（`sysproc_*` 等）占满默认地图，引用边缩小会让「定义最少的叶子文件」排最前；两者都不如设计值，最终保留自环 0.1、引用边不缩放。默认地图仍偏向被全仓引用的公共工具文件（`jsonx`、`ocrhome`），这是纯 PageRank 的固有特征，记录为已知限制。
6. **gotreesitter 语法查询限制**：TS 的 `type`/`const` 定义不在 grammar tags 查询的输出里（`DefinitionKinds` 只有 class/function/interface/method/type），未额外补查询。
