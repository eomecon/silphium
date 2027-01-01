# 事件收件箱（events）— 行为描述

记的是钉钉里来的事：私聊、群聊（含 @我）、待我审批的 OA、新邮件。它们现在刷过去就忘，谁问过什么、答过什么也没有底账。这一版把这三类事通过 `dws` 实时接进 silphium，**先只积累**：每一件记进事件账本，在 silphium 的「事件」页能看；IM 消息按会话聚成一段对话（私聊按对方、群聊按群），邮件一封一条、审批一条；不回复任何人，不调用模型。

产品说明与开发设计见 [events.md](events.md)。

```mermaid
flowchart TD
  A1["钉钉私聊"] --> B["dws 长连接监听"]
  A2["钉钉群聊（含 @我）"] --> B
  A3["OA 审批 · 待我处理"] --> B
  A4["新邮件"] --> B
  B --> C["归一"]
  C --> S{"发送人是本人 openDingTalkId?"}
  S -->|是| S1["忽略：不入账、不进段（自己的回声不形成循环）"]
  S -->|否| D{"这条来源事件已入账?"}
  D -->|是| D1["丢弃：不重复入账、不重复追加"]
  D -->|否| K{"来源是 IM?"}
  K -->|是：私聊按对方 / 群聊按群| G{"同一会话 45 分钟内已有段?"}
  G -->|是| G1["追加进这段（有新消息；事件时间更新）"]
  G -->|否| G2["开新的一段"]
  K -->|否：邮件 / OA 审批| G3["一封邮件 / 一个审批一条"]
  G1 --> E["记入事件账本"]
  G2 --> E
  G3 --> E
  E --> F["WebUI /ui/events 展示（私聊一段一条 / 群聊一段一条；只积累，不推送钉钉）"]
```

## 场景

### 接入与入账

  Scenario: 私聊消息实时入账为一段且不推送
    Given gateway 运行中且 dws 已登录，IM 监听已连接
    When 有人在钉钉上私聊我一条消息
    Then 事件账本里多一段来源 im、类型 im_private 的会话事件（这一段里一条消息），带会话、发送人、正文与事件时间
    And /ui/events 列表里出现这一段，显示对方名字
    And 不向钉钉发送任何通知，通知状态保持未发送

  Scenario: 群里 @我 的消息入账且不推送
    Given IM 监听已连接
    When 有人在群里 @我 发一条消息
    Then 入账一段 im_group_at 事件（这段里有这条 @我 的消息）
    And 不向钉钉发送通知

  Scenario: 群里没 @我 的消息只入账
    Given IM 监听已连接
    When 有人在群里发一条没 @我 的消息
    Then 按群入账一段 im_group 事件
    And 不向钉钉发送通知

  Scenario: OA 待我审批入账且不推送
    Given OA 审批监听已连接
    When 有一条 OA 审批任务创建或转交给我
    Then 入账一条 oa_approval 事件，审批状态为待处理
    And 不向钉钉发送通知

  Scenario: OA 审批办结后事件标为已办
    Given 账本里有一条待处理的 oa_approval 事件
    When 这条审批任务完成或审批实例终止
    Then 这条事件标为已办，不再算待处理
    And 不为此另产生一条事件

  Scenario: 新邮件入账且不推送
    Given 邮件监听已连接
    When 我的收信邮箱收到一封新邮件
    Then 入账一条 mail 事件
    And 不向钉钉发送通知

### IM 按会话聚合（2027-01-01 修订）

  Scenario: 同一个人连续发来的私聊消息聚成一段
    Given 账本里有一段与张三的私聊会话，最后一条消息在 10 分钟前
    When 张三又发来一条消息
    Then 不新增事件，新消息追进这一段
    And 这一段的条数加一，事件时间更新为最新一条消息的时间
    And 点开详情能看到整段每条消息（发送人、时间、正文）

  Scenario: 私聊两条消息间隔超过 45 分钟开新的一段
    Given 账本里有一段与张三的私聊会话，最后一条消息在 50 分钟前
    When 张三再发来一条消息
    Then 新增一段 im_private 事件，列表里出现两条
    And 原来那一段的内容与事件时间都不变

  Scenario: 群里没 @我 的多条消息按群聚成一段
    Given 账本里有一段某个群的 im_group 会话，最后一条消息在 5 分钟前
    When 同一个人又在这个群里发了一条没 @我 的消息
    Then 不新增事件，新消息追进这一段
    And 列表里这个群只有这一段，显示群名、最新一条摘要与条数

  Scenario: 群段里后来 @我，整段升为 im_group_at
    Given 账本里有一段该群的 im_group 会话
    When 这段里的某条消息被 @我（同一条消息的 @我 监听到达）
    Then 整段类型升为 im_group_at
    And 不另开新的事件，段里的消息不重复

  Scenario: 不同群里同时来的消息各聚各的
    Given 群 A 与群 B 各有一段进行中的会话
    When 群 A 与群 B 各来一条新消息
    Then 两条消息分别追进各自群的那一段，不混在一段

  Scenario: 邮件和 OA 审批不聚合
    Given 邮件监听与 OA 审批监听已连接
    When 先后收到两封新邮件，或出现两条待我的 OA 审批
    Then 一封邮件一条事件、一个审批一条事件，不合成一段

  Scenario: 段里追进新消息后回到未读
    Given 一段与张三的私聊会话已被标为已读
    When 张三在 45 分钟内又来一条消息
    Then 这段回到未读
    And 列表里这段排到前面

### 去重与失败

  Scenario: 同一来源事件重复推送不重复入账
    Given 账本里已有某条来源事件
    When dws 把同一来源事件 ID 再推一次
    Then 不新增事件
    And 不向钉钉发送通知

  Scenario: 同一条 IM 消息重复推送不重复追加
    Given 一段与张三的私聊会话里已有某条消息
    When dws 把同一条消息（同一消息 ID）再推一次
    Then 这段的条数不变，不重复追进同一条消息
    And 不新增事件

  Scenario: 本人发出的消息回声不入账、不进段
    Given IM 监听已连接且已识别本人 openDingTalkId，账本里有一段与张三的私聊会话
    When dws 监听到一条发送人 openDingTalkId 等于本人的消息（例如本人给自己发的消息）
    Then 不新增事件，也不追进、不延长已有的段
    And 不向钉钉发送通知，不形成自己触发自己的循环

  Scenario: 来源事件缺少来源事件 ID
    Given dws 推来一条没有来源事件 ID 的事件
    When gateway 收到它
    Then 不入账
    And 接入日志里记下这次丢弃

### 查看、筛选与分拣

  Scenario: 事件页上 IM 按私聊和群组显示
    Given 账本里有一个人的几段私聊、几个群各自的群段落和邮件
    When 打开 /ui/events
    Then 私聊一段一条（显示对方名字），群聊一段一条（显示群名），不把每条消息平铺成一行
    And 每行显示最新一条消息摘要、条数、时间与未读 / 已读标记
    And 点开一段详情，按时间顺序看到整段每条消息（发送人、时间、正文）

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
    Then 它从默认列表隐藏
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
    And 聚焦或悬停详情里的推送状态与来源状态徽标时，tooltip 说明它的含义

### 来源状态与暂停

  Scenario: 查看三个来源的连接状态
    When 打开 /ui/events 的来源状态区
    Then 看到 im、oa、mail 三个来源各自的状态与最近一次事件时间

  Scenario: 暂停某来源后不再入账，恢复后继续
    Given IM 监听已连接
    When 我把 im 来源暂停
    Then 状态显示已暂停，期间的新 IM 消息不入账
    And 恢复后新 IM 消息重新入账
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
    Then 钉钉里没有任何由 silphium 发出的消息（不回复他人或群，也不给自己发通知）

  Scenario: 重启 gateway 后账本与监听恢复
    Given 账本里有事件，且有的带着旧版推送留下的已发送状态
    When gateway 重启
    Then 账本里的事件都还在，三个监听自动恢复
    And 不因重启产生重复事件

  Scenario: 事件只存本机，本期不调用模型
    Given 新事件入账
    When 查看这次处理的对外请求
    Then 事件正文只写进了本机 silphium 数据库，没有发给任何模型或外部服务
    And 不向钉钉发送任何消息，也没有其他对外请求
