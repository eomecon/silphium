# 「项目」页（Projects）：技术设计

记录日期 2027-01-01。上游：[01-product-design.md](01-product-design.md)（G1–G6、R1–R12、F1–F8、验收 A1–A9）、[00-research.md](00-research.md)。

状态：**技术设计稿 v1**。目标版本记为 `0.10.0`（按发布节奏只记 CHANGELOG，不打 tag、不发布）。无 schema 变更、无新表、无迁移。

---

## 一、范围

新增：

1. `internal/repomap` 的只统计能力 `Summary`；
2. 新包 `internal/projects`：来源合并去重、本机扫描、调用归属（纯函数，无 DB / 无 HTTP）；
3. `internal/store` 四个只读查询（工作区、会话绑定、工作项工作区、repo 工具调用行）；
4. gateway 四个只读 GET 接口 + `[repo]` 配置节；
5. web UI「项目」页（`/projects`，侧栏入口）与 API client。

不改：数据库 schema、MCP 工具、CLI（可选：本期不加 CLI）、repo-map 的索引与排序算法。

## 二、架构与依赖约束

```
web ProjectsPage ──HTTP──▶ gateway/projects_api.go
                              │
                              ├─▶ store/projects.go (project, workspace, session, work_item, debug_call, mcp_server, skill)  只读
                              ├─▶ projects.Merge / projects.Scan / projects.AttributeCalls   (纯函数)
                              └─▶ repomap.Summary / repomap.Build / repomap.Search           (纯 Go，本地只读)
```

- `internal/projects` 不 import `internal/store`、`internal/gateway`、`internal/kb`、`internal/access`、`internal/ops`；输入输出都是本包定义的小结构体，可单独单测。
- `internal/gateway` 新增 import `internal/projects` 与 `internal/repomap`（两者都是纯 Go 包，无 CGO、无网络）。gateway 已经在 import `internal/cmdb` / `internal/kb`，不新增循环依赖。
- 不新增第三方依赖；不修改 `internal/repomap` 的只读 / 敏感文件 / 不出函数体约束（`Summary` 直接复用 `collectFiles` + `loadTags`）。
- `web` 侧沿用 TanStack Router + 现有 fetch client 风格（参照 `web/src/api/cmdb.ts`、`web/src/pages/CMDBPage.tsx`），不新增 npm 依赖。

## 三、`internal/repomap` 增量：`Summary`

新文件 `internal/repomap/summary.go`：

```go
// LangCount is one language's share of a repository summary.
type LangCount struct {
    Lang    string `json:"lang"`    // go / typescript / tsx / javascript / jsx / python
    Files   int    `json:"files"`
    Symbols int    `json:"symbols"`
}

// Summary is a count-only index of a repository root: no ranking, no rendering.
type Summary struct {
    Root      string      `json:"root"`
    Files     int         `json:"files"`      // collected supported source files
    Symbols   int         `json:"symbols"`    // definition tags across Files
    Languages []LangCount `json:"languages"`  // by files desc, then lang asc
    Skipped   int         `json:"skipped"`    // unreadable / unparsable files
    Truncated bool        `json:"truncated"`  // hit MaxFiles
    ElapsedMS int64       `json:"elapsed_ms"`
}

// Summary indexes root and returns counts only. Same root rules, ignore rules,
// sensitive-file rules and timeout as Build.
func Summary(ctx context.Context, root string) (Summary, error)
```

实现要点：

- 根解析复用 `ResolveRoot(root, "")`（与 `Build` 同一套：要求目录、解析符号链接、越界拒绝）；超时用 `withTimeout(ctx)`（默认 15s）。
- 文件集合复用 `collectFiles(root, root)`（忽略目录、`.gitignore` 子集、敏感文件、二进制、1 MiB 上限、`MaxFiles=20000` 都在这里）；`Files = len(files)`，`Truncated = walk.truncated`（按 `walkResult` 现有字段）。
- 逐文件 `loadTags(sf)`（命中 `~/.silphium/cache/repomap/v1` 的 mtime+size 缓存）；解析失败 `Skipped++` 并继续；`Symbols` 累加定义标签数（不数引用）；语言由 `displayLangForExt` 归一，`Symbols` 按语言累加。
- 不建图、不算 PageRank、不渲染、不读函数体——与 `Build` 的解析阶段对齐；`Symbols` 是**全量定义数**（`Build.Result.SymbolsShown` 是预算裁剪后的数，两者口径不同，接口字段名用 `symbols` 并在 UI 标「定义」）。
- 上下文取消 / 超时返回 `ErrTimeout`（已有）。

测试：`summary_test.go` 用现有 `testdata/`：文件数与 `Build().FilesIndexed` 一致；语言分布合计 = `Files`；`Symbols ≥ SymbolsShown`；敏感文件 / 忽略目录不计；超时 ctx 返回 `ErrTimeout`；非目录返回 `ErrNotDir`。

> 实现备注（T1）：函数定名为 `Summarize`（返回类型已叫 `Summary`，Go 不允许类型与函数同名）；`loadTags(sf)` 沿用现有缓存签名；截断取 `walkResult.fileLimitHit`；语言用 `sourceFile.lang` 归一（jsx 归 `javascript`）。`summary_test.go` 改用自造临时仓库覆盖语言排序、解析失败计入 `skipped`、截断、错误与敏感文件不泄漏。

## 四、`internal/projects` 包

文件：`types.go`、`merge.go`、`scan.go`、`calls.go` + `_test.go`。全部纯函数。

### 4.1 类型

```go
type SourceKind string

const (
    SourceProject  SourceKind = "project"   // KB project 表
    SourceWorkspace SourceKind = "workspace" // workspace 表
    SourceSession  SourceKind = "session"   // session.path
    SourceWorkItem SourceKind = "work_item" // work_item.workspace
    SourceScan     SourceKind = "scan"      // 本机扫描
)

var sourceOrder = []SourceKind{SourceProject, SourceWorkspace, SourceSession, SourceWorkItem, SourceScan}

// Entry is one raw (name, path, source) observation before merging.
type Entry struct {
    Name   string
    Path   string
    Source SourceKind
}

// Project is one deduplicated project row.
type Project struct {
    Name    string   `json:"name"`
    Path    string   `json:"path"`     // canonical: EvalSymlinks(abs) if resolvable, else Clean(abs)
    Sources []string `json:"sources"`  // in sourceOrder, deduped
    Exists  bool     `json:"exists"`   // Path is an existing directory
    IsGit   bool     `json:"is_git"`   // Path (or .git entry inside) looks like a git worktree
}
```

### 4.2 `Merge(entries []Entry) []Project`

1. 每个 Entry：`abs = Clean(expandHome(Path))`（空路径丢弃）；`canon = EvalSymlinks(abs)`，失败时 `canon = abs`。
2. 按 `canon` 分组；每组：
   - `Path = canon`；
   - `Sources` 取组内出现过的来源，按 `sourceOrder` 排序；
   - `Name` 取优先级最高的非空名：`project` > `workspace` > 目录 `base(canon)`（`session` / `work_item` / `scan` 不提供名字）；
   - `Exists` / `IsGit` 用 `os.Stat(canon)` 与 `hasGit(canon)` 现算（`hasGit`: `os.Lstat(canon/.git)` 存在，文件或目录都算）。
3. 排序：`strings.ToLower(Name)` 升序，平局按 `Path` 升序（稳定）。

### 4.3 `Scan(roots []string, depth int) []Entry`

- `expandHome`：`~` 或 `~/...` → `os.UserHomeDir()`；其余原样 `Clean`。
- 规范化 `depth`：未给（0）→ 2；上限 4。
- 对每个根：`os.Stat` 必须是目录，否则跳过（不报错）。递归 `walk(dir, level)`：
  1. `hasGit(dir)` → 产出一个 `Entry{Name: base(dir), Path: dir, Source: SourceScan}`，**不再下探**；
  2. `level >= depth` → 返回；
  3. `os.ReadDir(dir)`：跳过非目录、`entry.Type()&os.ModeSymlink != 0`、名字以 `.` 开头、`node_modules`、`vendor`；子目录递归 `level+1`。
- 总产出上限 500 个；整个扫描带 2 秒预算（每到一层 `time.Now()` 超时即停）；读目录失败静默跳过；结果按路径去重。
- 不跟随符号链接（`ReadDir` 的 `DirEntry.Type()` 对符号链接不置 `ModeDir`，再做一次 `entry.Type()&os.ModeSymlink != 0` 显式跳过）。

测试：`t.TempDir()` 造 `root/a/.git`、`root/b/c/.git`、`root/.hidden/x/.git`、`root/node_modules/y/.git`、`root/link -> root/a`：depth=2 只得到 `a` 与 `b/c`；depth=1 只得到 `a`；上限与超时测试。

### 4.4 调用归属

```go
// CallRow is one debug_call row (only rows whose tool_calls mention silphium-repo).
type CallRow struct {
    SessionID string
    CreatedAt time.Time
    ToolCalls string // JSON: [{"id","name","arguments"}]
}

// SessionBinding is a session's bound project directory.
type SessionBinding struct{ ID, Path string }

// CallStats is a per-project (or unattributed) tool-call tally.
type CallStats struct {
    Count  int            `json:"count"`
    LastAt time.Time      `json:"last_at,omitzero"`
    ByTool map[string]int `json:"by_tool"`
}

// AttributeCalls attributes rows to projects via session bindings.
// Returns per-canonical-path stats and the unattributed rest.
func AttributeCalls(rows []CallRow, bindings []SessionBinding, projects []Project) (map[string]CallStats, CallStats)
```

- 工具识别 `repoTool(name string) (string, bool)`：取 `name` 最后一个 `__` 之后的部分（无 `__` 则取整个 `name`），要求它是 `repo_map` / `repo_outline` / `repo_search_symbol` 之一，且名字不含 `silphium-repo` 时也接受（自家 driver 若只报裸名）；其他工具忽略。
- `tool_calls` 解析失败的行忽略（不使整个列表失败）。
- 归属：`sessionID → binding.Path → canon`，在 `projects` 的 `Path` 集合里找；找不到（无绑定、目录已不在列表）→ 累加到 `unattributed`。
- 时间：`LastAt` 取最大值；`ByTool` 只填出现过的工具或固定三个键（实现取固定三个键，值可为 0，方便前端直接显示）。

> 实现备注（T2）：路径规范化导出为 `projects.CanonicalPath(p)`，gateway 白名单匹配复用同一规则（展开 `~`、清理、解析符号链接）；`Scan` 的上限与时间预算做成包内变量，便于单测。

## 五、`internal/store` 只读查询（新文件 `internal/store/projects.go`）

| 方法 | SurrealQL | 说明 |
|---|---|---|
| `ListWorkspaces(ctx) ([]Workspace, error)` | `SELECT id, name, path, created_at, updated_at FROM workspace ORDER BY created_at DESC LIMIT 500;` | 现有 `Workspace` 结构（`store.go`）无读取方法，本期新增 |
| `SessionBindings(ctx) ([]SessionBinding, error)` | `SELECT id, path FROM session WHERE path != NONE AND path != '' ORDER BY created_at DESC LIMIT 2000;` | 同时用作会话目录来源与调用归属表 |
| `WorkItemWorkspaces(ctx) ([]string, error)` | `SELECT VALUE workspace FROM work_item WHERE workspace != NONE AND workspace != '' LIMIT 2000;` | 去空、去重 |
| `DebugCallToolRows(ctx, since time.Time) ([]DebugCallToolRow, error)` | `SELECT session_id, created_at, tool_calls FROM debug_call WHERE created_at >= $since AND string::contains(tool_calls ?? '', 'silphium-repo') ORDER BY created_at DESC LIMIT 2000;` | `DebugCallToolRow{SessionID string; CreatedAt time.Time; ToolCalls string}` |

- 全部只读，无写入、无 schema 变更；`string::contains` 已在 live 库验证可用（`debug_call` 7 行查询通过）。
- KB 项目复用现有 `ListKBProjects(ctx, 500, 0)`；内置接入状态复用 `MCPServer(ctx, "silphium-repo")` 与 `SDLCSkill(ctx, "silphium-repo")`（`key` 用 `driver.SilphiumRepoServerKey` / `driver.SilphiumRepoSkillKey` 常量）。
- 调用时间窗 `since = now - 7*24h`（`store.DebugCallTTL`）。

## 六、配置：`[repo]` 节

`internal/service/config.go` 新增：

```go
type RepoConfig struct {
    ScanRoots []string `toml:"scan_roots"` // e.g. ["~/code/github/eomecon"]; empty = no local scan
    ScanDepth int      `toml:"scan_depth"` // default 2, clamped 1..4
}

type Config struct {
    ...
    Repo RepoConfig `toml:"repo"`
}
```

- 校验：`scan_roots` 最多 10 个，每项非空；`scan_depth` 越界收敛到 1–4，0 → 2；非法值在加载配置时报错（与现有 `Validate` 风格一致）。
- gateway 启动时读取（`cmd/silphium/gateway.go` 把 `cfg.Repo` 传给 `srv.SetRepoConfig(...)`）；修改后重启 gateway 生效（与现有 gateway 配置节一致，不做热重载）。
- `~/.silphium/config.toml` 示例（README/CHANGELOG 说明，不自动写入用户配置）：

```toml
[repo]
scan_roots = ["~/code/github/eomecon"]
scan_depth = 2
```

> 实现备注（T4）：`RepoConfig.Normalized()` 负责去空白与 depth 收敛（0→2、1..4），`DefaultConfig()` 写入 `scan_depth = 2`。

## 七、Gateway HTTP API（`internal/gateway/projects_api.go`）

全部 `GET`、无请求体、无写接口；错误统一 `{"error":"中文说明"}`（沿用 `writeAPIError`）。

### 7.1 依赖注入与接线

```go
// RepoProjectsStore is the read-only store subset the handlers need.
type RepoProjectsStore interface {
    ListKBProjects(ctx context.Context, limit, offset int) ([]store.KBProject, error)
    ListWorkspaces(ctx context.Context) ([]store.Workspace, error)
    SessionBindings(ctx context.Context) ([]store.SessionBinding, error)
    WorkItemWorkspaces(ctx context.Context) ([]string, error)
    DebugCallToolRows(ctx context.Context, since time.Time) ([]store.DebugCallToolRow, error)
    MCPServer(ctx context.Context, key string) (sdlc.MCPServer, error)
    SDLCSkill(ctx context.Context, key string) (sdlc.Skill, error)
}

func (s *Server) SetRepoProjects(st RepoProjectsStore, cfg service.RepoConfig)
```

handler 结构持有 `store`、`cfg`、`now func() time.Time`（测试用），另持有可替换的 `summaryFn / buildFn / searchFn`（默认为 `repomap.Summary / repomap.Build / repomap.Search`）。`server.go` 注册：

```
GET /api/repo/projects
GET /api/repo/projects/summary
GET /api/repo/projects/map
GET /api/repo/projects/search
```

（与 `/api/cmdb/*` 同风格；不用路径参数，统一 `?path=<url-encoded 绝对路径>`，因为路径本身含 `/`。）

> 实现备注（T5）：四个路由另注册无方法路径模式，非 GET 一律 405（否则会落到 `/` 兜底）；搜索 `kind` 直接透传给 `repomap.Search`，只接受 `validSearchKind` 的十种值（没有 `other`）；`SetRepoProjects` 在 gateway 启动装配时调用 `srv.SetRepoProjects(db, cfg.Repo)`；未装配时四个接口返回 503。

### 7.2 `GET /api/repo/projects`

聚合步骤：

1. 读五个来源 → `[]projects.Entry`：KB 项目（`Name=p.Name, Path=p.Path, Source=project`）、工作区（`Name=w.Name, Path=w.Path`）、会话绑定（`Name=""`，Path）、工作项（Path）、`projects.Scan(cfg.ScanRoots, cfg.ScanDepth)`；
2. `projects.Merge(entries)`；
3. `projects.AttributeCalls(rows, bindings, merged)`；
4. 内置状态：`MCPServer("silphium-repo")`、`SDLCSkill("silphium-repo")` 是否查到（查不到不算错误，`registered=false`）；
5. 输出：

```json
{
  "generated_at": "2027-01-01T08:40:00+08:00",
  "scan_roots": ["~/code/github/eomecon"],
  "projects": [
    {
      "name": "silphium",
      "path": "/Users/hoofor/code/github/eomecon/silphium",
      "sources": ["project", "session", "scan"],
      "exists": true,
      "is_git": true,
      "calls": {"count": 2, "last_at": "2027-01-01T08:30:00+08:00",
                "by_tool": {"repo_map": 0, "repo_outline": 0, "repo_search_symbol": 2}}
    }
  ],
  "unattributed_calls": {"count": 0, "by_tool": {"repo_map": 0, "repo_outline": 0, "repo_search_symbol": 0}},
  "builtin": {"mcp_registered": true, "skill_registered": true}
}
```

- 列表**不含**摘要 / 地图（R5）。`calls` 里 `count=0` 时 `last_at` 省略（`omitzero`）。
- 列表接口不设长超时：扫描有 2s 预算、DB 查询各自走请求 ctx；整体用 `context.WithTimeout(r.Context(), 10*time.Second)`。

### 7.3 路径白名单（四个接口共用）

```go
func (h *repoProjectsHandler) resolve(r *http.Request, rawPath string) (projects.Project, error)
```

- 每次请求重新构造当前项目列表（同 7.2 的步骤 1–2，不读调用、不读内置状态），按规范化路径精确匹配 `rawPath`（也接受 `~` 展开后的写法）；
- 未匹配 → `404 {"error":"项目不在列表中：<path>"}`；不 `Stat`、不扫描、不计算任何东西（A7）；
- 匹配到但 `Exists=false` → `409 {"error":"项目目录不存在：<path>"}`（R4）。

### 7.4 `GET /api/repo/projects/summary?path=...`

调 `repomap.Summary(ctx, project.Path)`（15s 超时由 repomap 内部负责，外层再加 20s 兜底）；返回 `repomap.Summary` JSON。错误映射：`ErrNotDir` / `ErrNoPath` → 404；`ErrTimeout` → 504「repo-map 索引超时，请稍后重试」。

### 7.5 `GET /api/repo/projects/map?path=...&tokens=1024&focus=...`

调 `repomap.Build(ctx, repomap.Options{Root: project.Path, Tokens: tokens, Focus: focus})`；`tokens` 缺省 1024，范围校验沿用 `normalizeTokens`（越界 → 400 中文说明 + 合法范围）；返回 `repomap.Result` JSON（含 `map`、`tokens`、`truncated`、`files_indexed`、`symbols_shown`、`elapsed_ms`）。
**注意**：`Result.Map` 是仓库内容——UI 当数据展示，不解析为指令（与 repo-map 既有口径一致）。

### 7.6 `GET /api/repo/projects/search?path=...&q=...&kind=...&limit=20&refs=false`

调 `repomap.Search(ctx, repomap.SearchOptions{Root: project.Path, Query: q, Kind: kind, IncludeRefs: refs, Limit: limit})`；`q` 必填非空（否则 400），长度 / limit 约束沿用 repomap（`MaxQueryRunes=128`、`MaxSearchLimit=100`）；返回 `repomap.SearchResult` JSON。

### 7.7 鉴权与安全

- 沿用 gateway 现有的鉴权中间件（与 `/api/cmdb/*` 相同，无新开关）。
- 只读：没有 POST/PUT/DELETE 路由。
- 不返回任何文件内容、函数体、凭据；只返回计数、路径、语言名、符号名 / 种类 / 行号 / 签名（repo-map 既有范围）。
- 响应大小受 repomap 上限约束（地图 ≤ 8000 tokens；搜索 ≤ 100 条）。

## 八、Web 前端

### 8.1 文件

| 文件 | 内容 |
|---|---|
| `web/src/api/projects.ts` | `RepoProject` / `RepoProjectsResponse` / `RepoSummary` 类型 + `fetchRepoProjects()` / `fetchRepoSummary(path)` / `fetchRepoMap(path, {tokens, focus})` / `searchRepoSymbols(path, {q, kind, limit, refs})` |
| `web/src/pages/ProjectsPage.tsx` | 页面组件（列表 + 详情） |
| `web/src/router.tsx` | 新增 `projectsRoute`（`path: "/projects"`，`component: ProjectsPage`）并加入 route 树 |
| `web/src/components/AppShell.tsx` | 侧栏新增「项目」入口（`to="/projects"`），`isProjects` 判定 + 标题栏「项目 · Silphium Gateway」 |
| 样式 | 复用现有 CSS 变量 / class（`page`、`card`、`empty-state` 等）；新增的少数类放现有样式文件尾部 |

### 8.2 页面结构

- 顶部：标题「项目」+ 副标题 + 内置接入 chip（`内置接入：已注册` / `未注册`）+ 「刷新」按钮。
- 主体两栏（窄屏上下堆叠）：
  - 左：本地过滤输入框 + 项目列表。行内容：名称、路径（`~` 缩写）、来源标签（中文）、`目录不存在` 灰标（如 `exists=false`）、近 7 天调用次数徽标（`count>0` 才显示）。当前选中项高亮。
  - 右：未选中时提示「从左侧选择一个项目」。选中后：
    1. **概览**：完整路径、来源标签、git / 目录状态、复制外部接入命令按钮（`claude mcp add --scope user silphium-repo -- silphium mcp repo --root <path>`，`navigator.clipboard.writeText`，成功显示「已复制」2 秒）；
    2. **repo-map 摘要**：进入选中时自动请求 `summary`；四个数字（文件 / 定义 / 跳过 / 耗时）+ 语言分布小表；`truncated` 时加提示；加载中 / 错误态（「无法读取 repo-map 摘要：…」+ 重试）；
    3. **地图预览**：默认折叠，点「查看地图」请求 `map`；可选 tokens 输入（200–8000）与 focus 输入 + 「重新生成」；结果显示 `tokens≈… truncated=…` 头与 `<pre>` 文本；
    4. **符号搜索**：输入框 + 可选种类选择（全部 / function / method / type / class / interface / const / var / other）+ 「搜索」；结果行 `path:line  kind  signature`；空结果「没有找到符号」；错误「搜索失败：…」；
    5. **近 7 天调用**：`count`、`last_at`（本地时间格式）、三工具明细表；`count=0` 显示无调用说明。
- 页脚：`未归属调用 N 次（最近 …）`（N>0 才显示）+ 近 7 天口径说明。
- 状态：`fetchRepoProjects` 失败 → 整页错误 + 重试；空列表 → 空态（§七 文案）；`exists=false` 的项目选中时只显示概览，隐藏/禁用摘要、地图、搜索（显示「目录不存在，无法读取 repo-map 摘要」）。

### 8.3 请求时机

- 进入页面：`fetchRepoProjects()` 一次；「刷新」重拉列表 + 若已选中则重拉其 summary / 地图 / 搜索（按已展开状态）。
- 选中项目：`fetchRepoSummary(path)`；地图与搜索仅在点击时请求（R5）。
- 无轮询、无自动重试（除用户点重试）。

## 九、测试计划

| 层 | 测试 | 覆盖 |
|---|---|---|
| repomap | `summary_test.go` | 文件数 / 语言分布 / 定义数口径、忽略与敏感文件、超时、非目录 |
| projects | `merge_test.go`、`scan_test.go`、`calls_test.go` | 去重优先级与来源顺序、`~` 展开与 realpath、扫描深度 / 隐藏 / node_modules / 符号链接 / 上限、工具名识别（前缀 / 裸名 / 坏 JSON）、归属与未归属 |
| store | `projects_test.go`（`SILPHIUM_TEST_ENDPOINT` 门控，独立 namespace） | 四个只读查询；写入测试数据（workspace / session.path / work_item / debug_call）后读回；不写 schema |
| gateway | `projects_api_test.go`（httptest + 假 store + 假 repomap 函数） | 列表 JSON 形状、来源合并、内置状态缺失时 200、白名单 404 / 409、参数校验 400、超时 504、只注册了 GET（405） |
| 构建 | `make check`、`golangci-lint run ./internal/projects ./internal/repomap ./internal/gateway ./internal/store ./cmd/silphium`、`web` build | 门禁全过 |
| 手测 | 见验收 A1–A9（`docs/projects/acceptance.md`） | 页面在真实 gateway 下可用 |

## 十、实现顺序

| 步 | 内容 |
|---|---|
| T1 | `internal/repomap/summary.go` + 测试 |
| T2 | `internal/projects` 三块纯函数 + 测试 |
| T3 | `internal/store/projects.go` 四个只读查询 + 测试 |
| T4 | `internal/service/config.go` 的 `[repo]` 节 + 校验 |
| T5 | `internal/gateway/projects_api.go` 四接口 + `server.go` 接线 + `cmd/silphium/gateway.go` 传配置 + 测试 |
| T6 | `web` API client + `ProjectsPage.tsx` + 路由 + 侧栏入口 |
| T7 | README（中英源头 `docs/readme/src/{en,zh}.md` → `python3 scripts/readme.py`）、`docs/spec/_index.md`、`docs/spec/projects/` 迁移、`docs/projects/acceptance.md`、`docs/CHANGELOG.md` 记 `0.10.0`、`AGENTS.md` 如有必要 |

## 十一、风险与取舍

| 风险 | 处理 |
|---|---|
| live 库现在没有任何项目记录（project / workspace / work_item / session.path 全空），页面默认会是空列表 | 这是真实数据状态：空态文案给三种来源与 `scan_roots` 配置示例；验收时临时配置扫描根（例如 `~/code/github/eomecon`）验证 A2 |
| 调用归属只认会话绑定目录；旧会话没有 `path`，调用会落在「未归属」 | 明确显示未归属计数，不丢数据；不猜路径 |
| `debug_call` 只保留 7 天 | 页面标「近 7 天」；不建长期统计表（后续切片） |
| 扫描大目录耗时 | 2s 预算、深度上限 4、上限 500、跳过 node_modules/vendor/隐藏目录、不跟随符号链接；每次列表请求重扫（单用户本地可接受，后续可加 30s 内存缓存） |
| 冷启动摘要耗时（silphium 仓库约 0.7s） | 仅点开项目时请求；标签缓存按文件 mtime+size 命中后 ~0.09s |
| 路径即身份：用户改了目录名 / 换机器 | 白名单每次请求现算；不在列表的路径一律 404 |
| 外部 Claude Code 调用看不到 | 页面文案写明「外部 agent 的调用不计入」 |
