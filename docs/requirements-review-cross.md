# 需求文档交叉校验报告

**校验人**：交叉校验 Worker（独立审查）
**日期**：2026-12-23
**审查范围**：`requirements.md`、`gateway-design.md`、`service-management-plan.md`、现有代码

---

## 总体评分：6.5 / 10

需求文档覆盖了核心功能点，结构清晰，实现计划可行。但存在若干内部矛盾、与现有代码的脱节、以及未充分讨论的安全/边界问题，需要在实现前解决。

---

## 发现的问题（按严重程度排序）

### 🔴 严重问题（必须修复）

#### 1. 端口号内部矛盾（gateway-design.md）

`gateway-design.md` 中端口号存在严重不一致：

| 位置 | 端口 |
|------|------|
| 架构图（第 19 行） | `:8080` |
| 默认配置（第 77 行） | `20188` |
| 客户端连接示例（第 102-108 行） | `20188` |
| 配置文件示例（第 117 行） | `20188` |
| chat 集成示例（第 932-955 行） | `:8080` |
| 开发环境示例（第 967 行） | `:8080` |
| Docker 示例（第 989 行） | `EXPOSE 8080` |

`requirements.md` 和 `service-management-plan.md` 一致使用 20188，但 `gateway-design.md` 的架构图和多个代码示例使用 8080。如果实现者参照 gateway-design.md 的代码片段，会写出错误端口。

**建议**：全局统一为 20188，修正 gateway-design.md 中所有 8080 的引用。

#### 2. 压缩功能与现有 compact 包的关系完全未说明

现有代码库中 `internal/compact/` 包（~847 行 + 674 行测试）已实现：
- **工具输出截断**（`DefaultToolStubRunes = 1500`，`DefaultToolKeepTurns = 4`）
- **结构化摘要**（8 段式摘要，使用小模型）
- **轮次截断**（fallback 机制）

需求文档中 `internal/compress/` 包 proposed 的功能（按类型压缩工具输出：lines/json/code/prose）与现有 `internal/compact/` 的工具输出截断功能**功能重叠但策略不同**：

| 维度 | 现有 `compact/` | 提议 `compress/` |
|------|-----------------|------------------|
| 位置 | 在 silphium chat 内部 | 在 gateway 代理层 |
| 策略 | 统一截断为 stub（1500 字符） | 按类型智能压缩（保留头尾/错误/匹配行） |
| 触发 | 上下文超 token 预算时 | 每个请求实时处理 |
| 模型依赖 | 需要小模型做摘要 | 无模型依赖（规则式） |

**问题**：
- 两者同时启用时行为如何？Gateway 压缩后 compact 还会再压缩一次吗？
- 用户是否会困惑于两套压缩机制？
- 需求文档完全没有提及 `internal/compact/` 的存在，像是从零设计。

**建议**：
- 在需求文档中明确说明与现有 `compact/` 的关系
- 明确两种压缩的交互策略（互斥？叠加？gateway 压缩后 compact 是否还需要？）
- 考虑是否可以将 `compress/` 的规则式压缩作为 `compact/` 的一种截断策略复用

#### 3. 数据目录迁移未说明

现有 Makefile 使用 `var/data/silphium.db`（项目目录内相对路径）存储 DB 数据。需求文档规划 `~/.silphium/db/data/` 作为新数据目录。

**问题**：
- 现有用户升级后，数据目录完全不同
- 没有迁移方案或说明
- `make db` 和 `silphium db start` 将使用不同的数据目录，导致数据割裂

**建议**：
- 添加迁移章节：如何从 `var/data/` 迁移到 `~/.silphium/db/`
- 或者保持兼容：默认仍用项目目录，`~/.silphium/` 仅用于服务管理元数据（PID、日志）
- 至少在文档中说明这个变化

#### 4. BurntSushi/toml 依赖未评估

`service-management-plan.md` 的 `internal/service/config.go` 使用 `github.com/BurntSushi/toml`，但该依赖**不在当前 go.mod 中**。

**建议**：
- 明确需要新增的依赖列表
- 评估是否可以使用标准库（Go 1.27 仍无标准库 TOML，但可以考虑更轻量的替代方案或 JSON 配置）
- 或者使用已有的依赖解析 TOML（检查 surrealdb.go 是否间接引入）

---

### 🟡 中等问题（建议修复）

#### 5. PID 文件竞争条件

PID 文件操作（读-检查-写）没有任何锁机制。如果两个 `silphium gateway start` 同时执行：

```
进程 A: 读 PID 文件 → 不存在
进程 B: 读 PID 文件 → 不存在
进程 A: 写入 PID = A
进程 B: 写入 PID = B  ← 覆盖 A 的 PID
```

结果：进程 A 成为孤儿进程，无法通过 `stop` 命令停止。

**建议**：
- 使用 `flock` 或 `fcntl` 文件锁
- 或使用原子操作：先创建临时文件再 `os.Rename`
- 或在 PID 文件中记录启动时间戳，启动时验证

#### 6. `isRunning` 的跨平台问题

需求文档约束"跨平台兼容（macOS、Linux、Windows）"，但实现代码使用 `syscall.Signal(0)` 检查进程存活，这在 Windows 上不可用。

`service-management-plan.md` 在风险章节提到了这一点但没有给出解决方案。

**建议**：
- 提供 `process_unix.go` 和 `process_windows.go` 的构建标签分离
- Windows 使用 `os.FindProcess` + `OpenProcess` 检查
- 或第一版明确声明仅支持 Unix，Windows 后续支持

#### 7. DB reload 行为未定义

`silphium db reload` 向 SurrealDB 发送 SIGHUP，但：
- SurrealDB 是否处理 SIGHUP？文档未说明
- 如果 SurrealDB 忽略 SIGHUP，`reload` 命令会误导用户

**建议**：
- 验证 SurrealDB 对 SIGHUP 的实际行为
- 如果不支持，要么移除 `db reload` 子命令，要么改为重启 DB

#### 8. schema 命令的工作目录问题

`service-management-plan.md` 中 `applySchema` 使用：
```go
files, err := filepath.Glob("schema/*.surql")
```

这是相对路径，依赖于当前工作目录。但 Makefile 使用 `$(CURDIR)/schema/*.surql`（绝对路径）。

如果用户在 `~` 目录运行 `silphium db schema`，将找不到 schema 文件。

**建议**：
- Schema 文件应嵌入二进制（现有 `embed.go` 已做此事）
- 或从可执行文件位置推导 schema 路径
- 或在配置中指定 schema 目录

#### 9. 自动依赖的边界情况

`gateway start` 自动启动 DB 的设计有以下边界情况未讨论：

1. **停止顺序**：用户先 `gateway stop` 再 `db stop`，还是 `db stop` 会自动停止 gateway？
2. **DB 崩溃**：DB 崩溃后 gateway 仍在运行，自动重启 DB 的逻辑在哪里？
3. **手动启动 DB**：用户手动 `db start` 后，`gateway start` 检测到 DB 已运行，但 DB 配置可能与 gateway 期望的不同
4. **循环依赖**：如果 `db start` 将来也需要 gateway（例如健康检查），会形成循环

**建议**：
- 明确文档化：`db stop` 不会自动停止 gateway，但 gateway 会报告 DB 不可用
- 考虑添加 `silphium start`（同时启动两者）和 `silphium stop`（同时停止两者）

---

### 🟢 轻微问题（可选修复）

#### 10. 配置文件中的 `~` 展开

Gateway 配置示例中：
```toml
[log]
file = "~/.silphium/gateway/gateway.log"
```

TOML 解析器不会自动展开 `~`。代码中需要手动处理。

**建议**：在配置加载代码中明确处理 `~` 前缀。

#### 11. daemonize 实现的文件描述符泄漏

`service-management-plan.md` 的 `Daemonize` 函数：
```go
f, err := os.OpenFile(logFile, ...)
cmd.Stdout = f
cmd.Stderr = f
go cmd.Wait()
```

文件 `f` 在 `Daemonize` 返回后没有关闭（由子进程继承），但父进程也持有这个文件描述符。

**建议**：在父进程中 `f.Close()`，或在子进程中使用 `os.O_APPEND` 确保日志不冲突。

#### 12. 测试计划不够具体

测试计划列出了要测试的模块，但缺少：
- 并发启动/停止的压力测试
- 信号处理的集成测试（SIGTERM 后 PID 文件是否清理）
- 配置优先级的自动化测试（env > config > default）
- 压缩功能的端到端测试用例（什么样的输入产生什么样的输出）

**建议**：为每个测试类别写出具体的测试用例名称。

#### 13. 时间估算偏乐观

- `gateway-design.md`：Phase 1-4 共 4-6 周
- `service-management-plan.md`：11 天

考虑到需要处理 PID 锁、跨平台、配置优先级、与现有 compact 的集成、数据迁移等问题，11 天偏紧。

**建议**：更现实的估算是 15-20 天（含测试和文档）。

---

## 改进建议汇总

1. **统一端口号**：全局搜索替换 8080 → 20188
2. **说明与 compact 的关系**：新增章节说明两种压缩的定位和交互
3. **数据迁移方案**：说明从 `var/data/` 到 `~/.silphium/db/` 的迁移路径
4. **PID 文件锁**：使用 flock 或原子写入防止竞争
5. **跨平台策略**：明确第一版支持范围，使用 build tags 分离平台代码
6. **验证 SurrealDB SIGHUP**：确认 reload 是否有效
7. **Schema 嵌入**：利用现有 embed.go 机制，不依赖工作目录
8. **明确自动依赖边界**：文档化停止顺序和故障处理
9. **新增依赖清单**：列出所有需要新增的 go.mod 依赖
10. **细化测试用例**：从模块列表细化到具体用例

---

## 与 Codex Worker 可能不同的观点

作为交叉校验 Worker，我的审查角度可能不同于 Codex Worker：

1. **更关注文档间一致性**：我重点对比了三份文档的内部矛盾（端口号、数据目录），Codex 可能更关注单份文档的完整性。

2. **更关注与现有代码的兼容性**：我发现了 `compact/` vs `compress/` 的功能重叠和数据目录迁移问题。Codex 可能更关注新功能的实现细节。

3. **更保守的安全视角**：我对 PID 文件竞争、信号处理、文件描述符泄漏等问题更敏感。Codex 可能认为这些是"后续优化"。

4. **对时间估算更悲观**：基于现有代码的复杂度（main.go 775 行、store.go 859 行、compact.go 847 行），我认为 11 天偏紧。Codex 可能更乐观。

5. **对"自动依赖"设计更谨慎**：我认为 `gateway start` 自动启动 DB 是一个需要仔细设计的特性，而非简单的 `if !running { start() }`。Codex 可能认为这很简单。

---

## 结论

需求文档可以作为实现起点，但需要在上述严重问题解决后再开始编码。特别是：
- 端口号矛盾必须立即修复（否则实现者会困惑）
- compact/compress 关系必须明确（否则两套机制会冲突）
- 数据目录迁移必须规划（否则现有用户无法升级）

建议先更新文档，再开始实现。
