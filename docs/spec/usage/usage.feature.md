# 模型用量归属（usage）— 行为描述

每条经网关的模型请求，用量都带「谁在用（来源）× 用什么功能（对话 / 研判 / 周报 / 自动任务）× 哪个厂商账号（个人 / 公司）」。设备 token 可以改名并绑定默认厂商：请求虚拟模型 `silphium` 时走绑定厂商的默认模型，单次显式选 `<厂商>/<模型>` 仍可覆盖。模型页的「用量归属」面板按账号 × 来源展示当月用量，并能导出 CSV / Markdown 月度用量证明。

产品说明与开发设计见 [usage.md](usage.md)。

```mermaid
flowchart TD
  A["模型请求到达网关"] --> B{"凭据是什么?"}
  B -->|"设备 token（如 家里 Mac）"| C["调用方 caller = token 名称<br/>读取绑定的默认厂商"]
  B -->|"本机回环 / 静态 token"| D["caller = local / token<br/>无绑定厂商"]
  C --> E{"请求的模型"}
  D --> E
  E -->|"silphium 或空"| F{"token 绑定了厂商?"}
  F -->|"是"| G["用绑定厂商的 default_model<br/>（未设取首个启用模型）"]
  F -->|"否 / 厂商不可用"| H["用网关 default_model<br/>（不可用报错）"]
  E -->|"provider/model 或精确模型名"| I["按显式模型直达，不受绑定影响"]
  G --> J["转发请求并记录用量<br/>caller + feature + provider + account"]
  H --> J
  I --> J
  J --> K["gateway_usage（30 天明细）"]
  K -->|"超期每小时滚动"| L["gateway_usage_daily（永久日汇总）"]
  K --> M["模型页用量归属面板<br/>按 账号 × 来源 × 功能 展示"]
  L --> M
  M --> N["导出月度用量证明 CSV / Markdown"]
  O["后台任务：研判 completer"] -->|"feature=triage，caller=local"| J
```

## 行为场景

Feature: 模型用量归属

  Scenario: 家里 Mac 的请求记到个人账号与对话功能
    Given kube 网关配置里 token-bailian 的 account = personal、ha-gateway 的 account = company
    And 设备 token「家里 Mac」绑定默认厂商 token-bailian
    When 家里 Mac 用 token「家里 Mac」请求模型 silphium 并产生了 tokens
    Then gateway_usage 新增一条记录，caller = 家里 Mac、feature = chat、provider = token-bailian、account = personal、vendor = bailian

  Scenario: 办公室 Mac 的请求记到公司账号
    Given 设备 token「办公室 Mac」绑定默认厂商 ha-gateway
    When 办公室 Mac 用该 token 请求虚拟模型 silphium
    Then 本次请求转发到 ha-gateway 的 default_model，用量 account = company

  Scenario: 显式选模型覆盖设备绑定
    Given 设备 token「办公室 Mac」绑定默认厂商 ha-gateway
    When 办公室 Mac 请求模型 token-bailian/deepseek-v4.1-flash-1214
    Then 请求转发到 token-bailian/deepseek-v4.1-flash-1214，用量 account = personal

  Scenario: 绑定的厂商不可用时报错不改走别的厂商
    Given 设备 token 绑定的厂商已被禁用
    When 该 token 请求虚拟模型 silphium
    Then 网关返回 503 并提示绑定的默认厂商不可用，不转发到任何上游

  Scenario: 未绑定令牌与本机请求仍走网关默认模型
    Given 某个设备 token 没有绑定默认厂商
    When 它请求虚拟模型 silphium
    Then 请求转发到网关 default_model

  Scenario: 请求头声明功能
    When 带 X-Silphium-Feature: report 的代理请求被记录
    Then 该条用量的 feature = report
    And 带未知取值的请求头按 feature = chat 记录

  Scenario: 后台研判用量按功能打标
    Given 研判任务用带 triage 标签的 completer 调用模型
    When 一次 Complete 返回了 usage
    Then 写入一条 caller = local、feature = triage、provider 与 account 为所用厂商的用量

  Scenario: 超期明细滚动成永久日汇总
    Given gateway_usage 里有 31 天前的若干明细
    When 清理任务运行
    Then 该天的明细按天与维度汇总进 gateway_usage_daily
    And 原始明细被删除
    And 重复运行清理不会重复计数

  Scenario: 月度报表按天去重
    Given 某月既有某天的日汇总又有同一天的原始明细
    When 读取该月报表
    Then 该天只按日汇总计一次，不重复计数

  Scenario: 导出月度用量证明
    When 请求 GET /api/usage/export?month=2027-01&format=csv
    Then 返回 attachment 的 CSV，含账号、来源、功能、厂商、模型、请求数与 tokens 列
    And 请求 format=md 返回 Markdown 报表，含账号汇总与结论句
    And 月份非法返回 400

  Scenario: 模型页用量归属面板
    When 打开模型页并选择月份 2027-01
    Then 页面展示个人账号 / 公司账号 / 未标注 的请求数、tokens 与占比
    And 可按 账号 × 来源 × 功能 看明细，并有「导出 CSV」「导出 Markdown」按钮

  Scenario: 旧记录归入未标注
    Given 0.17.0 之前写入的网关用量行没有 caller / feature / provider / account
    When 导出包含这些行的月份
    Then 这些行归入「未标注」，不并入个人或公司账号
