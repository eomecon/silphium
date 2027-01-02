# 平台集成（integrations）

- [integrations.md](integrations.md) — 产品说明 + 开发设计（0.13.0；0.15.0 修订：退出登录 R11、登录态失效提示 R12；2027-01-02 首页简化修订：删除首页引导卡，原 R7）
- [integrations.feature.md](integrations.feature.md) — 行为场景
- [integrations.page.md](integrations.page.md) — 页面三层（集成页 `/ui/settings/integrations`；原首页引导 `/ui/` 已于 2027-01-02 删除）

验收记录见 [docs/integrations/acceptance.md](../../integrations/acceptance.md)。

## 本期任务清单

- [x] 后端 `internal/integrations`：探测（dws 路径 / 版本 / 登录态 / 账号）、下载任务（npm 全局安装）、登录任务（dws 授权链接 / 取消 / 超时）
- [x] 事件收件箱联动：`events.Service.SetBin` / `Reconnect`；下载成功、登录成功后自动重连
- [x] gateway `/api/integrations` 5 条路由 + 503 / 404 / 400 映射
- [x] Web：设置侧栏「集成」、`/ui/settings/integrations` 平台集成页、首页引导卡
- [x] 文档：规格、验收记录、CHANGELOG 0.13.0、README

## 退出登录修订任务清单（2027-01-01）

- [x] 规格三层同步：产品说明 R11 + 开发设计「退出登录修订」、行为场景 7 条、页面三层（「退出登录」按钮 + 确认框 + 失败态）
- [x] 设计：`integrations.Service.Logout`（`dws auth logout`，失败 `ErrLogoutFailed` → 502）；`events.Service.HaltForLogout` / `ResumeAfterLogin`；`Reconnect` 不清 `halted`
- [x] 后端：`POST /api/integrations/{id}/logout` + gateway 映射 + `attachIntegrations` 接线
- [x] Web：已登录区「退出登录」+ 确认框（取消 / 确认退出 / Esc / 遮罩）+ 失败提示 + 吐司
- [x] 自动化：`internal/integrations`（退出成功 / 幂等 / 失败不改状态 / 取消等待中的登录）、`internal/events`（停止监听 / 不重试 / 重新登录后恢复 / 暂停来源不动）、`internal/gateway`（404 / 502 / 转发 / 503）
- [x] 部署：`make update-local`
- [ ] 真实退出实测：点击「确认退出」会清掉本机真实钉钉登录态（需重新扫码登录），待用户本人确认后点一次

## 首页简化修订任务清单（2027-01-02）

- [x] 规格同步：`integrations.md` 原 R7 划掉 + 开发设计「首页简化修订」；`integrations.feature.md` 首页引导场景改为「首页不再显示钉钉引导卡」；`integrations.page.md` 去掉首页引导三层；导航调整见新篇 [../home/_index.md](../home/_index.md)
- [x] 实现：`web/src/pages/HomePage.tsx` 只留 hello world（删引导卡组件、集成状态查询与导入）；`web/src/styles.css` 删除 `.home-page-guide` / `.home-guide*`
- [x] 自动化与实看：`bun run typecheck`、`make check-ui`、`check_design_thin.py`、`make update-local` 后浏览器核对

## 下期候选

- 卸载 dws / 升级 dws
- 其他平台集成（飞书、企业微信…）
- 首页在已登录时展示当日事件摘要（未读数量）而非回到空白 hello world
