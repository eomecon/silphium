# CMDB（配置项台账）：产品设计（PRD）

记录日期 2027-01-01。上游：[00-research.md](00-research.md)（调研补充与设计约束 C1–C6）。下游：[02-technical-design.md](02-technical-design.md)（数据模型、接口与实现细节）。

状态：**产品设计稿 v1**。范围：M1（对应 0.8.0）为可验收的全部需求；M2（0.9.0，只读发现）与 M3（0.10.0，根因排查）只定范围，不在本期验收。

---

## 一、背景与问题

0.7.0 之后，silphium 已经有访问代理（`access_*`，凭据不落地、操作留痕）、运维编排（`ops_*`，剧本与证据）、知识库（`kb_*`，文档与记忆）。它们各自都可靠，但三者之间没有一张共同的"资源地图"：

1. **找目标靠猜**。`access_target` 是一张孤立的台账（`schema/0027_access.surql`，字段见 `internal/access/types.go:97`），只有 `key / kind / name / project / env / address / labels` 等自由字段；`access_list_targets` 没有参数，只能全量列举（`internal/access/store.go:388-390`，`ORDER BY key ASC LIMIT 500`）。AI 想"去查 payment 服务 prod 的库"，只能先拿到全量列表再按 key 猜。
2. **三种 project/env 各说各话**。`access_target.project/env` 是字符串，`ops_profile.project/env` 是字符串（`internal/ops/types.go:122`），`doc.project` 是 `record<project>`（`schema/0024_kb_docs.surql:21`）。没有任何东西把它们指到同一个"资源"上。
3. **观测止于单台主机**。`access_session` 有 `target_key` 索引和 `trace_session/turn/run/step`，`ops_run` / `ops_evidence` 有证据，但没法回答"哪个服务、哪个环境、影响谁、最近谁改过"——因为没有"服务 → 主机 / 数据库 / K8s"的关系。

结论：先建一张**小而有人用**的配置项台账（CMDB）：配置项（CI）、关系（Rel）、对外绑定（Link）和变更事件（Event）。它是访问、文档、运维编排与后续根因排查的共同锚点。

## 二、目标与非目标

### 目标（M1）

- **G1 找得到**：从"服务名 + 环境 + 标签 / 负责人"出发，一次搜索命中 CI，再拿到它绑定的 access target key，取代全量列举。
- **G2 挂得上**：文档（runbook、复盘）可以绑定到 CI；access target 可以声明自己通向哪个 CI。
- **G3 看得见关系**：CI 之间的"运行在 / 连接 / 依赖 / 属于 / 暴露"关系可登记、可按跳数查看，为影响面与后续排查提供拓扑。
- **G4 留得下痕迹**：CI、关系、绑定的每次变更都写事件，带操作者与版本号。
- **G5 不添乱**：账号、授权、策略、会话仍全部留在 access；密钥值只封存在 CMDB 的独立小表 `cmdb_secret`，运行时只能由绑定到该 CI 的 access target 解析，或由运维在 gateway 配置里显式写下的 `bailian_usage_secret_ref`（网关默认）或某个厂商的 `usage_secret_ref`（该厂商专用，优先于网关默认）交给百炼用量查询（`ResolveSecretForFeature`，授权来自配置本身，不另开授权面）；CMDB 不是第二套权限系统（R13）。

### 非目标（明确不做）

- 不做 IPAM、机架、机房、许可、成本等资产 / 财务建模。
- 不做自动变更、自动修复；CMDB 本身不执行任何对目标的操作。
- CI、`attrs`、关系、事件、MCP 与导出不存凭据、`secret_ref`、账号名、授权策略；不做第二套授权模型。密钥值只封存进独立的 `cmdb_secret` 表（R13、F14），不进 CI 字段。
- 不替代 `ops_playbook`（剧本仍在 ops）；不替代 `kb_doc`（文档正文仍在 kb）。
- 不引入图数据库；SurrealDB 的记录与关系表足够。
- M1 不做自动发现（M2）、不做根因排查流程（M3）、不做 Web 管理页（P1，可随 0.8.x 补）。

## 三、用户与场景

| 编号 | 用户 | 场景 | 期望 |
|---|---|---|---|
| S1 | AI 助手 / 运维人 | "payment 服务 prod 用哪些主机和库？" | `cmdb_search` → `cmdb_context` 一两次调用拿到 CI、邻居与可访问 target key，不再全量列 target |
| S2 | 授权者 / 审计者 | 看某个 target 的授权时想知道它是什么 | target 列表按 CI、项目、环境过滤；CI 详情里能看到指向它的 target（不含凭据） |
| S3 | 文档作者 | 写了一份 payment 的 runbook | 把文档绑定到 `service:payment-api`，之后按 CI 能列出来 |
| S4 | 值班 / 排查者（M3） | 收到告警，想知道排查起点 | 从异常 CI 出发看邻居、最近变更事件、关联文档、相关访问会话 |
| S5 | 首次接入者 | 已有一批 access target，不想从零手填 | `cmdb seed` 从现有 target 回填种子 CI 与绑定，重复执行无副作用 |

## 四、概念模型（名词表）

### 4.1 配置项 CI（Configuration Item）

"一个被管理的资源"。

| 字段 | 含义 | 规则 |
|---|---|---|
| `key` | 稳定标识，跨类型全局唯一 | 见 R1；创建后不可改 |
| `type` | 实体类型 | 八选一白名单，见下 |
| `name` | 展示名 | 默认等于 key，可改 |
| `project` | 项目 / 业务域 | 自由字符串，可空 |
| `env` | 环境（prod / staging / …） | 自由字符串，可空 |
| `owner` | 负责人或团队标识 | 自由字符串，可空 |
| `status` | `active` / `retired` | 默认 active；只能软退役（R6） |
| `labels` | 选择用标签 | `map<string,string>`，键值均可检索 |
| `attrs` | 类型相关的短属性 | 只放短标量（如 `os`、`kernel`、`cpu_cores`、`engine`、`version`、`region`）；不放数组、大对象、凭据 |
| `source` | 来源 | `manual` / `discovered` / `imported`（R5） |
| `rev` | 版本号 | 从 1 起，每次成功更新 +1（R4） |
| `created_at/by`、`updated_at/by` | 审计 | 自动记录 |

**类型白名单（8 种，不可扩展；0.17.0 增加 `credential`）**：`service`（服务）、`host`（主机）、`database`（数据库实例 / 库）、`kube_cluster`（Kubernetes 集群或 context）、`kube_namespace`（命名空间）、`workload`（K8s 中的部署/工作负载单元）、`domain`（对外域名）、`credential`（共享凭据持有者：用户名 / 适用地址模式写在 attrs，密码仍封在它的 `cmdb_secret` 里、以 `cmdb://` 引用；供数据库工具等通过引用共用一套账号，attrs 本身不放密码）。需要更细的分类用 `labels`。

### 4.2 关系 Rel

两个 CI 之间的一条有向边：`from --rel--> to`。

| 谓词 | 方向 | 含义 |
|---|---|---|
| `runs_on` | service / workload → host / kube_namespace / kube_cluster | 运行在……上 |
| `connects_to` | service / workload → database / service | 数据面连接（读写库、调用下游的数据通道） |
| `depends_on` | service → service | 调用依赖 |
| `member_of` | workload → service；kube_namespace → kube_cluster | 组成部分 |
| `exposes` | service → domain | 对外暴露的域名 |

字段：`from_key`、`rel`、`to_key`、`confidence`（0–1，人工默认 1.0）、`source`（manual / discovered / imported）、`attrs`、创建 / 更新审计。同一有序三元组唯一（R7）。

### 4.3 绑定 Link

CI 与外部系统对象之间的关联。Link 归 CMDB 所有，被绑定的系统不需要感知 CMDB。

| 字段 | 含义 |
|---|---|
| `ci_key` | 被绑定的 CI |
| `ref_kind` | M1：`access_target`、`doc`；预留：`ops_profile`、`ops_playbook` |
| `ref_key` | access target key / doc 记录 id（`doc:xxxx`）/ ops profile key |
| `role` | 可选角色，如 `runbook`、`postmortem`、`access` |
| `source` | `manual` / `imported` |
| 审计 | `created_at/by` |

基数（R8）：`access_target`（以及预留的 `ops_profile`）至多绑定一个 CI——一个 target 只通向一个资源；`doc` 可以绑定多个 CI——一份 runbook 可以覆盖多个服务。

### 4.4 事件 Event（`cmdb_event`）

追加式审计流，只写不改不删。M1 的事件类型：`ci_created`、`ci_updated`、`ci_retired`、`ci_restored`、`rel_added`、`rel_removed`、`link_added`、`link_removed`。每条事件带 `ci_key`（受影响的 CI）、`kind`、`actor`、`at`、`detail`（如 `{"fields":["owner"],"rev":3}` 或 `{"rel":"runs_on","other":"host:web-01"}`）。关系 / 绑定的变更对两端各写一条事件，便于按 CI 拉时间线。

### 4.5 上下文包 Context Pack

给 AI 或排查者的一次性只读摘要：一个 CI + 一跳邻居 + 绑定的 access target 摘要（key / kind / address / port / engine / database / enabled）+ 绑定的文档（doc id / 标题 / role）+ 最近若干条事件。**明确不含**：凭据、`secret_ref`、账号、授权规则。

### 4.6 密钥 Secret（`cmdb_secret`）

挂在 CI 下的封存密钥，独立成表，不属于 CI 的字段：`ci_key`、`name`、`kind`（`password` / `token` / `ssh_key` / `kubeconfig`）、`sealed`（AES-256-GCM 密文）、`fingerprint`（16 位十六进制指纹，用于核对是否轮换）、`rev` 与时间戳。`(ci_key, name)` 唯一。对外只暴露元数据；明文只在 access 为绑定到该 CI 的 target 解析 `secret_ref` 时短暂出现于内存。

## 五、行为规则

| 编号 | 规则 |
|---|---|
| R1 | **key**：`^[a-z0-9][a-z0-9:._-]{1,63}$`，全局唯一，创建后不可改。推荐写法 `<type>:<slug>`（如 `service:payment-api`、`host:web-01`），**推荐但不强制**。重复创建返回冲突。 |
| R2 | **type** 只能取八种白名单之一（0.17.0 起含 `credential`）；非法值在 schema 与校验两层拒绝。 |
| R3 | **project / env / owner** 是自由字符串，不建外键、不做强校验（避免登记被阻断）；搜索按值精确匹配；M1 不提供候选值提示（等出现真实需求再补）。 |
| R4 | **乐观锁**：更新 CI 必须携带当前 `rev`；`rev` 不匹配返回冲突（409），不静默覆盖；成功则 `rev + 1`。创建时不允许指定 `rev`。 |
| R5 | **来源与覆盖**：`manual` 人工值最高，发现（`discovered`，M2）不得覆盖人工值；`imported` 种子只补缺，重跑不修改已存在的 CI 与绑定。 |
| R6 | **软退役**：CI 不物理删除。`retire` 置 `status=retired`；默认搜索不含 retired（显式传 `status=retired` 或 `all` 才返回）；`show` / `neighbors` / `events` 仍可查；retired CI 禁止新增 link 与 rel（报错），已有关系保留只读；`restore` 恢复 active。 |
| R7 | **关系**：谓词只能取五种白名单；`(from_key, rel, to_key)` 唯一，重复添加返回冲突；禁止自环；新增时两端 CI 必须存在且为 active。 |
| R8 | **绑定**：M1 只接受 `access_target` 与 `doc`；`access_target` 一个 target 只能绑定一个 CI（换绑需先解绑）；`doc` 可绑多个 CI；同一 `(ci_key, ref_kind, ref_key)` 不重复；不得绑定到 retired CI。`doc` 的 ref 不校验文档是否存在（kb 有软删除），`show` 时查不到则标注 `missing: true`；`access_target` 的 ref 在绑定 / `seed` 时校验存在。 |
| R9 | **写路径**：所有写操作走 Gateway `/api/cmdb/*`；事件记录 actor，取自 `X-Silphium-Actor`（缺省 `unattributed`，与 access 一致）。MCP 不暴露任何写工具。 |
| R10 | **只读 MCP**：`silphium mcp cmdb` 仅提供查询工具（`cmdb_search`、`cmdb_get`、`cmdb_neighbors`、`cmdb_context`）。 |
| R11 | **敏感信息**：CMDB 任何 API、MCP 返回、事件 `detail` 中不得出现凭据、`secret_ref`、账号、授权规则、会话内容。address/port 属于 access 目标列表本就可见的信息，可以出现。 |
| R12 | **返回上限**：搜索默认 20、最大 100；邻居 `depth` 取 1 或 2，节点上限 200、边上限 500，超出以 `truncated: true` 标注；context 包默认取 1 跳，事件最近 10 条。 |
| R13 | **密钥封存**：`name` 为 `^[a-z][a-z0-9_]{0,47}$`；值不超过 64 KiB；只能经 `silphium cmdb secret set`（交互式 TTY 里明文显示输入两次、两次须一致以便核对，或 `--from-stdin` 从管道读）写入，没有 `--value` 参数、没有模型可达的写入工具。密文用 access 主密钥经 HKDF 派生的子钥加密，AAD 绑定 `(ci_key, name)`（密文行被搬移即无法解开）。任何 API / MCP / 事件 / 导出只出现 `name / kind / fingerprint / rev`，绝不返回 `sealed` 或明文。`secret_ref` 写作 `cmdb://<ci-key>/<name>`；只在两种执行路径解密：(a) access 为绑定到该 CI 的 target（`cmdb_link` 的 `access_target`）解析账号或跳板机密钥时；(b) gateway 查询百炼用量时按运维显式写入 `gateway.bailian_usage_secret_ref` 的 `cmdb://` 引用经 `ResolveSecretForFeature` 解析（不要求 target 绑定，授权即配置引用本身）。每次成功解析记一条 `secret_used` 事件（仅元数据与 target，feature 路径记 `gateway:<feature>`）；未绑定、无主密钥或条目不存在一律返回 `secret_unavailable`。本期不提供明文回显（`reveal`）、Web 表单与 ops profile 引用。 |

## 六、功能需求（M1）

优先级：**P0** = 0.8.0 验收必须；**P1** = 可随 0.8.x 补，不阻塞发布。

| 编号 | 需求 | 优先级 | 说明与验收要点 |
|---|---|---|---|
| F1 | CI 登记与管理 | P0 | CLI `silphium cmdb ci add / list / show / set / retire / restore` + API。`set` 必须带 `--rev`；`add` 支持 `--type --name --project --env --owner --label k=v --attr k=v`。 |
| F2 | 关系管理 | P0 | `silphium cmdb rel add <from> <rel> <to> [--confidence]`、`rel list [--ci <key>]`、`rel rm <from> <rel> <to>`。 |
| F3 | 绑定管理 | P0 | `silphium cmdb link add <ci> <access_target\|doc> <ref> [--role]`、`link list [--ci]`、`link rm`；`silphium access target add … --ci <key>` 一体化写入（先校验 CI 存在，再建 target，再建 link）。 |
| F4 | 搜索 | P0 | `GET /api/cmdb/cis?q=&type=&project=&env=&owner=&label=k:v&status=&limit=` 与 MCP `cmdb_search`。`q` 对 key / name / owner / project 做不区分大小写的子串匹配；精确命中 key 的排最前；`label=k:v` 要求标签存在且相等；默认 `status=active`，`status=all` 返回全部。返回摘要（不含 attrs）。 |
| F5 | 邻居 / 影响面 | P0 | `GET /api/cmdb/cis/{key}/neighbors?depth=1\|2&rel=` 与 MCP `cmdb_neighbors`。返回 `nodes`（CI 摘要）与 `edges`（from / rel / to / confidence / source），按 R12 截断。 |
| F6 | 上下文包 | P0 | `GET /api/cmdb/cis/{key}/context`、CLI `silphium cmdb context <key>`、MCP `cmdb_context`。内容见 4.5；target 摘要带 `enabled`，便于 AI 判断能否直接 `access_exec`。 |
| F7 | access 目标过滤 | P0 | `GET /api/access/targets` 新增可选查询参数 `ci`、`project`、`env`、`kind`、`q`（响应结构不变，向后兼容）；`silphium access target list` 与 MCP `access_list_targets` 同步支持同名参数。传 `ci` 时只返回绑定到该 CI 的 target；未知 CI 返回空列表。 |
| F8 | 种子回填 | P0 | `silphium cmdb seed [--apply]`（默认 dry-run，列出将创建的 CI、link 与被跳过的项）。从 `access_target` 映射：`ssh → host`（key `host:<target key>`）、`db → database`（`db:<target key>`）、`k8s → kube_cluster`（`k8s:<target key>`）；`project / env / name` 继承，`attrs.engine / attrs.database / attrs.address / attrs.port` 视 kind 带入，`source=imported`。重复执行零新增、零修改。 |
| F9 | 文档绑定 | P0 | 通过 F3 的 `link add <ci> doc <doc_id> --role runbook\|doc\|postmortem` 完成；`context` 与 `link list` 返回文档标题（查 kb 的 `doc` 表；查不到标 `missing`）。 |
| F10 | MCP 服务 | P0 | `silphium mcp cmdb` 提供 4 个只读工具；`access mcp` 的说明文案补充"先用 `cmdb_search` / `cmdb_context` 定位 target"。 |
| F11 | 事件查询 | P0 | `GET /api/cmdb/cis/{key}/events?limit=` 与 CLI `silphium cmdb events <key>`；所有写操作（F1–F3、F8 的 `--apply`）产生事件。 |
| F12 | Web 管理页 | P1 | `/ui/cmdb`：列表 + 搜索 + 详情（邻居、绑定、事件）。只读即可，写仍走 CLI。 |
| F13 | 导出 | P1 | `silphium cmdb export [--format json]`：导出全部 CI / Rel / Link，便于备份与迁移评估。 |
| F14 | 密钥封存与引用（0.10.0 已实现） | P1 | `silphium cmdb secret set <ci-key> <name> [--kind password\|token\|ssh_key\|kubeconfig] [--from-stdin]`、`secret ls <ci-key>`、`secret rm <ci-key> <name>`；API `GET/POST /api/cmdb/cis/{key}/secrets`、`DELETE /api/cmdb/cis/{key}/secrets/{name}` 只回元数据。account / gateway 的 `secret_ref` 支持 `cmdb://<ci-key>/<name>`，由 access 按绑定的 target 解析；gateway 配置 `bailian_usage_secret_ref = "cmdb://<ci-key>/<name>"` 可让百炼用量查询每次用该密钥（`AccessKeyId,AccessKeySecret`）现换控制台 token，经 `ResolveSecretForFeature` 解析；`[[gateway.providers]]` 的 `usage_secret_ref` 为该厂商单独指定引用（多个百炼账户各用各的 AK/SK，优先于网关默认）。Web 厂商弹窗在添加 / 编辑百炼 Token Plan / Coding Plan 厂商时显示「百炼用量查询配置」：当前状态（未配置 / 网关默认 / 本厂商引用）、三步配置（`bl workspace init --yes` 账号授权、`silphium cmdb secret set` 封存、配置引用）与 `usage_secret_ref` 输入框；步骤同时写入 README。规则见 R13。 |

## 七、后续切片（不在本期验收）

**M2（0.9.0）只读发现**：通过 access 的只读会话采集主机（OS / 内核 / 规格 / 监听端口 / 运行中的服务单元）、数据库（版本 / 库 / 表清单与行数估计）、Kubernetes（namespace / workload / service / ingress）的事实，写成 `cmdb_obs` 观测记录，并生成 `source=discovered` 的关系候选；提供 `silphium cmdb discover [--ci …]` 与 `silphium cmdb drift`（观测与人工值不一致清单）。发现不覆盖 manual（R5），每一次采集都留在 `access_session` 审计里。

**M3（0.10.0）根因排查**：`silphium cmdb investigate <ci> --since …`（名称待定）从 CI 出发聚合：亲属拓扑、最近 `cmdb_event`、绑定 target 最近的 `access_session` / `ops_run` / `ops_evidence`、绑定文档，输出带证据引用的排查报告并回写知识库。

## 八、与现有系统的边界

| 系统 | 拥有 | CMDB 只做 |
|---|---|---|
| access | target、account、grant、ticket、session、event、recording、gateway、主密钥 | 记录"这个 target 通向哪个 CI"（`cmdb_link`）；按 CI 过滤 target；`cmdb://` 引用只在 target 绑定的 CI 上解析（`cmdb_secret` 的密文由 access 主密钥的子钥加密） |
| ops | capability、adapter、profile、playbook / version、run / step / gate / evidence | M1 不写；预留 `ops_profile` / `ops_playbook` 绑定 |
| kb | doc、attach、切片、检索、project | 只存 doc 引用（`cmdb_link`）；标题从 `doc` 表读取 |
| project 表 | 项目档案（`key`、描述、`rev`） | `project` 为字符串，不建 `record<project>` 外键（Q1） |

## 九、验收场景

| 编号 | 步骤 | 期望 |
|---|---|---|
| A1 | 已有 3 个 access target（ssh / db / k8s 各一），执行 `cmdb seed` 再 `cmdb seed --apply`，再执行一次 `--apply` | 第一次输出 3 条待建；第二次建 3 个 CI + 3 条 link（类型分别为 host / database / kube_cluster）；第三次 0 新增 0 修改 |
| A2 | 登记 `service:payment-api`，`rel add service:payment-api depends_on service:ledger`、`rel add service:payment-api runs_on host:web-01`，`link add service:payment-api access_target web-01`，`link add service:payment-api doc doc:abc --role runbook` | `cmdb_search q=payment env=prod` 命中；`cmdb_context service:payment-api` 返回邻居 `service:ledger` 与 `host:web-01`、target 摘要、文档条目；返回中无任何凭据 / `secret_ref` / 账号 |
| A3 | `access target list --ci service:payment-api`；MCP `access_list_targets {"ci":"service:payment-api"}` | 只返回 `web-01`；不带参数调用行为与 0.8 之前完全一致 |
| A4 | `cmdb_neighbors service:payment-api --depth 2` 对比 `--depth 1` | depth 1 只有 ledger 与 web-01；depth 2 还包含 ledger 的邻居；结果不超过 R12 上限 |
| A5 | 两个终端同时 `ci set service:payment-api --rev 1 --owner team-a` / `--owner team-b` | 先到者成功、rev 变 2；后到者收到冲突错误，不覆盖 |
| A6 | `ci retire service:payment-api` 后：搜索、show、`link add`、`rel add`、`ci restore` | 默认搜索不出现；`show` / `events` 仍可见；新增 link / rel 被拒；restore 后恢复 |
| A7 | 依次执行创建、更新、加关系、加绑定、退役 | `cmdb events <key>` 依次可见对应事件，含 actor 与 rev / detail |
| A8 | 重复 `rel add` 同一三元组；`link add` 把同一 `access_target` 绑到第二个 CI；`rel add` 指向不存在的 CI | 分别返回冲突、冲突、不存在错误；数据不变 |
| A9 | `silphium mcp cmdb` 启动并调用 4 个工具；尝试调用任何写工具名 | 4 个只读工具正常返回；写工具不存在（返回 unknown tool） |
| A10 | `cmdb secret set service:payment-api db_password --from-stdin` 写入，再轮换一次；随后 `cmdb secret ls`、`cmdb show / context / export / events` 与 MCP 查询 | 回执只有 name / kind / fingerprint / rev（轮换后 rev +1、指纹变化）；各处均无明文、无 `sealed`；数据库 `cmdb_secret` 行只有密文与指纹 |
| A11 | `access account add --target web-01 --secret-ref cmdb://service:payment-api/db_password`（web-01 已绑定该 CI），再用同一引用配到一个未绑定的 target | 绑定的 target 连接时解析成功并新增一条 `secret_used` 事件（只含元数据）；未绑定的 target 解析失败（`secret_unavailable`），且与“密钥名不存在”不可区分；解绑后再次失败 |

## 十、度量（观察项，不进 0.8 验收）

- AI 会话中不带过滤条件的 `access_list_targets` 调用次数（期望随 `cmdb_search` / `cmdb_context` 上线而下降）；
- 有绑定 target 或文档的 CI 占 active CI 的比例；
- active CI 的 `owner` 填充率；
- `seed` 导入的 CI 中被人工补充 / 修改过的比例（衡量种子是否有用）。

## 十一、开放问题

| 编号 | 问题 | 建议（v1 倾向） |
|---|---|---|
| Q1 | `project` 是否应外键到 `project` 表 | 否。与 access / ops 保持一致的字符串口径；未来要收敛时统一迁移，不在 0.8 单独收紧 |
| Q2 | 同名服务在不同环境是否同一个 CI | 否。`project + env` 区分，`service:payment-api` 与 `service:payment-api-staging` 是两个 CI；跨环境关系（如"生产依赖预发")用 `depends_on` 显式表达 |
| Q3 | 服务的粒度：Deployment、workload 与 service 的关系 | 一个对外服务一个 `service` CI；其部署单元登记为 `workload`，用 `member_of` 指向 service（M2 发现时再确定采集规则） |
| Q4 | 是否引入团队 / 人员实体 | 否。`owner` 先作为字符串；等出现真实消费方（通知、审批）再评估 |
| Q5 | `doc` 绑定是否校验文档存在 | 否。kb 文档可软删除且写入路径独立；`context` 中标注 `missing` 即可 |
