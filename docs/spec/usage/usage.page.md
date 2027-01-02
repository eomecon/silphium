# 模型页「用量归属」面板（/ui/settings/models）— 页面三层

产品说明与开发设计见 [usage.md](usage.md)。使用端：仅 PC 网页，模型页 `ModelsPage.tsx` 新增一个 `<section class="section" aria-labelledby="usage-title">`，位于「厂商与后端」与「高级设置」之间；路由与页头不变。

## 结构层

```mermaid
flowchart LR
  subgraph SEC["模型页 · 用量归属 section"]
    direction TB
    HEAD["section-head<br/>标题：用量归属<br/>说明：每条网关用量的来源 × 账号归属<br/>右侧：月份选择 select（近 6 个月，默认当月）+ 导出 CSV + 导出 Markdown"]
    HEAD --> SUM["账号汇总行：个人账号 · 公司账号 · 未标注<br/>各显示 请求数 / tokens / 占比"]
    SUM --> CONC["结论句（一行）"]
    CONC --> FEAT["功能拆分表：功能 · 账号 · 来源 · 请求数 · prompt / completion / total tokens"]
    FEAT --> DET["明细表：账号 · 来源 · 功能 · 厂商 · 模型 · 请求数 · tokens"]
    HEAD --> EMPTY["空态：本月暂无用量记录"]
    HEAD --> ERR["失败态：加载用量归属失败 + 重试"]
  end
```

### 区块

- 页面 `ModelsPage` 在 `providersQuery` 之外新增 `reportQuery = useQuery(["usage-report", month])`，请求 `GET /api/usage/report?month=<month>`。
- 月份 `select`：当月 + 前 5 个自然月（`YYYY-MM`，选项文字 `YYYY 年 M 月`），默认当月；切换即重新请求。
- 账号汇总：三块并排（个人账号 / 公司账号 / 未标注），每块显示请求数、total tokens、占比（一位小数百分比，如 `93.0%`）。
- 结论句：来自接口 `conclusion` 字段，原样显示。
- 功能拆分表与明细表：明细按 total tokens 从高到低排序；数字千分位分组；账号与功能显示中文标签（个人账号 / 公司账号 / 未标注；对话 / 研判 / 周报 / 自动任务；`local` → 本机，`token` → 静态 token）。
- 导出按钮：`<a class="btn" href="/api/usage/export?month=<month>&format=csv" download>` 与 `format=md`；点击触发浏览器下载，不新增前端状态。

### 交互表

| 触发 | 操作 | 结果 |
|------|------|------|
| 打开模型页 | 加载 | 「用量归属」区显示当月报表；加载中显示 `…` |
| 切换月份 | 选择某月 | 重新请求 `GET /api/usage/report?month=YYYY-MM`，三块、结论句、两张表同步更新 |
| 点「导出 CSV」 | 点击链接 | 浏览器下载 `silphium-usage-YYYY-MM.csv` |
| 点「导出 Markdown」 | 点击链接 | 浏览器下载 `silphium-usage-YYYY-MM.md` |
| 接口失败 | — | 区块内 `.notice` 显示「加载用量归属失败：<原因>」+「重试」按钮 |

## 组件层

- 复用：`.section`、`.section-head`、`.section-title`、`.section-desc`、`.section-actions`、`.notice`、`.btn`、`PageHeader` 所在页面骨架、`useQuery`、`toast`。
- 新增：`.usage-account-grid`（三块汇总网格）、`.usage-account-card`（单块汇总：标签 + 主数字 + 副行）、`.usage-conclusion`（结论句条）、`.usage-table`（两张明细表共用，等价于既有 `.data-table` 边框与行距）、`.usage-panel`（区块容器）。
- 空态：当月无记录时显示「本月暂无用量记录」，不渲染两张表。

## 样式层

数值只取既有令牌或 4px 基线刻度（4 / 8 / 12 / 16 / 24）；新增类统一 `.usage-*` 前缀，颜色取既有变量（`var(--panel)` / `var(--border)` / `var(--fg)` / `var(--muted)` / `var(--faint)` / `var(--accent-soft)`）。

| 用途 | 值 |
|------|----|
| 区块容器 `.usage-panel` | `padding: 16px 0 0; border-top: 1px solid var(--border)` |
| 账号汇总网格 `.usage-account-grid` | `display:grid; grid-template-columns:repeat(3,minmax(0,1fr)); gap:12px; margin:16px 0` |
| 单块 `.usage-account-card` | `padding:12px 16px; border:1px solid var(--border); border-radius:8px; background:var(--panel)` |
| 单块标签 | `font-size:12px; color:var(--muted); margin:0 0 4px` |
| 单块主数字 | `font-size:24px; line-height:1.2; font-variant-numeric:tabular-nums; margin:0` |
| 单块副行 | `font-size:12px; color:var(--faint); margin:4px 0 0` |
| 结论句 `.usage-conclusion` | `margin:0 0 16px; padding:8px 12px; border-radius:8px; background:var(--accent-soft); font-size:12px; line-height:1.5` |
| 明细表 `.usage-table` | `width:100%; border-collapse:collapse; font-size:12px; font-variant-numeric:tabular-nums`；单元格 `padding:8px 12px; border-bottom:1px solid var(--border); text-align:start`；数字列右对齐（`text-align:end`） |
| 表头 | `color:var(--muted); font-weight:600; background:transparent` |
| 月份选择 | 复用既有 `.select` 控件（高度与 `.btn` 一致），`margin:0` |
| 区块标题动作 `.usage-actions` | `display:flex; align-items:center; gap:8px; flex-wrap:wrap` |
