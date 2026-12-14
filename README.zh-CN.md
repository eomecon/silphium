# silphium

<p align="right">
  <strong>简体中文</strong> | <a href="README.md">English</a>
</p>

[![go](https://img.shields.io/badge/go-1.27%2B-blue)](go.mod)
[![license](https://img.shields.io/github/license/eomecon/silphium)](LICENSE)

本机单用户的个人 agent：命令行里对话，内容落进 SurrealDB，可检索、可回溯。

> ⚠️ 项目尚未达到稳定运行版本，功能仍在完善中。

## 能力

- **对话**：流式输出，多会话，重启不丢；上下文按 token 预算自动压缩，摘要之外的原话仍留在库里
- **记忆**：每轮抽候选，人工确认后入册；常驻条目每轮注入，其余按全文检索召回；每条可回溯到原始 turn
- **整理**：`/mem tidy` 把近义候选合并成一条（默认只看不改），`stale-suggest` 列出长期没用过的
- **工具**：模型在对话里调用 `exec_task`，由外部执行器（heron）跑一个子任务，派发时确认一次
- **会话**：退出时给出可复制的恢复命令；`silphium sessions` 列出最近的会话；7 天没动过的会话在启动时自动回收——先导出原文，再留一条摘要与几条长期候选，正文换成占位符
- **可观测**：`task_run` 记执行终态，`run_event` 按 seq 记事件流，`conversation_summary` 记每次压缩的区间与焦点

## 安装

### 预编译二进制（Linux / macOS）

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh
```

脚本按 `uname` 选平台，下载同目录的 `checksums.txt` 校验 SHA-256，装到 `/usr/local/bin`
（不可写时退回 `~/.local/bin`）。

指定版本：

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitee
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitcode
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- v0.1.0
```

环境变量：`SILPHIUM_INSTALL_DIR`、`SILPHIUM_VERSION`、`SILPHIUM_REPO`。`SILPHIUM_BASE_URL`
可指向镜像（需同时给 `SILPHIUM_VERSION`），脚本只认
`silphium_<version>_<os>_<arch>.tar.gz` 和 `checksums.txt` 两个文件名。

### 升级

```sh
silphium update           # 换二进制，再用新二进制迁 schema
silphium update --check   # 报告当前/最新版本、schema 差什么、将要做的事
silphium update --binary  # 只换二进制
silphium update --schema  # 只迁 schema
```

顺序是定的：先换二进制，再由旧进程 `exec` 新二进制去迁 schema。新迁移只存在于新二进制里，
旧进程迁不了；反过来先迁，会得到一个当前程序用不了的库。`--repo` / `--base-url` 的选源逻辑
与 `install.sh` 一致，`--version` 指定版本（比当前旧需配合 `--allow-downgrade`），`--json`
输出一个结构化对象。校验不通过什么都不写；被替换的二进制留作 `<name>.bak-<旧版本>`。从源码
编译的 `dev` 版本不参与版本比较，但仍可单独跑 `--schema`。

### 从源码

```sh
make build     # 产出 bin/silphium，版本打印为 dev
```

## 依赖

- Go 1.27
- SurrealDB 4.0（`make db` 会找现有的 surreal，找不到就装一个）

## 跑起来

```sh
make db        # 前台启动数据库，数据在 var/data/silphium.db
make schema    # 按编号应用 schema/*.surql，幂等
make build
./bin/silphium doctor
./bin/silphium chat
```

在 `chat` 里输入一行回车发送，`/exit` 退出。下次接着上次的会话：

```sh
./bin/silphium chat --resume
```

`chat` 按环境自动选界面：stdin 与 stdout 都是真终端时进 TUI——inline 模式，完成的一轮写进
终端 scrollback（可滚动、可复制、可搜索），只有状态行、流式尾巴和输入框重绘；Enter 发送，
Ctrl+J 换行，Ctrl+C 中断当前一轮（连按两次退出）。任一侧不是终端（管道、重定向、CI）走行
模式，一行一答；`--plain` 在真终端下也强制行模式。

```sh
./bin/silphium chat            # 真终端进 TUI，管道走行模式
./bin/silphium chat --resume   # 续最近一个会话
./bin/silphium chat --plain    # 强制行模式
```

连接参数用 flag 或环境变量给（`--endpoint`、`--user`、`--pass`、`--ns`、`--db`，
对应 `SILPHIUM_ENDPOINT`、`SILPHIUM_USER`、`SILPHIUM_PASS`、`SILPHIUM_NAMESPACE`、
`SILPHIUM_DATABASE`）。默认连本机 `ws://127.0.0.1:8000`，ns `silphium`，db `main`。

`chat` 默认走模型（OpenAI 兼容接口）：

```sh
SILPHIUM_BASE_URL=http://127.0.0.1:10178/v1   # 默认值
SILPHIUM_MODEL=xylem-auto-1.1                 # 默认值，推荐用 xylem 管理多模型
SILPHIUM_API_KEY=                             # 可选，有就发 Bearer
SILPHIUM_TIMEOUT=120s
SILPHIUM_MAX_TURNS=20                         # 按轮数截断的上限（压缩兜底时用）
SILPHIUM_CONTEXT_BUDGET=8000                  # 历史 token 预算，超了自动压缩
SILPHIUM_EXTRACT_MODEL=deepseek-v4.1-flash    # 抽取记忆与写摘要用的小模型
SILPHIUM_EXEC_ROOT=/path/to/project          # exec_task 能操作的目录范围，默认当前目录
SILPHIUM_PRUNE_AFTER=168h                     # 多久没动过的会话在启动时回收，0 关闭
```

模型管理推荐用 [xylem](https://eomecon.com/zh/projects/xylem/)（本机多客户端统一接入层）。

不接模型、只排查输入输出时用 `./bin/silphium chat --echo`，它把输入原样回显（走行模式）。

## 会话

`--resume` 续最近活动过的那个会话；`--session <id>` 按 id（或唯一前缀）回到指定的那个。退出时
终端末尾会留两行：

```
会话 session:abc123「docs 分层与 Makefile」· 12 轮
续这次会话：silphium chat --session session:abc123
```

第二条可以直接复制。会话标题取第一轮用户输入的前 40 显示列；一句话都没说的会话在退出时删掉。

`silphium sessions`（或对话里的 `/sessions`）列出最近的会话：

```
 #  会话                            轮数  最后活动      状态
 1  session:abc123 docs 分层与…      12   2 小时前      活跃
 2  session:def456 向量检索调研        3   9 天前        可释放
```

超过 `SILPHIUM_PRUNE_AFTER`（默认 168h，`0` 关闭）没有活动、且从未归档的会话，在启动时自动回收：

1. 原文导出到 `var/archive/<id>.jsonl.gz`（JSONL，逐行 `seq/role/content/created_at`）
2. 让模型写一条会话摘要（存 `session.archived_summary`）与最多 3 条长期候选（进记忆，带
   `archived-session` 标签，在 `/memo` 里照常确认或作废）
3. turn 正文换成 `[已释放 2026-12-13，原 1234 字]`，会话标记归档

**turn 行不删**：`memory.source_turn`、`conversation_summary` 与 `/history` 都按 seq 引用，删行
会造悬空引用。归档后的会话仍能 `--session` 打开，`/history` 显示占位符而不是报错。

手动跑：`silphium prune`（默认 dry-run，只列不改）、`silphium prune --apply`、加
`--older-than 24h` 改窗口、`--no-summary` 跳过模型调用。

## 记忆

每轮完整对话结束后，后台用小模型抽记忆候选，不会挡住下一轮输入。确认工作靠斜杠命令：

```sh
/memo                      # 列出候选（编号、scope、类型、出处）
/adopt 2                   # 把第 2 条候选入册；相近的旧条目转为 stale
/drop 2                    # 作废第 2 条候选
/mem                       # 列出已入册的记忆
/mem --search 中文标点      # 全文检索已入册的记忆，带出处
/mem show <id>             # 看一条的详情与使用次数
/mem edit <id> <新正文>     # 改写；旧行转 stale，新行继承 pin
/mem merge <id> <id> <正文> # 手写合并多条
/mem forget <id>           # 软删，可 restore 找回
/mem restore <id>          # 撤销软删
/mem pin <id>              # 设为常驻：每轮注入，不靠检索
/mem unpin <id>            # 取消常驻
/mem stale-suggest         # 列出 30 天没被用过的
/mem tidy                  # 列出可合并的近义簇（只看不改）
/mem tidy --apply          # 真合并：每簇改写一条候选，旧条目置 stale
```

只有 `adopted` 的记忆会作为背景注入下一轮对话，并标注来源会话与轮次；候选永远不进上下文。
`pinned` 的条目每轮都在，超出预算时逐条列出被跳过的，不静默丢。

## 上下文压缩

历史超过 `SILPHIUM_CONTEXT_BUDGET`（默认 8000 tokens，按 3 字符/token 估算）时自动压缩，
顺序是：先把旧的工具输出换成一行占位（不花模型），够用就到此为止；不够再把中间段交给小模型
写一份八节摘要（当前任务 / 已完成的事 / 当前状态 / 未完成 / 关键决定 / 错误与修复 / 用户纠正 /
未验证假设），与上一版摘要滚动合并。

- 切点只落在 user / assistant 消息上，不会切进工具结果
- 原文永远留在 `turn` 表，压缩只改变「发给模型什么」
- 摘要失败有降级阶梯：换主模型重试 → 写兜底摘要 → 退回按轮数截断，任何一档都不中断对话
- 手动压缩：`/compact`，可带焦点（`/compact 聚焦认证重构`），焦点随摘要落库
- 想看原文：`/history [n]` 列最近 n 轮（默认 10），已被摘要覆盖的区间会标出来；
  模型侧对应的工具是 `search_turns`（全文/区间检索），摘要不够时它自己去捞

`SILPHIUM_COMPACT_DEBUG=1` 会把每次压缩的区间、切点、token 估算打到终端。

## 工具

模型在对话里可以调用 `exec_task`，由 heron 跑一个子任务。派发时终端显示 instruction、workdir、max_steps，问一次 `执行这次任务？[y/N/理由]`。批准后 heron 以 yolo 跑完整个任务，中间不再逐条确认；拒绝则不调用 heron，把理由作为工具结果回灌，整轮对话不失败。

`--yes` 跳过派发确认。

## 当前状态

M0–M8 已完成：骨架、模型接入、记忆抽取与增删改查、常驻通道、整理合并、上下文压缩、`search_turns` 工具与压缩前记忆沉淀、TUI 主界面（inline 模式 + 布局翻转 + 命令补全 + 输入法光标修复）、会话生命周期（按 id 恢复、列表、7 天自动回收）。0.2.1 起每轮记录注入了哪些记忆（`turn.memories` / `task_run.memories`），评估据此分出「没召回到」「召回了没用上」「用上了」三类。

> 0.2.1 起需要 `schema/0011`。未迁移的旧库会被拦下并列出缺失字段，先跑 `make schema` 再启动。

中断（模型报错、Ctrl-C）时屏幕上已经出现的半截回复会存成中断态（`turn.interrupted`）：
留在库里可查，但不进入下一轮上下文，不会被当成完整回答。Ctrl-C 会以 130 退出，并提示用 `--resume` 续会话。

设计与后续里程碑见 `docs/plan.md`，记忆与压缩的设计取舍见 `docs/memory-redesign.md`，TUI 的调研与设计见 `docs/tui-design.md`，会话的查看/恢复/回收见 `docs/sessions.md`。

## AI 辅助说明

本项目由 AI 辅助开发（代码、文档、测试）。使用时请自行检查与验证，AI 生成内容可能存在错误或不完整。

## 协议

MIT
