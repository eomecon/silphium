# 平台集成（integrations）— 行为描述

事件收件箱（0.12.0）依赖本机装好 `dws`（`dingtalk-workspace-cli`）并在终端里 `dws auth login`。这一版在「设置 → 集成」放一个**平台集成**页，第一个集成是钉钉：在网页上就能看见 dws 是否已下载、钉钉是否已登录，点按钮发起下载与登录；首页在发现 dws 未下载或钉钉未登录时给出分步引导。下载或登录成功后，事件收件箱的三个监听自动重连。

产品说明与开发设计见 [integrations.md](integrations.md)。

```mermaid
flowchart TD
  A["打开首页 /ui/"] --> B{"dws 已下载?"}
  B -->|否| B1["引导：第 1 步 下载 dws → 按钮「前往下载 dws」"]
  B -->|是| C{"钉钉已登录?"}
  C -->|否| C1["引导：第 2 步 登录钉钉 → 按钮「前往登录钉钉」"]
  C -->|是| C2["不显示引导"]
  B1 --> D["设置 → 集成 /ui/settings/integrations"]
  C1 --> D
  D --> E["点「下载 dws」：npm 全局安装，页面显示下载进度"]
  E --> F{"安装成功?"}
  F -->|否| F1["显示失败原因，可重试"]
  F -->|是| G["状态变「已下载 + 版本」，事件监听自动重连"]
  G --> H["点「登录钉钉」：后端启动 dws 授权流程"]
  H --> I["页面显示「打开钉钉授权页」链接"]
  I --> J{"用户在钉钉里确认?"}
  J -->|确认| K["状态变「已登录 + 账号」，事件监听自动重连"]
  J -->|取消| L["状态变「已取消」，可重新发起"]
  J -->|5 分钟未确认| M["状态变「已超时」，可重新发起"]
  K --> N["打开事件收件箱 /ui/events"]
```

## 场景

### 查看集成状态

  Scenario: 设置侧栏新增「集成」入口
    Given 我在 Web UI 的任意设置页
    When 查看左侧栏的设置菜单
    Then 菜单里有一项「集成」
    And 点击后进入 /ui/settings/integrations，页面标题是「平台集成」

  Scenario: dws 未下载时集成卡显示未下载
    Given 本机找不到 dws 可执行文件
    When 打开 /ui/settings/integrations
    Then 钉钉集成卡的状态显示「未下载」
    And 登录状态显示「未登录」
    And 页面主按钮是「下载 dws」

  Scenario: dws 已下载时显示版本与路径
    Given 本机已安装 dws
    When 打开 /ui/settings/integrations
    Then 钉钉集成卡显示「已下载」和 dws 版本号
    And 显示 dws 可执行文件路径

  Scenario: 钉钉已登录时显示账号信息
    Given 本机 dws 已下载且已登录钉钉
    When 打开 /ui/settings/integrations
    Then 钉钉集成卡显示「已登录」
    And 显示登录的钉钉账号信息（能取到时显示姓名与企业）
    And 不显示「登录钉钉」按钮，显示「打开事件收件箱」链接

### 下载 dws

  Scenario: 点「下载 dws」开始安装并看到进度
    Given dws 未下载且 gateway 能找到 npm
    When 我点击「下载 dws」
    Then 页面显示「正在下载 dws」和安装输出
    And 按钮变为不可点击

  Scenario: 下载成功后状态变为已下载
    Given 下载任务正在运行
    When npm 安装成功退出
    Then 钉钉集成卡显示「已下载」和版本号
    And 事件收件箱的监听自动重连
    And 「下载 dws」按钮不再显示，改为「登录钉钉」

  Scenario: 下载失败时显示原因并可重试
    Given npm 安装以非零状态退出
    When 查看钉钉集成卡
    Then 显示失败提示与 npm 输出的错误行
    And 显示「重试下载」按钮

  Scenario: 找不到 npm 时提示先安装 Node.js
    Given gateway 找不到 npm 可执行文件
    When 我点击「下载 dws」
    Then 下载任务失败，提示「未找到 npm：请先安装 Node.js（自带 npm）」

  Scenario: 下载进行中重复点击不会重复安装
    Given 下载任务正在运行
    When 再次调用发起下载
    Then 不启动第二个安装进程，返回进行中的同一个任务

### 登录钉钉

  Scenario: 点「登录钉钉」生成授权链接
    Given dws 已下载且未登录
    When 我点击「登录钉钉」
    Then 后端启动 dws 登录流程
    And 页面显示等待授权状态与「打开钉钉授权页」链接

  Scenario: 未生成授权链接前提示正在准备
    Given 登录任务刚启动、还没有抓到授权链接
    When 查看钉钉集成卡
    Then 显示「正在生成授权链接…」，不显示空的授权链接按钮

  Scenario: 授权完成后自动变为已登录
    Given 登录任务等待授权中
    When 用户在钉钉里确认授权，dws 登录进程成功退出
    Then 钉钉集成卡显示「已登录」和账号信息
    And 事件收件箱的监听自动重连
    And 页面提示「钉钉已登录」

  Scenario: 取消登录终止等待
    Given 登录任务等待授权中
    When 我点击「取消登录」
    Then 登录进程被终止
    And 状态显示「已取消」，页面回到显示「登录钉钉」按钮
    And 本机不留下登录态

  Scenario: 登录失败时显示原因
    Given dws 登录进程以非零状态退出且仍未登录
    When 查看钉钉集成卡
    Then 显示失败提示与原因

  Scenario: 登录超时提示重新发起
    Given 登录任务等待授权超过 5 分钟
    When dws 登录进程被终止
    Then 状态显示「已超时」，提示「授权链接已过期，请重新发起登录」
    And 页面显示「重新登录」按钮

  Scenario: 未下载 dws 时不能发起登录
    Given dws 未下载
    When 直接调用发起登录接口
    Then 返回 400，提示「未找到 dws，请先下载」

### 首页引导

  Scenario: dws 未下载时首页显示下载引导
    Given dws 未下载
    When 打开首页 /ui/
    Then 首页显示「先把钉钉接进来」引导
    And 第 1 步「下载 dws」标为当前步骤，第 2 步显示未完成
    And 按钮文案是「前往下载 dws」，点击后进入 /ui/settings/integrations

  Scenario: dws 已下载未登录时首页显示登录引导
    Given dws 已下载且未登录钉钉
    When 打开首页 /ui/
    Then 引导里第 1 步显示已完成，第 2 步「登录钉钉」标为当前步骤
    And 按钮文案是「前往登录钉钉」，点击后进入 /ui/settings/integrations

  Scenario: 已下载且已登录时首页不显示引导
    Given dws 已下载且已登录钉钉
    When 打开首页 /ui/
    Then 首页不显示钉钉接入引导

  Scenario: 集成服务不可用时首页不受影响
    Given /api/integrations 返回错误（例如 503）
    When 打开首页 /ui/
    Then 首页正常显示，不显示引导，也不弹出错误

### 边界与保护

  Scenario: 未知集成返回 404
    When 请求 /api/integrations/unknown 或对它发起安装 / 登录
    Then 返回 404，错误文案「未知集成」

  Scenario: 集成服务未挂载返回 503
    Given gateway 没有挂载集成服务
    When 请求任意 /api/integrations 接口
    Then 返回 503，错误文案「平台集成服务未启用」

  Scenario: 只执行固定命令，不接受用户输入
    Given 任意集成接口的请求体是空的或被忽略
    When 发起下载或登录
    Then 后端只运行固定的 npm 与 dws 命令及固定参数
    And 不把任何用户输入拼进命令

  Scenario: 页面轮询刷新状态
    Given 打开 /ui/settings/integrations
    When 下载任务运行中或登录任务等待授权中
    Then 页面每 2 秒重新获取一次集成状态
    And 没有任务时每 10 秒获取一次
