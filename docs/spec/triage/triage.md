# 事件研判（triage）：事件入账后先研判，再问人

记录日期 2027-01-01。行为场景见同目录 [triage.feature.md](triage.feature.md)，计划索引见 [_index.md](_index.md)。对应版本：**0.14.0**（2027-01-01 发布）（产品说明与开发设计已确认 2027-01-01，已实现，见 [_index.md](_index.md)；**2027-01-01 IM 聚合修订**：研判对象从「一条消息」改成「一段会话」——IM 私聊按对方、群聊按群聚成段，段安静 3 分钟后研判整段；邮件、OA 不变；开发设计已按修订更新）。方向来源：[docs/positioning.md](../../positioning.md)。

## 产品说明

- **用来做什么**：事件收件箱（events 0.12.0，0.13.7 起只入账不推送）把钉钉里来的事记进了账本，但只积累、不处理。钉钉里来的问题——「数据库连接地址是什么」「发布怎么做」「部署注意事项」——会被多个人反复问、同一个人反复问错。silphium 已经有事实依据（记忆、CMDB、知识库），也有事件账本积累的同类案例。这一版给范围内的事件做**研判**：每条事件入账后（IM 是一段对话安静下来之后），AI 判断它归哪一类、引用哪些依据、起草怎么答（OA 审批则给处理建议）；同类计数、连续出现天数、依据源值是否还成立这些**数字由代码从账本查出来**，验收脚本再核一遍，AI 只给「是 / 否 / 不知道」。**先问人**——我采纳、纠正或忽略；采纳后可点「发送答复」经钉钉发回原会话。按定位稿的原则：刚开始没有规则，合适的事都问用户；数字不靠模型猜；不自动发送，不自动执行。
- **做成后干成哪一件事**：钉钉上有人私聊问我「数据库连接地址是什么」→ 这段对话安静 3 分钟后，`/ui/events` 里这段会话的详情卡出现研判：归类「数据库连接地址」；依据引用 CMDB 的 database CI（当前值 + 版本）与知识库的一篇文档；一句答复草稿；指标写着「近 30 天第 3 次 · 连续 2 天出现 · 上次采纳了同样的答法 · 依据源值未变」；验收五项全过，AI 判定「是」。我扫一眼点「采纳」，再点「发送答复」→ 钉钉里对方收到答复，事件结案。
- **第一版核心功能**：
  - **研判范围与触发**：
    - 范围：`im_private`（与某个人的一段私聊会话）、`im_group_at`（群里的一段会话，至少一条 @我）、`mail`（新邮件）、`oa_approval`（待我处理的 OA 审批）四类事件。**IM 的事件是按会话（私聊按对方、群聊按群）聚成的一段对话**（见 events 篇），研判的是整段，不是每条消息各研判一次；邮件一封、审批一条照旧。
    - 研判时机（IM 会话段）：段内最后一条消息之后**安静 3 分钟**没有新消息，才在后台自动研判整段（段里每条消息按时间顺序给模型），不阻塞入账；期间又来新消息就重新等 3 分钟。邮件、OA 审批入账即研判。
    - 段里又来新消息：未结案的段拿到新消息 → 标「有新消息」，安静 3 分钟后再自动研判整段一次（新研判替换当前研判，旧研判保留），仍待我决定；已结案的段拿到新消息 → 只追加进段并标「有新消息」，结案与最终答复不变，不自动研判，人可以点「重新研判」把它重新打开。
    - 不研判：`im_group`（群里没 @我 的段）；这段后来有消息 @我 → 整段升为 `im_group_at` 后研判。
    - 研判状态：研判中 / 已完成 / 失败（带原因，可重试）；未结案的段可手动「重新研判」。
  - **研判卡（结构化，不是一段自然语言）**：
    - 归类 `category`：AI 从已有归类里选，或提出新归类（名字 + 一句话定义）；人纠正时可改名或改选。
    - 依据 `evidence`：每条 = 类型（记忆 / CMDB CI / 知识库文档）+ 引用 ID + 当时取到的值或摘录 + 来源版本（CI 更新时间 / 文档版本或更新时间）+ 相关说明。没有依据就写「无依据」，不编。
    - 草稿 `draft`：面向发问人的答复草稿（私聊 / 群 @我 / 邮件）；`oa_approval` 则是处理建议（建议同意 / 建议拒绝 + 理由）。
    - 量化指标 `metrics`（全部由代码从账本查出）：同类计数（近 7 天 / 近 30 天 / 累计）；连续出现天数；上次同类结案（时间、决定、结论摘要）；依据源值对比（与上次同类结案的快照比：未变 / 已变，旧值 → 新值 / 首次）。
    - 验收脚本 `checks`：五项，全过才算通过（见下）。
    - AI 判定 `verdict`：是 / 否 / 不知道。「是」表示依据与草稿切题、有据地答到了发问人的问题（审批则是依据与处理建议切题、有据地回应了这次审批），且至少带一条依据；「否」表示依据不足，或这不是要回答 / 处理的事；「不知道」表示拿不准——一律由人决定。
  - **验收脚本（代码执行，固定五项）**：
    - C1 结构合规：AI 输出字段齐全、枚举合法、归类名非空；
    - C2 引用存在：每条依据引用的记忆 / CMDB 记录 / 知识库文档真实存在；
    - C3 事实一致：草稿里出现的具体值（地址、端口、版本号等）都能在所引用的依据原文里找到；
    - C4 源值未变：本条引用的记录与上次同类结案快照相比，当前值 / 版本没变（上次没引用同一条记录按「首次」通过）；
    - C5 判定有据：判定为「是」时至少有一条依据且草稿非空。
    - 任一项失败：研判卡标「验收未过」并列出失败项，判定按「不知道」处理，必须人看；不因失败丢弃研判。
  - **我的决定（人）与结案**：
    - 采纳：认可草稿与归类 → 结案「采纳」；
    - 纠正：改草稿、改归类或改判定后保存 → 结案「纠正」，记下改前 / 改后；
    - 忽略：不是需要我答的事 → 结案「忽略」（不计入同类计数）；
    - 未决定的保持「待我决定」。结案写入案例账本：事件、归类（以人的为准）、决定、最终答复、AI 判定与验收结果、依据快照（引用 ID + 当时值 + 版本）、指标快照、时间。结案后事件不再自动研判。
  - **发送答复（人点才发）**：
    - 采纳或纠正后出现「发送答复」；只有人点了才经 `dws` 发回来源会话：`im_private` → 回复该私聊；`im_group_at` → 回复该群（回复原消息的细节在设计阶段定）。
    - 记录发送状态：未发送 / 已发送（时间）/ 失败（原因，可重试）。
    - `mail` 只研判出草稿，本期不代发邮件；`oa_approval` 只研判出处理建议，本期不代批（不在钉钉里代为同意或拒绝）。
  - **WebUI（沿用事件页 `/ui/events`）**：
    - 详情卡新增研判区：研判状态、归类、依据、草稿、量化指标、验收清单、AI 判定、决定按钮（采纳 / 纠正 / 忽略）、发送答复与发送状态。
    - 列表行显示研判状态标记；工具条加「研判」筛选（全部 / 待我决定 / 已结案 / 未研判）。
    - 指标用结构化数字展示（如「近 30 天 3 次 · 连续 2 天」），不写成自然语言段落。
- **使用端**：仅 PC 网页（现有 silphium Web UI，扩展 `/ui/events` 事件页；不新增路由）。
- **页面风格**：沿用现有事件页的样式与设计令牌；文案自解释，不写说明书旁白。
- **有哪些页面**：

  | 页面 | 一句话职责 | 关键操作 | 多榜呈现（模式+理由） | 长列表加载（策略+理由） |
  |------|------------|----------|------------------------|--------------------------|
  | `/ui/events` 事件（扩展） | 事件列表与详情卡上增加研判区：归类、依据、草稿、指标、验收、判定，以及采纳 / 纠正 / 忽略与发送答复 | 看研判、采纳、纠正、忽略、重新研判、发送答复、按研判状态筛选 | 无多榜：仍是一条事件时间线，用研判状态筛选缩小 | 沿用事件列表的游标翻页（「加载更多」），不变 |

  页面结构（谁在谁上面、谁在谁旁边）不写在本文件；开发设计阶段落同目录 `triage.page.md`。
- **谁用**：本人（silphium 单用户）。
- **怎样算失败**：编造依据或值（引用的记录不存在、草稿里的事实找不到出处）；数字靠猜（同类计数、连续天数、源值对比不是从账本查出来的）；没点发送就发了，或发错了会话；验收没过仍判定「是」；不是问题的（闲聊、通知）硬答；把一段对话拆碎（每条消息各出一张研判卡，「稍等」「多谢」单独成卡）；结案后计数、上次结果对不上。
- **目标**：
  - G1 自动研判：范围内事件（IM 是一段会话）安静后自动生成研判；范围外不研判；失败可重试。
  - G2 结构化研判卡：归类、依据引用、草稿、量化指标、验收结果、AI 判定（是 / 否 / 不知道）全部结构化入库。
  - G3 验收脚本：固定五项由代码执行；任一项失败 → 标「验收未过」，判定按「不知道」处理。
  - G4 人决定与结案：采纳 / 纠正 / 忽略写结案；指标从结案账本与事件算出；结案可追溯。
  - G5 人工发送：人点「发送答复」才经 dws 发回来源会话并记录结果；从不自动发送。
  - G6 不自动：本期无规则、无自动执行、无规则候选、无自动反思。
- **做/不做与优先级**：

  | 功能 | 档 | 理由 |
  |------|------|------|
  | 范围内四类事件自动研判（私聊、群 @我、邮件、OA 审批） | 必须 | 口述：解放双手；事件账本已积累，下期候选第一条就是研判 |
  | IM 按会话一段只研判一次（私聊按对方、群聊按群） | 必须 | 口述：「im 消息中应该按照 用户/用户组 聚合」 |
  | 段安静 3 分钟后研判整段；未结案段来新消息自动重新研判 | 必须 | 说明补全（避免「稍等」「多谢」单独成卡） |
  | 已结案段来新消息，人点「重新研判」重新打开 | 应该 | 说明补全 |
  | IM 逐条消息各研判一次 | 不做 | 口述（按会话聚合） |
  | 研判卡（归类 / 依据 / 草稿 / 指标 / 验收 / 判定） | 必须 | 口述：「任何任务和事件都要有结构化，量化指标做为数据支撑，而非自然语言」 |
  | 验收脚本五项 | 必须 | 口述：「增加脚本验收，ai 只需要验证是与否，减少 ai 犯错的机会」 |
  | 采纳 / 纠正 / 忽略与结案账本 | 必须 | 口述：「刚开始合适事情都要问用户」「人来判断是否准确，经过迭代形成规则」 |
  | 人点「发送答复」经 dws 发回来源会话 | 必须 | 口述：解决实际问题；信任阶梯第一步是问完人再发 |
  | 量化指标：同类计数、连续天数、上次结果、源值对比 | 必须 | 口述：「这个问题多少天出现过类似问题，或者连续多少天都出现这样的问题」 |
  | 重新研判、失败重试 | 应该 | 研判会失败；事件补充信息后可重来 |
  | 研判状态筛选与列表标记 | 应该 | 「待我决定」的事要一眼找得到 |
  | 邮件代发答复 | 不做 | 本期只研判出草稿，不代发邮件 |
  | OA 审批研判（归类、依据、处理建议） | 必须 | 口述：「oa 审批也要研判」 |
  | 研判 `im_group`（没 @我） | 不做 | 群聊没 @我 噪音大 |
  | 代批 OA 审批（自动同意 / 拒绝） | 不做 | 审批要在钉钉里由本人点；研判只给处理建议 |
  | 规则与自动执行（命中自动回复）、升格 / 降格 | 不做 | 下期 `rules` 篇；冷启动先全部问人 |
  | 反思出规则候选 | 不做 | 下期；本期先积累结案账本 |
  | 会话管家（事与会话两层） | 不做 | 另篇 `steward` |
  | 工作台首页四问 | 不做 | 另篇 `workbench` |
  | 不经人点的自动发送 | 不做 | 本期不发任何未经人点的消息 |
  | 多用户 / 权限分级 | 不做 | silphium 单用户 |
- **操作清单**：

  | 动作 | 结果 | 谁可操作 | 本期 | 来源 |
  |------|------|----------|------|------|
  | 范围内事件入账后自动研判 | IM 一段对话安静 3 分钟后（邮件 / OA 入账后）研判卡出现；失败显示失败与原因 | 系统 | 做 | 口述（主动自动化运行） |
  | IM 段里又来新消息 | 未结案：标「有新消息」，安静 3 分钟后自动重新研判整段；已结案：只追加并标「有新消息」，结案不变 | 系统 | 做 | 说明补全 |
  | 打开一条事件详情看研判区 | 看到归类、依据、草稿（OA 审批是处理建议）、指标、验收、判定 | 本人 | 做 | 口述（研判）+ 说明补全 |
  | 打开一条 OA 审批事件的研判区 | 看到归类、依据、处理建议、指标、验收、判定；没有「发送答复」 | 本人 | 做 | 口述（oa 审批也要研判） |
  | 采纳 | 结案「采纳」，可发送答复 | 本人 | 做 | 口述（人来判断是否准确） |
  | 纠正（改草稿 / 归类 / 判定） | 结案「纠正」，记下改前改后 | 本人 | 做 | 口述（纠正形成经验） |
  | 忽略 | 结案「忽略」，不计入同类计数 | 本人 | 做 | 说明补全 |
  | 重新研判 | 生成最新一次研判并替换展示，回到待我决定（未结案，或有新消息的已结案段；旧结案留档） | 本人 | 做 | 说明补全 |
  | 发送答复 | 经 dws 发回来源会话；发送状态变已发送 / 失败 | 本人 | 做 | 口述（解决实际问题）+ 说明补全 |
  | 重试发送 | 失败后再发一次 | 本人 | 做 | 说明补全 |
  | 按研判状态筛选（待我决定 / 已结案 / 未研判） | 列表缩小到符合条件的事件 | 本人 | 做 | 说明补全 |
  | 自动发送、按规则自动回复 | — | — | 不做（下期） | 口述（刚开始都问用户） |
  | 邮件回复发送 | — | — | 不做 | 说明补全 |

- **图**：

  ```mermaid
  flowchart TD
    E["事件入账：IM 一段对话（私聊按对方 / 群按群）· 新邮件 · 待我处理审批"] --> S{"在研判范围?<br>私聊段 / 含 @我 的群段 / 新邮件 / OA 审批"}
    S -->|否：不含 @我 的群段| X["不研判"]
    S -->|是| Q{"是 IM 会话段?"}
    Q -->|是| W["等这一段安静 3 分钟（期间又来了新消息就重新等）"]
    Q -->|否：邮件 / 审批| T
    W --> T["自动研判整段：AI 给归类·依据·草稿/处理建议·判定；代码算指标"]
    T -->|失败| F["研判失败 + 原因，可重试 / 重新研判"] --> T
    T --> C{"验收脚本五项全过?"}
    C -->|否| C1["标「验收未过」+ 失败项；判定按「不知道」"]
    C -->|是| C2["验收通过：判定 是 / 否 / 不知道"]
    C1 --> H["待我决定"]
    C2 --> H
    H --> N{"段里又来了新消息?"}
    N -->|是，未结案| N1["追加进段，标「有新消息」"] --> W
    N -->|否| D{"我的决定"}
    D -->|采纳| K1["结案：采纳"]
    D -->|纠正（草稿 / 归类 / 判定）| K2["结案：纠正，记改前改后"]
    D -->|忽略| K3["结案：忽略，不计入同类计数"]
    K1 --> P["人可点「发送答复」"]
    K2 --> P
    P --> Q2{"来源可发? im_private / im_group_at"}
    Q2 -->|是，且人点了| M["dws 发回来源会话 → 记发送结果"]
    Q2 -->|否：mail / oa_approval| M2["不代发邮件、不代批审批，只留草稿 / 处理建议"]
    M --> Z["结案入案例账本（指标与下期规则的数据）"]
    M2 --> Z
    K3 --> Z
    K1 --> L{"结案后段里又来了新消息?（还在 45 分钟窗口内）"}
    K2 --> L
    K3 --> L
    L -->|是| L1["追加进段，标「有新消息」；不改结案；人可点「重新研判」重新打开"] --> H
    L -->|否| L2["超 45 分钟封口，之后的新消息开新段"]
  ```

  行为描述见同目录 [triage.feature.md](triage.feature.md)。

### 依赖与归属

- **依赖**：events（事件账本与 `/ui/events` 页，0.12.0 / 0.13.7；2027-01-01 IM 聚合修订：IM 事件是会话段）、记忆（memory）、CMDB、知识库（kb）、gateway 模型配置、`dws` 发消息（`dws messages-send --yes`）、SurrealDB。
- **归属**：本篇为主篇——研判记录、验收脚本、结案账本的数据模型写在本篇；下期 `rules`、`workbench` 引用本篇，不重写。`steward`（会话管家）另篇。
- **本期**：本篇本期做；规则与信任阶梯、会话管家、工作台首页是下期候选（未写）。

## 概念模型（名词表）

### 研判 Triage

对一条事件做的一次结构化判断记录：归类、依据、草稿或处理建议、指标、验收、判定、决定、发送。每条事件同一时刻只有一份「当前研判」。IM 的事件是一段会话，研判的是整段对话。

### 归类 Category

一句话的问题类别，例如「数据库连接地址」「发布步骤」「部署注意事项」。AI 从已有归类里选或提出新归类（名字 + 一句话定义）；结案时以人的纠正为准。归类名就是「同类」的口径。

### 依据 Evidence

一条引用：类型 `memory` / `cmdb` / `kb`、引用 ID、取值或摘录、来源版本（CMDB CI 的更新时间 / 知识库文档的版本或更新时间 / 记忆条目 ID）、相关说明。

### 量化指标 Metrics

由代码从事件账本与结案账本查出，不是模型生成的：同类计数（近 7 天 / 近 30 天 / 累计）、连续出现天数、上次同类结案（时间、决定、结论摘要）、依据源值对比（未变 / 已变 / 首次）。

### 验收脚本 Checks

五项固定检查 C1–C5，代码执行，每项给「过 / 不过 + 说明」。

### AI 判定 Verdict

三值：`yes` 是 / `no` 否 / `unknown` 不知道。它回答的是「这份研判的依据与草稿（审批则是处理建议），是否切题、有据地答到了发问人的问题」。验收未过时按「不知道」处理。

### 决定 Decision

`open` 待我决定 → `adopted` 采纳 / `corrected` 纠正 / `ignored` 忽略。只能由本人做出。

### 结案 Case

决定落定后写进案例账本的一条记录（含依据快照、指标快照、改前改后）。结案是「经验」的唯一来源；忽略的结案不计入同类计数。

### 同类

归类相同、且已结案（采纳或纠正）的事件（IM 是会话段，一段算一次）。同类计数按事件时间（`occurred_at`；IM 是段内最新一条消息的时间）的自然日统计；一段来了新消息重新研判、再次结案的，仍算同一段一次。

## 行为规则

- **R1 研判范围**：对 `im_private`（私聊的一段会话）、`im_group_at`（含 @我 的群会话段）、`mail`、`oa_approval` 四类事件自动研判；`im_group` 段不研判（段里后来 @我 → 整段升为 `im_group_at` 后研判）。已结案的事件不再自动研判；段里来了新消息且人点了「重新研判」除外。
- **R2 自动、异步**：事件入账后自动生成研判，不阻塞入账；显示研判中；失败保留原因，可重试。IM 会话段等段内最后一条消息安静 3 分钟后再研判整段；研判中或研判后又来新消息（仍在同一段里），重新等安静 3 分钟后自动重新研判整段，替换为当前研判（旧研判保留），仍待我决定。
- **R3 结构化输出**：AI 的返回必须结构化（归类、依据引用、草稿、判定、引用的依据 ID），按 schema 校验；不合格即 C1 不过。
- **R4 数字与事实由代码给出**：指标全部从事件账本与结案账本查询计算；AI 不产出数字、不负责计数。
- **R5 依据必须可指**：每条依据必须指向库里真实存在的记忆 / CMDB 记录 / 知识库文档；草稿中的具体值必须能在依据原文找到；没有依据不得判定「是」。
- **R6 验收脚本五项**（C1–C5）：任一项不过 → 卡片标「验收未过」并列失败项，判定按「不知道」处理，仍展示给人。
- **R7 AI 判定只有三值**：是 / 否 / 不知道；「不知道」与验收未过一律升级给人。
- **R8 先问人**：研判完成即进入「待我决定」；未经本人点「发送答复」，不发送任何消息。
- **R9 发送只发回来源会话**：`im_private` → 原私聊；`im_group_at` → 原群；`mail` 不代发；`oa_approval` 不代批。发送结果（已发送 / 失败 + 原因）入库。
- **R10 结案即定稿**：一条事件一次决定一份结案；结案后归类、答复、判定、依据快照不再变；「重新研判」只对未结案事件、以及结案后段里来了新消息的已结案段可用——后者点「重新研判」回到待我决定，新决定落一份新结案记录，旧结案记录留档。
- **R11 归类的口径**：同类计数与「上次同类结案」都以结案时确认的归类为准；忽略的结案不计入同类。同类计数按事件算，IM 一段算一次（段里来了新消息再结案也不重复计）。
- **R12 源值对比**：与「上次同类结案」快照里同一引用 ID 的值 / 版本对比；没有上次、或上次没引用同一记录，按「首次」通过。
- **R13 隐私**：事件正文、研判、结案只存本机；调模型按 gateway 现有配置，只发研判所需内容；除人点发送外不外发。
- **R14 研判对象是整段对话（2027-01-01 修订）**：IM 的研判输入是这一段里的全部消息（每条带发送人、时间、正文），草稿与判定针对整段；不对每条消息各研判一次。

## 数据模型与约束

### 研判记录 Triage

| 字段 | 含义 |
|------|------|
| 事件 `event` | 事件 ID（IM 为会话段 ID） |
| 状态 `state` | `running` 研判中 / `done` 已完成 / `failed` 失败（`reason`） |
| 归类 `category` | 归类名 + 一句话定义 |
| 依据 `evidence[]` | 类型、引用 ID、取值或摘录、来源版本、说明 |
| 草稿 `draft` | 答复草稿（私聊 / 群 @我 / 邮件）或处理建议（OA 审批：建议同意 / 建议拒绝 + 理由） |
| 指标 `metrics` | 同类计数（7 天 / 30 天 / 累计）、连续天数、上次结案、源值对比 |
| 验收 `checks[]` | 每项：编号 C1–C5、过 / 不过、说明 |
| 判定 `verdict` | `yes` / `no` / `unknown`（验收未过显示为 `unknown`） |
| 决定 `decision` | `open` / `adopted` / `corrected` / `ignored` |
| 纠正记录 `corrections` | 改前 / 改后的草稿、归类、判定 |
| 发送 `send` | `not_sent` / `sent`（时间）/ `failed`（原因）/ `not_applicable` |
| 时间 | 生成时间、完成时间、决定时间、发送时间 |

### 结案记录 Case（案例账本，只增不改）

| 字段 | 含义 |
|------|------|
| `event` / `category` / `decision` | 事件（IM 为会话段）、结案确认的归类、决定 |
| `answer` | 最终答复或处理建议文本（采纳即草稿，纠正即改后） |
| `verdict` / `checks` | 结案时的 AI 判定与验收结果 |
| `evidence_snapshot` | 引用 ID + 当时值 + 版本 + 取到时间 |
| `metrics_snapshot` | 结案时的量化指标 |
| `closed_at` | 结案时间 |

### 约束

- 一条事件同时只有一份「当前研判」；重新研判把最新一次替换为当前，旧记录保留。已结案段来了新消息并点「重新研判」时决定回到 `open`，新研判成为当前，之前的结案记录留档；同类计数按这段最新一次非忽略结案算（仍只算一段一次）。
- 已结案的事件不再自动研判；结案只能从未决研判做出。结案后段里来了新消息（还在 45 分钟段窗口内）只追加并标「有新消息」，不改结案；人点「重新研判」后可再次结案（旧结案留档）。
- 决定迁移：`open → adopted | corrected | ignored`，不可逆。
- 发送迁移：`not_sent → sent | failed`；失败后可重试。
- 状态不是 `done` 的研判不能做决定。

## 验收场景

| 编号 | 场景 | 档位 |
|------|------|------|
| A1 | 私聊问我一个库里答得出的问题 → 这段对话安静 3 分钟后自动研判完成；卡上有归类、依据引用、草稿、量化指标、五项验收全过、判定「是」；进入待我决定 | 必须 |
| A2 | 群里 @我 的问题所在的群段 → 同 A1 自动研判整段 | 必须 |
| A3 | 新邮件 → 自动研判并出草稿；没有「发送答复」按钮（不代发邮件） | 必须 |
| A4 | 群聊没 @我 的段 → 不研判；段里后来 @我 → 整段升为 im_group_at 后研判 | 必须 |
| A18 | 待我处理的 OA 审批 → 自动研判：归类、依据、处理建议（建议同意 / 拒绝 + 理由）、量化指标、验收、判定；没有「发送答复」，不代批 | 必须 |
| A5 | 无依据或答非所问 → 判定「否」；拿不准 → 判定「不知道」；都进入待我决定 | 必须 |
| A6 | 验收不过：结构不合规 / 引用不存在 / 草稿的值与依据对不上 / 判定「是」却没有依据 / 源值已变 → 标「验收未过」+ 失败项，判定按「不知道」 | 必须 |
| A7 | 同类问题跨天重复出现 → 近 7 天 / 近 30 天计数、连续出现天数、上次结案与结果都对得上账本 | 必须 |
| A8 | 上次结案的依据快照与现在值不一致 → C4 不过，标「依据已变（旧值 → 新值）」 | 必须 |
| A9 | 采纳 → 结案「采纳」，出现「发送答复」 | 必须 |
| A10 | 纠正草稿或归类 → 结案「纠正」，记改前改后；后续同类计数用纠正后的归类 | 必须 |
| A11 | 忽略 → 结案「忽略」，不计入同类计数 | 必须 |
| A12 | 点「发送答复」：私聊 → 对方收到；群 @我 → 回到该群；记录发送状态与时间 | 必须 |
| A13 | 发送失败 → 记录失败原因，可重试 | 应该 |
| A14 | 研判失败（模型报错 / 超时）→ 显示失败原因与重试；事件照常入账 | 必须 |
| A15 | 重新研判：未结案事件（或有新消息的已结案段）可重跑，替换当前研判并回到待我决定；没有新消息的已结案事件不允许 | 应该 |
| A16 | 不点发送什么也不发：研判完成、采纳后没点「发送答复」→ 钉钉里没有 silphium 发出的任何消息 | 必须 |
| A17 | 结案后下次同类事件的指标随之更新：计数 +1、连续天数、上次结案与结果 | 必须 |
| A19 | 同一个人连着发来几条私聊（相邻间隔 ≤ 45 分钟）→ 聚成一段；安静 3 分钟后只生成一份研判，草稿回答整段 | 必须 |
| A20 | 段在待我决定时又来新消息 → 追加进段、标「有新消息」，安静 3 分钟后自动重新研判整段（旧研判保留），仍待我决定 | 应该 |
| A21 | 已结案段内又来新消息 → 标「有新消息」，结案与最终答复不变，不自动研判；点「重新研判」重新打开回到待我决定，旧结案留档 | 应该 |
| A22 | 同类计数按段算：同一人连发 3 条消息算 1 次，不是 3 次 | 必须 |
| A23 | 段里出现的「稍等」「多谢」这类消息跟着这一段的研判走，不单独成为一张研判卡 | 必须 |

行为场景见 [triage.feature.md](triage.feature.md)。

## 开发设计

### IM 聚合修订（2027-01-01）

- **研判对象是一段会话**：`event_id` 不变（IM 是 events 侧的会话段行）。`triage.Store.GetEvent` 读 `event_message`（`event_id = $id ORDER BY occurred_at ASC`）得到 `messages`；`buildMessages` 把整段按「[时间] 发送人：正文」逐条列给模型（段里没有消息行时退回单条 `body`）。`triage` 表加 `message_count`（int，默认 0）：这次研判看到的段内消息数。
- **安静 3 分钟触发**：`triage.Options.Quiet`（默认 `3*time.Minute`，测试可调小）。`OnEvent(eventID, kind)` 不变（入账 / 追加 / 升级时 events 回调）：`im_private` / `im_group_at` 只重置该事件的安静计时（`time.AfterFunc`；同一事件再来新消息就 `Stop` 旧计时、按最后一条重新计），计时到点把 `auto` 任务入队，复用现有队列与 2 个 worker；`mail` / `oa_approval` 仍入账即入队。`Service.Close()` 停掉所有计时（gateway 退出时调用）。
- **自动任务判定**（worker 里 `BeginRun` 前重读事件与当前研判）：
  - 当前研判 `done` 且 `decision` 已定（`adopted` / `corrected` / `ignored`）→ 不自动跑（即使有新消息，等用户点「重新研判」）；
  - 当前研判为空 / `failed` / `done` 且 `open`，且当前为空、失败、或 `ev.MessageCount > cur.MessageCount` → `BeginRun`（记下 `message_count = ev.MessageCount`）替换当前研判（旧行 `current=false` 保留），完成后仍待我决定；
  - 当前 `done`、`open`、`ev.MessageCount == cur.MessageCount` → 不重跑；
  - 当前 `running` → 跳过；`FinishRun` 后若 `ev.MessageCount > run.MessageCount`，再排一次安静计时。
- **有新消息（`has_new`）**：不落字段——事件 `message_count` 大于当前研判行 `message_count` 即「有新消息」。`/api/triage/items/{id}` 的 `item` 带 `message_count`；`/api/events/items` 列表的 `triage_state` 旁，events 侧 `decorateTriage` 顺带算 `triage_has_new`（`Event` JSON 加 bool，默认 false）。
- **重新打开**：`BeginRun` 的已结案拦截改为「`done` 且 `decision ≠ 'open'` 且 `ev.MessageCount ≤ cur.MessageCount` 才拒（`markerDecided` → 409「事件已结案」）」；`ev.MessageCount > cur.MessageCount` 允许，新研判行 `decision='open'`、`message_count = ev.MessageCount`，旧结案记录在 `triage_case` 留档。`triage_case` 的 `event_id` 唯一索引在 0036 里换成普通索引（同一段可有多条结案记录，旧留档、新决定落新行）。重跑后 `Decide` 仍按「当前研判 `decision='open'`」判断，不看结案记录是否存在。
- **同类计数按段**：`CasesSameCategory(category, notAfter, excludeEventID)`——排除当前事件自身的旧结案，并按 `event_id` 去重（同一段多次结案只留最新一次）；再交给 `ComputeMetrics`。一段连发多条消息只算一次；`event_occurred_at` 取段最新消息时间。
- **页面**：见 [triage.page.md](triage.page.md) 的「有新消息」徽标与已结案段重新研判。
- **验收**：A19–A23 由 `internal/triage` 单测（安静计时、按段去重计数、has_new 判定）与真库集成测试（段内新消息自动重研判、已结案有新消息不自动但允许 rerun、旧结案留档）+ 页面核对覆盖。

### 选型结论

- **解释图**：沿用产品说明的流程图（同一张也写在 [triage.feature.md](triage.feature.md) 场景前）。
- **栈**：沿用现有 silphium：Go 1.27 gateway（新增 `internal/triage` 包）+ 内嵌 Web UI（React + React Query，扩展 `EventsPage`）+ SurrealDB（新迁移 `schema/0035_triage.surql`，只新增表）。模型调用复用 `internal/llm`（`llm.Completer`，OpenAI 兼容，非流式 JSON 输出）；依据检索复用 `memory.Recall`、`cmdb.Service.Search`（加 CI 读取）、`kb.Service.SearchDocs`；答复发送复用 `dws chat +messages-send --as user --yes`（0.13.6 实测写法）。为何：不新增运行时、存储、模型通道，一人能装能改。
- **分流**：语言 Go（沿用）；存储 SurrealDB（沿用 silphium 主库，不另起 SQLite）；模型用 gateway 配置的默认对话模型（不新增模型选择）。
- **运行形态**：既有 gateway 单进程；研判是 gateway 进程内的后台 worker 加有界队列，随 gateway 启停，不另起服务。
- **对照同域契约**：沿用现有 mono-repo（Go embed Web，同域 `/api`），不新增 Origin。

### 使用端与排版（对齐产品说明）

- 使用端：仅 PC 网页；扩展 `/ui/events`，不新增路由（见 [triage.page.md](triage.page.md)）。
- 宽屏（> 960px）：沿用左列事件列表 + 右列详情卡双栏；研判区在详情卡内、事件正文与元信息之后。≤ 960px：沿用上下单列。
- 排版形态：研判区是详情卡内分区——标题行（「研判」+ 研判状态徽标 + 右端「重新研判」文字按钮）；归类一行；依据列表；草稿 / 处理建议文本块；量化指标一行数字（`tabular-nums`）；验收清单 C1–C5；AI 判定徽标；决定按钮组；发送行。分区之间 1px 分隔线，间距用 8 的倍数。
- 控件形态：决定按钮组为三个文字按钮「采纳 / 纠正 / 忽略」；纠正时草稿文本块展开为 `textarea` +「保存纠正」「取消」；「发送答复」按钮与发送状态同行；筛选是工具条的「研判」下拉（全部 / 待我决定 / 已结案 / 未研判），与现有类型下拉同款。
- 多榜 / 长列表：无多榜（事件仍是单一时间线，用研判筛选缩小）；长列表沿用游标翻页（「加载更多」）。

### 同域路径（硬）

- 业务接口：`/api/triage/...`，扩展 `GET /api/events/items`。
- 管理接口：本期无。管理页：本期无。
- 业务页：`/ui/events`（既有）。
- 本地：页面与接口同源，相对路径 `/api`，沿用现有开发代理；不写死第二个 Origin。

### 页面与站内导航

| 页面 | 路由 | 站内入口 | 状态 | 页面三层 |
|------|------|----------|------|----------|
| 事件（扩展） | `/ui/events` | 左侧栏「事件」（既有） | 改 | [triage.page.md](triage.page.md) |

不新增侧栏项，不改导航顺序。

### 接口轮廓

- **公司 API 标准**：老项目沿用旧约定。gateway 现有 REST JSON 约定：成功直接返回对象（列表 `{"items":[...],...}` 风格），错误 `{"error":"..."}` + HTTP 状态码（400 / 404 / 409 / 500 / 503）；不引入公共 envelope，不建 message key 表（沿用既有纯中文错误文案）。路径 `/api/triage/...` 与既有 `/api/events`、`/api/cmdb`、`/api/access` 同构；`GET /api/events/items` 只新增 query 参数与响应字段。

| 方法 | 路径 | 做什么 | 对齐操作清单 | 分页参数 |
|------|------|--------|--------------|----------|
| GET | `/api/events/items?triage=deciding\|closed\|none` | 事件列表新增研判筛选；每项新增 `triage_state` | 按研判状态筛选；列表行研判状态标记 | 沿用 `before` / `limit` |
| GET | `/api/triage/items/{eventId}` | 一条事件的当前研判；没有则 `{"item":null}` | 打开事件详情看研判区 | 无 |
| POST | `/api/triage/items/{eventId}/rerun` | 重新研判 / 失败后重试（未结案）→ 202 返回 `{"item"}` | 重新研判；重试 | 无 |
| POST | `/api/triage/items/{eventId}/decision` | 采纳 / 纠正 / 忽略并结案 | 采纳、纠正、忽略 | 无 |
| POST | `/api/triage/items/{eventId}/send` | 发送答复（`not_sent` / `failed` 可调） | 发送答复、重试发送 | 无 |

响应形状（`id` 为 SurrealDB record id 字符串；时间 UTC RFC3339Nano，与 events 接口一致）：

- `GET /api/events/items` 的每项新增 `triage_state`：`none` 未研判 / `running` 研判中 / `deciding` 待我决定 / `closed` 已结案 / `failed` 研判失败（无可用研判）。`triage=none` 等于「未研判或研判失败」，与页面「未研判」筛选一致。
- `GET /api/triage/items/{eventId}` →

  ```json
  {"item":{"id":"triage:tr_x","event_id":"event_item:evt_x","state":"done","current":true,
    "category":"数据库连接地址","category_def":"问某个环境数据库的地址或端口",
    "evidence":[{"type":"cmdb","ref_id":"ci:db_prod","title":"prod mysql","value":"10.0.0.8:3306","version":"2027-01-01T03:00:00Z","note":"主库地址"}],
    "draft":"生产库地址是 10.0.0.8:3306。",
    "metrics":{"same_7d":3,"same_30d":3,"same_total":3,"consecutive_days":2,
      "last_case":{"closed_at":"2027-01-01T02:00:00Z","decision":"adopted","answer":"生产库地址是 10.0.0.8:3306。"},
      "source_compare":"unchanged"},
    "checks":[{"code":"C1","pass":true,"detail":""},{"code":"C4","pass":true,"detail":"未变"}],
    "verdict":"yes","ai_verdict":"yes","decision":"open","corrections":[],
    "send_state":"not_sent","send_error":"","error":"","message_count":3,
    "created_at":"…","finished_at":"…","decided_at":null,"sent_at":null}}
  ```

  - `evidence[].type` ∈ `memory` / `cmdb` / `kb`；`value` / `version` 由代码在生成时从库里取（不信模型给的值）；`version`：CMDB 用 CI 的 `updated_at`，记忆与知识库用内容哈希。
  - `checks[]` 固定五项 C1–C5，每项 `pass` + `detail`（不过时写原因）。
  - `metrics.source_compare` ∈ `unchanged` 未变 / `changed` 已变 / `first` 首次；`changed` 时带 `old_value`、`new_value`。
  - `verdict` 一律三值；验收未过时服务端存 `verdict:"unknown"`，`ai_verdict` 保留 AI 原判。
  - `send_state` ∈ `not_sent` / `sent` / `failed` / `not_applicable`；`mail` 与 `oa_approval` 为 `not_applicable`。
- `POST /api/triage/items/{eventId}/decision` body：`{"decision":"adopted|corrected|ignored","draft?":"…","category?":"…","category_def?":"…","verdict?":"yes|no|unknown"}`；`corrected` 可带改后的 `draft` / `category` / `verdict` 任意组合，`adopted` / `ignored` 忽略这些字段 → `{"item": Triage}`。
- `POST /api/triage/items/{eventId}/send`：无 body → `{"item": Triage}`（`send_state` 为 `sent` 或 `failed` + `send_error`）。以事件 `event_id` 作 dws 幂等键（`--idempotency-key`），重试不重发两条。
- `POST /api/triage/items/{eventId}/rerun`：无 body → 202 `{"item": Triage}`；事件已结案且没有新消息 → 409 `{"error":"事件已结案"}`；已结案但有新消息（`message_count` 大于当前研判）→ 允许，回到待我决定，旧结案记录留档。

- **请求/响应约定**：GET 参数走 query，POST body 为 JSON，字段名小写下划线（与 events 接口同风格）。

### 数据模型与约束

新迁移 `schema/0035_triage.surql`（只新增表，幂等，随 gateway 启动 `store.ApplySchema` 应用）：

#### `triage`（研判记录）

| 字段 | 类型 / 约束 |
|------|------|
| `event_id` | string（事件 record id），索引 |
| `event_kind` | string，冗余事件类型 |
| `current` | bool，默认 true；同一事件只有一条 current |
| `state` | string ∈ `running` / `done` / `failed`，默认 `running` |
| `message_count` | int，默认 0；这次研判看到的段内消息数（IM 段） |
| `error` | string，失败原因 |
| `category` / `category_def` | string |
| `evidence` | array（type / ref_id / title / value / version / note） |
| `draft` | string（答复草稿或处理建议） |
| `metrics` | object FLEXIBLE（same_7d / same_30d / same_total / consecutive_days / last_case / source_compare / old_value / new_value） |
| `verdict` / `ai_verdict` | string ∈ `yes` / `no` / `unknown`（`verdict` 展示判定，`ai_verdict` 原判） |
| `checks` | array（code ∈ C1–C5 / pass / detail） |
| `decision` | string ∈ `open` / `adopted` / `corrected` / `ignored`，默认 `open` |
| `corrections` | array（field / before / after） |
| `send_state` | string ∈ `not_sent` / `sent` / `failed` / `not_applicable`，默认 `not_sent` |
| `send_error` | string |
| `created_at` / `started_at` / `finished_at` / `decided_at` / `sent_at` | datetime（后四项可空） |

索引：`(event_id)`、`(event_id, current)`、`(state)`、`(decision)`。

#### `triage_case`（结案账本，只增不改）

| 字段 | 类型 / 约束 |
|------|------|
| `event_id` | string，普通索引（0036 起不再唯一：同一段重新打开后再结案会多一条，旧记录留档） |
| `triage_id` | string，做出决定的研判记录 |
| `category` / `category_def` | string（以人的纠正为准） |
| `decision` | string ∈ `adopted` / `corrected` |
| `answer` | string（最终答复或处理建议） |
| `verdict` / `ai_verdict` | string |
| `checks` | array |
| `evidence_snapshot` | array（同 `evidence`，加 `captured_at`） |
| `metrics_snapshot` | object FLEXIBLE |
| `event_occurred_at` | datetime（取事件 `occurred_at`，缺则 `received_at`） |
| `closed_at` | datetime，默认 `time::now()` |

索引：`(event_id)`（2027-01-01 起普通索引）、`(category)`、`(category, event_occurred_at)`。忽略（`ignored`）不写 `triage_case`，只留在 `triage.decision`（因此天然不计入同类）。

#### 约束与写入规则

- 一条事件只有一条 `current=true` 的研判；重新研判在一个事务里把旧的置 `current=false`，新建一条 `current=true`。
- 决定只允许：`state=done`、`decision=open` → `open → adopted | corrected | ignored`，同时写 `triage_case`（忽略除外）。一条研判记录的决定不可逆；同一段重新打开（新研判行）后可再次决定，结案记录多一条，旧记录留档。
- 已结案的事件不再自动研判，不能决定；没有新消息时不能重新研判（409「事件已结案」）；段内来了新消息（`message_count` 大于当前研判行）时可点「重新研判」回到待我决定。
- 发送只允许：`decision ∈ {adopted, corrected}`、来源为 `im_private` / `im_group_at`、`send_state ∈ {not_sent, failed}` → `sent | failed`。
- gateway 启动时，遗留 `state=running` 的记录标为 `failed`（error「gateway 重启中断，可重试」）。
- 不删任何记录（无删除接口）。

#### 指标查询（`internal/triage/metrics.go`，全部代码查询）

- **同类**：`triage_case` 里 `category` 相同、且 `event_occurred_at` 不晚于本条事件 `occurred_at` 的结案。
- `same_7d` / `same_30d` / `same_total`：按 `event_occurred_at` 落在含本条事件当日的近 7 / 30 个自然日（Asia/Shanghai）与全部，计结案件数。
- `consecutive_days`：把本条事件与同类结案的本地日期去重排序，从本条事件日期起往前数，连续每天都有（含当日，至少 1）的天数。
- `last_case`：同类结案里 `event_occurred_at` 最大的一条的 `closed_at` / `decision` / `answer` 摘要（截断 80 字）。
- `source_compare`：对每条 evidence 找 `last_case.evidence_snapshot` 里同一 `ref_id`：没有 `last_case` 或一条都比不上 → `first`；比上的引用 `value` 与 `version` 全都没变 → `unchanged`；任意一条变了 → `changed`（带第一处 `old_value` / `new_value`）。C4 通过条件 = `source_compare ≠ changed`。

#### 验收脚本（`internal/triage/checks.go`，五项固定、代码执行）

| 编号 | 检查 | 实现 |
|------|------|------|
| C1 结构合规 | AI 输出过 schema：`category` 非空、`verdict ∈ yes/no/unknown`、`evidence[].ref_id` 在检索候选内、`draft` 是字符串 | JSON 解码 + 字段校验 |
| C2 引用存在 | 每条 `ref_id` 在对应存储里存在，且代码取到的值与模型引用的值一致 | 现查 memory 条目 / CMDB CI / KB 文档；任一不存在即不过 |
| C3 事实一致 | 草稿里的具体值都能在所引用依据的 `value` / `title` 里找到 | 正则抽取草稿中的具体值（IPv4、`host:port`、域名、URL、版本号、路径），逐个做包含匹配；抽不到具体值算过；对不上即不过，`detail` 列出对不上的值 |
| C4 源值未变 | `metrics.source_compare ≠ changed` | 见上 |
| C5 判定有据 | 若 `verdict=yes`：`len(evidence) ≥ 1` 且 `draft` 去空白非空 | 计数与字符串检查 |

- 任一项不过：`checks` 记实际结果，展示判定 `verdict = unknown`（`ai_verdict` 留原判），`state` 仍为 `done`（研判完成，待人看）。

#### 研判生成（`internal/triage/service.go`、`worker.go`）

1. **入队**：给 `events.Service` 加入账回调（新增可选回调字段，向后兼容）——事件入账成功后交给 triage；`kind ∈ {im_private, im_group_at, mail, oa_approval}` 且未结案才入队；`im_group` 与已结案事件不入队。队列有界（chan 容量 64），固定 2 个 worker，同一事件重复入队去重。
2. **找依据**：事件标题 / 正文 → 并行三路检索：`memory.Recall`（5 条）、`cmdb.Service.Search`（5 条，取关键属性）、`kb.Service.SearchDocs`（5 条）。候选列表（type / ref_id / 标题 / 值 / 版本）随 prompt 给模型；模型只回 `ref_id` 与说明。
3. **调模型**：`llm.Completer.Complete`，system prompt 要求只输出 JSON（`category` / `category_def` / `evidence:[{type, ref_id, note}]` / `draft` / `verdict`），温度 0，超时 60 秒；不要求模型复述数值。
4. **回填与验收**：按 `ref_id` 从库里取当前值、版本、标题回填 `evidence` → 跑 C1–C5 → 算 metrics → 定 `verdict`（未过 → `unknown`）→ 写 `triage` `state=done`。
5. **判定口径**（prompt 里写死）：有依据、草稿（或处理建议）切题答到了问题 → `yes`，且必须带至少一条依据；没依据或答非所问、不是要回答 / 处理的事 → `no`；拿不准 → `unknown`；验收未过一律展示为 `unknown`。三种判定都写到研判卡上，都进入「待我决定」，由人决定。
6. **失败**：模型报错 / 超时 / 输出不合 JSON → `state=failed`，`error` 记原因，可重试。
7. **启动**：把遗留 `running` 标 `failed`。

#### 发送（`internal/triage/send.go`）

- 私聊：`dws chat +messages-send --as user --open-dingtalk-id <event.sender_id> --text <answer> --yes --idempotency-key <event_id>`。
- 群 @我：`dws chat +messages-send --as user --group <event.conversation_id> --text <answer> --yes --idempotency-key <event_id>`。
- 只发 `answer`（结案后的最终文本：采纳 = 草稿，纠正 = 改后）；超时 30 秒；失败记 `send_error`。
- **只发回来源会话**：`im_private` 只发给这条事件记录的 `sender_id`（原私聊的发送人）；`im_group_at` 只发到这条事件记录的 `conversation_id`（原群）；发送目标只取自事件本身，不能由页面或请求指定，不会发到别的会话。
- 只有 `im_private` / `im_group_at` 可发；`mail` / `oa_approval` 的 `send_state=not_applicable`，服务端对它们的 send 请求返回 400「该来源本期不发送」。

### 身份与协作（无账号时也要写）

- 无账号：单用户本机 gateway，沿用既有本地访问边界；接口不鉴权（与既有 `/api/events` 一致）。
- 能做决定、发送的只有本人（本机浏览器或 curl）。无协作方、无共享。

### 时间与「按日」

- 一律存 UTC datetime；页面按本机时区显示。
- 「按日」口径：Asia/Shanghai 自然日；近 7 / 30 天 = 含本条事件当日的近 7 / 30 个自然日。
- 缺 `occurred_at` 的事件用 `received_at`。

### 失败态与边界

| 情况 | 用户可见 | 服务端 |
|------|----------|--------|
| `decision` 非法 / 纠正字段非法 | 吐司显示原因 | 400 `{"error":"…"}` |
| 事件不存在 | 吐司「事件不存在」 | 404 |
| 事件没有当前研判 | 研判区空态「尚未研判」 | `GET` → `{"item":null}`；`decision` → 409「还没有可决定的研判」 |
| 研判 `running` 时决定 | 按钮不可用（显示研判中） | 409「研判尚未完成」 |
| 已结案再决定 / 重新研判 | 按钮不出现；接口兜底吐司「事件已结案」 | 409 |
| 模型失败 / 超时 / 输出不合规 | 研判区「研判失败：原因」+「重试」 | `state=failed`，`error`；事件照常入账 |
| 发送失败（dws 报错 / 未安装 / 未登录） | 发送状态「失败：原因」+「重试」；未安装或未登录时提示去「设置 → 集成」 | `send_state=failed`，`send_error` |
| 对不可发来源调 send | 页面不出现按钮 | 400「该来源本期不发送」 |
| 研判服务未启用（`[triage].enabled=false`） | 研判区显示「研判未启用」 | 503 `{"error":"研判服务未启用"}` |
| gateway 重启时 `running` | 「研判失败：gateway 重启中断，可重试」 | 启动时 running → failed |
| 不点发送 | 不发任何消息 | 只有 `POST …/send` 一条代码路径调用 dws 发消息 |

### 运行与部署路径

- 本地起：沿用 `make build` + `silphium gateway start`（既有 db / gateway 服务管理命令）；新表随 gateway 启动 `store.ApplySchema` 自动建（0035 迁移）；探活沿用现有 gateway 健康检查。
- 本期远程选型：无，仅本机自用（与 silphium 既有部署一致，不开远程端口）。
- 配置：`~/.silphium/config.toml` 可选 `[triage]` 节（`enabled`，默认 true；`model`，空则用 gateway 默认对话模型）；`[events]` 沿用；`dws` 沿用集成页已装的二进制。
- CI / 放行不在本期。

### 部署配置说明

- 跨方配置：无（不接第三方 OA / 加签）。
- 本项目内配置变更：新增可选 `[triage]`（`enabled`、`model`）；其余沿用 `[gateway]` 模型、`[events]`、`dws`。
- 需要提供的凭据：无新增（模型 key 已在 `[gateway]`）。

### 验收对齐与优先级

| # | todo（完整交互闭环） | 优先级 | 验收点（对应 A1–A18） |
|---|----------------------|--------|------------------------|
| 1 | 表迁移 0035 + `internal/triage` 骨架 + 入账回调 + worker + gateway 路由 | 必须 | A1–A4、A14、A18：范围内自动研判、范围外不研判、失败可重试 |
| 2 | 研判生成：依据检索、结构化输出回填、指标、验收 C1–C5、判定 | 必须 | A1、A5、A6、A7、A8：记录字段与结果正确，数字来自查询 |
| 3 | 事件页研判区展示 + 列表 `triage_state` 与「研判」筛选 | 必须 | 打开事件见研判区与空态；筛选待我决定 / 已结案 / 未研判 |
| 4 | 决定与结案：采纳 / 纠正 / 忽略写 `triage_case`，改前改后，结案定稿 | 必须 | A9、A10、A11、A15、A17 |
| 5 | 发送答复（私聊 / 群 @我）+ 失败重试 + 幂等键 | 必须 | A12、A13、A16；mail / OA 无按钮 |
| 6 | 跨天同类指标与源值对比（含造数用例） | 必须 | A7、A8：计数、连续天数、`changed` 让 C4 不过 |
| 7 | 真事件实测（私聊、群 @我、邮件、OA 审批各一条） | 必须 | 真实链路走通研判 → 决定 → 发送（或 `not_applicable`） |

### 设计对说明交叉验证

- 操作清单逐项：打开看研判区（#3）、自动研判（#1）、采纳 / 纠正 / 忽略（#4）、重新研判（#4/#1）、发送答复 / 重试发送（#5）、按状态筛选（#3）——都有接口与页面位；无遗漏。
- 使用端一致：仅 PC，扩展 `/ui/events`，不新增路由。
- 文案口径：沿用中文错误文案，不套 envelope、无 message key 表（老项目旧约定）。
- 做成哪一件事：覆盖（研判卡 → 采纳 → 发送 → 结案）。
- 怎样算失败逐条对应：编造依据 → C2 / C3；数字靠猜 → 指标由 `metrics.go` 查询、证据值由代码回填；越权发送 → 只有 `POST …/send` 一条路径，且要求已采纳 / 纠正；验收不过仍判「是」 → 展示判定强制 `unknown`；丢账 → `triage_case` 只增不改、决策受限。
- 设计层澄清（补设计，不改说明）：① 依据的 `value` / `version` 由代码从库里取，模型只选 `ref_id` 与说明；② 发送用事件 ID 做 dws 幂等键，重试不会发两条；③ 验收未过时服务端存 `verdict=unknown`，`ai_verdict` 留原判。

### 技术不做

- 不做规则、规则候选、自动执行（下期 `rules`）。
- 不做 OA 代批、邮件代发。
- 不做 SSE / WebSocket（沿用 React Query 轮询 + 操作后失效重取，事件页现有 10 秒轮询）。
- 不做研判历史版本浏览界面（旧记录保留在库不展示）。
- 不做模型选择界面；不新增向量库或检索设施（复用 memory / CMDB / KB 既有检索）。
- 不做人工编辑依据、人工添加依据。
- 不做多用户 / 权限。
