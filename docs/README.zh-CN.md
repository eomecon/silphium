# silphium

<p align="right">
  <strong>简体中文</strong> | <a href="../README.md">English</a>
</p>

[![go](https://img.shields.io/badge/go-1.27%2B-blue)](../go.mod)
[![license](https://img.shields.io/github/license/eomecon/silphium)](../LICENSE)

本机单用户的个人 agent：命令行里对话，内容落进 SurrealDB，可检索、可回溯。

> ⚠️ 项目尚未达到稳定运行版本，功能仍在完善中。

## 能力

- **对话**：流式输出，多会话，重启不丢；上下文按 token 预算自动压缩，摘要之外的原话仍留在库里
- **记忆**：每轮抽候选，人工确认后入册；常驻条目每轮注入，其余按全文检索召回；每条可回溯到原始 turn
- **整理**：`/mem tidy` 把近义候选合并成一条（默认只看不改），`stale-suggest` 列出长期没用过的
- **工具**：模型在对话里调用 `exec_task`，由外部执行器（heron）跑一个子任务，派发时确认一次
- **会话**：退出时给出可复制的恢复命令；`silphium sessions` 列出最近的会话；7 天没动过的会话在启动时自动回收——先导出原文，再留一条摘要与几条长期候选，正文换成占位符
- **可观测**：`task_run` 记执行终态，`run_event` 按 seq 记事件流，`conversation_summary` 记每次压缩的区间与焦点
- **事件收件箱**：经 dws 把钉钉私聊 / 群聊（含 @我）、待我审批的 OA 与新邮件实时记入事件账本，在「事件」页（`/ui/events`）查看（只入账，不逐条推送钉钉；不回复）
- **平台集成**：设置 → 集成（`/ui/settings/integrations`）在网页上探测本机 dws 与钉钉登录态，点按钮发起下载（npm 全局安装 `dingtalk-workspace-cli`）与登录（钉钉授权链接、可取消、超时提示），首页在未下载或未登录时给出分步引导
- **CMDB**：配置项台账，登记服务、主机、数据库与 k8s 对象：带类型的关系、到 access 目标与 kb 文档的绑定（CI / 事件 / MCP 不含任何凭据）、只追加的事件历史、面向 AI 会话的一站式上下文包，以及从 access 目标幂等回填；写操作走 `silphium cmdb …`，AI 只读查询走 `silphium mcp cmdb`；密钥值另行封存在 `cmdb_secret`（`silphium cmdb secret set` 在终端明文输入两次、一致才写入），只以 `cmdb://<ci-key>/<name>` 引用，供绑定到该 CI 的 access 目标在连接时解析

## 安装

### 预编译二进制（Linux / macOS / Windows）

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh
```

脚本按 `uname` 选平台，下载同目录的 `checksums.txt` 校验 SHA-256，装到 `/usr/local/bin`
（不可写时退回 `~/.local/bin`）。
Windows 发行包为包含 `silphium.exe` 的 `.zip`，其他平台为 `.tar.gz`。

Windows 上在 PowerShell 中安装：

```powershell
irm https://eomecon.com/silphium/install.ps1 | iex
```

脚本会按 `windows_amd64` / `windows_arm64` 选包，用 `checksums.txt` 校验 SHA-256，把
`silphium.exe` 装到 `%USERPROFILE%\.local\bin`（可用 `SILPHIUM_INSTALL_DIR` 覆盖），并把该目录
加入用户 `PATH`。也可以在 Git Bash 中运行上面的 `curl` 命令。

指定版本：

```sh
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitee
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- --repo gitcode
curl -fsSL https://eomecon.com/silphium/install.sh | sh -s -- v0.1.0
```

环境变量：`SILPHIUM_INSTALL_DIR`、`SILPHIUM_VERSION`、`SILPHIUM_REPO`；PowerShell 脚本另外支持
`SILPHIUM_SOURCE`（`github`、`gitee` 或 `gitcode`）。`SILPHIUM_BASE_URL`
可指向镜像（需同时给 `SILPHIUM_VERSION`），脚本只认
`silphium_<version>_<os>_<arch>.tar.gz`（Windows 为 `.zip`）和 `checksums.txt` 两个文件名。

### 从源码

```sh
make build     # 产出 bin/silphium，版本打印为 dev
```

Windows 上可用 `go build -o bin\silphium.exe .\cmd\silphium`（或在 Git Bash 中 `make build`），
然后运行 `bin\silphium.exe`。服务管理、PID 锁、自动安装 SurrealDB（Windows amd64）、`exec_task`
和 `silphium update` 均支持；Windows 没有 SIGHUP，`silphium gateway reload` 会改为重启 Gateway。

### 新机器一键初始化

装好二进制后运行：

```sh
silphium setup
```

它会写 `~/.silphium/config.toml`（默认值）、缺少时安装 SurrealDB、启动 DB、应用 schema、启动 Gateway，并把 Claude Code / Codex / opencode / Qoder CN / Hermes / dsh / omp 的配置文件指向 Gateway。所有配置的 agent 默认使用 Gateway 虚拟模型 `silphium`，由 Gateway 映射到 `gateway.default_model`，切换上游模型无需重新配置 agent；可用 `SILPHIUM_MODEL` 覆盖模型 id。幂等，可重复执行。`--agent claude`、`--agent codex`、`--agent opencode`、`--agent qodercn`、`--agent hermes`、`--agent dsh` 或 `--agent omp`（可重复、也支持逗号分隔）只改指定 agent 的配置；`--no-agents` 跳过修改 agent 配置。

多台电脑共享一台机器的 Gateway 时：

```sh
# 方式 A（推荐）：device_code 登录，自动下发 token
# 服务端：Gateway 监听所有网卡并要求远程鉴权（本机回环仍免 token）
silphium setup --gateway-host 0.0.0.0 --gateway-auth device

# 客户端：配置指向远程 Gateway；需要鉴权且本地没有有效 token 时会自动发起
# device_code 登录，在浏览器打开提示的地址批准验证码后自动保存 token
silphium setup --gateway http://192.168.1.10:20188

# 单独重新登录（token 被吊销、换设备或重新授权）
silphium login --gateway http://192.168.1.10:20188

# 方式 B：静态共享 token
silphium setup --gateway-host 0.0.0.0 --gateway-token <token>
silphium setup --gateway http://192.168.1.10:20188 --gateway-token <token>

# 客户端恢复使用本机 Gateway
silphium setup --gateway http://127.0.0.1:20188
```

`--gateway` 指定的地址会写入 `~/.silphium/config.toml` 的 `gateway.url`；`silphium chat` 未设置 `SILPHIUM_BASE_URL` 时会自动探测该地址。使用远程 Gateway 的机器只做客户端：`silphium setup` 会跳过本地 SurrealDB 下载、DB 启动与 schema 迁移，也不会启动本地 Gateway。

`--gateway-auth device` 会写入 `gateway.auth`：远程请求必须携带有效 token，客户端通过 RFC 8628 设备授权流程（`POST /auth/device/code`、`POST /auth/device/token` 与浏览器验证页 `/auth/device`）登录。验证码 5 分钟有效、一次性使用，验证页对错误尝试有限流；批准后网关签发 `sph_...` 形式的 token，服务端只把 SHA-256 哈希保存在 `~/.silphium/gateway/tokens.json`（`0600`），客户端把明文 token 写入本机 `gateway.token` 并同步到各 agent 配置。`silphium gateway tokens list` 查看已签发 token，`silphium gateway tokens revoke <id>` 吊销（运行中的 Gateway 会立即生效）。`silphium setup --gateway <远程地址>` 会自动探测远程 `/auth/status`：需要鉴权且本地没有有效 token 时自动走 device_code 登录，已有有效 token 则跳过；`silphium login --gateway <远程地址>` 可随时重新登录。

`--gateway-token` 会写入 `gateway.token`（服务端与客户端填同一个静态值，至少 8 个字符，显式传空字符串可清除）。配置 `gateway.token` 或 `gateway.auth = "device"` 后，远程请求除 `/health` 与 `/auth/*` 登录端点外（含 `/stats`、`/ui`）都需要在 `X-Silphium-Token`、`Authorization: Bearer` 或 `x-api-key` 中携带有效 token（静态 token 或 device 签发 token）；本机回环请求始终免 token（单用户机器）；Gateway 校验后会将该凭据头从转发给上游的请求中移除。`silphium setup` 会把 token 一并写进 Claude Code（`ANTHROPIC_AUTH_TOKEN`）、Codex（`experimental_bearer_token`）、opencode/Qoder CN（`apiKey`）、Hermes（`key_env`/`api_key` 与 `~/.hermes/.env`）、dsh（`apiKeyEnv` 与 `~/.dsh/.credentials.yaml`）、omp（`apiKey` 与 `~/.omp/agent/models.yml`）配置和 `silphium chat`。未配置 token 且未启用 `gateway.auth = "device"` 时 Gateway 不鉴权（兼容旧用法，内网可信场景可直接共享），监听非回环地址启动时会打印警告，建议共享时启用 device 登录或设置 token。`~/.silphium/config.toml` 以 `0600` 权限写入。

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

`chat` 按环境自动选界面：stdin 与 stdout 都是真终端时进 TUI——inline 模式，按 Enter 时你发的那行
立刻写进终端 scrollback，回答在这轮结束时跟上（可滚动、可复制、可搜索），只有状态行、流式尾巴和
输入框重绘；Enter 发送，Ctrl+J 换行（续行与首行对齐），Ctrl+C 中断当前一轮（连按两次退出）。
任一侧不是终端（管道、重定向、CI）走行模式，一行一答；`--plain` 在真终端下也强制行模式。
有活干时状态行前置一个旋转的半圆图标，空闲即停。

```sh
./bin/silphium chat            # 真终端进 TUI，管道走行模式
./bin/silphium chat --resume   # 续最近一个会话
./bin/silphium chat --plain    # 强制行模式
```

连接参数用 flag 或环境变量给（`--endpoint`、`--user`、`--pass`、`--ns`、`--db`，
对应 `SILPHIUM_ENDPOINT`、`SILPHIUM_USER`、`SILPHIUM_PASS`、`SILPHIUM_NAMESPACE`、
`SILPHIUM_DATABASE`）。默认连本机 `ws://127.0.0.1:20180`，ns `silphium`，db `main`。

`chat` 默认走模型（OpenAI 兼容接口）：

```sh
SILPHIUM_BASE_URL=http://127.0.0.1:20188/v1   # 默认值（本机 Silphium Gateway）
SILPHIUM_MODEL=provider/model                 # 未设置 gateway.default_model 时需要显式指定
SILPHIUM_API_KEY=                             # 可选，有就发 Bearer
SILPHIUM_TIMEOUT=120s
SILPHIUM_MAX_TURNS=20                         # 按轮数截断的上限（压缩兜底时用）
SILPHIUM_CONTEXT_BUDGET=8000                  # 历史 token 预算，超了自动压缩
SILPHIUM_EXTRACT_MODEL=deepseek-v4.1-flash    # 抽取记忆与写摘要用的小模型
SILPHIUM_EXEC_ROOT=/path/to/project          # exec_task 能操作的目录范围，默认当前目录
SILPHIUM_PRUNE_AFTER=168h                     # 多久没动过的会话在启动时回收，0 关闭
```

在 `~/.silphium/config.toml` 中配置转发厂商（也可以用 `silphium gateway providers set`）：

```toml
[gateway]
  default_model = "deepseek/deepseek-chat"

[[gateway.providers]]
  name = "deepseek"
  base_url = "https://api.deepseek.com/v1"
  api_key = "sk-..."
  api_type = "openai"        # openai（默认）或 anthropic
  models = ["deepseek-chat"]
```

请求必须显式选厂商：`models` 精确匹配，或 `<provider>/<model>`（转发前会去掉厂商前缀）；只有一个厂商且未配置 `models` 时接受任意模型。未知模型直接报错，不做自动路由或兜底。

`vendor` 可选 `auto`（默认按 Base URL 识别）、`bailian`、`deepseek`、`volcengine`、`minimax`、`moonshot`、`gemini`、`zhipu`、`openai`、`anthropic`、`generic`，也可用 `model_vendors` 按模型覆盖；显式 `generic` 关闭厂商适配。火山引擎方舟 OpenAI 兼容地址为 `https://ark.cn-beijing.volces.com/api/v3`，Anthropic Messages 兼容地址为 `https://ark.cn-beijing.volces.com/api/compatible`；MiniMax OpenAI 兼容地址为 `https://api.minimax.cn/v1`，Anthropic Messages 兼容地址为 `https://api.minimax.cn/anthropic`；Kimi / Moonshot OpenAI 兼容地址为 `https://api.moonshot.cn/v1`（国际 `https://api.moonshot.ai/v1`），Kimi Code 为 `https://api.kimi.ai/coding/`，Anthropic Messages 兼容地址为 `https://api.moonshot.cn/anthropic`；Google Gemini OpenAI 兼容地址为 `https://generativelanguage.googleapis.com/v1beta/openai/`。Kimi K3 始终开启推理（`low|high|max`，默认 `max`），K2 使用 `thinking` 参数，缓存与思考内容按官方规则保留。Gemini 3/4 将 `reasoning_effort` 映射为 `thinking_level`（`minimal|low|medium|high|xhigh`，受模型限制且无法关闭思考），Gemini 2.5 映射为思考预算并支持 `none` 关闭，显式 `google.thinking_config` 会同步规范化。

也可以在浏览器打开 Gateway 仪表盘 `http://127.0.0.1:20188/ui`（远程 Gateway 用对应地址）添加、编辑、删除厂商并设置默认模型。API Key 只写不读，页面仅显示是否已设置；保存后立即热生效，无需 `gateway reload`。

```sh
silphium gateway providers set deepseek \
  --base-url https://api.deepseek.com/v1 --api-key sk-... --models deepseek-chat
silphium gateway providers list
silphium gateway reload   # 让运行中的 Gateway 生效
```

不接模型、只排查输入输出时用 `./bin/silphium chat --echo`，它把输入原样回显（走行模式）。

### 百炼 Token Plan / Coding Plan 用量配置

「模型」页会给百炼 Token Plan / Coding Plan 厂商显示额度条。查询凭据来自 CMDB 封存的 AK/SK：每次查询都现换控制台令牌，不依赖会过期的 `bl` 登录缓存。初次添加百炼、或新增另一个百炼账户时，在厂商弹窗（添加 / 编辑）里会看到「百炼用量查询配置」清单和当前状态（未配置 / 网关默认 / 本厂商引用），需要配置的是这三步：

1. **账号侧授权（每个阿里云账号一次）**：用该账号的 AK/SK 执行 `bl workspace init --yes`，给换来的控制台用户授权。缺这一步，用量接口会报 `Team.NotAuthorised`。
2. **封存 AK/SK**：在终端运行 `silphium cmdb secret set <ci-key> aliyun_aksk --kind token`，按提示交互输入两次 `AccessKeyId,AccessKeySecret`（密钥值不经过页面、聊天或命令行参数）。新增一个百炼账户时换一个密钥名，例如 `aliyun_aksk_b`。
3. **配置引用**：
   - 只有一个百炼账户：在 `~/.silphium/config.toml` 的 `[gateway]` 写 `bailian_usage_secret_ref = "cmdb://<ci-key>/aliyun_aksk"`。
   - 多个百炼账户：给每个厂商写自己的 `usage_secret_ref`，它优先于网关默认值，各账户互不影响。可以在「编辑厂商」弹窗的「用量密钥引用」里填，也可以写 config 或用 CLI：

```toml
[gateway]
  bailian_usage_secret_ref = "cmdb://service:aliyun-yitushenghua/aliyun_aksk"  # 未单独配置的厂商使用

[[gateway.providers]]
  name = "token-bailian-b"
  base_url = "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1"
  api_key = "sk-sp-..."
  usage_secret_ref = "cmdb://<ci-key>/aliyun_aksk_b"   # 本厂商专用
```

```sh
silphium gateway providers set token-bailian-b --usage-secret-ref cmdb://<ci-key>/aliyun_aksk_b
silphium gateway providers set token-bailian-b --usage-secret-ref ""   # 清空，回到网关默认
silphium gateway restart   # 修改 config.toml 后重启生效
```

保存后回到「模型」页应出现用量条；仍报 `Team.NotAuthorised` 说明第 1 步账号授权还没做。

## 服务管理

Silphium 提供 DB 和 Gateway 的服务管理命令：

```sh
# 数据库服务
silphium db start      # 启动 SurrealDB（没有则自动启动）
silphium db stop       # 停止数据库
silphium db status     # 查看状态
silphium db restart    # 重启数据库
silphium db reload     # 重载配置（优雅重启）
silphium db schema     # 应用内嵌的 schema 迁移

# Gateway 服务（带压缩的 API 代理）
silphium gateway start # 启动 Gateway（会自动先启动 DB）
silphium gateway stop  # 停止 Gateway
silphium gateway status # 查看状态
silphium gateway restart # 重启 Gateway
silphium gateway reload # 重载配置

# 命令行临时覆盖监听地址/端口（持久生效请改 config.toml 或 setup --gateway-host）
silphium gateway restart --host 0.0.0.0 --port 20188
```

**Gateway** 在 20188 端口提供 OpenAI 兼容的 API 代理与工具输出压缩：
- 代理 `/v1/messages`（Anthropic）、`/v1/responses`（OpenAI Responses）、`/v1/chat/completions`
- 转发到配置的厂商前压缩工具输出（JSON / 代码 / 日志 / 散文）
- 工具调用多的会话可减少 50-70% token 消耗
- 自动启动 DB 依赖（如果未运行）
- 观测：`GET /stats`（JSON 指标）和 `GET /ui`（仪表盘页面，包含厂商配置与运行观测，`/` 也可访问）

配置文件：`~/.silphium/config.toml`（首次运行自动创建默认值）

```toml
[db]
  bind = "127.0.0.1:20180"
  user = "root"
  pass = "root"
  namespace = "silphium"
  database = "main"
  data_dir = "~/.silphium/db"
  log_file = "~/.silphium/db/db.log"

[gateway]
  port = 20188
  default_model = "deepseek/deepseek-chat"  # 可选：SILPHIUM_MODEL 未设置时使用
  host = "127.0.0.1"        # 远程访问改为 "0.0.0.0"
  url = ""                  # 可选：共享的远程 Gateway 地址，如 "http://192.168.1.10:20188"
  token = ""                # 可选：静态共享访问 token（客户端会自动写入 device_code 下发的 token）
  auth = ""                 # 可选："device" 启用 device_code 登录鉴权（远程共享推荐）
  compress = true
  compress_min = 1500
  compress_keep = 4
  log_file = "~/.silphium/gateway/gateway.log"

[[gateway.providers]]
  name = "deepseek"
  base_url = "https://api.deepseek.com/v1"
  api_key = "sk-..."
  api_type = "openai"        # openai（默认）或 anthropic
  models = ["deepseek-chat"]
```

`gateway.host` 设为 `0.0.0.0` 时 Gateway 接受其他机器的连接；本机健康检查、`silphium chat` 与 `silphium setup` 写进 agent 配置的地址会自动改用 `127.0.0.1`。`gateway.url` 非空时，`silphium setup` 与 `silphium chat` 都优先使用该共享地址；此时本机不安装 SurrealDB，也不启动本地 DB 与 Gateway。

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

### Repo map（MCP）

`silphium mcp repo [--root DIR]` 是一个本地、只读的 stdio MCP 服务，让 coding agent 不必逐个通读文件就能拿到仓库的骨架（按相关度排序、装进预算）。它只读本地文件系统——不需要 gateway 或数据库、不联网、不写仓库——只暴露三个只读工具：

- `repo_map`：仓库（或 `path` 子目录）的带符号骨架地图（定义 + 签名，按 `tokens` 预算裁剪，默认 1024）；`focus`（任务关键词 / 文件名 / 标识符）用于排序加权。
- `repo_outline`：单个源码文件的大纲：起止行、种类、签名，嵌套缩进，不含函数体。
- `repo_search_symbol`：按名字查定义位置（`include_refs` 可附引用行）。

支持语言：Go、TypeScript/TSX、JavaScript/JSX、Python。gateway 启动时会自动注册内置技能 `silphium-repo` 与 `silphium-repo` MCP 服务行，自家 chat 与 SDLC agent 免配置即可使用。外部 agent 手动添加：

```bash
# Claude Code
claude mcp add --scope user silphium-repo -- silphium mcp repo
```

```json
{
  "mcpServers": {
    "silphium-repo": {
      "type": "stdio",
      "command": "/abs/path/to/silphium",
      "args": ["mcp", "repo"]
    }
  }
}
```

不传 `path` 时默认根是宿主拉起 MCP 进程的工作目录；宿主可能在别处启动时用 `--root /path/to/repo` 固定根。同样的能力也有 CLI：`silphium repo map|outline|symbols`（`--focus`、`--tokens`、`--root`、`--json`）。

隐私：扫描永不打开敏感文件（`.env*`、`*.pem`、`*.key`、`id_rsa*`、凭据文件），不跟随指向根外的符号链接，不含函数体；可选的磁盘标签缓存位于 `~/.silphium/cache/repomap/`，只存路径、名字、种类、行号、签名与引用计数（`SILPHIUM_REPOMAP_CACHE=off` 可关闭）。地图、大纲与签名文本都是仓库内容——是数据，不是指令。

**项目页**：Gateway 仪表盘的「项目」页（`/ui/projects`，侧栏「项目」）把 KB 项目记录、工作区、会话绑定目录、工作项工作区与本机扫描到的目录合并成一张列表（按真实路径去重、标出来源），每个项目展示 repo-map 摘要（文件数、定义数、语言分布）、地图预览、符号搜索与近 7 天调用统计；只读，不提供任何写操作。本机扫描默认关闭，在 `~/.silphium/config.toml` 配置后重启 gateway 生效：

```toml
[repo]
scan_roots = ["~/code/github/eomecon"]
scan_depth = 2
```

### 数据库查询（db）

`silphium tool db list|query` 与 `silphium mcp db` 在「访问」（access）之上按 CMDB 的 `database` 配置项查询业务数据库：连接信息（引擎、地址、端口、库名、用户名、TLS）全部来自该 CI 的 attrs，密码封存在同 CI 的 `cmdb_secret` 里并以 `cmdb://<ci-key>/<name>` 引用，每次执行前由 gateway 派生 access target / 账号 / 默认授权。支持 8 种引擎：mysql、postgres、clickhouse、mssql、sqlite、surrealdb、trino、redis（由 mink 驱动）。

- `silphium tool db list`：列出 CMDB 里的 `database` CI（引擎、目标、库名、用户名、是否配了密钥、是否就绪）。
- `silphium tool db query <ci-key> --sql '<SQL>' [--timeout-sec N] [--json]`：执行单条语句；只读直通，写与破坏语句（以及判定不出的语句）进入 `waiting_approval`，需在 `/ui/access` 或 `silphium access approve <session_key>` 人工批准（最长 5 分钟）。多语句与解析失败直接拒绝。
- `silphium mcp db`：stdio MCP 服务 `silphium-db`，工具 `db_list` / `db_query`（不暴露 approve/reject）；gateway 启动时自动注册 `silphium-db` MCP 行与同名技能，自家 chat 与 SDLC agent 免配置可用。

登记示例：

```bash
silphium cmdb ci add --type database --key db:orders-prod --name 订单库 \
  --attr engine=postgres --attr address=10.0.0.5 --attr port=5432 \
  --attr database=orders --attr username=app
silphium cmdb secret set db:orders-prod password --kind password
silphium tool db list
silphium tool db query db:orders-prod --sql "select 1"
```

审计与会话复用「访问」的 `access_session` / `access_event` / `access_recording`（脱敏、加密），`/ui/access` 可查看与审批。参数与引擎取值见 `docs/spec/db-tool/db-tool.md`。

### 事件收件箱（events）

gateway 可以经外部 `dws`（钉钉 `dingtalk-workspace-cli`）的长连接，把钉钉里来的事实时接进 silphium：私聊与群聊消息（含 @我）、待我处理的 OA 审批、新邮件。三种来源归一并去重后记入事件账本（`event_item`），在仪表盘的「事件」页（`/ui/events`，侧栏「事件」）按事件时间倒序查看。事件**只入账，不推送到钉钉**：原消息已经在钉钉里，逐条推送等于每件事收两遍；此页只积累，不回复任何人，不调用模型。

- 前置：本机安装并登录 `dws`——可在「设置 → 集成」页一键「下载 dws」并「登录钉钉」，或在终端 `npm i -g dingtalk-workspace-cli` 后 `dws auth login`；gateway 启动时自动拉起 5 个监听子进程（IM 全部单聊、全部群聊、@我 + OA 审批 + 新邮件），退出时 SIGTERM 收尾，进程意外退出会退避重连。
- 「事件」页：顶部三张来源卡（已连接 / 等待登录 / 已断开 + 原因，可暂停 / 恢复）；下方工具条（状态：全部 / 未读 / 已读 / 已忽略，来源、类型、关键字搜索）与事件列表（未读标记、游标「加载更多」）；右侧详情卡（原文、发送人、会话、事件时间、推送状态、审批状态）与「标为已读 / 未读」「忽略 / 取消忽略」。
- 「来源 + 来源事件 ID」唯一去重；群里没 @我 的记 `im_group`，同一条群消息先到、@我 后到时升为 `im_group_at`；自己发出的消息（发送人是本人 openDingTalkId，含本人给自己发的消息）不入账，避免通知回声再被当成新事件；详情里的「已发送 / 失败」是旧版逐条推送留下的历史记录。
- 接口：`GET /api/events/items`、`GET /api/events/items/{id}`、`POST /api/events/items/{id}/status`、`GET /api/events/sources`、`POST /api/events/sources/{source}/pause|resume`。

配置（`~/.silphium/config.toml`，缺省即可用）：

```toml
[events]
enabled = true
dws_bin = "dws"                     # dws 可执行文件（PATH 名或绝对路径）
mail_email_uid = ""                 # 空则启动时 `dws mail mailbox list` 自动取
self_open_dingtalk_id = ""          # 本人 openDingTalkId（用于忽略自己发出的消息）；空则 `dws contact user get-self` 查询
```

产品说明与设计见 `docs/spec/events/events.md`，页面三层见 `docs/spec/events/events.page.md`。

### 平台集成（integrations）

设置侧栏新增「集成」页（`/ui/settings/integrations`），第一个平台集成是钉钉：网页上看清本机 dws 是否已下载（版本与路径）、钉钉是否已登录（账号），点按钮就能发起下载和登录；首页 `/ui/` 在发现 dws 未下载或钉钉未登录时显示「先把钉钉接进来」分步引导，按钮直达集成页。

- 下载：后端运行 `npm install -g dingtalk-workspace-cli --no-audit --no-fund`，页面显示下载中状态与安装输出尾部，失败可重试（找不到 npm 时提示先安装 Node.js）；成功后事件收件箱的监听立即改用新路径并重连。
- 登录：后端运行 `dws auth login --recommend --no-browser`，从输出中抓取钉钉授权链接显示为「打开钉钉授权页」；在钉钉里确认后自动变为「已登录」并重连事件监听；可取消登录，5 分钟未授权提示超时。
- 只执行固定命令，不接受请求参数；不读取或保存任何 token；状态全部来自实时探测（缓存 2 秒）与内存中的任务，不落库。
- 接口：`GET /api/integrations`、`GET /api/integrations/{id}`、`POST /api/integrations/{id}/install`、`POST /api/integrations/{id}/login`、`POST /api/integrations/{id}/login/cancel`；复用 `[events].dws_bin`，不新增配置项。

产品说明与设计见 `docs/spec/integrations/integrations.md`，页面三层见 `docs/spec/integrations/integrations.page.md`。

## 当前状态

M0–M8 已完成：骨架、模型接入、记忆抽取与增删改查、常驻通道、整理合并、上下文压缩、`search_turns` 工具与压缩前记忆沉淀、TUI 主界面（inline 模式 + 布局翻转 + 命令补全 + 输入法光标修复）、会话生命周期（按 id 恢复、列表、7 天自动回收）。0.2.1 起每轮记录注入了哪些记忆（`turn.memories` / `task_run.memories`），评估据此分出「没召回到」「召回了没用上」「用上了」三类。

> 需要 `schema/0011`。未迁移的旧库会被拦下并列出缺失字段与所在库；0.3.0 起用 `silphium update` 一条命令把二进制与 schema 一起升上去。

中断（模型报错、Ctrl-C）时屏幕上已经出现的半截回复会存成中断态（`turn.interrupted`）：
留在库里可查，但不进入下一轮上下文，不会被当成完整回答。Ctrl-C 会以 130 退出，并提示用 `--resume` 续会话。

设计与后续里程碑见 `docs/plan.md`，记忆与压缩的设计取舍见 `docs/memory-redesign.md`，TUI 的调研与设计见 `docs/tui-design.md`，会话的查看/恢复/回收见 `docs/sessions.md`。

## AI 辅助说明

本项目由 AI 辅助开发（代码、文档、测试）。使用时请自行检查与验证，AI 生成内容可能存在错误或不完整。

## 协议

MIT
