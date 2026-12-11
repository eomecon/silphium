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

## 当前状态

M0 骨架：echo core（把输入原样当回复，逐块发出），不接模型，没有工具、web 和 TUI。

模型报错、Ctrl-C 中断时，屏幕上已经出现的半截回复会存成中断态（`turn.interrupted`）：
留在库里可查，但不进入下一轮上下文，不会被当成完整回答。
设计与后续里程碑见 `docs/plan.md`。
