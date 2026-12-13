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
- **`--resume` 改成按 `last_active_at` 排序**，不再按 `created_at`。这是「续最近那个会话」的本意——按创建时间排，用户昨天开的会话今天就续不到了。`LatestSession` 改 `ORDER BY last_active_at DESC`。
- **迁移要回填老数据**（`schema/0008`）：`last_active_at IS NONE` 的行按各自 turn 的最大 `created_at` 填，没有 turn 的用 `created_at`。SurrealQL 的写法（`UPDATE session SET ... = (SELECT math::max(created_at) FROM turn WHERE session = $parent.id)` 或 Go 侧遍历）**先实测一条再落笔**，不能想当然——`$parent` 在 UPDATE 里的可用性和子查询返回类型都值得验一次。
- **`/sessions <n>`** 选中即恢复？不做。切换会话意味着换 sessionID、清空上下文、重建压缩状态，行模式里等于退出重开，TUI 里要重置整个 model。**退出重启比会话内切换干净**，且用户只要复制那条命令就行。

### 2.3 回收（第三批）

判定：`archived = false AND last_active_at < now - 7d`。

动作顺序（顺序本身是设计）：

1. **先导出**：把该会话的 turns 写成 `var/archive/<session-id>.jsonl.gz`（逐行 `{seq, role, content, created_at}`）。默认开，`--no-export` 关。不可逆操作要有后路，gzip 后一个会话通常几十 KB。目录可用 `SILPHIUM_ARCHIVE_DIR` 改。
2. **再提炼两样东西**（一次模型调用，硬性约束输出）：
   - **一条会话摘要**写回 session（新字段 `archived_summary`）：这个会话讲了什么、做到了哪一步。
   - **最多 3 条长期事实候选**进 `memory`（`tags=[archived-session]`，`source` 指向该会话最后一个 turn）：只收**长期有效的**偏好、约定、决定，明确禁止「第 N 轮记录进度」这类过程记录。
   
   **不逐轮抽候选**：7 天前的会话逐轮抽会往 `/memo` 灌几十条过程噪声（M6 的抽取质量本来就不过关），人工确认入口被淹掉就没人看了。但也不能只留一句摘要——摘要进不了召回，用户真正要的是「有用信息」，那必须落进记忆候选池才有被采纳的机会。所以：**摘要给会话，候选给记忆，候选封顶 3 条**。
3. **再释放**：`turn.content` 换成 `[已释放 2026-12-13，原 1234 字]`，加 `purged_at`。**不删行**：id / seq / role / created_at 全留着，`memory.source_turn`、`conversation_summary.to_seq`、`/history` 的引用都不破，点进去看到占位符而不是报错。
4. **最后标记**：`session.archived = true`、`archived_at = time::now()`。
5. **顺手清空壳**：`0 轮且 created_at < now - 24h` 的会话直接删。B1 只在正常退出时删空会话，崩溃或 `kill -9` 会留下空壳，回收这一步是兜底。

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
| 回收时逐轮抽候选，还是每会话一条摘要 | **摘要给会话 + 最多 3 条长期候选给记忆** | 逐轮抽会往 `/memo` 灌几十条过程噪声，把人工确认入口淹掉；只留摘要又进不了召回，用户要的「有用信息」必须落进候选池 |
| 释放是删 turn 还是清 content | **清 content 留行** | `source_turn`、`from_seq/to_seq`、`/history` 都按 seq 引用，删行会造悬空引用；留着行才能让 `/mem show` 说「原文已释放」而不是报错 |
| 自动还是手动触发回收 | **启动时自动 + `prune` 手动** | 用户要的是自动；但不可逆操作要能看到清单，所以手动 dry-run 也必须存在 |
| `--resume` 按创建时间还是最后活动 | **最后活动** | 按创建时间排，用户昨天开的会话今天就续不到；`last_active_at` 本来就要为回收而加，顺手修掉这个语义错误 |
| 会话内切换会话 | **不做** | 要清空上下文、重建压缩状态，等于退出重开；复制那条 `--session` 命令更干净 |
| 标题用模型生成还是取首轮输入 | **取首轮输入** | 零成本、离线可测；模型生成要一轮调用，且列表里 40 列就够读了 |
| 回收后摘要存哪 | **session 上 `archived_summary` 字段** | 存进 memory 就进了召回池，一条「某天聊过 X」的事实会被无差别注入；摘要属于会话，跟着会话走，`/sessions` 里看得见 |

## 四、批次（全部完成）

- **B1**：`--session <id>`、退出打印恢复命令、标题取首轮输入、空会话删掉。commit `b6bade5`。
- **B2**：`last_active_at`（`schema/0008`）+ `silphium sessions` + `/sessions`，`--resume` 改按最后活动。commit `b5bc20c`、`a194f63`。
- **B3**：`prune`（dry-run 默认）+ 导出 + 归档摘要与候选（`schema/0009`）+ 启动自动回收。commit `1fc905f`、`116e466`、`1e81c9a`。

### 实现与设计的偏差

- **回填必须带守卫**。B2 的回填一开始是无条件 `UPDATE ... SET last_active_at = array::max(...)`，`make schema` 重放会把已经被 `AppendTurn` 推到 `now()` 的活跃时间改回最后一个 turn 的时间——**一次 schema 重放就能把活跃时间往回拨**。改法是加 `WHERE last_active_at IS NONE`，第二遍跑零行受影响，才是真幂等。schema 幂等测试因此多了一种判据：`UPDATE` 开头且带 `IS NONE` 守卫的算幂等。
- **`math::max` 不能用于 datetime**：SurrealDB 4.0 报 `Expected array<number>`，要用 `array::max`。
- **`purged_at` 是 `turn` 表的字段**，不在原设计里：`turn` 是 SCHEMAFULL，没有这个字段时释放正文的 UPDATE 直接失败。
- **导出只在 `--apply` 时发生**。原设计把 export 与 apply 写成并列开关，但 dry-run 还留文件就不算 dry-run 了。
- **候选带 `tags`**：`core.Candidate` 新增 `Tags`，`Propose` 写入并按小写去重。不加标签的话，归档挖出来的候选与每轮抽取的混在一起，`/memo` 里分不出哪条来自回收。
- **摘要失败则整条跳过**：不释放、不标记，下一个会话继续。阶段顺序是导出 → 摘要 + 写候选 → 释放正文 → 归档，任何一步失败都不留半截。
- **与 B3 同时修的一个 flaky**：`TestRecallRanksImportantRowFirst` 在 B2 的 HEAD 上十次真跑有四次红——它造的两句话在 `Similar()` 眼里是同一句的改写，Adopt 第二行会把第一行置 stale。修法是让两行 type 不同（Adopt 不跨 type 作废），**改的是测试夹具不是算法**。
