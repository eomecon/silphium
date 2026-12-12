# silphium

<p align="right">
  <img alt="简体中文" src="https://img.shields.io/badge/%E7%AE%80%E4%BD%93%E4%B8%AD%E6%96%87-%E2%9C%93-2f81f7?style=flat-square">
  <a href="docs/en/README.md"><img alt="English" src="https://img.shields.io/badge/English-%E2%86%92-6e7781?style=flat-square"></a>
</p>

[![go](https://img.shields.io/badge/go-1.27%2B-blue)](go.mod)
[![license](https://img.shields.io/github/license/eomecon/silphium)](LICENSE)

本机单用户的个人 agent：命令行里对话，内容落进 SurrealDB，可检索、可回溯。

## 能力

- **对话**：流式输出，多会话，重启不丢
- **记忆**：每轮抽候选，人工确认后入册，全文召回注入下一轮，每条可回溯到原始 turn
- **工具**：模型在对话里调用 `exec_task`，由外部执行器跑一个子任务（heron），派发时确认一次，拒绝作为工具结果回灌
- **可观测**：`task_run` 记执行终态，`run_event` 按 seq 记事件流

## 安装

### 预编译二进制（Linux / macOS）

```sh
curl -fsSL https://raw.githubusercontent.com/eomecon/silphium/main/scripts/install.sh | sh
```

脚本按 `uname` 选平台，下载同目录的 `checksums.txt` 校验 SHA-256，装到 `/usr/local/bin`
（不可写时退回 `~/.local/bin`）。交互式运行时会提示选择下载源（GitHub 或 Gitee）；
管道输入时默认 GitHub。GitHub 与 Gitee 仓库同源，GitCode 上的是同一份代码的镜像。

指定下载源或版本：

```sh
curl -fsSL https://raw.githubusercontent.com/eomecon/silphium/main/scripts/install.sh | sh -s -- --repo gitee
curl -fsSL https://raw.githubusercontent.com/eomecon/silphium/main/scripts/install.sh | sh -s -- --repo gitcode
curl -fsSL https://raw.githubusercontent.com/eomecon/silphium/main/scripts/install.sh | sh -s -- v0.1.0
```

环境变量：`SILPHIUM_INSTALL_DIR`、`SILPHIUM_VERSION`、`SILPHIUM_REPO`。`SILPHIUM_BASE_URL`
可指向镜像（需同时给 `SILPHIUM_VERSION`），脚本只认
`silphium_<version>_<os>_<arch>.tar.gz` 和 `checksums.txt` 两个文件名。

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

## 记忆

每轮完整对话结束后，后台用小模型抽记忆候选，不会挡住下一轮输入。确认工作靠斜杠命令：

```sh
/memo                 # 列出候选（编号、scope、类型、出处）
/adopt 2              # 把第 2 条候选入册；相近的旧条目转为 stale
/drop 2               # 作废第 2 条候选
/mem                  # 列出已入册的记忆
/mem --search 中文标点 # 全文检索已入册的记忆，带出处
```

只有 `adopted` 的记忆会作为背景注入下一轮对话，并标注来源会话与轮次；候选永远不进上下文。

## 工具

模型在对话里可以调用 `exec_task`，由 heron 跑一个子任务。派发时终端显示 instruction、workdir、max_steps，问一次 `执行这次任务？[y/N/理由]`。批准后 heron 以 yolo 跑完整个任务，中间不再逐条确认；拒绝则不调用 heron，把理由作为工具结果回灌，整轮对话不失败。

`--yes` 跳过派发确认。

## 当前状态

M4 第一步：审批改为按任务授权一次。M0–M3 已完成（骨架、模型接入、记忆、工具调用与任务派发）。

模型报错、Ctrl-C 中断时，屏幕上已经出现的半截回复会存成中断态（`turn.interrupted`）：
留在库里可查，但不进入下一轮上下文，不会被当成完整回答。
Ctrl-C 会以 130 退出，并提示用 `--resume` 续会话。

设计与后续里程碑见 `docs/plan.md`。

## 协议

MIT
