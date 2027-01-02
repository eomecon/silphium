# 平台集成（integrations）验收记录

日期 2027-01-01；版本 **0.13.0**；环境 macOS/arm64，Go 1.27.5，gateway `127.0.0.1:20188`（pid 74663），SurrealDB `ws://127.0.0.1:20180`。本机初始没有 `dws`，live 走查里通过新页面的「下载 dws」按钮真实安装了 `dingtalk-workspace-cli` 1.0.74（`/opt/homebrew/bin/dws`）。

## 自动化验证（全部 PASS）

| 命令 | 结果 |
|------|------|
| `go test ./internal/integrations/ -count=1` | PASS：解析单测（版本 / 授权链接 / 授权码 / 登录态 JSON / 最后非空行）+ 假 npm / 假 dws 脚本流程测试（未安装与错误映射、下载成功与幂等、下载失败、无 npm、登录授权成功并回调、等待中取消、超时、非零退出、退出 0 未登录） |
| `SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/events/ -count=1 -run Integration` | PASS（0.12.0 的假 dws + 真 SurrealDB 流程仍通过；`TestSetBinAndReconnectRestartsListeners` 在普通 `go test ./internal/events/` 里 PASS：`SetBin` / `Reconnect` 换 bin 重起 5 个监听并解析 self ID / 邮箱 UID） |
| `go test ./internal/gateway/ -run TestIntegrations -count=1` | PASS（5 条路由转发、503 未挂载、404 / 400 / 500 错误映射） |
| `make check` | PASS（fmt-check / vet / test / lint `0 issues`） |
| `npm --prefix web run build` | PASS（tsc + vite） |
| `python3 /Users/hoofor/.agents/skills/ct-indie/scripts/check_design_thin.py docs/spec/integrations/integrations.md` | `OK: 开发设计非薄（1 个文件）` |
| `python3 /Users/hoofor/.agents/skills/ct-ui/scripts/check_frontend_bdd.py docs/spec/integrations/integrations.feature.md --page docs/spec/integrations/integrations.page.md --project .` | `OK: 前端 BDD 断言可判定` |
| `python3 scripts/readme.py --check` | `readme outputs are up to date` |

## 场景对照（A1–A24）

| 编号 | 场景 | 结论 | 证据 |
|------|------|------|------|
| A1 | 设置侧栏新增「集成」入口 | 通过（live UI） | Playwright：设置菜单第一项「集成」→ `/ui/settings/integrations`，标题「集成 · Silphium Gateway」，页头 h1「平台集成」 |
| A2 | dws 未下载时显示未下载 | 通过（live UI + API） | `GET /api/integrations` → `installed=false, npm_path=/opt/homebrew/bin/npm, logged_in=false, install.state=idle, login.state=idle`；卡片徽标「未下载」「未登录」、主按钮「下载 dws」 |
| A3 | dws 已下载时显示版本与路径 | 通过（live UI + API） | 下载成功后 API `installed=true, version=v1.0.74, dws_path=/opt/homebrew/bin/dws`；卡片信息行「dws 版本 v1.0.74」「dws 路径 /opt/homebrew/bin/dws」 |
| A4 | 钉钉已登录时显示账号 | 通过（live + 自动化） | 真实登录后 `dws auth status --readonly --format json` 返回 `corp_name=重庆悦派对信息科技有限公司`、`user_name=胡毅`、`user_id=21453708251050372`；0.13.1 按实样校正候选键（`user_name` / `corp_name` / `user_id`）并用 `dws contact user get-self --format json` 补 `open_dingtalk_id`（`DzOgVAtFso3Qh7o7k8rzS5aVEiPAMqWpvX`），见「已登录实样校正（0.13.1）」 |
| A5 | 点「下载 dws」开始安装并看到进度 | 通过（live UI） | 点击后徽标加「下载中」，状态文字「正在下载 dws，可能需要一两分钟…」，安装输出块「等待输出…」，按钮消失 |
| A6 | 下载成功后状态变为已下载并自动重连 | 通过（live） | 真实 `npm install -g dingtalk-workspace-cli --no-audit --no-fund` 退出 0（输出 `added 9 packages in 4s`）；API `install.state=succeeded`、`installed=true`；吐司「dws 下载完成」；`/api/events/sources` 由「executable file not found」变为 IM×3 + OA 监听 `waiting_login`（`Reconnect` 生效） |
| A7 | 下载失败时显示原因并可重试 | 通过（自动化） | `TestInstallNpmFailure`：假 npm 退出 1 → `install.state=failed`，`message` 为最后一行 `npm ERR! errno -13`，`output` 含 `npm ERR! code EACCES`；页面失败分支显示「下载失败：…」与「重试下载」（代码路径，live 未真实触发） |
| A8 | 找不到 npm 时提示先安装 Node.js | 通过（自动化） | `TestInstallWithoutNpm`：`install.state=failed`，`message=未找到 npm：请先安装 Node.js（自带 npm）` |
| A9 | 下载进行中重复点击不会重复安装 | 通过（自动化） | `TestInstallSuccessAndAlreadyInstalled`：已安装后再次 `StartInstall` 不调 npm（调用计数 1）；`runInstall` 作业槽互斥、运行中重复发起返回当前作业 |
| A10 | 点「登录钉钉」生成授权链接 | 通过（live） | 真实 `dws auth login --recommend --no-browser`：API `login.state=waiting`，`login.url=https://login.dingtalk.com/oauth2/auth?…redirect_uri=http%3A%2F%2F127.0.0.1%3A54588%2Fcallback…`；页面徽标「等待授权」、状态「等待钉钉授权…」、链接按钮「打开钉钉授权页」、「取消登录」 |
| A11 | 未生成授权链接前提示正在准备 | 通过（代码路径） | 状态 `starting` 分支渲染「正在生成授权链接…」+「取消登录」，无空链接；自动化 `TestLoginWaitingThenCancel` 观察到 `waiting` 且 URL 非空，`starting` 为瞬时中间态未单独断言 |
| A12 | 授权完成后自动变为已登录并自动重连 | 通过（自动化 + live 重连） | `TestLoginAuthorized`：假 dws 打印链接 → 写登录态 → 退出 0 → `login.state=authorized`、`logged_in=true`、账号解析、`OnAuthorized` 调用 1 次；live：本机真实登录完成后 `GET /api/integrations` 为 `logged_in=true` + 账号，`/api/events/sources` 五个监听（im×3 / oa / mail）全部 `connected`（真实授权确认不是经本页按钮完成的，见「未做 / 待实测」） |
| A13 | 取消登录终止等待 | 通过（live + 自动化） | live：点「取消登录」→ API `login.state=cancelled, message=已取消登录`，日志 `finished_at` 写入；吐司「已取消登录」；页面回到「登录钉钉」+ 状态条「已取消登录」；`pgrep -fl "auth login"` 为空（wrapper 与 vendor 进程均已退出）。自动化 `TestLoginWaitingThenCancel` 断言取消后状态不被退出回调覆盖、重复取消返回 400 |
| A14 | 登录失败时显示原因 | 通过（自动化） | `TestLoginFailureAndNoAuthExit`：非零退出且输出 `错误: 授权被拒绝` → `failed` 且 message 含「授权被拒绝」；退出 0 仍未登录 → `failed` 且 message 含「登录未完成」 |
| A15 | 登录超时提示重新发起 | 通过（自动化） | `TestLoginTimeout`（LoginTimeout 设为 300ms）：`login.state=timeout`，`message=授权链接已过期，请重新发起登录`；页面超时分支显示该文案与「重新登录」按钮 |
| A16 | 未下载 dws 时不能发起登录 | 通过（自动化） | `TestGetNotInstalledAndErrors`：`StartLogin` → `ErrDWSMissing`；gateway 映射 400 `未找到 dws，请先下载` |
| A17 | dws 未下载时首页显示下载引导 | 通过（live UI） | Playwright 首页：区域「先把钉钉接进来」，第 1 步「下载 dws」徽标「当前步骤」、第 2/3 步「未开始」，按钮「前往下载 dws」→ `/ui/settings/integrations` |
| A18 | dws 已下载未登录时首页显示登录引导 | 通过（live UI） | 下载后回首页：第 1 步「已完成」+「已下载 v1.0.74」，第 2 步「登录钉钉」徽标「当前步骤」，按钮「前往登录钉钉」→ `/ui/settings/integrations` |
| A19 | 已下载且已登录时首页不显示引导 | 通过（live UI） | 真实登录后首页不再出现「先把钉钉接进来」引导卡，只剩 hello world；集成页显示「已下载 / 已登录」、账号「胡毅 · 重庆悦派对信息科技有限公司」与「打开事件收件箱」 |
| A20 | 集成服务不可用时首页不受影响 | 通过（代码路径 + 单测 503） | 首页 query `retry: false`，错误时 `query.data` 为空 → 不渲染引导、不弹吐司；503 文案由 `TestIntegrationsRoutesDisabledWithoutService` 覆盖 |
| A21 | 未知集成返回 404 | 通过（live + 自动化） | live：`GET /api/integrations/unknown` → 404 `{"error":"未知集成"}`；自动化覆盖 4 个入口的 404 映射 |
| A22 | 集成服务未挂载返回 503 | 通过（自动化） | `TestIntegrationsRoutesDisabledWithoutService`：5 条路由均 503 `平台集成服务未启用` |
| A23 | 只执行固定命令，不接受用户输入 | 通过（代码审阅） | `integrations.Service` 的 5 个方法只接收 `id`（仅用于比对 `dingtalk`），不读 `r.Body`；命令参数在 `job.go` 写死：`npm install -g --no-audit --no-fund dingtalk-workspace-cli`、`dws auth login --recommend --no-browser`；探测固定 `--version` / `auth status --readonly --format json` / `prefix -g` |
| A24 | 页面轮询刷新状态 | 通过（代码 + live 观察） | 集成页 `refetchInterval`：任务进行中（下载 running / 登录 starting 或 waiting）2000ms，否则 10000ms；首页 15000ms；live：点击后 2 秒内看到状态变化 |

## live 走查（2027-01-01 12:1x–13:1x UTC+8）

- `make update-local`：`build OK`、`install OK`、`restart pid 65463 -> 73730`、`health OK`、`ui 2/2 assets match`；按实测校正 IM 监听参数后再次 `make update-local` → pid 74663。
- `GET /api/integrations`（初始）：`installed=false, npm_path=/opt/homebrew/bin/npm, logged_in=false`，`install.state=idle`，`login.state=idle`。
- Playwright 首页 → 引导卡（第 1 步当前，按钮「前往下载 dws」）→ 点击进集成页 → 截图：设置菜单「集成 / 模型 / 观测 / 调试」，钉钉卡「未下载 / 未登录」+「下载 dws」。
- 点「下载 dws」→ 截图「下载中 / 正在下载 dws，可能需要一两分钟… / 安装输出：等待输出…」→ 真实 npm 全局安装成功（`added 9 packages in 4s`）→ 页面变「已下载 / 未登录」、信息行 v1.0.74 与 /opt/homebrew/bin/dws、说明「dws 已就绪…」+「登录钉钉」。
- 事件收件箱联动：`/api/events/sources` 在安装 + `Reconnect` 后由「启动 dws 失败」变 IM×3 + OA `waiting_login`（等待登录文案已指向平台集成页）；mail 在未登录时仍为「无法获取邮箱账号 UID」（登录后可解析）。
- 点「登录钉钉」→ 截图「等待授权 / 等待钉钉授权… / 打开钉钉授权页 / 取消登录」，API `login.url` 为真实 `https://login.dingtalk.com/oauth2/auth?...redirect_uri=http%3A%2F%2F127.0.0.1%3A54588%2Fcallback...`。
- 点「取消登录」→ 吐司「已取消登录」、状态条「已取消登录」、按钮回「登录钉钉」；`pgrep -fl "auth login"` 为空。
- 首页（已下载未登录）→ 第 1 步「已完成 已下载 v1.0.74」、第 2 步「当前步骤」、按钮「前往登录钉钉」。
- 负向：`GET /api/integrations/unknown` → 404 `{"error":"未知集成"}`；`POST /api/integrations/dingtalk/login/cancel`（无等待中登录）→ 400 `{"error":"没有等待中的登录"}`；`/ui/settings/integrations` → 200。
- 窄窗（760×900）：`window.innerWidth=760, document.documentElement.scrollWidth=760`（无横向溢出），信息行单列、登录按钮整行；截图留存会话目录 `.playwright-cli/`。
- 事件页 `/ui/events`：来源提示条出现「前往平台集成下载」/「前往平台集成登录」链接；「未找到可用的 dws」提示在 dws 已安装、mail UID 获取失败时不再误报（本次一并修正）。

## 已登录实样校正（0.13.1 补丁，随下一版发布）

用户在 2027-01-01 13:2x–13:3x（UTC+8）于本机完成真实钉钉登录后：

- `dws auth status --readonly --format json` 实样：`success / authenticated / token_valid / refresh_token_valid / expires_at / corp_id / corp_name / user_id / user_name`——没有 `openDingTalkId`，账号字段是 snake_case（`user_name`、`corp_name`、`user_id`）。0.13.0 的候选键不含 `user_name`，姓名显示为空；0.13.1 把实测键放最前，并在已登录且缺 open ID / 姓名 / 企业时调 `dws contact user get-self --format json`（实样 `result[0].orgEmployeeModel.openDingTalkId` = `DzOgVAtFso3Qh7o7k8rzS5aVEiPAMqWpvX`，`orgUserName` = 胡毅）补齐；单测 `TestParseAuthStatus`（真实形状）与 `TestProbeEnrichesAccountFromGetSelf` 覆盖。
- 真实登录后事件收件箱五个监听（im all-direct / all-group / at-me、oa、mail）全部 `connected`，`dws mail mailbox list --format json` 实样返回 `emailAccounts[0].emailUid` 被解析；已入账 3 条真实群消息（`im_group`，按规则不通知，见 `docs/events/acceptance.md`）。
- 集成页已登录态 live 走查：徽标「已下载」「已登录」，信息行「dws 版本 v1.0.74」「dws 路径 /opt/homebrew/bin/dws」「登录账号 胡毅 · 重庆悦派对信息科技有限公司」，操作区「事件收件箱已经可以使用。」+「打开事件收件箱」，无「登录钉钉」按钮；首页引导消失。

## 未做 / 待实测

- **经本页按钮完成一次真实授权确认**：live 的「登录钉钉」只发起到「等待授权」并取消（链接、取消、进程清理已实测）；真实登录态是在页面外完成的（之后 0.13.1 校正了已登录解析）。「等待授权 → 点授权页确认 → `authorized` 吐司 → 监听重连」的完整页面路径由假 dws 自动化 `TestLoginAuthorized` 覆盖，未在真实钉钉页面上按按钮走完一遍。
- **下载失败 / 无 npm / 登录失败 / 超时 / 幂等**：由假 npm / 假 dws 自动化覆盖，live 只走了真实下载成功与真实登录发起 / 取消。
- 其他平台集成卡片、卸载 / 升级 dws：0.13.0 期「不做」项，未实现（退出登录见下节）。

## 退出登录修订（2027-01-01，随 0.15.0 发布）

- 规格：`integrations.md` R11 + 开发设计「退出登录修订」、`integrations.feature.md`「退出登录」7 条场景、`integrations.page.md` 已登录区按钮 + 退出确认框 + 失败态；`check_design_thin.py` OK、`check_frontend_bdd.py` OK、`check_page_layout.py` OK。
- 后端：`integrations.Service.Logout`（先取消等待中的登录任务；未安装 / 未登录幂等返回；否则 30 秒超时运行固定 `dws auth logout`；成功清探测缓存、登录任务归零、调 `OnLoggedOut`；失败 `ErrLogoutFailed` → gateway 502，状态与监听不动）；`events.Service.HaltForLogout`（停全部监听并等待退出、未暂停来源置 `waiting_login` +「已退出登录：在平台集成页点「登录钉钉」恢复接收」、`halted` 后 `startSource` / `Reconnect` 都不再起监听、不重试；暂停来源保持 `paused`）；`events.Service.ResumeAfterLogin`（清 `halted` 后走 `Reconnect`）；`attachIntegrations`：`OnAuthorized → ResumeAfterLogin`、`OnLoggedOut → HaltForLogout`、`OnDWSReady → Reconnect`（不清 `halted`）。
- 接口：`POST /api/integrations/{id}/logout` → 200 `{"item": Integration}`；未知 id 404；`dws auth logout` 失败 → 502 `{"error":"退出登录失败：<原因>"}`；未挂载 503。
- Web：已登录区「打开事件收件箱」旁加次按钮「退出登录」→ 确认框（标题「退出钉钉登录」、说明「退出后本机不再接收钉钉消息，事件收件箱已有的消息不会被清理。」、「取消」/「确认退出」）；确认中「退出中…」且按钮禁用；Esc / 遮罩 /「取消」关闭；失败在框内 `.notice`（`role="alert"`）显示原因；成功关闭确认框、状态变未登录（账号清空、回登录区）、吐司「已退出钉钉登录」。
- 自动化（全过）：`go test ./internal/integrations/ -count=1`（`TestLogoutSuccess` 含二次调用幂等与 `OnLoggedOut` 只调一次、`TestLogoutFailureKeepsState`、`TestLogoutCancelsPendingLogin`）；`go test ./internal/events/ -run TestHaltForLogout -count=1 -v`（`TestHaltForLogoutStopsListenersUntilLogin`：停后 5 个监听全 `waiting_login` + detail、`Reconnect` 不重起、`ResumeAfterLogin` 后恰好再起 5 个；`TestHaltForLogoutLeavesPausedSourceAlone`）；`go test ./internal/gateway/ -run TestIntegrations -count=1`（logout 转发、404、502、503）；`make check`、`make check-ui`。
- **真实退出未在本机点**：点「确认退出」会清掉本机真实钉钉登录态（需要重新扫码登录才能恢复接收），留待用户本人需要时点一次；`dws auth logout` 的真实执行只用假 dws 自动化覆盖。

## 登录态失效提示与探测补丁（2027-01-01，随 0.15.0 发布）

- 规格：`integrations.md` R12（`reauth_required`）、页面三层与首页引导卡同步。
- 登录态失效提示：`events.Service.AuthStale()`（任一监听因认证失败停在 `waiting_login` 且未主动退出登录）；`integrations` 视图 `reauth_required=true` 时 `POST login` 不再因 `logged_in=true` 短路；集成页徽标「需要重新登录」、账号标「（登录已失效）」、主按钮「重新登录」，首页引导卡显示第 2 步「登录已失效，需要重新登录钉钉恢复接收」。
- 探测：dws / npm 查找覆盖 nvm 目录（`TestNvmConfigDWSDiscovery`、`TestNvmDWSInHomeNvm`、`TestFindNpmPrefersNvmOverSystem`、`TestWithBinOnPath`）；npm 失败原因取 `Error:` 行（`TestNpmFailureLine`）。
- doctor：schema 必查表 / 索引补上 0036 新增项（`TestRequiredIndexesExistAfterMigrations`）。
- 自动化（全过）：以上用例 + `TestAuthStaleFollowsListenerAuthFailure`、`TestReauthRequiredAllowsLoginOverStaleStatus`；`make check`、`make check-ui`。

## 首页简化修订（2027-01-02，随 0.16.0，未发布）

- 规格：`integrations.md` 原 R7 划掉 + 开发设计「首页简化修订」、`integrations.feature.md` 首页场景改为「首页不再显示钉钉引导卡」、`integrations.page.md` 去掉首页引导三层；导航调整见 [../home/acceptance.md](../home/acceptance.md)。
- 实现：`web/src/pages/HomePage.tsx` 只留 hello world（删 `DingTalkGuide` / `GuideStep`、`listIntegrations` 查询与相关导入）；`web/src/styles.css` 删除 `.home-page-guide` / `.home-guide*`。
- 实看：`/ui/` 不请求 `/api/integrations`、无引导卡；`/ui/settings/integrations` 集成卡正常；后端零改动。
