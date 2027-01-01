# 事件收件箱（events）：把钉钉来的事接进 silphium，先积累

记录日期 2027-01-01。行为场景见同目录 [events.feature.md](events.feature.md)，计划索引见 [_index.md](_index.md)。对应版本：**0.12.0**。

上游调研与实测记录在本文件「调研与实测（2027-01-01）」一节。

## 产品说明

- **用来做什么**：我要处理的事大多从钉钉来——私聊、群聊（含 @我）、等我处理的 OA 审批、新邮件。它们现在只躺在钉钉里：刷过去就忘；谁问过什么、答过什么没有底账；像「数据库连接地址」「发布怎么做」「部署注意事项」这类问题会被多个人反复问，也会被同一个人反复问错。silphium 已经有了记忆、CMDB、知识库、访问审批这些**基石**，但没有「感知」的入口。这一版把钉钉这三类事通过 `dws`（钉钉 DWS 工具）**实时**接进 silphium：**先积累**——每一件都记进事件账本，在 silphium WebUI 的「事件」页能看；该我知道的，用 `dws` 发一条钉钉消息通知我。自动回复不做，等积累到一定程度、看得清哪些是重复问题之后再做（见下期候选）。
- **做成后干成哪一件事**：有人私聊我、在群里发消息（尤其 @我）、有一条 OA 审批等我处理、或收到一封新邮件时，我不用盯着钉钉：它出现在 silphium `/ui/events` 的「事件」列表里；命中的（私聊、@我、待我审批、新邮件）同时在我的钉钉里收到一条 `dws` 通知。过一段时间，我能在这页查到「谁、在哪个会话、什么时候、问过什么」。
- **第一版核心功能**：
  - **三个事件源，实时接入（dws 长连接，不轮询）**：
    - 钉钉 IM：**私聊**（全部单聊消息）+ **群聊**（全部群消息；@我 的单独标成 `im_group_at`）；
    - OA 审批：**待我处理**的审批任务（创建或转交给我）入账并通知；任务完成或审批实例终止后，把对应事件标为「已办」；
    - 新邮件：我的收信邮箱收到新邮件。
  - **事件账本**：三个来源归一成一个事件模型（来源、类型、标题、正文、发送人、会话、事件时间、来源事件 ID、状态、通知状态、审批状态）；按「来源 + 来源事件 ID」去重，重复推送不重复入账、不重复通知。
  - **WebUI「事件」页 `/ui/events`**：按事件时间倒序的列表（未读有标记），按来源 / 类型筛选、关键字搜索，点开看详情；标为已读 / 取消已读、忽略 / 取消忽略；页头看到三个来源的连接状态与暂停 / 恢复。
  - **dws 通知**：命中通知规则的新事件，通过 `dws` 发一条钉钉单聊消息给本人；通知发没发出去不影响入账，失败在事件详情里看得到。
  - **默认通知规则**：私聊、群里 @我、待我审批、新邮件 → 通知；群里没 @我的 → 只入账不通知（避免刷屏）。
  - **只积累，不回应**：不在钉钉里回复任何人或群；唯一的对外动作是给自己的通知；本期不调用任何模型。
- **使用端**：仅 PC 网页（现有 silphium Web UI 新增 `/ui/events` 页）+ 钉钉单聊通知（`dws` 发给本人）。沿用现有桌面优先布局，不做移动端专门适配。
- **页面风格**：沿用现有 Web UI 的样式与布局（与知识库页、访问页一致）；文案自解释，不写说明书旁白；间距 / 字号 / 颜色用现有设计令牌。
- **有哪些页面**：

  | 页面 | 一句话职责 | 关键操作 | 多榜呈现（模式+理由） | 长列表加载（策略+理由） |
  |------|------------|----------|------------------------|--------------------------|
  | `/ui/events` 事件 | 钉钉来的事按事件时间倒序收在一页：谁、在哪个会话、说了什么，以及通知与审批状态 | 按来源 / 类型筛选、关键字搜索、打开详情、标已读 / 取消已读、忽略 / 取消忽略、暂停 / 恢复来源 | 无多榜：只有一条时间线，用来源 / 类型筛选缩小 | 游标翻页（「加载更多」）：事件持续增长，不能一次拉全 |

- **谁用**：本人（本机操作者，silphium 单用户）。
- **怎样算失败**：该来的事件没入账（漏）；同一件事入账两次或被通知两次（重）；通知发不出去而我不知道（哑）；在钉钉里对别人发了消息（越界）。

### 目标

- **G1 实时接入三个来源**：钉钉 IM（私聊全部 + 群聊全部，@我 单独标记）、OA 待我审批（创建 / 转交 / 办结）、新邮件，全部走 dws 钉钉事件长连接。
- **G2 事件账本**：三个来源归一成一个事件模型，持久化在本机 silphium 数据库；按来源事件 ID 去重；重启 gateway 后账本仍在、监听自动恢复、已通知的不重复通知。
- **G3 WebUI「事件」页**：`/ui/events` 时间倒序列表、来源 / 类型筛选、关键字搜索、详情、已读 / 未读、忽略 / 取消忽略；空态有提示。
- **G4 dws 通知**：命中默认通知规则的新事件，通过 `dws` 发钉钉消息给本人；通知状态（已发送 / 失败 + 原因）在事件详情可见；通知失败不影响入账。
- **G5 来源状态与开关**：每个来源显示已连接 / 等待登录 / 已断开 + 原因 + 最近事件时间；可暂停 / 恢复；dws 未安装或未登录时给出可操作的提示。
- **G6 只积累不回应**：本期不在钉钉里回复任何人或群；不调用模型、不外发事件内容；事件只存本机。

### 做/不做与优先级

| 功能 | 档 | 理由 |
|------|------|------|
| 钉钉 IM 实时接入（私聊 + 群聊 + @我 标记） | 必须 | 口述：「实时监测 im」「私聊消息也要同步」 |
| OA 审批实时接入（待我处理的任务） | 必须 | 口述：「oa 审批」 |
| 新邮件实时接入 | 必须 | 口述：「邮箱」 |
| 事件账本（归一、去重、持久化） | 必须 | 积累阶段的底料，后两期研判与自动回复都靠它 |
| WebUI `/ui/events` 事件页（列表、筛选、搜索、详情） | 必须 | 口述：「silphium webui 展示」 |
| dws 通知本人（默认规则） | 必须 | 口述：「dws 指令发送通知给我」 |
| 已读 / 未读、忽略 / 取消忽略 | 应该 | 积累多了要能分拣，不然一页全是未读 |
| 来源状态可见、来源暂停 / 恢复 | 应该 | 断线要看得见；某个来源太吵或出问题要能停 |
| OA 审批办结后把对应事件标为「已办」 | 应该 | 不然待审批事件会一直挂在「待处理」 |
| 自动回复（群里 / 私聊回问题） | 不做 | 口述：先积累，到一定程度再做（下期） |
| 事件研判、答案草稿与依据（记忆 / CMDB / 知识库） | 不做 | 下期；本期不调用模型 |
| 简单发布任务的自动执行 | 不做 | 下期；本期只积累事件 |
| 事件打标分类（发布 / 数据库地址 / 部署细节） | 不做 | 下期研判时一起做 |
| 修改通知规则 | 不做 | 一期固定默认规则，够用再说 |
| 删除事件 | 不做 | 账本只增不删；不要的用「忽略」 |
| 编辑事件内容 | 不做 | 原文为准 |
| 补拉历史消息 / 历史邮件 | 不做 | 只记接入之后的新事件 |
| 移动端专门适配 | 不做 | 沿用现有桌面优先布局 |
| 多用户 / 权限分级 | 不做 | silphium 单用户 |

### 操作清单

| 动作 | 结果 | 谁可操作 | 本期 | 来源 |
|------|------|----------|------|------|
| 打开「事件」页浏览列表 | 按事件时间倒序看到入账的事件，未读有标记 | 本人 | 做 | 口述（WebUI 展示） |
| 按来源 / 类型筛选、关键字搜索 | 列表缩小到符合条件的 | 本人 | 做 | 说明补全 |
| 打开一条事件详情 | 看全文、发送人、会话、时间、通知状态、审批状态 | 本人 | 做 | 口述（展示）+ 说明补全 |
| 标为已读 / 取消已读 | 未读标记消失 / 恢复 | 本人 | 做 | 说明补全 |
| 忽略 / 取消忽略 | 从默认列表隐藏 / 恢复显示 | 本人 | 做 | 说明补全 |
| 暂停 / 恢复某一来源 | 暂停期间该来源新事件不入账、不通知 | 本人 | 做 | 说明补全 |
| 查看来源状态 | 已连接 / 等待登录 / 已断开 + 原因 + 最近事件时间 | 本人 | 做 | 说明补全 |
| 删除事件 | — | — | 不做（账本只增不删） | — |
| 修改通知规则 | — | — | 不做（一期固定默认规则） | — |
| 在 WebUI 或钉钉里回复某人 / 自动回复 | — | — | 不做（下期） | 口述 |
| 手动补拉历史 | — | — | 不做（只记接入之后的新事件） | — |

### 图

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

行为描述见同目录 [events.feature.md](events.feature.md)。

### 依赖与归属

- **依赖**：`dws` CLI（钉钉 DWS 工具，本机个人 OAuth 登录；当前不在 PATH，待安装与实测，见「调研与实测」）；既有 gateway、Web UI 与 SurrealDB。
- **归属**：本篇单篇，无共享设计分篇。

## 概念模型（名词表）

### 事件 Event

一条从钉钉来源进来、被归一后记进账本的事。字段与约束见「数据模型与约束」。

### 类型 kind（固定五种）

| 来源 | 类型 | 说明 | 默认通知 |
|------|------|------|----------|
| `im` | `im_private` | 私聊消息 | 通知 |
| `im` | `im_group_at` | 群聊里 @我 的消息 | 通知 |
| `im` | `im_group` | 群聊消息（没 @我） | 只入账，不通知 |
| `oa` | `oa_approval` | 待我处理的审批（任务创建或转交给我） | 通知 |
| `mail` | `mail` | 新邮件 | 通知 |

### 来源 Source

三个来源：`im`（钉钉 IM）、`oa`（OA 审批）、`mail`（新邮件）。每个来源有：状态（`connected` 已连接 / `waiting_login` 等待登录 / `disconnected` 已断开 + 原因）、最近一次事件时间、暂停 / 恢复开关。

### 通知 Notification

通过 `dws` 发给本人的钉钉单聊消息。每个事件最多通知一次；状态：未发送 / 已发送（带时间）/ 失败（带原因）。

## 行为规则

- **R1 实时接入，不轮询**：三个来源都用 dws 的钉钉事件长连接（IM 用 `dws event +listen-im`，OA 审批与新邮件用 `dws event consume`）；gateway 启动时自动拉起监听，gateway 停止时干净退出（SIGTERM，不用强杀）。
- **R2 监听的是本人**：用 dws 当前登录的个人 OAuth 身份；IM 监听本人的全部私聊、全部群聊与 @我；OA 监听与本人相关的审批任务；邮箱监听本人收信邮箱（按邮箱账号 UID）。
- **R3 归一**：三种来源统一记成「事件」；事件时间取来源侧的时间（不是入账时间）；正文保留原文，过长时截断并标记。
- **R4 去重**：同一来源的同一个来源事件 ID 只入账一次；重复推送、重连重放不重复入账；同一事件只通知一次。
- **R5 先入账后通知**：事件先写入账本，再按通知规则发送；通知失败只记下失败状态并在事件详情显示，不影响入账，不重复发送。
- **R6 默认通知规则**：`im_private`、`im_group_at`、`oa_approval`、`mail` 通知；`im_group` 只入账不通知。通知只发给本人（钉钉单聊，经 `dws` 发送）。
- **R7 只积累不回应**：本期 silphium 不在钉钉里回复任何人或群，不给别人发消息；唯一的对外动作是给自己的通知。
- **R8 状态可见**：每个来源显示状态（已连接 / 等待登录 / 已断开 + 原因 + 最近事件时间）；dws 没装或没登录时页面给出可操作的提示（去哪装、去哪登录）。
- **R9 来源可暂停**：每个来源可暂停 / 恢复；暂停期间该来源的新事件不入账、不通知；恢复后从当下继续，不补拉暂停期间的历史。
- **R10 只增不删，操作可逆**：事件不提供删除；不想要的标「忽略」（默认列表隐藏，可切「已忽略」看回）；已读、忽略都能取消。
- **R11 隐私**：事件只存在本机 silphium 数据库；本期不调用任何模型，不把事件正文发给任何外部服务；通知只发给本人。
- **R12 列表顺序**：按事件时间从新到旧；事件时间相同按入账时间从新到旧。

## 数据模型与约束

### 事件字段

| 字段 | 含义 |
|------|------|
| 来源 `source` | `im` / `oa` / `mail` |
| 类型 `kind` | `im_private` / `im_group_at` / `im_group` / `oa_approval` / `mail` |
| 标题 `title` | 列表里一句话：人名或群名 + 正文摘要 / 审批标题 / 邮件主题 |
| 正文 `body` | 原文（IM 消息正文、审批摘要、邮件正文/节选）；过长时截断并标记 |
| 发送人 `sender` | 展示名 + 来源侧稳定 ID |
| 会话 `conversation` | IM：私聊的对方 / 群聊的群名 + 会话 ID；OA 与邮件可为空 |
| 事件时间 `occurred_at` | 来源侧的事件时间 |
| 来源事件 ID `external_id` | 来源侧稳定 ID：消息 ID / 审批任务 ID / 邮件 message_id |
| 状态 `status` | `unread` 未读 / `read` 已读 / `ignored` 已忽略 |
| 通知 `notify` | 未发送 / 已发送（时间）/ 失败（原因） |
| 审批状态 `oa_state` | 仅 `oa_approval`：`pending` 待处理 / `done` 已办 |
| 入账时间 `received_at` | silphium 收到并写入的时间 |

### 约束

- **唯一**：同一 `source` 下 `external_id` 唯一。
- **状态迁移**：`unread ⇄ read`、`unread|read ⇄ ignored`；`oa_state` 只能 `pending → done`。
- **通知**：每个事件最多一条通知记录（未发送 / 已发送 / 失败）。
- 来源侧事件 ID 缺失的推送：不入账，记一条接入日志（设计阶段定细节）。

## 验收场景

| 编号 | 场景 | 档位 |
|------|------|------|
| A1 | 有人私聊我一条消息 → 几秒内入账 `im_private` 事件，出现在 `/ui/events`，我的钉钉收到一条 dws 通知，通知状态为已发送 | 必须 |
| A2 | 群里有人 @我 → 入账 `im_group_at` 事件并通知 | 必须 |
| A3 | 群里没 @我 的消息 → 入账 `im_group` 事件，不通知 | 必须 |
| A4 | 有一条 OA 审批任务创建或转交给我 → 入账 `oa_approval` 事件（待处理）并通知 | 必须 |
| A5 | 我的收信邮箱收到新邮件 → 入账 `mail` 事件并通知 | 必须 |
| A6 | 同一来源事件重复推送（重连重放）→ 不重复入账、不重复通知 | 必须 |
| A7 | 通知发送失败 → 事件照样入账，详情里显示通知失败与原因，不重复发送 | 应该 |
| A8 | 事件页按事件时间倒序；按来源 / 类型筛选与关键字搜索生效 | 必须 |
| A9 | 标已读 / 取消已读；忽略 / 取消忽略 | 应该 |
| A10 | 暂停某个来源后新事件不入账、不通知，状态显示已暂停；恢复后新事件继续入账 | 应该 |
| A11 | dws 未安装或未登录、或连接断开 → 来源状态显示等待登录 / 已断开 + 原因；登录后自动恢复接入 | 应该 |
| A12 | OA 审批任务完成或实例终止 → 对应 `oa_approval` 事件标为已办，不另发通知 | 应该 |
| A13 | 除给自己的通知外，钉钉里没有任何由 silphium 发出的消息（不在钉钉里回复任何人或群） | 必须 |
| A14 | 重启 gateway 后账本仍在、三个监听自动恢复、已通知的事件不重复通知 | 必须 |
| A15 | 空态：账本里没有事件时事件页给出空态文案 | 可以 |

## 调研与实测（2027-01-01）

### dws（钉钉 DWS 工具）

- **是什么**：npm 包 `dingtalk-workspace-cli`（`~/.dws/cache/version-check.json` 记 current `1.0.74`，2026-12-29 检查）；16 个 `dingtalk-*` skill 已装（`~/.claude/skills/`、`~/.dws/skills/multi/`）。
- **本机状态（未实测项）**：`dws` **不在 PATH**（普通 shell 与登录 shell 均未找到可执行文件）；`~/.dws/audit/audit-20261230.jsonl` 最后一条记录为**未登录**（`not_authenticated`）。开工前要先装 `dws` 并 `dws auth login`。
- **事件监听接口（读 skill 参考，未实跑）**：
  - IM 消息：`dws event +listen-im` 长连接；EventKey 有 `user_im_message_receive_o2o_all`（全部单聊）、`user_im_message_receive_group_all`（全部群消息）、`user_im_message_receive_at`（被 @ 消息）；`-f ndjson` 输出（dws v1.0.74 实测：`+listen-im` 不接受 `--flatten`），stdout 每行一个事件，stderr 为生命周期（有 `[event] ready ...` 行）；SIGTERM 干净退出并自动取消本次新订阅；常见字段 `event_id` / `message_id` / `conversation_id` / `sender` / `sender_open_dingtalk_id` / `content` / `create_time` / `event_time` / `quoted_message` 等。
  - OA 审批：`dws event consume user_oa_approval_task_created|task_redirected|task_finished ... --flatten -f ndjson` 长连接；用当前用户 OAuth 登录态；范围是该 OAuth 用户相关的全部 OA 事件（不需要审批人参数）；另有 `instance_started/cc/terminated/finished`。
  - 新邮件：`dws event consume user_mail_message_created --email-uid <emailUid> --flatten -f ndjson`；`emailUid` 从 `dws mail mailbox list --format json` 取；同一事件里 `email` 是收信地址、`message_id` 是邮件稳定 ID。
  - 发给本人：`dws chat +messages-send --as user --open-dingtalk-id <本人 openDingTalkId> --text ... --yes`（身份矩阵：`user` 身份可发 `direct-open-dingtalk-id`，支持 text / markdown）；非交互环境必须带 `--yes`，否则 dws 以 exit 3 要求确认（2027-01-01 真实私聊事件实测）。
  - skill 约定：仅要求监听、记录、分析时，不向事件来源自动发送回复或占位卡（与 R7 一致）。
- **待实测**：dws 安装与登录；`+listen-im` 能否在同一进程订阅 o2o_all + group_all + at 三类；OA / 邮件事件在本账号能否订阅；给自己发通知的确切参数；三类事件的实际字段样例。

### silphium 现状

- Web UI 路由：`/ui/{chat,work,bots,tools,knowledge,access,cmdb,projects,settings/*}`——**没有事件页**。
- 数据库表：有各领域自己的事件表（`access_event` / `cmdb_event` / `ops_event` / `kb_event` / `run_event` / `dispatch_event`）和 SDLC 工作项消息 `inbox_message`——**没有通用的事件收件箱表**，本期不复用 `inbox_message`。
- gateway 本地单用户：`127.0.0.1:20188`；SurrealDB `127.0.0.1:20180`。
- 既有可复用能力：KB 记忆 / 知识库、CMDB、`internal/access` 审批与审计——本期只做接入与账本，尚未接它们（下期研判时用）。

## 开发设计

### 选型结论

- **解释图**：沿用产品说明的流程图（同一张也写在 [events.feature.md](events.feature.md) 场景前）。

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

- **栈**：Go 1.27（仓库既有 gateway，标准库 + 既有依赖）；Web 用既有 React 19 + TanStack Router/Query + `web/src/styles.css`；存储用仓库既有 SurrealDB（`store.Store` + `schema/*.surql` 版本迁移，写记录同库）；事件接入用外部 CLI `dws`（钉钉 `dingtalk-workspace-cli`）子进程 + stdout NDJSON。**为何**：全部落在仓库既有栈与依赖里，不引入新的语言 / 框架 / 库；dws 是本人点名的入口（「通过钉钉 dws 工具」），直接走子进程，不再封一层 SDK。
- **分流**：语言：没说，沿用仓库 Go（gateway）+ 既有 TS React（web）；存储：没说，沿用仓库 SurrealDB（不新起 SQLite）；事件接入：选 dws 长连接子进程（dws 是个人 OAuth 的本地 CLI，没有可被回调的公网地址，也不轮询）；页面刷新：选 React Query 每 10 秒轮询（不新增 SSE/WebSocket）；通知去向：选 `dws chat +messages-send` 钉钉单聊发给本人。
- **运行形态**：既有 gateway 单进程（HTTP + 内嵌静态 UI + 新增 `events` 服务 goroutine）+ gateway 拉起的 `dws` 子进程（IM 3 个监听 + OA 1 个 + 邮件 1 个，共 5 个长连接）+ 既有 SurrealDB；dws 子进程随 gateway 生灭。
- **对照同域契约**：本期不新增同域（无新服务 / 新端口 / 新 origin）；接口在既有 gateway `/api/events/*`，页面在既有 `/ui/events`；Web 仍走 `web/src/api.ts` 的相对 `/api`。

### 使用端与排版（对齐产品说明）

- **使用端**：仅 PC 网页（现有 Web UI 新增 `/ui/events`）+ 钉钉单聊通知（dws）。照抄产品说明。
- **稀疏触发**：产品说明有页面（一页、职责与关键操作已写），不算稀疏；仍按 ct-ui 主动补全页面形态、空态与失败态（见 [events.page.md](events.page.md)），不留「前端再说」。
- **美化底线（至少不丑）**：一页（`/ui/events`）；沿用现有 Web UI 的暗 / 亮主题与面板、边框、圆角（`.access-*` 同款）；字号层次 20 / 16 / 14 / 13 / 12；文本左对齐；空态（无事件 / 筛完为空 / 未选中）与失败态（吐司 + 来源卡原因文字）可见；窄窗 ≤ 960px 单列叠放。
- **文案口径**：界面自解释、不写说明书旁白（照抄说明）。
- **布局要点**：仅 PC；>960px 主区左右双栏（左列工具条+列表、右列详情卡，左列 sticky），≤960px 单列上下；来源状态区 `auto-fit minmax(220px,1fr)` 自然折行。
- **页面三层（有页面才写，顺序固定）**：事件页见 [events.page.md](events.page.md)。
- **对等多榜/长列表（须选型）**：本期无多榜（只有一份事件时间线）。
- **长列表加载（须选型）**：事件列表用「加载更多」游标翻页（`before` + `limit=50`）；理由：事件持续增长、按事件时间倒序、只需往回看几屏；不做页码跳页（没有跳到第 N 页的需求），不做触底无限滚动（避免误触，翻页可控）。
- **布局自检**：一屏只有一份列表 + 一份详情，来源状态区是三张小卡，不挤占；加载方式匹配体量。
- **排版形态（不留给前端猜）**：一组事件用**列表**（每行：未读点 + 类型徽标 + 标题 + 发送人 / 会话 + 时间；浅色横向细线分隔，紧凑密度，文本左对齐，时间右对齐）；详情用**卡片**（元信息 key-value 行 + 正文块）；筛选在列表上方工具条；行尾无 chevron，整行可点；已选行高亮。
- **控件形态（不留给前端猜）**：筛选放工具条一行——状态是独立按钮组（胶囊，`.access-filter` 同款，`aria-pressed`），来源与类型是下拉，关键字是搜索框（防抖 300ms）；已应用筛选直接显示在控件上；「清除筛选」只在筛完为空时出现；已读 / 忽略是详情卡头部的文字按钮，不放列表行里（避免每行两个按钮的噪声）；列表行内不放图标按钮。

### 同域路径（硬）

- 业务接口：`/api/events/*`（gateway 既有同域 `127.0.0.1:20188`）
- 管理接口：本期无
- 管理页：本期无
- 业务页：`/ui/events`（web 路由 `/events`，router basepath `/ui`）
- 本地：沿用 `web/src/api.ts` 的相对 `/api` + vite 开发代理；不写死第二 Origin、不新增代理 / 端口

### 页面与站内导航

| 页面/视图 | 路由或入口 | 职责 | 关键操作 | 多榜布局（模式 + 理由） | 列表加载（策略 + 理由） |
|-----------|------------|------|----------|--------------------------|--------------------------|
| `/ui/events` 事件 | 左侧栏「事件」（`AppShell.tsx`，放在「项目」之后），路由 `to="/events"` | 钉钉私聊 / 群聊（含 @我）、待我审批、新邮件按事件时间倒序收在一页：来源状态、筛选搜索、列表、详情、已读 / 忽略、来源暂停 / 恢复 | 筛选、搜索、打开详情、标已读 / 取消已读、忽略 / 取消忽略、暂停 / 恢复来源、加载更多 | 无多榜 | 「加载更多」游标翻页，每页 50（翻页） |

### 接口轮廓

- **公司 API 标准**：老项目沿用旧约定。gateway 现有 REST JSON 约定：成功直接返回对象（列表 `{"items":[...],"truncated":bool}` 风格），错误 `{"error":"..."}` + HTTP 状态码（400 / 404 / 409 / 503）；不引入公共 envelope，不建 message key 表（沿用既有纯中文错误文案）。路径 `/api/events/...` 与既有 `/api/cmdb`、`/api/access`、`/api/projects` 同构。

| 方法 | 路径 | 做什么 | 对齐操作清单 | 分页参数 |
|------|------|--------|--------------|----------|
| GET | `/api/events/items` | 事件列表，按 `occurred_at DESC, id DESC`；`status` 默认 `active`（未读+已读），可 `unread`/`read`/`ignored`；`source`、`kind`、`q` 可选 | 浏览列表、筛选、搜索 | `before` 游标（上页 `next_before`）+ `limit`（默认 50，上限 200） |
| GET | `/api/events/items/{id}` | 单条事件 | 打开详情 | 无 |
| POST | `/api/events/items/{id}/status` | 改事件状态；body `{"status":"unread\|read\|ignored"}` | 标已读/取消已读、忽略/取消忽略 | 无 |
| GET | `/api/events/sources` | 三个来源的运行时状态 + 暂停 + 最近事件时间 | 查看来源状态 | 无 |
| POST | `/api/events/sources/{source}/pause` | 暂停来源 | 暂停来源 | 无 |
| POST | `/api/events/sources/{source}/resume` | 恢复来源 | 恢复来源 | 无 |

响应形状（`id` 为 SurrealDB record id 字符串，如 `event_item:evt_xxx`）：

- `GET /api/events/items?status=&source=&kind=&q=&before=&limit=` →

  ```json
  {"items":[{"id":"event_item:evt_x","source":"im","kind":"im_group_at","title":"…","body":"…","body_truncated":false,"sender_name":"…","sender_id":"…","conversation_name":"…","conversation_id":"…","occurred_at":"2027-01-01T04:00:00Z","received_at":"2027-01-01T04:00:01Z","status":"unread","notify_state":"sent","notified_at":"2027-01-01T04:00:02Z","notify_error":"","oa_state":""}],
   "next_before":"2027-01-01T04:00:00Z|event_item:evt_x","unread":3}
  ```

  - `next_before` 为空串表示没有下一页；`unread` 是全部未读数（不受筛选影响）。
  - 游标格式 `<occurred_at RFC3339Nano UTC>|<record id>`；下一页条件 `occurred_at < $t OR (occurred_at = $t AND id < $id)`；非法游标 → 400。
  - `notified_at` 为空（未通知 / 失败）时省略该字段；时间一律 UTC RFC3339Nano。
- `GET /api/events/items/{id}` → `{"item": Event}`；不存在 → 404 `{"error":"事件不存在"}`。
- `POST /api/events/items/{id}/status` → `{"item": Event}`；`status` 非三值之一 → 400 `{"error":"status 只能是 unread、read 或 ignored"}`；不存在 → 404。
- `GET /api/events/sources` → `{"items":[Source...]}`：

  ```json
  {"source":"im","state":"connected","detail":"","paused":false,"last_event_at":"2027-01-01T04:00:00Z",
   "listeners":[{"kind":"all-direct","state":"connected","detail":""},{"kind":"all-group","state":"connected","detail":""},{"kind":"at-me","state":"connected","detail":""}],
   "dropped":0,"last_drop":""}
  ```

  - `state` ∈ `connected` / `waiting_login` / `disconnected` / `paused`；`last_event_at` 空时省略；`detail` 是原因文案（如「等待登录：在平台集成页点「登录钉钉」（或运行 dws auth login）」）；`listeners` 仅 `im` 有（oa / mail 各一个监听，可省略或一项）。
- `POST /api/events/sources/{source}/pause|resume` → `{"source": Source}`；未知 source → 400 `{"error":"未知来源: xxx"}`。
- events 服务未挂载（`[events].enabled = false`）→ 503 `{"error":"事件服务未启用"}`（与 `cmdbServiceUnavailable` 同款）。

- **请求/响应约定**：GET 参数走 query，POST body 为 JSON，值一律字符串；字段名小写下划线（与既有 CMDB / Access 接口同风格）。

### 数据模型与约束

Schema 迁移：`schema/0034_events.surql`（新表，无已有行，字段带默认值，不需要 MIGRATE）。

| 实体 | 关键字段 | 约束/索引 | 备注 |
|------|----------|-----------|------|
| `event_item`（事件） | `source`、`kind`、`external_id`、`title`、`body`、`body_truncated`（bool）、`sender_name`、`sender_id`、`conversation_name`、`conversation_id`、`occurred_at`（datetime）、`received_at`（datetime）、`status`（`unread`/`read`/`ignored`，默认 `unread`）、`notify_state`（`not_sent`/`sent`/`failed`，默认 `not_sent`）、`notified_at`（option\<datetime\>）、`notify_error`、`oa_state`（`""`/`pending`/`done`）、`oa_instance_id` | UNIQUE `(source, external_id)`；索引 `occurred_at`（列表排序）、`status`、`kind` | 只增不删；`kind` 五值 `im_private` / `im_group_at` / `im_group` / `oa_approval` / `mail`；正文上限 16 KiB（按字节截断并置 `body_truncated`）；标题 ≤ 120 字摘要 |
| `event_source`（来源） | `source`、`paused`（bool，默认 false）、`last_event_at`（option\<datetime\>）、`dropped_count`（int）、`last_drop`、`last_drop_at`（option\<datetime\>）、`updated_at` | UNIQUE `source`（三行 `im` / `oa` / `mail`，启动时 `INSERT IGNORE` 保证存在） | 持久的是暂停开关与统计；连接态（`connected` 等）是运行时内存态，重启后由 supervisor 重建 |

- **榜单/汇总**：未读数实时聚合（`SELECT count() FROM event_item WHERE status = 'unread'`）；无物化。
- **删除策略**：不删除（无删除接口）；忽略是 `status='ignored'`。

### 身份与协作（无账号时也要写）

- **谁**：本人（本机 silphium 单用户，无账号体系）；沿用 gateway 既有本地访问约定（`gateway.token` / `auth` 模式不变）。
- **防撞与冒充**：不适用（单用户本机）；通知只发给 dws 登录身份本人（目标 openDingTalkId 来自 dws 或 `[events].self_open_dingtalk_id`），不接受外部传入。
- **权限**：本人可改事件状态、暂停 / 恢复来源；无删除；事件不可编辑。

### 时间与「按日」

- **时区**：存储与接口一律 UTC（SurrealDB datetime / RFC3339Nano）；页面按浏览器本地时区显示。
- **日界**：本期无按日统计与日界。

### 失败态与边界

沿用 gateway 既有约定（`{"error":"..."}` + HTTP 状态码，页面吐司显示 `error` 文本；无公司错误码 / 提示符表）。

| 情况 | 用户可见结果 | 服务端行为 |
|------|--------------|------------|
| `status` / `limit` / `before` 参数无效 | 吐司：具体原因 | 400 + `{"error":"…"}` |
| 事件不存在 | 吐司「事件不存在」；详情回到未选中态 | 404 + `{"error":"事件不存在"}` |
| 未知来源 | 吐司「未知来源」 | 400 + `{"error":"未知来源: …"}` |
| events 服务未挂载（`[events].enabled=false`） | 页面提示「事件服务未启用」；接口吐司 | 503 + `{"error":"事件服务未启用"}` |
| 空列表 | 空态「还没有事件」 | 200 + `items: []` |
| 筛完为空 | 「没有符合条件的事件」+ 清除筛选 | 200 + `items: []` |
| dws 未安装 | 来源卡：已断开 + 「未找到 dws 可执行文件（检查 [events].dws_bin）」；提示条 | 监听不启动，状态记在内存 |
| dws 未登录 / 登录失效 | 来源卡：等待登录 + 「在终端运行 dws auth login」；提示条 | 子进程退出 → 识别为等待登录，30 秒后重试 |
| 监听进程意外退出 | 来源卡：已断开 + 最后一行 stderr | supervisor 退避重启：2s → 5s → 10s → 30s 封顶 |
| 通知失败 | 事件详情：通知失败 + 原因 | `notify_state='failed'`、`notify_error`，不重发 |
| 重复推送 | 页面无变化 | 唯一索引挡住，不重复通知 |
| 缺 `external_id` 的推送 | 页面无变化 | 不入账不通知；`event_source.dropped_count+1`、`last_drop` 记前 120 字 |
| OA 办结事件找不到对应待审批事件 | 页面无变化 | 忽略，记 `dropped_count` |
| 暂停期间来的事件 | 页面无变化 | 子进程已停，不接收也不补拉 |

### 运行与部署路径

- **本地如何起**：`make update-local`（构建 web、装二进制、重启 gateway）；gateway 监听 `127.0.0.1:20188`，探活 `GET /health`；事件页 `http://127.0.0.1:20188/ui/events`。前置：本机装 `dws`（npm 包 `dingtalk-workspace-cli`）并 `dws auth login`。
- **gateway 内挂载**：`cmd/silphium/gateway.go` 新增 `attachEvents(srv, db)`（与 `attachCMDB` 同款，永不阻断启动；schema 由既有迁移流程应用），`srv.SetEvents(svc)`；`Server.Start(ctx)` 里 `go eventsSvc.Run(ctx)`，`ctx` 取消时向 5 个子进程发 SIGTERM 并等待退出（最长 5s 后 Kill）。
- **配置**（`~/.silphium/config.toml` 新增 `[events]`，见下节）：`enabled`（默认 `true`）、`dws_bin`（默认 `dws`）、`mail_email_uid`（可选，空则启动时 `dws mail mailbox list --format json` 取第一个邮箱账号）、`self_open_dingtalk_id`（可选，空则用 dws 查询本人，命令以实测为准）。
- **本期远程路径（须选型+理由）**：仅本机自用。dws 是个人 OAuth 的本地 CLI 登录态，监听与发通知都依赖本机 `~/.dws`；gateway 与 dws 子进程同机同用户。不新增远程部署、端口、服务。
- **尚未做的**：不随发布包分发 `dws`（本人自装并登录）；不做 launchd / systemd 单元（随 gateway 生灭）；不做远程 / 多机事件接入；不接远程 CI。

### 部署配置说明

**配置清单**（跨进程 / 跨方）：

| 配置项 | 用途 | 提供方 | 接收方 | 备注 |
|--------|------|--------|--------|------|
| `[events].enabled` | 是否启用事件接入 | `~/.silphium/config.toml` | gateway | 默认 true |
| `[events].dws_bin` | dws 可执行文件 | 本机安装 `dingtalk-workspace-cli` | gateway 子进程 | 默认 `dws`（PATH） |
| `[events].mail_email_uid` | 监听哪个邮箱账号 | `dws mail mailbox list` | gateway | 空则自动取第一个 |
| `[events].self_open_dingtalk_id` | 通知目标的本人 ID | dws 本人 | gateway | 空则用 dws 查询本人（实测后定命令） |
| dws OAuth 登录态（`~/.dws`） | 事件监听与发通知的身份 | `dws auth login`（本人操作） | dws 子进程 | 登录失效 → 来源等待登录 |

**本次迭代变更**：新增 `[events]` 配置节四个键。
**需向哪方提供**：不涉及对外提供；本人侧需装 dws 并登录。

### 验收对齐与优先级

- **优先级档**：必须 / 应该 / 可以（同产品说明「做/不做与优先级」）。
- **plan todo（内联）**：

| # | todo（完整交互闭环） | 优先级 | 验收点 |
|---|------------------------|--------|--------|
| 1 | `internal/events` 存储 + schema 0034：事件与来源两表、去重、状态迁移、列表筛选/搜索/游标分页、未读计数 | 必须 | 单测 + 真库测试：插入 / 重复推送 / at-me 升级 / 列表序 / 筛选 / 游标翻页 / 未读数 |
| 2 | dws 监听 supervisor + 归一 + 通知：IM 三监听、OA 五事件、邮件监听；NDJSON 解析；字段映射；at-me 升级与补通知；`dws chat +messages-send` 通知本人；状态机与退避重启 | 必须 | 用假 dws 脚本 + 假事件行的单测 / 端到端：A1–A6、A12、A13、A14、A7 |
| 3 | gateway 接口与挂载：6 个接口 + 错误码 + `SetEvents` + 启动/退出 | 必须 | httptest 覆盖接口与失败态；`go test ./internal/gateway/ ./internal/events/` |
| 4 | Web `/ui/events` 页 + 路由/导航 + 样式（按 [events.page.md](events.page.md) 三层） | 必须 | `npm --prefix web run build` 通过；手测列表 / 筛选 / 搜索 / 详情 / 已读 / 忽略 / 暂停恢复 / 加载更多 / 空态 / 窄窗 |
| 5 | 文档与发布物：CHANGELOG 0.12.0、`docs/readme/src/{en,zh}.md` 加节并重生成、验收记录 `docs/events/acceptance.md` | 必须 | `python3 scripts/readme.py --check`；`make check` 全绿 |
| 6 | live 验收：装 dws 并登录后的 A1–A15 逐项 | 必须 | 记录在 `docs/events/acceptance.md`；dws 未就绪前以假 dws 端到端 + 页面手测为准，真实 dws 项标未测 |

### 设计对说明交叉验证

- 操作清单 → 接口/页面：浏览列表（GET items + 页）、筛选/搜索（`source/kind/status/q`）、详情（GET item + 详情卡）、已读/取消已读与忽略/取消忽略（POST status）、暂停/恢复来源（POST pause/resume）、查看来源状态（GET sources）——都有对应；不做项（删除、改通知规则、回复、补拉历史）无接口无控件。
- 使用端：一致（仅 PC 网页 + dws 通知）。
- 文案口径：一致（界面自解释；UI 文案在 page 文件）。
- 做成哪一件事：覆盖（A1–A5、A8）。
- 失败态（漏 / 重 / 哑 / 越界）：漏 → supervisor 重启 + 状态可见；重 → 唯一索引 + 只通知一次；哑 → 通知失败可见；越界 → 本期没有任何给他人 / 群发消息的代码路径（只有 `notify.go` 给本人发）。
- 发现的缺陷 / 遗漏 / 冲突 + 处置：
  - **「@我 标记」的双路事件顺序**：IM 同时监听 all-group 与 at-me，同一条消息可能先后到两条事件。处置（补设计）：以 `(source, external_id)` 去重；`all-group` 先到记 `im_group`（不通知），`at-me` 到达时若已有 `im_group` 则升为 `im_group_at` 并补通知（仅当 `notify_state='not_sent'`），若尚无则直接记 `im_group_at` 并通知；`at-me` 先到记 `im_group_at`，后到的 `all-group` 被唯一索引挡住。与 R4「同一事件只通知一次」、R6 一致。
  - **通知目标怎么来**：产品说明只说「发给本人」。处置（补设计）：`[events].self_open_dingtalk_id` 可配；为空时用 dws 查询本人（命令实测后钉死）；都失败 → 通知失败可见。
  - **暂停后是否保持**：产品说明未说。处置（补设计）：暂停开关存 `event_source.paused`，重启 gateway 后仍暂停；「重启后三个监听自动恢复」指未暂停的来源。
  - **点开详情是否自动标已读**：产品说明未说。处置（设计定）：不自动标已读，只能显式「标为已读」。
  - **A10 不补拉暂停期间历史**：设计满足（暂停停子进程，恢复重新订阅，只推新事件）。

### 技术不做

- **只积累不回应**：本期对外只有一处 `dws` 写命令——`notify.go` 的 `dws chat +messages-send` 发给本人；没有回复会话、给群 / 他人发消息的代码路径。
- 不做 SSE / WebSocket 推送到页面（用 React Query 每 10 秒轮询 + 操作后失效重取）。
- 不做任何 LLM / 研判 / 建议 / 自动回复代码路径（下期）。
- 不做事件删除、导出、编辑、分类打标、批量已读、侧栏未读角标。
- 不做通知规则配置界面（默认规则写在 `notifyKind` 表）。
- 不做移动端专版（仅 ≤960px 单列叠放）。
- 不随包分发 dws；不直接调钉钉 OpenAPI / SDK（只经 dws CLI）。
- 不做多用户 / 权限体系；不改 gateway 鉴权。
