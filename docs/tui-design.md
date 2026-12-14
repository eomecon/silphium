# TUI 设计（M7）

调研对象：本机装着的 5 个 agent（Claude Code 2.1.341、Codex 0.177.1、Gemini CLI、opencode dev、omp 19.4.11），外加同为 Go 的 Crush。结论与证据都来自二进制里的框架指纹、仓库源码和注释，不是文档转述。

## 一、结论

**主界面走 inline（写进终端 scrollback），只有浏览类界面用 alt-screen 覆盖层。**

理由：聊天是追加式的，终端自己的 scrollback 已经是一个免费、可搜索、可复制、随窗口缩放的成熟滚动容器。一旦进 alt-screen，就要自己实现滚动、虚拟化、帧缓存、鼠标选择——Crush 为此写了 1.6 MB Go 源码（`internal/ui`），Codex 的 `codex-rs/tui` 顶层就有 4.1 MB。

而 inline 模式下，silphium 的既有优势正好都用得上：`/history` 与 `search_turns` 是取回原文的正规通道，滚动回看只是顺手的一条。

## 二、五种做法的实测

| | 语言 / 框架 | 二进制 | 界面模式 | 证据 |
|---|---|---|---|---|
| Claude Code | Bun + Ink（React） | 313 MB | **inline**：已完成消息走 Ink `<Static>` 落进 scrollback，只有输入区与流式尾重绘 | 二进制里 254 处 `Static`；alt-screen 转义 `?1049h/l` 仅 2 对，只用于覆盖层 |
| Gemini CLI | Node + Ink | 100 MB | **inline**，同上 | bundle 里 12473 处 `ink`、514 处 `Static`、147 处 `stdout.write` |
| Codex | Rust + ratatui + crossterm | 287 MB | **inline**，但自己往 scrollback 里插行 | `insert_history.rs` 头注释：*"Codex uses the terminal scrollback itself for finalized chat history, so inserting a history cell is an escape-sequence operation rather than a normal ratatui render."* |
| opencode | OpenTUI + SolidJS | 227 MB | **alt-screen 全屏**，路由 + 弹层 | `packages/tui` 0.9 MB TS；`@opentui/core`、`@opentui/keymap`、`solid-js`；`routes/{home,session}`、20+ 个 `dialog-*` |
| omp | Bun + SolidJS 自绘 | 299 MB | 自绘全屏 | `@oh-my-pi/*`、`solid-js/store`、`bun:ffi` |
| Crush | Go + bubbletea v2 + ultraviolet | — | **alt-screen 全屏** | `internal/ui/model/ui.go:4686` `v.AltScreen = true` |

规模对照（同一件事，两条路的代价）：

| | 界面源码 | 关键文件 |
|---|---|---|
| Codex | 4.1 MB（`codex-rs/tui` 顶层） | `app.rs` 1840 行、`tui.rs` 1983 行、`bottom_pane/mod.rs` 4706 行、`chatwidget.rs` 2281 行 |
| Crush | 1.6 MB（`internal/ui`） | 单一 `UI` model + `chat/`、`dialog/`、`list/`、`styles/` |
| opencode | 0.9 MB（`packages/tui/src`） | `app.tsx` 55 KB、`component/`、`routes/session/` |

三种做法里真正值得抄的不是框架，是四条结构：

1. **Codex 的 bottom pane 栈**：输入框在最下面，弹层（补全、确认、选择）从栈顶接管输入，Ctrl-C 先给栈顶消化，没人要才算中断。silphium 的派发确认、斜杠命令补全、`/mem` 列表都需要这个。
2. **Crush 的单一 model + 命令式子组件**：只有 `UI` 是 `tea.Model`，`Chat`、`List`、`Attachments` 都不是——主 model 直接调 `SetMessages()`、`ScrollBy()`。理由写在它自己的 `internal/ui/AGENTS.md`：嵌套 Elm 循环会让消息路由和焦点判断变成一团。同一条还禁了三件事：`Update` 里不许做 IO、`Cmd` 里不许改状态、`View` 里不许做重活。
3. **Codex 的 commit tick**：流式文本不逐字重绘，按队列压力分批把"已稳定的行"结算成 history cell 再一次性插入（`streaming/commit_tick.rs`、`chunking.rs`）。逐 token 重绘在大回答上会明显掉帧。
4. **opencode 的 mount budget**：transcript 按"渲染条目数"算预算而不是行数（`routes/session/mount-budget.ts`）——折叠的组按 1 条计，展开才按子项算。这是全屏模式必须付的账，inline 模式省掉了。

## 三、silphium 的做法

### 3.0 框架

**用 bubbletea v2，跟 Crush 是同一套框架**（`charm.land/bubbletea/v2` v2.2.0 + `charm.land/lipgloss/v2` + `charm.land/bubbles/v2`，本机 module cache 里都有）。表里 Crush 那行的「alt-screen 全屏」不是 bubbletea 的属性，是它自己选了全屏：

```go
// crush internal/ui/model/ui.go:4686
func (m *UI) View() tea.View {
	var v tea.View
	v.AltScreen = true        // ← 全屏是这么来的，不是框架强加
```

v2 里 alt-screen 是 `View` 的字段，**不设它就是 inline**——同一份 bubbletea、同一个 `Init/Update/View`，区别只在收尾时那一行字段和「历史用 `tea.Println` 还是自己画」。

**入口策略：只有一个 `silphium chat` 子命令**，界面由 TTY 探测决定——stdin 与 stdout 都通过 `term.IsTerminal`（`github.com/charmbracelet/x/term`，ioctl，不是 `os.ModeCharDevice`：`/dev/null` 也是字符设备）就起 TUI，任一侧不是（管道、重定向、CI）就走 `cli.App.Chat` 的行模式，`--plain` 强制行模式。两个分支共用同一份 flag 与同一个 `wireModel`，界面不会改变一轮对话的含义。

已实测（`/tmp/bt-inline-cnfT`，pty 跑 3 轮，90×24）：不设 `AltScreen` + 每轮结束 `tea.Println("[历史] …")`，输出是

```
── 活区（每帧重绘）──
你>
[历史] 第 1 轮完整回答已结算
[历史] 第 2 轮完整回答已结算
[历史] 第 3 轮完整回答已结算
── 活区（每帧重绘）──
你>
```

三行历史各出现一次、留在终端里；活区在下方重绘。`bytes=434`，没有整屏重画。这就是 M7 想要的形态。

### 3.1 渲染

- 主界面 **inline**：`tea` 程序不设 `AltScreen`。用户行在提交时写进 scrollback；一轮结束时把回答（助手全文 + 工具行）用 `tea.Println` 一次性写进 scrollback；滚动、复制、搜索、窗口缩放全部交给终端。
- **布局策略**：输入框在顶部，状态行、流式尾巴、审批提示依次在下方。光标 Y 偏移为零——输入框在活区第一行，textarea 报告的 cursor 直接就是终端光标位置，不需要额外偏移。
- **用户行立即进 scrollback**：按 Enter 时先 `tea.Println("你> …")`，再启动这一轮。等结算才打印会让「已发送、正在等回答」这段时间看起来像什么都没发生——模型慢或卡住时尤其明显。回答块在结算时单独打印一次，不重复用户行。
- 活区（只有这几行重绘）：输入框、状态行（模型、token 估算、压缩状态）、流式尾巴（最多 12 行）、审批提示。
- **命令补全**：输入 `/` 开头时弹出补全列表（在输入框与状态行之间），上下箭头选择、Tab/Enter 补全、Esc 关闭。前缀匹配，最多显示 10 条，超出滚动。
- **alt-screen 只给三个界面**：`/history` 分页浏览、`/mem` 列表、`/compact` 报告。退出覆盖层回到主界面，scrollback 不受影响。
- 颜色、边框用 lipgloss，不做整屏背景——inline 模式下刷背景色会和终端已有内容打架。

### 3.2 模块

```
internal/transport/tui/
  app.go           单一 tea.Model：状态、布局、消息路由（照 Crush 的做法，不嵌套）
  writer.go        io.Writer → tea.Msg：把 core 的 delta 按 50 ms 合并成一条流式消息
  live.go          活区：输入框（顶部）+ 状态行 + 流式尾巴（最多 12 行）+ 审批提示
  completions.go   斜杠命令补全：前缀匹配、上下选择、Tab/Enter 补全、Esc 关闭
  history.go       已完成轮的排版：一轮只渲染一次，整块 Println 进 scrollback
  approval.go      派发确认：ApprovalRequest 往返，Update 只入栈不等待
  keys.go          快捷键表（一处定义）
  status.go        状态词：空闲 / 思考中 / 执行任务 / 等确认 / 压缩中
  style.go         lipgloss 样式（只上色，不铺背景）
```

`cli` 包保留，行模式仍走它；TUI 是 `silphium chat` 在真终端下的那个分支，两个界面共用一个 `core`。M7 的验收本来就是"换界面时 core 一行不改"，`core.Chat` 现在只吐 `<-chan core.Event`，这一点已经成立。

M7a 已按这个结构落地：`cli.App` 多了三个薄包装 `Turn` / `Command` / `OpenSession`
（第三个是因为 `/compact` 与 `search_turns` 都读 `App.SessionID`，TUI 自己开会话时得写回），
`cmd/silphium` 里模型接线抽成 `wireModel`，TUI 与行模式共用，避免两端口径漂移。

### 3.3 事件接线

`core` 已有的事件够用，不需要动 core：

| core.Event | TUI 处理 |
|---|---|
| `run.start` | 状态行进"思考中"，清空流式缓冲 |
| `text.delta` | 追加到缓冲；**不立即重绘**，由 30–60 ms 的 tick 统一刷新 |
| `tool.call` | 活区插一行 `⟳ recall_memory …`（结束前显示旋转） |
| `tool.result` | 该行改成结果摘要，折叠成一行 |
| `memory.pinned_skipped` | 状态行标一个 `记忆: 超预算 N 条`，`/mem` 覆盖层里看明细 |
| 提交（Enter） | 用户行 `tea.Println` 进 scrollback，然后启动这一轮 |
| `run.end` | 把回答 `tea.Println` 进 scrollback，清空活区（用户行已在提交时打印，不重复） |
| `error` | 活区显示错误行 + 可达性提示，不进 scrollback 的正文流 |

### 3.4 审批不阻塞

现在 CLI 的 `approve` 是同步读一行（`internal/transport/cli/tools.go:28`）。TUI 里必须改成往返：

```go
// approve 在 tools.Registry 眼里仍是一个同步函数，内部发消息给 Program 并等答复。
func (a *App) approve(ctx context.Context, ap tools.Approval) (tools.Decision, error) {
    reply := make(chan tools.Decision, 1)
    a.program.Send(approvalRequest{approval: ap, reply: reply})  // 从任意 goroutine 投递是安全的
    select {
    case d := <-reply:  return d, nil
    case <-ctx.Done():  return tools.Decision{Reason: "已取消"}, nil
    }
}
```

要点：`approve` 跑在 core 的 goroutine 上，**不能在 `Update` 里等它**；`Update` 只负责把请求压进 bottom pane 栈，用户按键后往 `reply` 写一次。`--yes` 时 `approve` 为 nil，这条路径不触发。

### 3.5 明确不做

- 不做鼠标选择/拖选复制（终端自己有）
- 不做 transcript 虚拟化（inline 模式下 scrollback 已经托管了历史）
- 不做分屏、侧栏、文件树（那是 IDE 的活）
- 不引入 ultraviolet/自绘 ScreenBuffer（Crush 的混合渲染是为了全屏布局，inline 用不上）

## 四、里程碑

- **M7a**（已完成）：inline 主界面、流式 + 工具行、审批往返、状态行、`/exit`。用户行在提交时
  Println 进 scrollback，回答在结算时单独 Println；流式 delta 按 50 ms 合并（2000 字回答 ≤40 帧）；审批 `ApprovalRequest`
  往返，拒绝带理由；Ctrl+C 运行中只取消本次 run。验收见 `internal/transport/tui/*_test.go`
  与 `scripts/test-m7a-tui-pty.py`（tmux 真跑，检查 scrollback 每轮只出现一次、原始字节里没有
  整屏清空、两条审批路径）。
- **M7b**（顺手）：`/history`、`/mem`、`/compact` 三个覆盖层；斜杠命令补全；快捷键帮助。
- **M7c**（可选）：主题、token 用量条、`/mem tidy` 的并排对比视图。

## 五、风险

1. **deltas 太碎导致闪烁**：必须 tick 节流；否则中文流式每字一次全屏重绘。测法：一次 2000 字回答，记录重绘次数（目标 < 40 次）。
2. **滚动中插入内容**：用户正往上翻时来了一轮新消息，`tea.Println` 会把视口顶走。缓解：检测滚动位置，用户不在底部时不自动插入，状态行提示"有新消息"。
3. **窄终端**：中文宽度按 `runewidth` 算，不要用 `len()`；表格类输出在 < 60 列时退化成竖排。
4. **inline 与 alt-screen 切换的键盘模式**：进覆盖层要 push 一组键盘模式，退出 pop（Codex 在 `tui/alternate_screen.rs` 里专门处理这个，注释就是讲踩过的坑）。M7b 做覆盖层时照做。
