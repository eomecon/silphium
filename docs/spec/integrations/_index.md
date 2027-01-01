# 平台集成（integrations）

- [integrations.md](integrations.md) — 产品说明 + 开发设计（0.13.0）
- [integrations.feature.md](integrations.feature.md) — 行为场景
- [integrations.page.md](integrations.page.md) — 页面三层（集成页 `/ui/settings/integrations` + 首页引导 `/ui/`）

验收记录见 [docs/integrations/acceptance.md](../../integrations/acceptance.md)。

## 本期任务清单

- [x] 后端 `internal/integrations`：探测（dws 路径 / 版本 / 登录态 / 账号）、下载任务（npm 全局安装）、登录任务（dws 授权链接 / 取消 / 超时）
- [x] 事件收件箱联动：`events.Service.SetBin` / `Reconnect`；下载成功、登录成功后自动重连
- [x] gateway `/api/integrations` 5 条路由 + 503 / 404 / 400 映射
- [x] Web：设置侧栏「集成」、`/ui/settings/integrations` 平台集成页、首页引导卡
- [x] 文档：规格、验收记录、CHANGELOG 0.13.0、README

## 下期候选

- 退出登录 / 卸载 dws / 升级 dws
- 其他平台集成（飞书、企业微信…）
- 首页在已登录时展示当日事件摘要（未读数量）而非回到空白 hello world
