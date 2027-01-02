# 首页与侧栏导航（home）— 行为描述

记的是打开网页时看到的第一屏和左侧菜单：首页 `/ui/` 只留 hello world，首页上的钉钉三步引导卡删掉；左侧主菜单只保留「事件」；其余 8 个页面（工作区、任务、机器人、工具、知识库、访问、CMDB、项目）迁进「设置」，设置菜单分「平台」与「AI 的数据」两组。路由不变，迁入的页面照旧直达。

产品说明与开发设计见 [home.md](home.md)。

```mermaid
flowchart TD
  A["打开网页"] --> B{"先到哪个页面?"}
  B -->|"首页 /ui/"| C["首页：只显示 hello world<br/>主菜单：只有「事件」"]
  B -->|"事件 /ui/events"| D["事件收件箱<br/>主菜单：只有「事件」（当前高亮）"]
  B -->|"设置 /ui/settings/*"| E["设置菜单（两组）<br/>平台：集成 · 模型 · 观测 · 调试<br/>AI 的数据：工作区 · 任务 · 机器人 · 工具 · 知识库 · 访问 · CMDB · 项目"]
  B -->|"旧链接 /ui/chat 等 8 个地址"| E
  C -->|"点「设置」"| E
  D -->|"点「设置」"| E
  E -->|"组内点任一项"| F["打开对应页面（路由不变）<br/>侧栏仍是设置菜单，当前项高亮"]
  E -->|"点页脚「主页」"| C
```

## 首页

### 首页只显示 hello world

  Scenario: 首页只显示 hello world
    When 打开 /ui/
    Then 页面只显示 hello world
    And 不再显示钉钉引导卡与「先把钉钉接进来」三步清单
    And 页面不再请求 /api/integrations

  Scenario: 首页的左侧主菜单只有事件
    When 打开 /ui/
    Then 左侧主菜单只有「事件」一项
    And 侧栏底部保留「设置」与主题切换
    And 左侧没有工作区、任务、机器人、工具、知识库、访问、CMDB、项目

## 主菜单与设置菜单

### 事件留在主菜单

  Scenario: 事件页仍从主菜单进入
    When 打开 /ui/events
    Then 左侧主菜单只有「事件」一项且当前高亮
    And 事件收件箱的列表、详情与来源状态照常可用

  Scenario: 钉钉接入入口收敛到设置 → 集成
    Given dws 未下载或钉钉未登录
    When 打开 /ui/events
    Then 事件页的来源提示条仍显示「前往平台集成下载」/「前往平台集成登录」
    And 点击后进入 /ui/settings/integrations

### 设置菜单分两组

  Scenario: 进入设置后看到两组菜单
    When 打开 /ui/settings/integrations
    Then 左侧显示设置菜单，分「平台」与「AI 的数据」两组
    And 「平台」组依次是 集成、模型、观测、调试，当前页「集成」高亮
    And 「AI 的数据」组依次是 工作区、任务、机器人、工具、知识库、访问、CMDB、项目
    And 页脚出现「主页」，点它回到首页

  Scenario Outline: 打开迁入的页面时侧栏归到设置
    When 打开 <地址>
    Then 该页面照常显示
    And 左侧显示设置菜单，没有主菜单
    And 「AI 的数据」组里的<菜单项>当前高亮

    Examples:
      | 地址 | 菜单项 |
      | /ui/chat | 工作区 |
      | /ui/work | 任务 |
      | /ui/bots | 机器人 |
      | /ui/tools | 工具 |
      | /ui/knowledge | 知识库 |
      | /ui/access | 访问 |
      | /ui/cmdb | CMDB |
      | /ui/projects | 项目 |

  Scenario: 旧链接直达迁入页
    When 直接打开 /ui/cmdb
    Then CMDB 页面照常打开
    And 侧栏显示设置菜单且「CMDB」当前高亮
    And 地址仍是 /ui/cmdb

  Scenario Outline: 既有设置页留在平台组
    When 打开 <地址>
    Then 左侧显示设置菜单，「平台」组里的<菜单项>当前高亮

    Examples:
      | 地址 | 菜单项 |
      | /ui/settings/integrations | 集成 |
      | /ui/settings/models | 模型 |
      | /ui/settings/observability | 观测 |
      | /ui/settings/debug | 调试 |

### 侧栏外观

  Scenario: 窄侧栏显示两个组标题
    Given 浏览器窗口宽 1728px，侧栏为默认窄栏
    When 打开 /ui/settings/integrations
    Then 「平台」与「AI 的数据」两个组标题都可见，居中显示在各自组上方，不换行

  Scenario: 展开侧栏显示两个组标题
    Given 浏览器窗口宽 1728px
    When 展开侧栏并打开 /ui/settings/integrations
    Then 「平台」与「AI 的数据」两个组标题左对齐显示在各自组上方
    And 组内条目沿用展开栏的行式布局

  Scenario: 页面标题不变
    When 打开 /ui/chat
    Then 浏览器标题是「工作区 · Silphium Gateway」
    When 打开 /ui/cmdb
    Then 浏览器标题是「CMDB · Silphium Gateway」
    When 打开 /ui/settings/integrations
    Then 浏览器标题是「集成 · Silphium Gateway」
    When 打开 /ui/
    Then 浏览器标题是「Silphium Gateway»

## 不变的部分

  Scenario: 集成页功能不受首页引导删除影响
    Given 打开 /ui/settings/integrations
    When 页面轮询集成状态、发起下载或登录、退出登录
    Then 功能与失败提示与之前一致
