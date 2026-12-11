# heron 作为执行层：现状与接入方案

记录日期 2026-12-12。状态：**只记录，不改造**。heron 仓库 `github.com/eomecon/heron`。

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

目标：silphium 能执行简单任务，先不做交互式工具调用。

1. 新子命令 `silphium run "<任务>"`：
   - 参数：`--workdir`（必填，缺省当前目录）、`--model`、`--max-steps`、`--mode yolo|confirm`、`--dry-run`。
   - 直接调用 `heron.Run`，`OnEvent` 逐条打到终端。
   - 先只支持 `Local` 环境；docker 留给后面。
2. 事件落库：把 `Event{Kind, Detail}` 写进已有的 `run_event` 表（表建好了但一直没写入），字段：`run, seq, kind, detail`。这一步让执行过程可查，也为以后搬远端做准备。
3. 与对话的关系：`run` 是独立子命令，不接进 `chat`。`chat` 里想触发执行，以后再加工具调用（那是 M4）。
4. 依赖：silphium 的 `go.mod` 加 `github.com/eomecon/heron`（本地 replace 到 ../heron，等 heron 发 tag 再换版本）。

验收：在一个临时 git 仓库里 `silphium run "把这个仓库的 README 补一句构建说明"`，能看到逐条 bash 执行、结束后 `run_event` 里有完整记录。

## 六、以后才做的 heron 改造（不着急）

按性价比排序，等真有第二个消费者或痛了再做：

1. `OnEvent` 结构化 + 可落盘：加 `Step / ActionID / ExitCode / Cost / TraceID`，允许传 writer。
2. 工作区生命周期：docker 挂载、结束后保留、支持 resume。
3. 补 `docs/library-gap.md` 里那四个：`Limits(MaxCost, WallTime)`、`Whitelist`、`SystemTemplate`、`Environment.Env`。

## 七、待定

- `run` 的审批：默认 yolo 还是 confirm？在 CLI 里 confirm 需要终端交互，非交互场景要提供 `--yes`。
- 一次 `run` 算不算一条记忆来源？按 plan.md 第六节，只有对话轮次进记忆；执行记录要不要也抽取，等 M2 跑一段再定。
