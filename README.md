# silphium

本机单用户的个人 agent：命令行里对话，内容落进 SurrealDB，可检索、可回溯。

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

连接参数用 flag 或环境变量给（`--endpoint`、`--user`、`--pass`、`--ns`、`--db`，
对应 `SILPHIUM_ENDPOINT`、`SILPHIUM_USER`、`SILPHIUM_PASS`、`SILPHIUM_NAMESPACE`、
`SILPHIUM_DATABASE`）。默认连本机 `ws://127.0.0.1:8000`，ns `silphium`，db `main`。

`chat` 默认走模型（OpenAI 兼容接口）：

```sh
SILPHIUM_BASE_URL=http://127.0.0.1:10178/v1   # 默认值
SILPHIUM_MODEL=xylem-auto-1.1                 # 默认值
SILPHIUM_API_KEY=                             # 可选，有就发 Bearer
SILPHIUM_TIMEOUT=120s
SILPHIUM_MAX_TURNS=20                         # 回放到上下文里的最近轮数
SILPHIUM_EXTRACT_MODEL=deepseek-v4.1-flash    # 抽取记忆用的小模型（默认值）
SILPHIUM_EXEC_ROOT=/path/to/project          # exec_task 能操作的目录范围，默认当前目录（可选）
```

不接模型、只排查输入输出时用 `./bin/silphium chat --echo`，它把输入原样回显。

每轮完整对话结束后，后台用小模型抽记忆候选，不会挡住下一轮输入。确认工作靠斜杠命令：

```sh
/memo                 # 列出候选（编号、scope、类型、出处）
/adopt 2              # 把第 2 条候选入册；相近的旧条目转为 stale
/drop 2               # 作废第 2 条候选
/mem                  # 列出已入册的记忆
/mem --search 中文标点 # 全文检索已入册的记忆，带出处
```

只有 `adopted` 的记忆会作为背景注入下一轮对话，并标注来源会话与轮次；候选永远不进上下文。

## 当前状态

M2 记忆：抽取候选、人工确认、全文召回注入、每条可回溯到原始 turn。
追加进 M1 的对话能力之上，仍然没有工具、web 和 TUI。

模型报错、Ctrl-C 中断时，屏幕上已经出现的半截回复会存成中断态（`turn.interrupted`）：
留在库里可查，但不进入下一轮上下文，不会被当成完整回答。
Ctrl-C 会以 130 退出，并提示用 `--resume` 续会话。
设计与后续里程碑见 `docs/plan.md`。
