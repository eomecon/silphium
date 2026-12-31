# CMDB 方向：调研补充

记录日期 2027-01-01。上游：对话中"下一步优先做 CMDB"的判断，以及 [01-product-design.md](01-product-design.md)、[02-technical-design.md](02-technical-design.md)。

> 调研口径：本次会话的联网检索没有返回结果，以下对外部产品的描述来自既有知识，属于**定性概括**，不含版本号、价格、发布日期等易变事实。对外引用前请对照各产品官方文档核对。文末列出参考入口名称。

## 一、这份补充要回答什么

前一轮只给了结论（CMDB 优先）。补这份调研是为了回答三个问题：

1. 外部世界把 CMDB 做成什么样，有哪些流派；
2. 为什么多数 CMDB 最终变成"死表"；
3. 因此 silphium 的 CMDB 必须守哪些约束，才能不重蹈覆辙。

## 二、外部版图：六种做法

| 流派 | 代表 | 核心抽象 | 数据从哪来 | 对 silphium |
|---|---|---|---|---|
| 网络与数据中心资产 | NetBox、Nautobot | 机柜 / 设备 / 接口 / IP / 前缀 / VLAN | 人工 + API + 导入 | 借：key + labels 的扁平模型、API 优先；不借：机架/IP 的深模型 |
| 图模型 + 版本化 | Infrahub（OpsMill） | schema 驱动的节点与边，Git 式分支 / 评审 / 回滚，generator 与 artifact | 声明式数据 + 生成 | 借：关系是一等公民、变更可审计；不借：完整分支工作流（对 0.8 太重） |
| 服务目录 / 开发者门户 | Backstage Software Catalog 及其派生 | Component / API / System / Domain / Resource / Group / User，`ownedBy` / `dependsOn` / `partOf` / `providesApi` | `catalog-info.yaml` 随代码仓 + 处理器发现 | 借：owner 头等字段、声明与发现并存、实体种类刻意少 |
| 传统 ITSM CMDB | ServiceNow CMDB（CSDM）、iTop、CMDBuild | 业务服务 → 应用服务 → 技术/基础设施 CI 的分层 | 流程驱动的人工录入 + 集成 | 借：服务到基础设施的分层方向；不借：流程重量、全量录入 |
| 云原生轻量派 | Port、OpsLevel、Cortex 等 | YAML/API 描述服务、所有权、成熟度 | 随仓库声明 + 集成拉取 | 借：少字段、消费方驱动、只回答"谁负责、依赖谁" |
| 可观测性实体模型 | OpenTelemetry Resource Semantic Conventions（`service.name`、`service.namespace`、`deployment.environment`、`host.name`、`k8s.*` 等）；Entity Data Model 方向的提案 | 资源属性 + 实体标识 | SDK / 采集器自动打标 | 借：属性键命名向 OTel 语义靠，后续接 trace/metrics 不用二次映射 |

几点补充：

- **NetBox / Nautobot**：NetBox 的 API 优先和"模型简单、扩展靠插件/自定义字段"是它能流行起来的原因。Nautobot 在分支上加了 GraphQL、Apps，以及 SSoT（Single Source of Truth）工作流：要么把外部系统的数据同步进来，要么把 CMDB 里的意图渲染成下游配置。关键启示是**同步必须记录来源**，否则人和机器写的值会互相覆盖。
- **Infrahub**：把基础设施数据当代码管理——schema 定义、分支、评审、合入、生成产物。它证明"关系图 + 变更审计"是 CMDB 最有价值的部分；但它的分支评审流程是给平台工程团队用的，silphium 现阶段只需要事件流级别的审计。
- **Backstage**：实体类型只有少数几种（组件、API、系统、域、资源、组、用户），关系是固定谓词。所有者信息写进代码仓里的 YAML，再由处理器合并发现结果。启示是**实体种类少反而好用**。
- **ServiceNow CSDM / iTop / CMDBuild**：以业务服务为中心做多层 CI 建模，配合变更、事件、问题流程。它们能跑是因为有专职团队和流程强制；否则手工录入的数据几个月就过期。这是 CMDB 失败叙事里最常见的来源。
- **OpenTelemetry**：`service.name` + `service.namespace` + `deployment.environment` 实际上已经是"服务身份"的事实标准三元组，主机和 Kubernetes 也有对应的 `host.*` / `k8s.*` 属性约定。silphium 的 CMDB 属性命名没有理由另起一套。

## 三、共同的成功与失败因素

**失败三因**（几乎每个失败案例都命中至少两条）：

1. **手工录入**：数据靠人填，填的人不是用的人。
2. **没有消费方**：表建好了，日常工作没有任何流程读取它，于是没人维护。
3. **过期**：环境一变数据就错，错了没人发现，最后没人再信。

对照 silphium 现状：

- 已有的 `access_target` 就是一张半手工台账（`schema/0027_access.surql`，`internal/access/types.go:97`），由 `silphium access target add` 逐条录入；
- `access_list_targets` 无参数全量列举（`internal/access/store.go:388-390`，`LIMIT 500`），是唯一消费方；
- 文档、运维 profile 的资源侧信息与它互不相通。

**成功四做法**：

1. **先定消费方**，再定字段——字段不存在"以后可能有用"的。
2. **权威源按属性划分**：人工（manual）/ 发现（discovered）/ 导入（imported）三类来源各自有标记，冲突时人工优先，不静默覆盖。
3. **关系优先于属性**：根因、影响面、文档归属都靠边（`runs_on`、`depends_on`、`connects_to`）而不是靠字段堆。
4. **变更留事件流**：CI 与关系的每次增删改都是可追溯事件，这是后续做时间线排查的原料。

## 四、AI Agent 视角（silphium 特有）

一般的 CMDB 给人看报表；silphium 的 CMDB 主要给 **AI 会话**和 **排查流程**用。这改变了需求的重心：

- AI 不需要资产报表，需要**在一两次工具调用内**从"服务名 + 环境"拿到：这个服务是哪个 CI → 它关联哪些 access target → 它的邻居 → 挂在上面的文档 → 最近的变化。上下文预算有限，返回必须是摘要而不是全表。
- ops MCP 已经确立了先例：只给 AI 只读的摘要信封工具（`ops_start_run`、`ops_read_evidence` 等 9 个），写操作留给人或门禁。CMDB 的 MCP 同样只读——AI 可以查、可以在回答里建议改，但不直接写台账。
- 根因排查的原始材料是三样东西的拼接：**拓扑**（`cmdb_rel`）+ **变化**（`cmdb_event`、未来的变更记录）+ **观测**（`access_session` 按 `target_key` 索引、`ops_run`/`ops_evidence`）。CMDB 提供前两样和"观测挂到哪个 CI 上"的映射。

## 五、对 silphium 的设计约束

| 编号 | 约束 | 来源 |
|---|---|---|
| C1 | **不为报表建字段**：每个字段至少服务一个消费方（找目标 / 挂文档 / 排查时间线） | 失败三因之"没有消费方" |
| C2 | **凭据不进入 CMDB**：端点、账号、密钥、授权仍在 access；CMDB 只记"这个 target 通向哪个 CI" | 现有分层 + 安全边界 |
| C3 | **关系优先、属性克制**：`attrs` 只放短标量；结构与拓扑进关系表 | 成功做法 3 |
| C4 | **来源可追溯**：manual / discovered / imported + confidence；人工值不被发现覆盖 | 成功做法 2 |
| C5 | **消费方先行**：0.8 必须同时交付 `cmdb_search` / `cmdb_context` / `access` 目标过滤，否则不发版 | 失败三因之"没有消费方" |
| C6 | **服务身份向 OTel 三元组靠拢**：`project`≈`service.namespace`、`env`≈`deployment.environment`、`name`≈`service.name`，属性键优先借用 `host.*` / `k8s.*` 词汇 | 外部标准 |

## 六、结论

外部经验收敛到一条：**小而有人用、来源可追溯、以关系为中心的台账**能活；大而全、手工维护的死了。所以 silphium 做 CMDB-lite：

- 7 种实体类型、5 种关系、3 种绑定对象，先只交付这一层；
- 不做 IPAM、机架、机房、许可、成本，不做自动变更；
- 0.9 才做只读发现，且发现必须走 access 的只读会话（让每一次采集也留在审计里）；
- 0.10 做根因排查，作为 CMDB 的第二个消费方。

## 七、遗留调研项（0.9 前要补）

1. **采集面白名单**：Linux 主机（`uname`、`/etc/os-release`、`nproc`、`free`、`ss -lntp`、`systemctl list-units` 等只读命令的精确 argv）、PostgreSQL / MySQL 目录视图的最小集合、Kubernetes 需要列举的资源类型（namespace / deployment / statefulset / service / ingress / endpoint）。
2. **CI 搜索是否需要全文索引**：先看 `CONTAINS` 在几百到几千 CI 规模下的表现，再决定是否像 `doc` 那样建 FULLTEXT。
3. **服务粒度共识**：一个 Deployment 算一个 `workload` 还是一个 `service`，多环境是否共享同一个 `service` CI（当前设计按 `project + env` 分开登记，同名服务在不同环境是两个 CI）。
4. **团队/人员是否成为 CI 类型**：当前 `owner` 是字符串，不建议在 0.8 引入人/组实体。

## 参考入口（按名称检索官方文档）

- NetBox / Nautobot：DCIM、IPAM、GraphQL、SSoT（Single Source of Truth）同步
- Infrahub（OpsMill）：schema、branch、generator、artifact
- Backstage：Software Catalog、entity kinds、catalog-info.yaml、well-known relations
- ServiceNow：CSDM（Common Service Data Model）；iTop；CMDBuild
- Port / OpsLevel / Cortex：software catalog、scorecards、ownership
- OpenTelemetry：Resource Semantic Conventions（service、host、k8s 命名空间）
