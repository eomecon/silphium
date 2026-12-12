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

已经做对的四点直接可用：`Confirm` 回调当审批门、`Client` 接口换 provider、`Mode` 的 fail-fast 语义、`flow` 的中断状态可映射成 dispatch 终态。

## 五、接入方案（下一步，暂不改造 heron）

目标：在对话里就能派发执行，不做独立子命令。用户在 chat 里说"把这个仓库的 README 补一句构建说明"，模型自己决定调用执行工具，过程与结果都在对话里。

工具形态取"子任务"，不取"单条命令"：

- 单条命令（`exec(cmd)`）等于把 silphium 自己变成 agent loop，heron 的轨迹、限额、审批、跑分全部用不上。
- 子任务（`task(instruction, workdir)`）复用 `heron.Run` 的整套执行能力，silphium 的 core 只负责对话与派发。

要做的事：

1. `internal/llm` 支持 tool calling：请求带 `tools`，响应解析 `tool_calls`（当前只解 `delta.content`），并能回传 `role=tool` 的消息。这是整件事的前提，没有它就没有"派发"。
2. `internal/core` 的对话循环加工具轮：模型返回 tool_calls → 执行 → 结果作为 tool 消息回灌 → 继续，直到模型不再调用工具。设最大工具轮数，防止打转。
3. 新增 `internal/tools`（新包）：
   - `exec_task` 工具，参数 `{instruction, workdir?, max_steps?}`，内部调 `heron.Run`。
   - `OnEvent` 写进 `run_event`（字段见 plan.md 第四节）。`type` 只用 `tool.call` / `tool.result`，heron 的 `Event.Kind` 放进 `payload.kind`：assistant → `tool.call`（带命令文本），tool → `tool.result`（带输出），exit → `tool.result`（带 heron 的退出状态），system / user / done 不落。终端上以执行块展示：命令、输出、退出状态。
   - 工具结果只回灌一段有界摘要（退出状态、执行器的说明、最后一条命令的输出），不把整段轨迹塞进上下文。只回 `Result.Output` 不够：heron 的 submission 只是完成标记之后的文本，常常为空，模型会把空结果当成"什么都没发生"。执行本身归属于 `task_run`（plan.md 第四节），工具调用结束写终态。
4. 审批：`Mode` 用 `confirm`，`Confirm` 回调接到 CLI 的 y/n 提示；拒绝时**不 abort 任务**，而是把"用户拒绝 + 理由"作为工具结果回灌，让模型自己改方案。这条和 heron 现有的 abort 语义不同，需要工具层处理。
5. 依赖：`go.mod` 加 `github.com/eomecon/heron`，本地 `replace` 到 `../heron`，等 heron 发 tag 再换版本。

接入层的验收（里程碑验收在 plan.md M3，不在此重复）：拒绝一次后模型换方案而不是整轮作废；`run_event` 里能看到每一步的 kind 与输出；`exec_task` 失败时工具结果是可读的失败原因而不是栈。


## 六、以后才做的 heron 改造（不着急）

按性价比排序，等真有第二个消费者或痛了再做：

1. `OnEvent` 结构化 + 可落盘：加 `Step / ActionID / ExitCode / Cost / TraceID`，允许传 writer。
2. 工作区生命周期：docker 挂载、结束后保留、支持 resume。
3. 补 `docs/library-gap.md` 里那四个：`Limits(MaxCost, WallTime)`、`Whitelist`、`SystemTemplate`、`Environment.Env`。

## 七、待定

- 审批粒度：每条命令确认太烦，按"每次派发的第一个危险命令"确认还是按任务级授权一次，等真用过再定。
- 一次 `exec_task` 算不算一条记忆来源？按 plan.md 第六节，只有对话轮次进记忆；执行记录要不要也抽取，等 M2 跑一段再定。
