# 「项目」页（Projects）：调研

记录日期 2027-01-01。上游：无（由「怎么确认 repo-map 被调用」问题引出）。下游：[01-product-design.md](01-product-design.md)、[02-technical-design.md](02-technical-design.md)。

## 一、问题

repo-map（0.9.0）已经上线并在线上 gateway 自动注册了 `silphium-repo` MCP 行与技能，但**没有一个按「项目」组织的地方**能看到：

1. 这台机器 / 这个 Silphium 里已经有那些项目（目录）；
2. 每个项目是否被 repo-map 覆盖（能不能扫、扫了多少文件多少符号）；
3. repo-map 有没有真的被调用过（上次问过的问题）。

现在只能：翻 `/ui/settings/debug` 的通用调试记录一条条找工具名；或手敲 `silphium repo map --root <路径>`。两者都不显示「已有的项目」。

## 二、现状调查（2026-12-30 ~ 2027-01-01，live 库 `silphium/main` + 代码）

### 2.1 「项目」相关数据分散在四处，且互不引用

| 来源 | 存储 | 字段 | live 库现状 | 谁写 |
|---|---|---|---|---|
| KB 项目记录 | `project` 表 | `key` `name` `path` `description` `rev` `updated_by` | 0 条 | KB 工具 `kb_project_save`（`internal/kb/docs.go`） |
| 工作区 | `workspace` 表 | `name` `path` `created_at` `updated_at` | 0 条 | 工作/会话功能（目前 store 层没有列出方法） |
| 会话绑定目录 | `session.path` | 会话记录上的 `path`、`workspace` | 78 个会话，**没有一个绑定 path** | `UpdateSessionPath`（`internal/store/store.go:351`） |
| 工作项 | `work_item.workspace` | 工作项的工作区目录 | 0 条 | SDLC 工作项创建 |

另外 `ops_profile.project`、`access_target.project`、`cmdb_ci.project` 是**项目名字符串**（不是路径），不能直接当 repo-map 根，本期不纳入来源。

### 2.2 本机已有的代码目录

`~/code/github/eomecon/` 下 12 个目录，其中 11 个是 git 仓库（`silphium`、`heron`、`xgo-dev`、`website` 等）。这些目录在 Silphium 里没有任何登记。要让页面「显示已经有的项目」，需要一个**只读的本机扫描**来源（配置一个扫描根，找 git 仓库）。

### 2.3 repo-map 现有能力

- `internal/repomap`：`Build`（地图）、`Search`（符号搜索）、`OutlineFile`（大纲），都要求给定 root；
- 缓存 `~/.silphium/cache/repomap/v1/` 按文件 `mtime+size` 存标签——同一项目重复计算很快（silphium 仓库实测冷 0.66s / 热 0.09s）；
- 没有「列出项目」的能力，也没有汇总（语言分布 / 总符号数）的输出：`Result` 只有受预算裁剪后的 `SymbolsShown`。

### 2.4 调用证据（延续上一个问题）

- gateway 的 `debug_call` 表（`internal/store/debug_call.go`，TTL 7 天）记录每次模型调用的 `session_id`、`created_at`、`tool_calls`（JSON 数组，含 `name` / `arguments`）以及 `raw_request`；
- 工具名形如 `mcp__silphium-repo__repo_search_symbol`（外部 Claude Code 实测的名字；自家 driver 也走同一套 `mcp.json`，名字里带 `silphium-repo`）；
- live 库现有 7 条 `debug_call` 全是 2026-12-26 的旧记录（`qodercn` / `silphium-chat-web`），**没有一条含 repo-map 工具**——自家 chat 还没真实调用过；
- 外部 Claude Code 的调用不在 Silphium 库里（证据在 `~/.claude/projects/.../*.jsonl`），本页不聚合；
- `debug_call.session_id` 可以关联 `session.path`，但旧会话没有绑定目录，所以一部分调用只能记为「未归属」。

## 三、结论与落点

1. 新增一个只读的 **「项目」页**（web UI `/ui/projects`，侧栏入口「项目」），按目录（真实路径）去重，把 KB 项目 / 工作区 / 会话绑定目录 / 工作项工作区 / 本机扫描 五个来源合并成一张项目列表，每行标来源标签。
2. 列表不计算地图，只给元信息 + **近 7 天 repo-map 调用统计**（来自 `debug_call` 按会话目录归属，归不上的计入「未归属调用」）。
3. 点开项目按需算 **repo-map 摘要**（文件数、符号数、语言分布、耗时）与 **地图预览 / 符号搜索**，直接调用 `internal/repomap` 的进程内能力（新增一个只统计的 `Summary`），沿用只读 / 敏感文件不读 / 不出函数体的约束。
4. 本机扫描来源只扫描配置的 `[repo] scan_roots`（`~` 展开），只认 git 仓库，不跟随符号链接，不进入隐藏目录与 `node_modules` / `vendor`。
5. 后端只接受**已在列表里的项目路径**，不接受任意路径；不新增表、不改 schema、全部 GET 只读。

范围外（写入后续切片）：在页面上增删改项目、从项目直接开聊 / 建工作项、聚合外部 agent 的调用、跨机器。
