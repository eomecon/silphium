# Changelog

## 0.2.0 - 2026-12-13

- **TUI**：inline 终端界面（bubbletea v2 + lipgloss v2）并入 `silphium chat`，不再有单独的
  `tui` 子命令：stdin 与 stdout 都是真终端就起 TUI，管道、重定向、CI 走行模式，`--plain`
  强制行模式；非终端输入会先打印一行说明。两个分支共用同一份 flag 与同一个 `wireModel`，
  也共用同一个 core 和同一套接线（会话、记忆、压缩、工具），`core` 未改动。完成的一轮整块
  写进终端 scrollback（一轮只写一次），活区只重绘状态行、流式尾巴与输入框；流式增量按
  50 ms 合并，2000 字的回答不再逐字重绘。派发确认改成消息往返，拒绝可带理由且不中断对话。
- **布局翻转**：输入框移到活区顶部，状态行、流式尾巴、审批提示依次在下方。光标 Y 偏移
  归零——输入框在活区第一行，textarea 报告的 cursor 直接就是终端光标位置，IME 候选框
  不再需要额外偏移修正。
- **命令补全**：输入 `/` 开头时弹出补全列表（输入框与状态行之间），18 条斜杠命令前缀
  匹配，上下箭头选择、Tab/Enter 补全、Esc 关闭，最多显示 10 条超出滚动。
- **输入法**：输入框改用终端真实光标（textarea 关掉虚拟光标，`View()` 交出 `v.Cursor`，
  形状与闪烁沿用 textarea 的配置），中文候选框不再停在原处——之前光标藏在字符样式里，
  真实光标不动，候选框也就跟着不动。
- **会话身份**：`--session <id>` 按 id 或唯一前缀回到指定会话（`--resume` 保持「最近一个」）；
  退出时打印 `会话 session:xxx「标题」· N 轮` 与可复制的 `silphium chat --session …` 两行，
  行模式与 TUI 都有，Ctrl-C 中断退出也打；首轮用户输入按 40 显示列截断成会话标题；一句话
  都没说的会话在退出时删掉，不留空壳。
- **会话列表**：`silphium sessions`（命令行）与 `/sessions`（对话中）列出最近的会话，带轮数、
  最后活动时间与状态。新增 `session.last_active_at`（`AppendTurn` 顺手更新），`--resume`
  改为按最后活动排序——按创建时间排，昨天开的会话今天就续不到。
- **会话回收**：超过 `SILPHIUM_PRUNE_AFTER`（默认 168h，`0` 关闭）没有活动、且从未归档的会话，
  启动时自动释放：先导出 `var/archive/<id>.jsonl.gz`，再让模型写一条会话摘要（存
  `session.archived_summary`）和最多 3 条长期候选（进记忆，带 `archived-session` 标签），
  最后把 turn 正文换成 `[已释放 …]` 占位并标记 `archived`。`silphium prune` 可手动跑，
  默认 dry-run，`--apply` 才执行，`--no-summary` 跳过模型。**不删 turn 行**——`memory.source_turn`、
  `conversation_summary` 与 `/history` 都按 seq 引用，删行会造悬空引用；归档会话仍能打开，
  `/history` 显示占位符而不是报错。
- **流式节流测试不再按固定帧数断言**：2000 次写入的用例原先写死「不超过 40 帧」，
  但 `time.Sleep(200µs)` 在真机上实际按 ~1 ms 睡，整段耗时约 2 s 而不是注释里假设的
  0.4 s，于是 42–43 帧被误判超限、release 的 Vet and test 步骤失败。改成按实测耗时
  算上限（`elapsed/50ms + 2`），断言回到底层契约「每个 50 ms 窗口最多一帧」。

## 0.1.0 - 2026-12-12

首个版本：本机单用户的个人 agent，命令行里对话，内容落进 SurrealDB，可检索、可回溯。

- **对话**：流式输出；多会话；重启不丢，`--resume` 续最近一个会话。模型走 OpenAI 兼容
  接口（默认指向本机 xylem-gateway），`--echo` 可在不调模型的情况下排查输入输出。
  中断（模型报错、Ctrl-C）时屏幕上的半截回复按 `turn.interrupted` 落库，可查但不进下一轮
  上下文；Ctrl-C 以 130 退出。
- **记忆**：每轮结束后台用小模型抽候选，不挡下一轮输入；`/memo` 查看、`/adopt` 入册、
  `/drop` 作废、`/mem` 查看已入册、`/mem --search` 全文检索。只有已入册的记忆作为背景
  注入下一轮，并标注来源会话与轮次；相近的旧条目入册时转 stale 并记 `superseded_by`。
  中文检索先 `search::analyze('zh', …)` 分词再逐词 OR（`content @@ "整句"` 是 AND 语义，
  整句提问几乎必然零命中）。
- **工具**：模型在对话里调用 `exec_task`，由 heron 跑一个子任务。派发时确认一次
  instruction / workdir / max_steps，批准后整个任务 yolo 执行；拒绝不调用执行器，把理由
  作为工具结果回灌，整轮对话不失败。`--yes` 跳过派发确认。执行终态写 `task_run`，事件按
  seq 写 `run_event`。
- **schema**：编号迁移 `schema/0001`–`0004`，`make schema` 幂等；`doctor` 检查连通性与
  已应用字段。
- **发布**：`scripts/build-release.sh` 交叉编译 linux/darwin × amd64/arm64 并生成
  `checksums.txt`；`scripts/install.sh` 按 `uname` 选平台、校验 SHA-256 后装到
  `/usr/local/bin`（不可写时退回 `~/.local/bin`），支持 `--repo github|gitee|gitcode`。
