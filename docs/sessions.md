# 会话：查看、恢复、回收

现状是「会话能建、能续最近一个，但没有身份」。下面按「痛点 → 方案 → 取舍」写，最后给批次。

## 一、现在的缺口

查代码（`internal/store/store.go`、`internal/transport/cli/cli.go`、`internal/transport/tui/app.go`）：

| 缺口 | 证据 |
|---|---|
| 退出后不知道自己回到了哪个会话 | `/exit` 直接 `return nil`（`cli.go:276`），TUI 的 `quit()` 只在输入框非空时打一行（`app.go:427`）；`--resume` 只认**最近创建**的那一个（`LatestSession`：`ORDER BY created_at DESC LIMIT 1`）——开过新会话就再也回不去旧的那个 |
| 没法列出会话 | 没有 `/sessions` 命令，也没有 `silphium sessions` 子命令；store 里只有 `Session` / `LatestSession` |
| 标题永远是「新会话」 | `CreateSession` 默认 `title = "新会话"`，之后没人改过，列表就算做出来也读不懂 |
| 空会话也落库 | 一进 `chat` 就建 session，退出后 0 轮的会话永远留在库里 |
| `archived` 定义了但没人用 | `schema/0001:27` 有 `archived bool DEFAULT false`，全仓库没有任何地方写它 |
| 没有「最后使用时间」 | session 只有 `created_at`（创建时间）。7 天回收要的是**最后活动**，不是创建 |
| 回收会破坏引用 | `memory.source_turn` 指向 turn、`conversation_summary` 记 `from_seq/to_seq`、`/history` 按 seq 翻。硬删 turn 会留下悬空引用 |

## 二、方案

### 2.1 会话要有身份（第一批）

- **`--session <id>`**：精确恢复。`--resume` 保持「最近一个」不变（兼容），`--session` 接受完整 id、`session:xxx` 或唯一前缀。
- **退出时打印恢复命令**：行模式与 TUI 都打，内容含 id、标题、轮数：

  ```
  会话 session:abc123「docs 分层与 Makefile」· 12 轮
  续这次会话：silphium chat --session session:abc123
  ```
  中断退出（Ctrl-C）走同一条提示，附一句半截回复已存为中断态。
- **标题取第一轮用户输入**：前 40 显示列（`ansi.StringWidth` 截断，中文按 2 列）。零成本，不调模型。后续再加 `/title <新标题>` 手动改。
- **空会话退出时删掉**：退出时该会话 0 轮就 `DELETE`。比起「惰性创建」（要改 turn 的写入路径），只在退出时判一次，改动面小得多。

### 2.2 能看见（第二批）

- **`silphium sessions`**（启动前看）+ **`/sessions`**（对话中看），同一份渲染：
  ```
   #  会话                            轮数  最后活动      状态
   1  session:abc123 docs 分层与…      12   2 小时前      活跃
   2  session:def456 向量检索调研        3   9 天前        可释放
  ```
  排序按最后活动倒序，默认 20 条。TUI 里走 alt-screen 覆盖层（M7b 的形态），行模式直接打印。
- **`last_active_at` 字段**（`schema/0008`）：`AppendTurn` 时顺手 `UPDATE session SET last_active_at = time::now()`。每轮一次 UPDATE，可以接受；不这么做的话，每次列表和回收都要 `SELECT session, math::max(created_at) FROM turn GROUP BY session`，反而更贵。
- **`/sessions <n>`** 选中即恢复？不做。切换会话意味着换 sessionID、清空上下文、重建压缩状态，行模式里等于退出重开，TUI 里要重置整个 model。**退出重启比会话内切换干净**，且用户只要复制那条命令就行。

### 2.3 回收（第三批）

判定：`archived = false AND last_active_at < now - 7d`。

动作顺序（顺序本身是设计）：

1. **先导出**：把该会话的 turns 写成 `var/archive/<session-id>.jsonl.gz`（逐行 `{seq, role, content, created_at}`）。默认开，`--no-export` 关。不可逆操作要有后路，gzip 后一个会话通常几十 KB。
2. **再提炼**：调一次抽取模型，产出**一条归档摘要**记忆（`scope=project, type=fact, tags=[archived-session]`），内容是这个会话讲了什么、留下了什么约定。**不逐轮抽候选**——7 天前的会话逐轮抽会往 `/memo` 里灌几十条「第 N 轮记录进度」这类噪声（M6 的抽取质量本来就不过关），一个人工确认入口被噪声淹掉就没人看了。
3. **再释放**：`turn.content` 换成 `[已释放 2026-12-13，原 1234 字]`，加 `purged_at`。**不删行**：id / seq / role / created_at 全留着，`memory.source_turn`、`conversation_summary.to_seq`、`/history` 的引用都不破，点进去看到占位符而不是报错。
4. **最后标记**：`session.archived = true`、`archived_at = time::now()`。

幂等性：处理过的会话 `archived=true`，下次不会再进来，所以**不需要额外的节流表**。启动时只跑一条索引查询（`archived=false AND last_active_at < ...`），有结果才动，没有就零开销。

- **什么时候跑**：`chat` 启动时自动跑，打印一行 `正在释放 N 个 7 天未使用的会话…`。`SILPHIUM_PRUNE_AFTER=0` 关闭（`168h` 默认，接受 Go duration 或 `0`）。另有 `silphium prune [--apply]` 手动跑，默认 dry-run 列出将要释放的会话。
- **失败不阻塞**：抽摘要或导出失败就跳过这个会话，打印一行原因，对话照常开始。

### 2.4 顺带修的

- `/history` 碰到已释放的轮次要显示占位符而不是空行。
- `/mem show` 的 source 若指向已释放的 turn，提示「原文已释放」。
- 列表里 `archived` 的会话可以看，但 `--resume` 不会选到（`LatestSession` 已经过滤 `archived = false`，天然满足）。

## 三、取舍记录

| 问题 | 选择 | 为什么 |
|---|---|---|
| 回收时逐轮抽候选，还是每会话一条摘要 | **每会话一条** | 7 天前的会话逐轮抽噪声远大于价值，会把 `/memo` 淹掉；一条摘要保留了「这个会话讲过什么」的可检索性，人工还能合并/删 |
| 释放是删 turn 还是清 content | **清 content 留行** | `source_turn`、`from_seq/to_seq`、`/history` 都按 seq 引用，删行会造悬空引用；留着行才能让 `/mem show` 说「原文已释放」而不是报错 |
| 自动还是手动触发回收 | **启动时自动 + `prune` 手动** | 用户要的是自动；但不可逆操作要能看到清单，所以手动 dry-run 也必须存在 |
| 会话内切换会话 | **不做** | 要清空上下文、重建压缩状态，等于退出重开；复制那条 `--session` 命令更干净 |
| 标题用模型生成还是取首轮输入 | **取首轮输入** | 零成本、离线可测；模型生成要一轮调用，且列表里 40 列就够读了 |

## 四、批次

- **B1（先做）**：`--session <id>`、退出打印恢复命令、标题取首轮输入、空会话删掉。验收：开三个会话后能用第一条的 id 回去；退出提示能直接复制粘贴；0 轮会话不在库里。
- **B2**：`last_active_at` + `silphium sessions` + `/sessions`。
- **B3**：`prune`（dry-run 默认）+ 启动自动回收 + 导出 + 归档摘要 + content 占位。

B1 不依赖 schema 变更，可以立刻做；B2、B3 各带一条 `schema/0008`、`0009` 迁移。
