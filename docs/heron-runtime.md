# heron 作为执行层：现状与接入方案

记录日期 2026-12-12。状态：**只记录，不改造**。heron 仓库 `github.com/eomecon/heron`。

本文只写执行层：heron 的现状与缺口、聊天派发的接入细节、heron 自身要改什么。表结构、接口签名、里程碑与验收在 [plan.md](plan.md)，不在这里重复。

## 一、heron 是什么

mini-swe-agent v2 的 Go 实现：一个 bash 工具、一个循环。M1–M4 已完成，单任务、三种动作协议、两种传输、docker 沙箱、SWE-bench 批量跑分可用。

对外只有一个入口：`heron.Run(ctx, Task{Instruction, Workdir}, Options{...})`。

## 二、现有执行能力

| 能力 | 位置 | 备注 |
| --- | --- | --- |
| 单任务循环 | `internal/flow`、`internal/agent` | 含步数/成本/时间限额、连续格式错误容忍、中断状态 |
| 三种动作协议 | `internal/action` | toolcall / text（围栏块 + 正则）/ responses |
| 执行环境 | `internal/env` | `Local` 直跑宿主机；`Docker` 每任务起一个容器 `docker run -d --rm <image> sleep 2h`，`docker exec` 执行，`Close` 删除 |
| 审批 | `Options.Mode` + `Confirm(ctx, Action)` | `ModeConfirm` 且 `Confirm == nil` 时在发第一个模型请求前就失败，不静默退化成 yolo |
| 事件 | `OnEvent(Event{Kind, Detail})` | 同步回调，六种 Kind 加一个 done 汇总 |
| 批量跑分 | `internal/bench` | SWE-bench |
| 库化 | `heron.go` | `Message` 用 map 暴露，外部模块可自写 `Client` |

## 三、作为 runtime 缺的七件事

1. 没有任务入口：只能被同进程调用，没有 intake / claim / lease / 幂等键，进程崩了运行中的任务没有归属者。
2. 事件不可持久化：同步回调、只有 Kind 和一段人读文本，没有结构化字段与 trace id，崩溃后不可回放、无法远程消费。
3. 没有 checkpoint：上下文只在内存，trajectory 是结果不是状态，不能从第 N 步继续。
4. 工作区随容器消失：`docker run --rm`，默认无挂载，`RunArgs` 可加但没有工作区生命周期。对 SWE-bench 无所谓（只要 patch），对 runtime 致命。
5. 没有权限分级：只有命令行白名单（待加），没有 read / write / exec / net 的能力区分。
6. 没有配额：无 CPU / 内存 / 磁盘 / 进程数限制，只有容器 TTL。
7. 没有并发模型：一进程一任务，容器不复用不池化。

## 四、定位

heron 是 **executor**，不是 runtime：

```
runtime（外壳）：task intake → lease → 事件日志 → workspace 生命周期 → 配额 → 产物
      └── executor：heron.Run(ctx, Task{Instruction, Workdir}, Options{Mode, Confirm, MaxSteps})
```

已经做对的四点直接可用：`Client` 接口换 provider、`Mode` 的 fail-fast 语义、`flow` 的中断状态可映射成 dispatch 终态，以及 `Confirm` 回调（silphium 现在不用它做逐条审批，见第五节）。

## 五、接入（M3 已完成，未改造 heron）

目标：在对话里就能派发执行，不做独立子命令。用户在 chat 里说"把这个仓库的 README 补一句构建说明"，模型自己决定调用执行工具，过程与结果都在对话里。

工具形态取"子任务"，不取"单条命令"：

- 单条命令（`exec(cmd)`）等于把 silphium 自己变成 agent loop，heron 的轨迹、限额、审批、跑分全部用不上。
- 子任务（`task(instruction, workdir)`）复用 `heron.Run` 的整套执行能力，silphium 的 core 只负责对话与派发。

做了什么（接口与里程碑在 plan.md，这里只记执行层细节）：

1. `internal/llm` 支持 tool calling：请求带 `tools`，流式 `tool_calls` 按 index 累积，能回传 `role=tool` 的消息。
2. `internal/core` 的对话循环加工具轮：模型返回 tool_calls → 执行 → 结果作为 tool 消息回灌 → 继续，最多 6 轮。
3. `internal/tools`：
   - `exec_task` 工具，参数 `{instruction, workdir?, max_steps?}`，内部调 `heron.Run`。workdir 必须在 `SILPHIUM_EXEC_ROOT` 内，默认当前目录。
   - `OnEvent` 写进 `run_event`（字段见 plan.md 第四节）。heron 事件映射到 `run_event.type` 只用 `tool.call` / `tool.result`，heron 的 `Event.Kind` 放进 `payload.kind`：assistant → `tool.call`（带命令文本），tool → `tool.result`（带输出），exit → `tool.result`（带 heron 的退出状态），system / user / done 不落。派发被拒另写一条 `type=error`（见第 4 条），不属于这个映射。
   - 工具结果只回灌一段有界摘要（退出状态、执行器的说明、最后一条命令的输出，各截断 2000 字符），不把整段轨迹塞进上下文。
4. 审批：派发时在工具边界确认一次。终端显示 instruction、workdir、max_steps，问 `执行这次任务？[y/N/理由]`。批准后 heron 用 `yolo` 跑完整个任务，中间不再询问任何命令；拒绝则不调用 heron，把"用户拒绝这次执行：<理由>。可以修改 instruction 或改用别的办法。"作为工具结果回灌，整轮对话不失败。拒绝也留痕：写一条 `aborted` 的 `task_run` 和一条 `type=error` 的 run_event（payload 里 `kind=dispatch` 带理由）。`--yes` 跳过派发确认。
5. 依赖：`go.mod` 加 `github.com/eomecon/heron v0.0.1`，本地 `replace` 到 `../heron`，等 heron 发新 tag 再换版本。

验收结果（`scripts/test-m3-e2e.sh` 非交互，证据写 `var/e2e/`）：临时 git 仓库里让模型改 README。第一次派发被拒（理由要求只追加一行），模型改 instruction 后第二次派发获准，整个任务 yolo 跑完；全程 2 次派发确认，README 只多一行；拒绝留下一个 aborted 的 `task_run`（run_event 里 `kind=dispatch`），跑完的那条是 done；`run_event` 每个 run 的 seq 从 1 连续。

### 接入时踩的坑

首次真网关验收实际没通过（`exec_task` 每次都失败），五处都是离线测试用假 Runner 盖不住的：

| 坑 | 现象 | 修法 |
| --- | --- | --- |
| heron 要求 Token 非空 | `SILPHIUM_API_KEY` 未设时 heron 拒绝启动 | 空 token 用占位常量；本地网关忽略 Authorization |
| `DEFINE FIELD IF NOT EXISTS` 对已存在字段静默跳过 | 0003 想放开 `run_event.type` 的 ASSERT，没生效 | 0004 用 `OVERWRITE` 重写；`doctor` 目前查不出这种过期 |
| payload 以 `[]byte` 写入 | SurrealDB 拒收 | 转成 object 再写 |
| 管道输入下确认框读不到输入 | 确认框和对话循环各开一个输入源 | 共用同一个 reader |
| 任务成功时 `Result.Output` 为空 | 模型把空结果当"什么都没发生"，反复试探到轮数用尽 | 回灌有界摘要而不是只回 `Output` |

### 接入后暴露的问题

- **确认次数**：M3 按命令确认时，改一行 README 要确认 23 次，不可用；M4 第一步改成任务级授权一次（见第五节），逐条确认与 `ConfirmRejected` 的转换路径已删除。
- **没有沙箱**：heron 的 `Local` 环境直接跑在宿主机，命令不受限、继承环境变量，默认工作目录是启动目录。`SILPHIUM_EXEC_ROOT` 只约束 `workdir` 参数，不约束命令本身（`cd` 到别处照样跑）。
- 事件与终态写失败仍静默；`run_event` 没有逐条命令的退出码；模型不知道可用 workdir 有哪些。


## 六、以后才做的 heron 改造（不着急）

按性价比排序，等真有第二个消费者或痛了再做：

1. `OnEvent` 结构化 + 可落盘：加 `Step / ActionID / ExitCode / Cost / TraceID`，允许传 writer。
2. 工作区生命周期：docker 挂载、结束后保留、支持 resume。
3. 补 `docs/library-gap.md` 里那四个：`Limits(MaxCost, WallTime)`、`Whitelist`、`SystemTemplate`、`Environment.Env`。

## 七、待定

- 一次 `exec_task` 算不算一条记忆来源？**已定**：算，但只抽"结论"（改了什么、最终状态），不抽过程；出处指向 `task_run`。规则与实现见 [memory-redesign.md 3.3](memory-redesign.md)。
