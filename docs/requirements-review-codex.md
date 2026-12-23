# Silphium 服务管理需求文档校验报告

**校验人**: Codex Worker
**日期**: 2026-12-23
**校验范围**: requirements.md, gateway-design.md, service-management-plan.md

---

## 评分总览

| 维度 | 评分 (1-10) | 说明 |
|------|:-----------:|------|
| 完整性 | **7** | 核心功能覆盖良好，但存在若干遗漏 |
| 一致性 | **5** | 文档间存在端口号冲突和重复实现 |
| 可实现性 | **7** | 主体方案可行，但跨平台和部分技术细节需补充 |

---

## 一、完整性检查

### ✅ 已覆盖

| 功能 | 状态 | 备注 |
|------|:----:|------|
| DB start/stop/status/restart/reload/schema | ✅ | 6 个子命令全部覆盖 |
| Gateway start/stop/status/restart/reload | ✅ | 5 个子命令全部覆盖 |
| 自动依赖（gateway start → db start） | ✅ | 10 秒超时，WebSocket 就绪检测 |
| 压缩功能需求 | ✅ | 4 种内容类型 + 配置阈值 |
| 自动检测（chat → gateway） | ✅ | 健康检查端点探测 |
| PID 文件管理 | ✅ | 写入/读取/删除 |
| 信号处理 | ✅ | SIGTERM/SIGINT/SIGHUP |
| 后台运行（daemonize） | ✅ | 环境变量标记法 |
| 配置优先级 | ✅ | CLI > ENV > config file > defaults |
| 健康检查端点 | ✅ | DB: WebSocket, Gateway: HTTP /gateway/health |
| 文件结构 | ✅ | 三个文档基本一致 |
| 测试需求 | ✅ | 单元测试 + 集成测试 |
| 验收标准 | ✅ | 8 条明确标准 |

### ❌ 遗漏项

1. **日志轮转需求缺失**
   - gateway-design.md 的 config.toml 示例包含 `max_size` 和 `max_backups`，但 requirements.md 完全没有提及日志轮转
   - 如果不在本期实现，应在需求文档中明确标注为"后续优化"

2. **`silphium db schema --version` 未定义**
   - gateway-design.md 第 71 行提到 `silphium db schema --version`（查看 schema 版本），但 requirements.md 和 service-management-plan.md 均未包含此功能

3. **Gateway 压缩统计端点 `/gateway/stats` 和 `/gateway/config` 未在需求中列出**
   - gateway-design.md 定义了 3 个管理端点（health/stats/config），但 requirements.md 只提到 health

4. **缺少日志级别配置需求**
   - gateway-design.md 的 config.toml 有 `level = "info"`，但 requirements.md 没有日志级别相关需求

5. **缺少错误恢复场景**
   - 如果 gateway start 过程中 DB 启动成功但 Gateway 本身启动失败，是否需要回滚 DB？未定义

6. **缺少并发/竞态测试需求**
   - 同时运行两个 `silphium gateway start` 的竞态条件未覆盖

---

## 二、一致性检查

### 🔴 严重问题

#### 1. 端口号冲突（gateway-design.md）

**requirements.md 和 service-management-plan.md** 一致使用：
- Gateway 端口: **20188**
- DB 端口: **20180**

**gateway-design.md** 多处使用旧端口 **8080**：

| 位置 | 内容 | 应改为 |
|------|------|--------|
| 第 21 行 | 架构图中 `gateway :8080` | `:20188` |
| 第 932 行 | `SILPHIUM_BASE_URL=http://127.0.0.1:8080/v1` | `:20188` |
| 第 948 行 | `http.Get("http://127.0.0.1:8080/gateway/health")` | `:20188` |
| 第 950 行 | `return "http://127.0.0.1:8080/v1"` | `:20188` |
| 第 967 行 | `SILPHIUM_BASE_URL=http://127.0.0.1:8080/v1` | `:20188` |
| 第 989 行 | Dockerfile `EXPOSE 8080` | `EXPOSE 20188` |

**影响**: 如果开发者参照 gateway-design.md 实现，端口会不一致。

#### 2. 重复实现代码

gateway-design.md 和 service-management-plan.md 都包含完整的 Go 实现代码，但存在差异：

| 差异点 | gateway-design.md | service-management-plan.md |
|--------|-------------------|---------------------------|
| PID 管理 | 内联函数 (readPID/writePID) | 独立 PIDFile 结构体 |
| 配置加载 | 内联 loadDBConfig | service.LoadDBConfig |
| 代码组织 | 单文件风格 | 模块化 (internal/service/) |
| daemonize | `--daemon` 标志 | `SILPHIUM_DAEMON=1` 环境变量 |

**风险**: 两份设计可能进一步分化，开发者不确定该参照哪个。

### 🟡 中等问题

#### 3. homeDir() 路径不一致

gateway-design.md 第 870 行：
```go
DataDir: filepath.Join(homeDir(), ".silphium", "db"),
```
暗示 `homeDir()` 返回 `~`（用户主目录）。

但 service-management-plan.md 第 228 行：
```go
func HomeDir() string {
    home, _ := os.UserHomeDir()
    return filepath.Join(home, ".silphium")
}
```
`HomeDir()` 返回 `~/.silphium`。

两者矛盾，会导致路径错误。

#### 4. DB reload 语义不明确

- requirements.md 说 `reload - 重新加载配置`
- 但 SurrealDB 是否支持 SIGHUP 重新加载配置？文档未说明
- 如果 SurrealDB 不支持，reload 命令的实际行为是什么？空操作？报错？

#### 5. Gateway reload 范围未定义

- SIGHUP 触发 `gw.Reload()`，但哪些配置可以热加载？
- 端口变更是否需要重启？压缩阈值变更是否即时生效？

### 🟢 轻微问题

#### 6. 代码中的 TODO/占位符

service-management-plan.md 中有多处未实现代码：
- 第 689 行: `// parse int`（端口解析未实现）
- 第 700 行: `// parse int`（同上）
- 第 159 行: `func sleep(ms int) { // Use time.Sleep in actual implementation }`

#### 7. 环境变量名不一致

- requirements.md 使用 `SILPHIUM_GATEWAY_COMPRESS_MIN` 和 `SILPHIUM_GATEWAY_COMPRESS_KEEP`
- service-management-plan.md 的 LoadGatewayConfig 只处理了 `SILPHIUM_GATEWAY_COMPRESS`，未处理 `_MIN` 和 `_KEEP`

---

## 三、可实现性检查

### ✅ 可行

| 项目 | 评估 |
|------|------|
| PID 文件管理 | 标准做法，无风险 |
| 进程信号管理 | Unix 平台完全可行 |
| WebSocket 健康检查 | gorilla/websocket 成熟库 |
| daemonize（re-exec 方式） | Go 社区常用模式 |
| 压缩功能 | 依赖 internal/compress，已有设计 |
| 自动依赖启动 | 逻辑清晰，可实现 |

### ⚠️ 有风险

#### 1. 跨平台兼容性（约束第 7 节）

requirements.md 约束要求支持 macOS、Linux、Windows，但：
- `syscall.SIGTERM`, `syscall.SIGHUP`, `syscall.SIGKILL` 在 Windows 上行为不同或不存在
- `os.FindProcess(pid)` 在 Windows 上需要不同的进程检查方式
- daemonize 的 re-exec 模式在 Windows 上需要特殊处理

**建议**: 明确 Windows 支持的范围（仅前台运行？使用 Windows Service API？），或将其标记为"后续支持"。

#### 2. PID 文件竞态条件

当前设计没有文件锁机制。如果两个 `gateway start` 同时运行：
1. 都检查 PID 文件 → 不存在
2. 都启动进程
3. 都写入 PID 文件 → 后者覆盖前者
4. 结果：一个进程成为孤儿进程

service-management-plan.md 的风险部分提到了这个问题，但需求文档没有对应的解决方案需求。

**建议**: 添加文件锁（flock）需求，或使用原子文件创建（O_CREATE|O_EXCL）。

#### 3. SurrealDB 二进制依赖

`findSurrealBin()` 依赖系统安装的 `surreal` 二进制。需求文档没有说明：
- 是否需要自动下载安装？
- 版本要求是什么？
- 如果找不到二进制，错误信息是否足够友好？

---

## 四、发现的问题汇总

| # | 严重度 | 问题 | 所在文档 |
|---|--------|------|----------|
| 1 | 🔴 高 | gateway-design.md 使用端口 8080，与其他文档的 20188 冲突 | gateway-design.md |
| 2 | 🔴 高 | 两份设计文档包含重复且不一致的实现代码 | gateway-design.md + plan.md |
| 3 | 🔴 高 | HomeDir() 返回值定义不一致 | gateway-design.md vs plan.md |
| 4 | 🟡 中 | 跨平台兼容性约束无法用当前方案满足 | requirements.md |
| 5 | 🟡 中 | PID 文件竞态条件无解决方案 | requirements.md |
| 6 | 🟡 中 | DB reload 的实际行为未定义 | requirements.md |
| 7 | 🟡 中 | Gateway reload 可热加载的配置未定义 | requirements.md |
| 8 | 🟡 中 | 日志轮转需求在配置示例中出现但需求中缺失 | gateway-design.md vs requirements.md |
| 9 | 🟡 中 | `schema --version` 子命令只在设计文档中出现 | gateway-design.md |
| 10 | 🟡 中 | 压缩相关环境变量 `_MIN`/`_KEEP` 在实现代码中未处理 | service-management-plan.md |
| 11 | 🟢 低 | 代码中有未实现的占位符 | service-management-plan.md |
| 12 | 🟢 低 | 缺少错误恢复场景定义（DB 成功但 Gateway 失败） | requirements.md |
| 13 | 🟢 低 | 缺少并发测试需求 | requirements.md |
| 14 | 🟢 低 | `/gateway/stats` 和 `/gateway/config` 端点未在需求中列出 | gateway-design.md |
| 15 | 🟢 低 | SurrealDB 版本要求和安装指引缺失 | requirements.md |

---

## 五、改进建议

### 必须修复（发布前）

1. **统一端口号**: 将 gateway-design.md 中所有 8080 改为 20188
2. **消除重复实现**: 确定 service-management-plan.md 为唯一实现参考，gateway-design.md 只保留架构和接口设计，删除重复代码
3. **统一 HomeDir()**: 明确 `HomeDir()` 返回 `~/.silphium`，修正 gateway-design.md 中的路径拼接
4. **明确跨平台范围**: 将 Windows 支持标记为"后续"或提供 Windows 特定的进程管理方案
5. **添加 PID 文件锁**: 在需求中增加文件锁/原子创建的需求

### 建议改进

6. **明确 reload 语义**: 定义 DB/Gateway reload 的具体行为（哪些配置可热加载，哪些需要重启）
7. **补充日志轮转需求**: 要么加入需求，要么在约束中明确标注不在本期实现
8. **补充 `schema --version`**: 要么加入需求，要么从设计文档中删除
9. **补充压缩环境变量处理**: 在 LoadGatewayConfig 中实现 `SILPHIUM_GATEWAY_COMPRESS_MIN` 和 `_KEEP` 的解析
10. **添加错误恢复需求**: 定义 gateway start 部分失败时的回滚策略

### 可选优化

11. 添加 `silphium db logs` 命令（tail 日志）
12. 添加 `silphium gateway logs` 命令
13. 添加 `silphium status` 总览命令（同时显示 DB 和 Gateway 状态）
14. 考虑使用 `cobra` 库替代手写子命令解析（如果项目已有依赖）

---

## 六、总结

需求文档整体质量良好，核心功能覆盖完整，自动依赖逻辑清晰。主要问题集中在：

1. **文档间一致性**：gateway-design.md 的端口号和实现代码与其他文档冲突，需要统一
2. **跨平台约束**：当前方案无法满足 Windows 支持的要求，需要调整约束或补充方案
3. **边界场景**：PID 竞态、部分失败恢复等边界场景缺少定义

建议先修复 3 个高严重度问题（端口统一、消除重复实现、HomeDir 统一），再补充跨平台和竞态条件的解决方案，然后可以进入实现阶段。
