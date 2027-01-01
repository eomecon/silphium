# 事件收件箱（events）— 行为描述

记的是钉钉里来的事：私聊、群聊（含 @我）、待我审批的 OA、新邮件。它们现在刷过去就忘，谁问过什么、答过什么也没有底账。这一版把这三类事通过 `dws` 实时接进 silphium，**先只积累**：每一件记进事件账本，在 silphium 的「事件」页能看，命中的经 `dws` 发一条钉钉通知给我；不回复任何人，不调用模型。

产品说明与开发设计见 [events.md](events.md)。

```mermaid
flowchart TD
  A1["钉钉私聊"] --> B["dws 长连接监听"]
  A2["钉钉群聊（含 @我）"] --> B
  A3["OA 审批 · 待我处理"] --> B
  A4["新邮件"] --> B
  B --> C["归一成事件"]
  C --> D{"同一来源事件已入账?"}
  D -->|是| D1["丢弃：不重复入账，也不重复通知"]
  D -->|否| E["记入事件账本"]
  E --> F["WebUI /ui/events 展示"]
  E --> G{"命中通知规则?"}
  G -->|"私聊 / @我 / 待我审批 / 新邮件"| H["dws 发钉钉单聊消息给本人"]
  G -->|"群里没 @我"| G1["只入账，不通知"]
  H -->|"发送失败"| H1["记下通知失败原因，事件仍在账本"]
```

## 场景

### 接入与入账

  Scenario: 私聊消息实时入账并通知
    Given gateway 运行中且 dws 已登录，IM 监听已连接
    When 有人在钉钉上私聊我一条消息
    Then 事件账本里多一条来源 im、类型 im_private 的事件，带发送人、会话、正文与事件时间
    And /ui/events 列表里出现这条事件
    And 我的钉钉收到一条 dws 通知
    And 这条事件的通知状态记为已发送

  Scenario: 群里 @我 的消息入账并通知
    Given IM 监听已连接
    When 有人在群里 @我 发一条消息
    Then 入账一条 im_group_at 事件
    And 我的钉钉收到一条 dws 通知

  Scenario: 群里没 @我 的消息只入账不通知
    Given IM 监听已连接
    When 有人在群里发一条没 @我 的消息
    Then 入账一条 im_group 事件
    And 不发送 dws 通知

  Scenario: OA 待我审批入账并通知
    Given OA 审批监听已连接
    When 有一条 OA 审批任务创建或转交给我
    Then 入账一条 oa_approval 事件，审批状态为待处理
    And 我的钉钉收到一条 dws 通知

  Scenario: OA 审批办结后事件标为已办
    Given 账本里有一条待处理的 oa_approval 事件
    When 这条审批任务完成或审批实例终止
    Then 这条事件标为已办，不再算待处理
    And 不为此另发一条通知

  Scenario: 新邮件入账并通知
    Given 邮件监听已连接
    When 我的收信邮箱收到一封新邮件
    Then 入账一条 mail 事件
    And 我的钉钉收到一条 dws 通知

### 去重与失败

  Scenario: 同一来源事件重复推送不重复入账
    Given 账本里已有某条来源事件
    When dws 把同一来源事件 ID 再推一次
    Then 不新增事件
    And 不再次通知

  Scenario: 通知失败不影响入账
    Given dws 发送通知失败（如登录失效）
    When 有一条命中通知规则的新事件入账
    Then 事件仍在账本与 /ui/events 里
    And 事件详情显示通知失败与原因
    And 不重复发送

  Scenario: 来源事件缺少来源事件 ID
    Given dws 推来一条没有来源事件 ID 的事件
    When gateway 收到它
    Then 不入账也不通知
    And 接入日志里记下这次丢弃

### 查看、筛选与分拣

  Scenario: 事件页按事件时间倒序
    Given 账本里有几条不同时间的事件
    When 打开 /ui/events
    Then 看到它们按事件时间从新到旧排列
    And 未读的事件有未读标记

  Scenario: 按来源和类型筛选
    Given 账本里三个来源的事都有
    When 在事件页选择来源 im 与类型 im_group_at
    Then 列表只剩来源 im 且类型 im_group_at 的事件

  Scenario: 关键字搜索
    Given 账本里有提到“数据库连接地址”的事件，也有没提的
    When 在事件页搜索“数据库连接地址”
    Then 列表只剩正文或标题里含该关键字的事件

  Scenario: 标为已读与取消已读
    Given 有一条未读事件
    When 我把它标为已读
    Then 未读标记消失
    And 再取消已读后未读标记恢复

  Scenario: 忽略与取消忽略
    Given 有一条未读事件
    When 我把它标为忽略
    Then 它从默认列表隐藏，不再通知
    And 在「已忽略」里能看到它并取消忽略，取消后回到默认列表

  Scenario: 事件页空态
    Given 账本里没有任何事件
    When 打开 /ui/events
    Then 页面显示空态文案，说明事件从哪些来源接进来

  Scenario: 事件标题与正文按 Markdown 渲染
    Given 一条真实钉钉告警事件，标题是「#### <font color="#FF0000">S2 - Triggered - 磁盘空间使用率超过80</font>」，正文是同样格式的告警 Markdown（四级标题、分隔线、加粗列表项、末尾 @某人）
    When 打开 /ui/events 并选中这条事件
    Then 列表与详情标题都显示「S2 - Triggered - 磁盘空间使用率超过80」，不出现「####」与「<font」字样
    And 标题文字按 #FF0000 红色显示
    And 详情正文显示为四级标题、分隔线、无序列表与加粗的「规则标题」「监控指标」等列表项，不出现原始「**」与「---」标记

  Scenario: 宽屏下页面铺满主区且页头单行
    Given 浏览器窗口宽 1728px（侧栏收起）
    When 打开 /ui/events
    Then 页面内容区铺满主栏，左右没有居中的大块留白
    And 页头只占一行：标题与用途问号在左，未读计数在右
    And 页面无横向滚动

  Scenario: 补充说明走 tooltip
    Given 打开 /ui/events
    When 鼠标悬停或键盘聚焦页头标题旁的问号按钮
    Then 弹出 tooltip 显示页面用途说明，页头本身不常驻这段文字
    And 按 Esc 后 tooltip 消失
    And 聚焦或悬停「尚未通知」与来源状态徽标时，tooltip 说明它的含义

### 来源状态与暂停

  Scenario: 查看三个来源的连接状态
    When 打开 /ui/events 的来源状态区
    Then 看到 im、oa、mail 三个来源各自的状态与最近一次事件时间

  Scenario: 暂停某来源后不再入账，恢复后继续
    Given IM 监听已连接
    When 我把 im 来源暂停
    Then 状态显示已暂停，期间的新 IM 消息不入账也不通知
    And 恢复后新 IM 消息重新入账并通知
    And 暂停期间的历史消息不补拉

  Scenario: dws 未登录或断开时给出提示
    Given dws 未安装或未登录，或监听进程断开
    When 打开 /ui/events
    Then 来源状态显示等待登录或已断开与原因
    And 页面提示去哪安装 / 去哪登录
    And 登录恢复后来源自动回到已连接

### 边界与保护

  Scenario: 只积累不回应
    Given 账本里已有几条来自私聊与群聊的事件
    When gateway 处理完这些事件
    Then 钉钉里没有任何由 silphium 发给他人或群的回复
    And 唯一的对外消息是发给本人的 dws 通知

  Scenario: 重启 gateway 后账本与监听恢复
    Given 账本里有事件，且有的已通知过
    When gateway 重启
    Then 账本里的事件都还在，三个监听自动恢复
    And 已通知过的事件不重复通知

  Scenario: 事件只存本机，本期不调用模型
    Given 新事件入账并发出通知
    When 查看这次处理的对外请求
    Then 事件正文只写进了本机 silphium 数据库，没有发给任何模型或外部服务
    And 对外只有发给本人的 dws 通知
