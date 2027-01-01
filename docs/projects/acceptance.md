# 「项目」页（0.10.0）验收记录

- 日期：2027-01-01
- 环境：macOS / arm64，Go 1.27.5，gateway `http://127.0.0.1:20188`（live 库 `silphium/main`）
- 依据：[产品设计稿](../spec/projects/01-product-design.md)（G1–G6、R1–R12、F1–F8、验收 A1–A9）、[技术设计稿](../spec/projects/02-technical-design.md)（T1–T7）
- 范围：`internal/repomap.Summarize`、`internal/projects`、`internal/store` 四个只读查询、`[repo]` 配置、gateway 四个只读 GET 接口、web `/ui/projects`。版本：0.10.0 只记 `docs/CHANGELOG.md`（按发布节奏积累，不打 tag、不发布）。

## 走查方式

- 单元测试：`go test ./internal/repomap ./internal/projects ./internal/gateway ./internal/service ./cmd/silphium` 全部通过（`summary_test.go`、`projects/{merge,scan,calls}_test.go`、`projects_api_test.go`、`config_test.go`）。`gofmt -l cmd internal` 无输出；`go vet` 通过；`golangci-lint run` 对改动包 0 issues。
- 集成测试：`SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/store -run TestProjectsReadQueries` 通过（在 `silphium_test` namespace 造数并自清理，不碰 `silphium/main`）。
- 浏览器走查：Playwright 打开 `http://127.0.0.1:20188/ui/projects`（页面标题「项目 · Silphium Gateway」），选中 `silphium` 项目，展开摘要、查看地图、搜索 `OutlineFile`，并截图核对布局。
- 线上 gateway 实测：`make update-local` 构建安装并重启 gateway（pid 60896 → 72047，`/health` status=ok，UI 2/2 assets match）。为验证扫描来源，**临时**在 `~/.silphium/config.toml` 末尾追加 `[repo] scan_roots = ["~/code/github/eomecon"] / scan_depth = 2`，重启 gateway 跑完 A2 / A4 / A5 后已原样恢复配置（现文件无 `[repo]` 节）并再次重启。

## 验收对照（A1–A9）

| 编号 | 证据 | 结果 |
|---|---|---|
| A1 | 同一目录多来源合并去重由单测 `TestMergeDedupesByCanonicalPathAndKeepsSourceOrder` 固定：同目录经符号链接别名 + KB 项目记录 + 工作区 + 会话 + 扫描五条 `Entry` 合并为一行，`sources=["project","workspace","session","scan"]`，名称取 KB 项目名（项目记录 > 工作区 > 目录名）。gateway 列表测试 `TestRepoProjectsListShape` 断言 alpha 行来源 `project,session,work_item`、名称 `Alpha KB`。**说明**：live 库当前没有任何 KB 项目 / 工作区 / 会话绑定 / 工作项记录，无法在线上叠加多来源实测，多来源合并仅由上述单测与集成测试覆盖 | PASS（单测） |
| A2 | 临时配置 `[repo] scan_roots=["~/code/github/eomecon"], scan_depth=2` 后 `GET /api/repo/projects` 返回恰好 11 个项目：`dsh-skills, heron, kingfisher, mink, myclium, rhizome, silphium, website, xgo-dev, xylem, xylem-gateway`，全部 `sources=["scan"]`、`exists=true`、`is_git=true`；隐藏目录、`node_modules`、`vendor` 与符号链接不出现由 `scan_test.go`（`TestScanFindsGitWorktreesWithinDepth` 等）固定 | PASS |
| A3 | 恢复配置后（库中无项目、`scan_roots=[]`）实测 `GET /api/repo/projects` 返回 200：`projects=[]`、`scan_roots=[]`、`builtin={mcp_registered:true,skill_registered:true}`；浏览器打开 `/ui/projects` 显示空态文案（三种添加方式 + `[repo] scan_roots` 示例）与「从左侧选择一个项目」，无报错；页头 chip 显示「内置接入：已注册」 | PASS |
| A4 | live 摘要 `GET /api/repo/projects/summary?path=…/silphium`：`files=537`、`symbols=7776`、`skipped=0`、`truncated=false`、`languages` 文件数之和 `537 = files`（go 502 / tsx 20 / typescript 11 / python 3 / javascript 1）；`~/.local/bin/silphium repo map . --format json --tokens 1024` 的 `files_indexed=537`，两者一致；gateway `map` 接口同样 `files_indexed=537`。浏览器详情页展示同样的 537 / 7776 数字 | PASS |
| A5 | gateway `map?path=…/silphium`（默认 tokens=1024）：`budget=1024 tokens=1010 truncated=true files_shown=39 symbols_shown=76`，文本与 `silphium repo map . --format json --tokens 1024` 的 `map` 逐行一致（仅 `elapsed_ms=` 数值不同，已剔除后 `diff` 为空）；`search?q=EnsureBuiltinRepoSkill` → `internal/store/sdlc.go:330  method  func (s *Store) EnsureBuiltinRepoSkill(ctx context.Context, dir string) error`；浏览器里以 1024 tokens 查看地图（`tokens 1010 / 预算 1024 · 文件 39 / 537 · 符号 76 · truncated`）并搜到 `internal/repomap/outline.go:14 function func OutlineFile(…)`；`tokens=300&focus=gateway` 实时返回 `budget=300 tokens=285 truncated=true` | PASS |
| A6 | 归属纯函数由 `TestAttributeCalls` 固定：绑定到项目的会话调用计入该项目（按工具分、取最大时间），未绑定 / 目录不在列表的会话计入「未归属」，非法 JSON 行忽略；store 查询由集成测试 `TestProjectsReadQueries` 在真实 SurrealDB 上验证 `DebugCallToolRows` 只回含 `silphium-repo` 的行且遵守 `since` 截止；gateway `TestRepoProjectsListShape` 验证列表 JSON 的 `calls` 与 `unattributed_calls`。**说明**：未在线上发起一次真实 web chat 模型调用做端到端实测（live `debug_call` 当前没有 silphium-repo 调用行） | PASS（单测 + 集成） |
| A7 | live `GET /api/repo/projects/summary?path=%2Fetc`（`/etc` 不在列表）→ `404 {"error":"项目不在列表中：/etc"}`，未返回摘要；`TestRepoProjectsWhitelistAndErrors` 用可计数假函数断言被拒路径（含真实存在但不在列表的目录）summary/map/search 的 repomap 函数调用次数为 0；列表中但目录不存在 → `409 {"error":"项目目录不存在：…"}` | PASS |
| A8 | 只有四个 `GET` 路由（`TestRepoProjectsMethodNotAllowed` 与 live `POST /api/repo/projects` → `405 {"error":"method not allowed"}`），无写接口、无 schema 变更；`repomap.Summarize` 复用 `collectFiles` / `loadTags`，不读函数体；`TestSummarySensitiveFileNotRead` 与 `TestSummaryCountsLanguagesAndSkips` 断言 `.env`、`credentials.json`、`.gitignore`/`node_modules` 不计入、不出现哨兵；live 响应只含路径、语言、文件/定义计数与地图文本（与 CLI 同一输出口径，不含函数体与凭据） | PASS |
| A9 | live 页头 chip 显示「内置接入：已注册」（title 提示 MCP 与技能均已注册）；概览里的复制按钮命令为 `claude mcp add --scope user silphium-repo -- silphium mcp repo --root /Users/hoofor/code/github/eomecon/silphium`（浏览器快照核对，包含当前项目路径）；`builtin` 两条任一缺失时 chip 显示「未注册」由 `TestRepoProjectsListBuiltinMissingAndStoreError` 覆盖 | PASS |

## 与设计稿的偏差（均已回填技术设计）

1. **`repomap.Summarize`**：函数名定为 `Summarize`，返回类型仍叫 `Summary`（Go 不允许同包内类型与函数同名）。
2. **`projects.CanonicalPath`**：路径规范化导出，供 gateway 白名单匹配复用同一规则。
3. **非 GET → 405**：四个路由另注册无方法路径模式显式返回 405（只注册 `GET` 模式时，其他方法会落到 `/` 兜底返回 404）。
4. **搜索种类**：只提供 repomap `validSearchKind` 的十种值（function / method / type / class / interface / struct / enum / const / var / module），没有 `other`（接口会 400）。
5. **`RepoConfig.Normalized()`**：`scan_roots` 去空白、`scan_depth` 收敛（0→2、1..4）集中在该方法，`DefaultConfig()` 写 `scan_depth = 2`；`scan_roots` 默认空（Q1 保持开放，未自动写入用户配置）。
