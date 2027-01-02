# 平台集成（integrations）：在网页上装好并登录钉钉（dws）

记录日期 2027-01-01。行为场景见同目录 [integrations.feature.md](integrations.feature.md)，页面三层见 [integrations.page.md](integrations.page.md)，计划索引见 [_index.md](_index.md)。对应版本：**0.13.0**（2027-01-01 修订，随 0.15.0 发布）：新增退出登录（R11、接口 `POST /api/integrations/{id}/logout`）；同日再修订：登录态失效提示（R12、`reauth_required`）、nvm 目录探测与 npm 失败原因提取。2027-01-02 首页简化修订：删除首页引导卡（原 R7，见 [../home/home.md](../home/home.md)），钉钉接入入口只剩「设置 → 集成」与事件页来源提示条。

## 产品说明

- **用来做什么**：事件收件箱（0.12.0）靠本机装好的 `dws`（`dingtalk-workspace-cli`）接钉钉事件，并要求在终端里跑 `dws auth login`。对不常开终端的人这是两道门槛，而且「没装 dws」「没登录」只在事件页的来源卡里以一行原因出现，不容易找到下一步。这一版在「设置」里加一个**平台集成**页，第一个集成是钉钉：网页上看清 dws 装没装、钉钉登没登，点按钮就能发起下载和登录。
- **使用端**：仅 PC 网页。设置侧栏新增「集成」，路由 `/ui/settings/integrations`；事件页 `/ui/events` 不变。2027-01-02 首页简化修订后首页 `/ui/` 只留 hello world，不再有引导卡（见 [../home/home.md](../home/home.md)）。
- **做成后干成哪一件事**：打开「设置 → 集成」进入平台集成页 → 点「下载 dws」等它装完 → 点「登录钉钉」→ 在新窗口的钉钉授权页确认 → 回到页面看到「已登录」→ 点「打开事件收件箱」。
- **做 / 不做与优先级**：
  - **P0 必须**：设置侧栏「集成」入口与平台集成页；钉钉集成卡（已下载 / 未下载、dws 版本与路径、已登录 / 未登录、登录账号）；「下载 dws」按钮（本机 `npm install -g dingtalk-workspace-cli`，页面显示进度与结果、失败可重试）；「登录钉钉」按钮（发起 `dws auth login` 授权流程，页面展示授权链接、等待授权、成功自动变已登录、可取消、超时提示）；下载或登录成功后事件收件箱的监听自动重连；「退出登录」按钮（已登录时显示，二次确认后清除本机钉钉登录态，事件监听停止、已有事件不清理，重新登录成功后恢复监听）。
  - **应该**：登录等待中显示授权码（dws 输出里有就显示）；已登录后给出「打开事件收件箱」入口。
  - **可以（本期不做）**：卸载 dws、升级 dws、其他平台集成（飞书 / 企业微信…）的卡片——页脚只留一句「其他平台集成会在后续版本加入」。
- **行为规则**：
  - **R1 状态探测**：每次查看集成时实时探测：先找 dws 可执行文件（`[events].dws_bin` 配置项 → PATH → npm 全局 bin 目录 → 常见安装目录），找到就运行 `dws --version` 取版本号，再运行 `dws auth status --readonly --format json` 判断是否已登录并解析账号信息（已登录且缺 open ID / 姓名 / 企业时补一次 `dws contact user get-self --format json`，只读）；探测结果缓存 2 秒。
  - **R2 下载 dws**：仅未下载时在页面显示。后端运行 `npm install -g dingtalk-workspace-cli --no-audit --no-fund`，捕获输出（只保留尾部 8 KiB）与退出码；同一时刻只允许一个下载任务，运行中再次发起返回同一个进行中的任务；成功后立即重新探测状态，并把新的 dws 路径交给事件收件箱、触发监听重连。
  - **R3 下载失败**：找不到 npm → 任务失败，文案「未找到 npm：请先安装 Node.js（自带 npm）」；npm 非零退出或超时（10 分钟）→ 失败，文案取输出里的 `Error: …` 行（没有则取 `code …` 行，再没有才取最后一个非空行；不取 npm 调试日志路径），页面显示「重试下载」。
  - **R4 登录钉钉**：仅已下载且（未登录，或登录态已失效，见 R12）时在页面显示。后端运行 `dws auth login --recommend --no-browser`，从子进程输出里抓取 `https://login.dingtalk.com/...` 授权链接（含 `授权码:` 时一并抓取），页面把它显示成「打开钉钉授权页」链接；同一时刻只允许一个登录任务，运行中再次发起返回同一个进行中的任务。
  - **R5 登录完成**：登录子进程退出（0）后复核 `dws auth status`：已登录 → 任务状态「已授权」，集成变「已登录」并带账号信息，触发事件收件箱监听重连；仍未登录 → 任务失败并带原因。子进程非零退出 → 任务失败，原因取输出尾部最后一个非空行。
  - **R6 取消与超时**：等待授权时可以「取消登录」，后端终止登录子进程，状态「已取消」，不写任何登录态；等待超过 5 分钟（dws 授权链接有效期）自动终止，状态「已超时」，文案「授权链接已过期，请重新发起登录」。
  - ~~**R7 首页引导**~~（2027-01-02 首页简化修订已删除：首页不再读取集成状态、不再显示引导卡，见 [../home/home.md](../home/home.md)）
  - **R8 安全边界**：后端只执行写死的命令与参数（npm 与 dws），不读取请求体、不把任何用户输入拼进命令；不读取、不展示、不保存任何 token 或登录凭证；退出登录只调用写死的 `dws auth logout` 清除本机登录态，不做删除凭证。
  - **R9 配置复用**：dws 可执行文件沿用 `[events].dws_bin`（默认 `dws`）；不新增配置项。
  - **R10 未挂载**：gateway 没有挂载集成服务时，`/api/integrations*` 返回 503 `{"error":"平台集成服务未启用"}`；未知集成 id 返回 404 `{"error":"未知集成"}`。
  - **R11 退出登录**：仅已登录时在页面显示「退出登录」；点击先二次确认，确认后后端运行 `dws auth logout`（清除本机钉钉登录态，固定命令）。成功后：集成状态立即变未登录（账号清空，操作区回到「登录钉钉」）；事件收件箱停止全部监听、未暂停来源显示「等待登录」并注明已退出登录，不再接收钉钉消息、不自动重试；账本里已有事件与研判一条不动。之后重新点「登录钉钉」并授权成功 → 事件监听重新发起并恢复。退出失败（dws 非零退出 / 超时）→ 返回失败原因，页面提示，状态与监听都不假装已退出。未登录时发起退出 → 幂等返回当前状态（不改任何东西）。退出前先取消等待中的登录任务。
  - **R12 登录态失效提示**：dws 的 `auth status --readonly` 在登录 token 过期且无法刷新时仍可能报已登录，而事件监听的 dws 子进程已因认证失败停在「等待登录」。此时 `events.Service.AuthStale()` 为真，集成视图返回 `reauth_required=true`（`logged_in` 仍为 true）：页面徽标从「已登录」改为「需要重新登录」（warn 色），登录账号后标「（登录已失效）」，警示「事件收件箱提示钉钉登录已失效：本机保存的登录态无法再自动刷新，消息监听已暂停。请重新登录钉钉恢复接收。」，主按钮改「重新登录」（保留「退出登录」）。此时 `POST /api/integrations/{id}/login` 即使探测 `logged_in=true` 也照常启动 `dws auth login`；授权成功后 `reauth_required` 消失、事件监听自动重连恢复。用户主动退出登录造成的等待登录（`HaltForLogout`）不算失效，已暂停的来源也不算。

## 开发设计

### 选型结论

- **解释图**：沿用 [integrations.feature.md](integrations.feature.md) 的流程图（同一张也写在产品说明上方路径里）。
- **后端新包 `internal/integrations`**：一个 `Service` 管三件事——探测（dws 在哪、版本、是否登录、账号）、下载任务（npm 全局安装）、登录任务（dws 授权流程）。不新起进程、不新起存储；任务状态只放内存（gateway 重启即清空，重看状态仍准确）。
- **复用 `internal/events`**：dws 可执行文件沿用 `[events].dws_bin`；`events.Service` 增加 `SetBin(path)` 与 `Reconnect()`——集成服务在下载成功时换路径并重连，在登录成功后重连（登录前 `dws contact user get-self` / `dws mail mailbox list` 解析不到自身 ID 与邮箱 UID，重连时补解析）。
- **不直接调钉钉 OpenAPI**：安装、登录都只经本机 `npm` 与 `dws` CLI，和 events 同一原则。
- **登录走 loopback 授权链接，不走终端扫码**：`dws auth login --recommend --no-browser` 会把带 `redirect_uri=http://127.0.0.1:<port>/callback` 的钉钉授权链接打到 stderr 并起本地回调监听（2027-01-01 用 dws v1.0.74 实测）；网页把它显示成链接，点击即在新窗口授权，完成后 CLI 自己收尾退出。不用 `--device` 设备码流程（要多一步手输授权码；解析到授权码时仍展示，作为兜底）。
- **探测命令实测形状（dws v1.0.74；已登录形状为真实登录后实测）**：
  - `dws --version` → 首行 `dws version v1.0.74 (c1fff15…, 2026-12-23T11:02:11Z)`（约 0.1s）。
  - `dws auth status --readonly --format json` → 未登录时 `{"success":true,"authenticated":false,"message":"未登录",…}`；已登录实测（dws v1.0.74，2027-01-01）：`{"success":true,"authenticated":true,"token_valid":true,"corp_id":"…","corp_name":"…","user_id":"…","user_name":"…"}`（不含 `openDingTalkId`）。解析按候选键容错（`authenticated` / `token_valid`；账号字段优先实测键 `user_name` / `corp_name` / `user_id`，兼容 camelCase `userName`、`corpName`、`nick`、`userId` 等，递归查找）；已登录且缺 `open_dingtalk_id` / 姓名 / 企业时，再运行 `dws contact user get-self --format json` 补齐（实测取 `result[0].orgEmployeeModel.openDingTalkId`，姓名 / 企业兜底 `orgUserName` / `orgName`）。
  - `dws auth login --recommend --no-browser` → stderr 打印「登录钉钉 / 请在浏览器中完成扫码授权。 / 如果浏览器未自动打开，请手动访问: / https://login.dingtalk.com/oauth2/auth?…redirect_uri=http%3A%2F%2F127.0.0.1%3A<port>%2Fcallback… / 等待授权中…」；`--device` 流程的 stderr 有「授权码: XXXX-XXXX / 授权链接（已填入授权码）：/ https://login.dingtalk.com/oauth2/device/verify.htm?…」。
- **页面用 React Query 轮询**：集成页有任务在跑（下载中 / 等待授权）时每 2 秒刷新，空闲时每 10 秒刷新；不加 SSE / WebSocket，与事件页一致。
- **前端在设置侧栏新增「集成」入口 + 一个页面 + 首页一张引导卡**：`AppShell.tsx` 设置菜单新增「集成」链接（`/settings/integrations`，当前路由时 `aria-current="page"`）；新增 `web/src/pages/IntegrationsPage.tsx`、`web/src/api/integrations.ts`。首页 `HomePage.tsx` 的引导卡已于 2027-01-02 首页简化修订删除（见下「首页简化修订」）。

### 同域路径

- **既有相邻实现**：`internal/events`（dws 子进程的启动、终止、stderr 读取，见 `listener.go` / `term_unix.go` / `term_windows.go`）、`internal/gateway/events_api.go`（`EventsService` 接口 + `SetEvents` 挂载 + 503 文案）、`internal/service/config.go` 的 `[events]`（`dws_bin`）、`internal/gateway/server.go` 的 `routes()`、`cmd/silphium/gateway.go` 的 `attachEvents`。
- **新文件**：
  - `internal/integrations/types.go`：`Integration`、`Account`、`InstallJob`、`LoginJob` 与状态常量。
  - `internal/integrations/service.go`：`Service`、`Options`、`List` / `Get` / `StartInstall` / `StartLogin` / `CancelLogin` / `Logout`、探测与缓存、dws / npm 解析、`enrichAccount`（`contact user get-self` 补 open ID）。
  - `internal/integrations/job.go`：下载任务与登录任务（起子进程、读输出、解析授权链接、退出处理、取消 / 超时）。
  - `internal/integrations/dws.go`：`dws --version` 解析、`dws auth status` 解析、授权链接 / 授权码解析、候选键递归查找。
  - `internal/integrations/service_test.go`：解析单测 + 假 npm / 假 dws 脚本的流程测试（临时目录，真实子进程）。
  - `internal/gateway/integrations_api.go`：`IntegrationsService` 接口与 6 个 handler。
  - `web/src/api/integrations.ts`、`web/src/pages/IntegrationsPage.tsx`。
- **改动文件**：`internal/events/service.go`（`SetBin`、`Reconnect`、`HaltForLogout`、`ResumeAfterLogin`、`AuthStale`、bin 读写加锁）、`internal/events/notify.go`（通知器读当前 bin）、`internal/gateway/server.go`（接口字段、路由、关停时 `Stop()`）、`cmd/silphium/gateway.go`（`attachIntegrations`，`attachEvents` 启动前先用 `integrations.ResolveDWS` 把 `dws_bin` 解析成绝对路径）、`web/src/pages/HomePage.tsx`、`web/src/pages/EventsPage.tsx`（来源提示条加「前往平台集成下载 / 登录」链接）、`web/src/router.tsx`、`web/src/components/AppShell.tsx`、`web/src/styles.css`。
- **命名**：后端包 `internal/integrations`；接口前缀 `/api/integrations`；页面类统一 `.integrations-*`（原 `.home-guide*` 已随首页引导卡删除）；路由 `/ui/settings/integrations`。

### 接口轮廓

- **公司 API 标准**：老项目沿用旧约定。gateway 现有 REST JSON 约定：成功直接返回对象（列表 `{"items":[...]}` 风格），错误 `{"error":"..."}` + HTTP 状态码（400 / 404 / 409 / 503）；不引入公共 envelope，不建 message key 表（沿用既有纯中文错误文案）。路径 `/api/integrations/...` 与既有 `/api/events`、`/api/cmdb`、`/api/access` 同构。本服务没有用户输入参数。

| 方法 | 路径 | 做什么 | 对齐场景 | 分页参数 |
|------|------|--------|----------|----------|
| GET | `/api/integrations` | 全部集成（本期只有钉钉）的探测状态 + 两个任务状态 | 查看集成状态 | 无 |
| GET | `/api/integrations/{id}` | 单个集成；未知 id → 404 `未知集成` | 查看集成状态 | 无 |
| POST | `/api/integrations/{id}/install` | 发起下载 dws（npm 全局安装）；已有任务在跑 → 返回同一个任务 | 下载 dws | 无 |
| POST | `/api/integrations/{id}/login` | 发起登录钉钉（dws 授权流程）；已有任务在跑 → 返回同一个任务；未下载 dws → 400 | 登录钉钉 | 无 |
| POST | `/api/integrations/{id}/login/cancel` | 取消等待中的登录；没有等待中的任务 → 400 `没有等待中的登录` | 取消登录 | 无 |
| POST | `/api/integrations/{id}/logout` | 退出钉钉登录（`dws auth logout`）；成功后停止事件监听、已有事件不动；未登录 → 幂等返回当前状态；失败 → 502 | 退出登录 | 无 |

响应形状：

- `GET /api/integrations` → `{"items":[Integration]}`；`GET /api/integrations/dingtalk`、四个 POST 成功（200）都返回同一个形状：`{"item": Integration}`。

  ```json
  {"item":{"id":"dingtalk","name":"钉钉","description":"钉钉私聊、群聊（含 @我）、OA 审批与新邮件，经 dws 实时接入事件收件箱。","installed":true,"dws_path":"/opt/homebrew/bin/dws","version":"v1.0.74","npm_path":"/opt/homebrew/bin/npm","logged_in":false,"account":{"name":"","corp":"","open_dingtalk_id":"","user_id":""},"auth_message":"未登录","install":{"state":"succeeded","message":"","output":"added 9 packages in 5s","started_at":"2027-01-01T05:10:00Z","finished_at":"2027-01-01T05:10:05Z"},"login":{"state":"waiting","url":"https://login.dingtalk.com/oauth2/auth?…","code":"","message":"","started_at":"2027-01-01T05:11:00Z"},"checked_at":"2027-01-01T05:11:02Z"}}
  ```

  - 顶层时间字段一律 UTC RFC3339Nano；可选字段为空时省略（`omitempty`）。
  - `install.state` ∈ `idle` / `running` / `succeeded` / `failed`；`install.output` 是输出尾部（≤ 8 KiB）；`install.message` 是失败原因（成功时为空）。
  - `login.state` ∈ `idle` / `starting` / `waiting` / `authorized` / `failed` / `cancelled` / `timeout`；`login.url` 是钉钉授权链接（抓到后才有）；`login.code` 是授权码（输出里有才有）；`login.message` 是失败 / 超时原因。
  - `installed=false` 时 `dws_path`、`version` 省略，`auth_message` 为空；`logged_in=false` 时 `account` 各字段为空串；`npm_path` 找不到 npm 时省略。
- 错误映射：
  - 集成服务未挂载 → 503 `{"error":"平台集成服务未启用"}`。
  - 未知 id（两个 GET 与四个 POST）→ 404 `{"error":"未知集成"}`。
  - 发起登录但找不到 dws → 400 `{"error":"未找到 dws，请先下载"}`。
  - 取消登录但没有等待中的登录任务 → 400 `{"error":"没有等待中的登录"}`。
  - 退出登录失败（dws 非零退出 / 超时）→ 502 `{"error":"退出登录失败：<原因>"}`。
  - 下载进行中再次发起 install → 200，返回同一个进行中任务的当前状态（幂等，不报 409）；登录同理。
- 请求 / 响应约定：POST 不带请求体（或忽略请求体）；字段名小写下划线。

### 数据模型与约束

- **不落库**：集成状态全部来自实时探测与内存中的两个任务；gateway 重启后 `install` / `login` 回到 `idle`，探测结果照常准确。不新增 SurrealDB schema。
- **Integration（内存视图）**：`id`（固定 `dingtalk`）、`name`（「钉钉」）、`description`、`installed`、`dws_path`、`version`、`npm_path`、`logged_in`、`account{name,corp,open_dingtalk_id,user_id}`、`auth_message`、`reauth_required`（仅登录态失效时出现，`omitempty`）、`install`、`login`、`checked_at`。
- **InstallJob**：`state`、`message`、`output`（尾部 ≤ 8 KiB，按字节截断后去掉不完整首行）、`started_at`、`finished_at`。
- **LoginJob**：`state`、`url`、`code`、`message`、`started_at`、`finished_at`。
- **探测缓存**：探测结果（installed / dws_path / version / logged_in / account / auth_message / npm_path / auth checked_at）缓存 2 秒；`StartInstall`、`StartLogin`、`CancelLogin`、`Logout` 与任务进入终态时清缓存。任务状态本身每次读取都取最新。
- **dws 解析顺序**：① `[events].dws_bin`（含路径分隔符 → 必须存在且可执行；否则 `exec.LookPath`）；② `npm prefix -g` 得到的全局 bin 目录下的 `bin/dws`（Windows 为 `dws.cmd`）；③ 固定候选目录：`/opt/homebrew/bin`、`/usr/local/bin`、`~/.npm-global/bin`、`~/.local/bin`、`~/.volta/bin`、`~/Library/pnpm`、`~/.yarn/bin`，以及 nvm 的 node bin 目录（`$NVM_BIN` 优先，其后 `$NVM_DIR`、`$XDG_CONFIG_HOME/nvm`、`~/.nvm`、`~/.config/nvm` 下的 `versions/node/*/bin`，按版本号从新到旧；gateway 不是从登录 shell 启动时 PATH 里没有 nvm，靠这一步找到 `~/.config/nvm/versions/node/<ver>/bin/dws`）。按序取第一个可执行的。找不到时 `installed=false`。
- **npm 解析顺序**：`Options.NpmBin`（测试用）→ nvm 目录里的 npm（同上 nvm 目录，新版本优先；系统 `/usr/bin/npm` 往 `/usr/local/lib/node_modules` 装会 EACCES，所以排在 PATH 前）→ `exec.LookPath("npm")` → 固定候选目录（含 nvm 目录）。找不到时 `npm_path` 省略，发起下载直接失败（`install.state=failed`，文案「未找到 npm：请先安装 Node.js（自带 npm）」）。
- **版本解析**：`dws --version` 输出里第一个 `v\d+\.\d+\.\d+`；超时 3 秒，超时或失败时 `version` 省略但 `installed` 仍为 true。
- **登录解析**：合并 stdout + stderr 逐行扫描；链接正则 `https://login\.dingtalk\.com/\S+`；授权码正则 `授权码[:：]\s*([A-Za-z0-9-]+)`。
- **并发**：下载任务与登录任务各自一个 `sync.Mutex` 保护的作业槽；不同作业互不阻塞；同一任务重复发起幂等返回当前作业。登录取消与超时先置终态再终止子进程；子进程退出回调只在作业仍是本次启动时改写状态（避免覆盖已取消 / 超时）。
- **子进程**：`exec.CommandContext` + 独立进程组（Unix `Setpgid`，Windows 直接 Kill），取消时杀整个进程组；读取用 `StdoutPipe` / `StderrPipe` 双 goroutine 扫描并合并到同一日志缓冲；输出行上限缓冲不做无限增长（安装输出只留尾部 8 KiB；登录只解析链接 / 授权码且保留最后 4 KiB 用于失败文案）。
- **进程环境**：子进程继承 gateway 的环境变量（含 PATH、HOME、npm 配置），并把所执行文件（dws / npm 的绝对路径）所在目录前置到 PATH——dws 是 `#!/usr/bin/env node` 脚本，配套的 node 就在它旁边；不额外注入凭证。

### 失败态与边界

| 场景 | 后端行为 | 状态 / 文案 |
|------|----------|-------------|
| 本机没有 npm | 不启动安装进程 | `install.state=failed`，`message=未找到 npm：请先安装 Node.js（自带 npm）` |
| npm 非零退出 | 收尾任务、清探测缓存 | `install.state=failed`，`message` 取输出里的 `Error: …` 行（其次 `code …` 行，再次最后一个非空行），否则 `npm install 退出：<err>` |
| npm 超时（10 分钟） | 杀进程组 | `install.state=failed`，`message=下载超时（10 分钟），请检查网络后重试` |
| npm 成功但找不到 dws | 任务仍成功但 `installed=false`，下次探测再看 | `install.state=succeeded`，探测结果如上 |
| 下载中重复 POST install | 不加锁等待，直接读当前作业 | 200 `{"item": Integration}`（`install.state=running`） |
| 已下载时 POST install | 不启动 npm | 200 `{"item": Integration}`（`installed=true`，`install` 保持上次结果） |
| 已登录时 POST login | 不启动 dws | 200 `{"item": Integration}`（`logged_in=true`，`login` 保持上次结果） |
| 登录态已失效时 POST login（`reauth_required=true`） | 照常启动 `dws auth login` | 200 `{"item": Integration}`（`login.state=starting`，随后 waiting）；授权成功后 `reauth_required` 消失、监听重连 |
| 子进程启动失败 | 任务直接收尾 | `install`：`启动 npm 失败：<err>`；`login`：`启动 dws 失败：<err>` |
| 未下载 dws 时 POST login | 不启动进程 | 400 `{"error":"未找到 dws，请先下载"}` |
| 登录进程退出 0 但仍未登录 | 复核登录态 | 已登录 → `authorized`；否则 `login.state=failed`，`message=登录未完成：dws auth login 已退出，但钉钉仍未登录` |
| 登录进程非零退出 | 复核登录态 | 已登录 → `authorized`；否则 `failed`，`message` 取输出最后一个非空行 |
| 取消登录 | 置 `cancelled`、杀进程组 | `login.state=cancelled`，`message=已取消登录` |
| 取消时没有等待中的登录 | 不改状态 | 400 `{"error":"没有等待中的登录"}`（登录任务已是终态时也返回 400） |
| 登录等待超过 5 分钟 | 置 `timeout`、杀进程组 | `login.state=timeout`，`message=授权链接已过期，请重新发起登录` |
| 登录已授权后事件重连 | 调 `events.Reconnect()`：重新解析 self ID / 邮箱 UID（为空时），逐个重起未暂停来源的监听 | 事件页来源状态在下一个重试周期内变 `connected` |
| 下载成功后事件重连 | `events.SetBin(新路径)` + `events.Reconnect()` | 事件监听改用新路径启动 |
| 集成服务未挂载 | 路由仍注册 | 503 `平台集成服务未启用` |
| 未知集成 id | 不进服务 | 404 `未知集成` |
| 并发的 Reconnect / pause / resume | `events.Service` 用 `opsMu` 串行化生命周期操作 | 不出现重复启动或悬空监听 |
| 退出登录（已登录） | 先取消等待中的登录任务，再运行 `dws auth logout`（超时 30 秒）；成功后清缓存、登录任务归零（`idle`，清 url / code / message）、调 `OnLoggedOut` → `events.HaltForLogout()` | 200 `{"item": Integration}`：`logged_in=false`，账号清空；事件来源 `waiting_login`，detail「已退出登录：在平台集成页点「登录钉钉」恢复接收」；账本不变 |
| 退出登录（未登录 / 未安装 dws） | 不跑命令，幂等返回 | 200 `{"item": Integration}`（不改任何状态） |
| 退出登录失败（dws 非零退出 / 超时） | 不改状态、不停监听、清缓存以便重试 | 502 `{"error":"退出登录失败：<输出最后一个非空行或错误>"}` |
| 退出后点下载 / 安装完成（`OnDWSReady`） | `events.SetBin` + `events.Reconnect()`；`Reconnect` 不清 `halted`，不启动监听 | 事件来源保持 `waiting_login` |
| 退出后重新登录成功 | `OnAuthorized` → `events.ResumeAfterLogin()`：清 `halted`，走 `Reconnect` 流程（重新解析 self ID / 邮箱 UID） | 监听重起，来源在下一个周期内变 `connected` |
| 已暂停的来源遇到退出登录 | `HaltForLogout` 不启动也不改它的状态 | 该来源仍为 `paused`；恢复不自动解除暂停 |

### 退出登录修订（2027-01-01）

- **`integrations.Service.Logout(ctx, id)`**：`id != dingtalk` → `ErrNotFound`；先取消等待中的登录任务（置 `cancelled`「已取消登录」）；探测（强制刷新）发现 dws 未安装或未登录 → 幂等返回 `Get(ctx, id)`，不跑命令；否则用 `exec.CommandContext` 超时 30 秒运行固定的 `dws auth logout`。非零退出 / 超时 → `ErrLogoutFailed`（`退出登录失败：<输出最后一个非空行，空则错误>`），不改状态、不停监听、清探测缓存；成功 → 清探测缓存、登录任务归零（`idle`，清 url / code / message / 时间），调用 `Options.OnLoggedOut()`，返回 `Get(ctx, id)`（`logged_in=false`）。
- **`events.Service.HaltForLogout()`**：`opsMu` 串行化；置 `halted=true`；对每个来源 `stopSource`，逐个 `wg.Wait()`；暂停中的来源保持 `paused` 不动，其余来源的全部监听置 `StateWaitingLogin`，`detail="已退出登录：在平台集成页点「登录钉钉」恢复接收"`。`startSource` 在 `halted` 时不启动监听，后台不重试、不再起 dws 监听进程。
- **`events.Service.ResumeAfterLogin()`**：清 `halted` 后走 `Reconnect` 流程（空 self ID / 邮箱 UID 重新解析，逐个重起未暂停来源的监听）。`Reconnect()` 本身不清 `halted`（`OnDWSReady` 在已退出状态下不重启监听）。
- **接线**：`attachIntegrations` 里 `Options.OnLoggedOut = func() { ev.HaltForLogout() }`、`Options.OnAuthorized = func() { ev.ResumeAfterLogin() }`；`OnDWSReady` 仍是 `ev.SetBin(path); ev.Reconnect()`。
- **接口**：`POST /api/integrations/{id}/logout` → 200 `{"item": Integration}`；`ErrLogoutFailed` → 502 `{"error":"退出登录失败：…"}`；`IntegrationsService` 接口加 `Logout`。
- **不落库**：`halted` 只在进程内；gateway 重启后按原有「未登录」流程探测（监听起后拿到未登录 → 等待登录 + 30 秒重试），没有登录态就收不到消息。账本（`event_item` / `event_message` / `triage` / `triage_case`）一律不动。
- **页面**：见 [integrations.page.md](integrations.page.md)「退出登录」按钮与确认弹窗。

### 首页简化修订（2027-01-02）

- **首页不再读取集成状态**：`web/src/pages/HomePage.tsx` 删除 `DingTalkGuide` / `GuideStep`、`listIntegrations` 查询与 `.home-guide*` 样式，只保留 `hello world`；`GET /api/integrations` 与集成页轮询不变。
- **入口收敛**：钉钉接入只从「设置 → 集成」进入（侧栏设置菜单「平台」组）与事件页来源提示条的「前往平台集成下载 / 登录」；首页引导卡（原 R7）删除。导航调整见 [../home/home.md](../home/home.md)。
- **退出登录 / 失效提示不变**：`POST /api/integrations/{id}/logout`、`reauth_required`、`AuthStale` 等后端行为与集成页交互不受影响。

### 运行与部署路径

- **运行路径**：gateway 进程内；`cmd/silphium/gateway.go` 在 `attachEvents` 之后调 `attachIntegrations(srv, cfg, ev)`；`integrations.Service` 不自己起 goroutine 直到有任务发起。gateway 退出（`Server.Start` 的 ctx 取消）时，`integrations.Service.Stop()` 终止进行中的下载 / 登录子进程（由 `Server` 在等待 `eventsDone` 之前或之后调用，最多等 3 秒），避免留下孤儿 `npm` / `dws auth login` 进程。
- **部署配置说明**：不新增配置项；沿用 `[events].dws_bin`（默认 `dws`）。gateway 进程需要能继承到用户 PATH（含 npm / node）；找不到时集成页会明确提示。npm 全局目录需对当前用户可写（Apple Silicon Homebrew 的 `/opt/homebrew` 默认是当前用户可写）；不可写时 npm 自己会报 `EACCES`，页面显示 npm 输出里的错误行。
- **无迁移**：不新增 SurrealDB schema、不改既有表。

### 验收对齐与优先级

- 自动化：`go test ./internal/integrations/ -count=1`（解析单测 + 假 npm / 假 dws 的下载、登录、取消、超时、退出登录流程）、`go test ./internal/events/ -count=1`（`SetBin` / `Reconnect` / `HaltForLogout` / `ResumeAfterLogin`）、`go test ./internal/gateway/ -run TestIntegrations -count=1`、`make check`、`npm --prefix web run build`。
- live 走查：本机没有 npm 时走失败态；本机有 npm 时在页面上真点「下载 dws」（全局安装 `dingtalk-workspace-cli`），再点「登录钉钉」看授权链接出现、取消登录，并检查集成页状态随下载 / 登录变化。
- 真实钉钉授权（用户扫码确认）与已登录后的账号字段解析：待用户在页面上完成一次授权后按实样校正，记在 `docs/integrations/acceptance.md`「未做 / 待实测」。

### 设计对说明交叉验证

- 产品说明每条 R 都能在「接口轮廓」找到对应端点，或在「数据模型与约束」「失败态与边界」找到落点：R1 ↔ 探测 + 缓存；R2 / R3 ↔ `POST install` + 依赖表；R4 / R5 / R6 ↔ `POST login`、`POST login/cancel` + 登录解析 + 超时；R8 ↔ 只执行固定命令；R9 ↔ 配置复用；R10 ↔ 503 / 404 映射；R11 ↔ `POST logout` + `HaltForLogout` / `ResumeAfterLogin` + 失败态表退出登录各行。
- feature 场景每个 Then 都对应具体字段或元素：徽标文字、按钮文案、授权链接 `href`、`install.state` / `login.state`、`installed` / `logged_in` 布尔、`aria-current`、按钮 `disabled`。
- 页面三层里的类名（`.integrations-*`）与组件层「有什么 / 关键约束」一一对应；样式层只引用既有变量与 4px 刻度。

### 技术不做

- 不做卸载 dws、升级 dws（`npm update -g` 仍可在终端做）。
- 不做删除凭证、不踢其他设备下线（退出登录只清本机登录态）。
- 不做其他平台集成（飞书、企业微信…）的接口、卡片或占位。
- 不做 SSE / WebSocket 推送到页面（用 React Query 轮询）。
- 不做终端交互式扫码（不经 /dev/tty），只经子进程输出解析授权链接。
- 不把请求体或任何用户输入拼进命令；不做自定义 npm registry / 代理配置界面。
- 不落库、不做审计表、不做多用户与权限。
- 不随包分发 dws 或 Node.js。
