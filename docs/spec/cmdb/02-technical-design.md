# CMDB（配置项台账）：技术设计

记录日期 2027-01-01。上游：[01-product-design.md](01-product-design.md)（PRD v1，需求 F1–F13、规则 R1–R12、验收 A1–A9）、[00-research.md](00-research.md)（约束 C1–C6）。

状态：**技术设计稿 v1**。范围：M1（0.8.0）给出可实现的全部细节；M2（0.9.0，只读发现）与 M3（0.10.0，根因排查）只定接口与表结构，不实现行为。

> 验证口径：本文的 `0031_cmdb.surql` 草案、唯一索引、计算字段、`INSERT IGNORE`、CAS 更新、搜索与邻居查询，均在本机 `surreal 4.0.2`（`surreal sql --endpoint memory`，memory 模式）实测通过，验证记录见 §3.3。未标注"已验证"的部分（Go 层的事务无关性、事件写入、HTTP 与 MCP 往返）由 T1–T8 的单元 / 集成测试保证。本文引用的现有代码行号以 `main` 当前 HEAD 为准，实现时以函数名为准。

---

## 一、范围

| 范围 | 内容 | 落地里程碑 |
|---|---|---|
| M1 完整实现 | `schema/0031_cmdb.surql`；`internal/cmdb`（类型、校验、Store、Service：CI / Rel / Link / Search / Neighbors / Context / Events / Seed）；`internal/gateway/cmdb_api.go` 与服务装配；`silphium cmdb …` CLI；`silphium mcp cmdb`（4 个只读工具）；`/api/access/targets` 过滤参数与 `ci_key` 写入；`access_list_targets` 新参数与说明文案；`silphium access target add --ci`；测试 | M1（0.8.0） |
| M2 只预留 | `schema/0032_cmdb_obs.surql` 草案；`Collector` / `Observation` 类型与 `cmdb_obs` 表；`source=discovered` 的置信度与覆盖规则；`drift` 的判定口径 | M2 开工即用；M1 不写 `cmdb_obs` |
| M3 只预留 | 排查所需输入（拓扑、事件、access 会话、ops 证据、文档）的取数接口与时间线条目结构 | M3 开工再定 |

---

## 二、架构与依赖约束

```
AI 会话（MCP host）                         人 / CI 脚本
   │ stdio: silphium mcp cmdb                  │ silphium cmdb …
   ▼                                           ▼
cmd/silphium/cmdb_mcp.go                  cmd/silphium/cmdb.go
   └──────────────┬───────────────────────────┘
                  │ HTTP  /api/cmdb/*   （X-Silphium-Actor / Trace / Session / Turn / Profile）
                  ▼
internal/gateway
   ├── cmdb_api.go ─────────► internal/cmdb.Service ──► internal/cmdb.Store ──► SurrealDB（cmdb_*）
   │                               ▲
   │        TargetSource（access）/ DocLookup（store.GetKBDoc）两个适配器在 gateway 装配时注入
   │
   ├── access_api.go ───────► internal/access.Service（不变；仅在 gateway 层按 ci 过滤）
   ├── ops_api.go / kb_api.go / …
   ▼
SurrealDB：access_target / doc / ops_profile 等（只读，schema 不改）
```

依赖规则（硬约束）：

1. `internal/cmdb` **不导入** `internal/access`、`internal/ops`、`internal/kb`。跨域数据通过两个窄接口注入：
   ```go
   // TargetSource 由 gateway 用 access.Service 适配；Seed、link 校验、context 的 target 摘要都用它。
   type TargetSource interface {
       ListTargets(ctx context.Context) ([]TargetInfo, error)
   }
   // DocLookup 由 gateway 用 store.GetKBDoc（internal/store/kb_doc.go:125）适配；context 取标题用。
   type DocLookup interface {
       DocTitles(ctx context.Context, ids []string) (map[string]DocInfo, error) // key 为 "doc:<id>"
   }
   ```
2. `internal/access` **不感知** CMDB：`/api/access/targets?ci=` 的过滤在 gateway 里先查 `cmdb` 再筛 `access.Targets` 的结果。
3. 单一写路径：所有写操作经 gateway `/api/cmdb/*`；MCP 只读。这与 access / ops 的 "CLI 与 MCP 都走 Gateway" 模式一致（`cmd/silphium/access_mcp.go:108` 的 `callAccessMCPTool` 即 HTTP 客户端）。
4. `internal/cmdb.Store` 与 `internal/access.Store` 同构：持有 `*store.Store`，使用 `store.QueryMany[T]` 与 `store.QueryRaw`（`internal/store/store.go:987,993`）。
5. schema 由 `store.ApplySchema`（`internal/store/schema.go:288-291`）按文件顺序自动应用；新增 `schema/0031_cmdb.surql` 即可，无需改装配代码。

---

## 三、数据模型

### 3.1 `schema/0031_cmdb.surql` 草案（已验证，见 3.3）

```surql
-- 0031: CMDB ledger — configuration items, typed relations, links to external
-- objects (access targets, kb docs; ops_* reserved), and an append-only event log.
--
-- Additive and idempotent: startup applies this file on every boot through
-- store.ApplySchema. No existing table is altered; access / ops / kb are untouched.

USE NS silphium DB main;

-- cmdb_ci -------------------------------------------------------------------
DEFINE TABLE IF NOT EXISTS cmdb_ci SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON cmdb_ci TYPE string;
DEFINE FIELD IF NOT EXISTS type ON cmdb_ci TYPE string ASSERT $value INSIDE ['service', 'host', 'database', 'kube_cluster', 'kube_namespace', 'workload', 'domain', 'credential'];
-- 0.17.0 起白名单含 credential：由 schema/0037_cmdb_credential.surql 以 DEFINE FIELD OVERWRITE 重写本字段定义（上行为当前有效定义）。
DEFINE FIELD IF NOT EXISTS name ON cmdb_ci TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS project ON cmdb_ci TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS env ON cmdb_ci TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS owner ON cmdb_ci TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS status ON cmdb_ci TYPE string DEFAULT 'active' ASSERT $value INSIDE ['active', 'retired'];
DEFINE FIELD IF NOT EXISTS labels ON cmdb_ci TYPE object FLEXIBLE DEFAULT {};
DEFINE FIELD IF NOT EXISTS attrs ON cmdb_ci TYPE object FLEXIBLE DEFAULT {};
DEFINE FIELD IF NOT EXISTS source ON cmdb_ci TYPE string DEFAULT 'manual' ASSERT $value INSIDE ['manual', 'discovered', 'imported'];
DEFINE FIELD IF NOT EXISTS rev ON cmdb_ci TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS created_at ON cmdb_ci TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON cmdb_ci TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS updated_at ON cmdb_ci TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_by ON cmdb_ci TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS cmdb_ci_key ON cmdb_ci FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS cmdb_ci_scope ON cmdb_ci FIELDS project, env, status;
DEFINE INDEX IF NOT EXISTS cmdb_ci_type ON cmdb_ci FIELDS type;
DEFINE INDEX IF NOT EXISTS cmdb_ci_owner ON cmdb_ci FIELDS owner;

-- cmdb_rel ------------------------------------------------------------------
DEFINE TABLE IF NOT EXISTS cmdb_rel SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS from_key ON cmdb_rel TYPE string;
DEFINE FIELD IF NOT EXISTS rel ON cmdb_rel TYPE string ASSERT $value INSIDE ['runs_on', 'connects_to', 'depends_on', 'member_of', 'exposes'];
DEFINE FIELD IF NOT EXISTS to_key ON cmdb_rel TYPE string;
DEFINE FIELD IF NOT EXISTS confidence ON cmdb_rel TYPE float DEFAULT 1.0 ASSERT $value >= 0.0 AND $value <= 1.0;
DEFINE FIELD IF NOT EXISTS source ON cmdb_rel TYPE string DEFAULT 'manual' ASSERT $value INSIDE ['manual', 'discovered', 'imported'];
DEFINE FIELD IF NOT EXISTS attrs ON cmdb_rel TYPE object FLEXIBLE DEFAULT {};
DEFINE FIELD IF NOT EXISTS created_at ON cmdb_rel TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON cmdb_rel TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS updated_at ON cmdb_rel TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_by ON cmdb_rel TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS cmdb_rel_edge ON cmdb_rel FIELDS from_key, rel, to_key UNIQUE;
DEFINE INDEX IF NOT EXISTS cmdb_rel_from ON cmdb_rel FIELDS from_key;
DEFINE INDEX IF NOT EXISTS cmdb_rel_to ON cmdb_rel FIELDS to_key;

-- cmdb_link -----------------------------------------------------------------
-- single_ref is NONE for doc links (a document may cover several CIs) and
-- for role=credential links (a credential CI coexists with the owner link),
-- and "<ref_kind>:<ref_key>" otherwise, so the UNIQUE index allows many doc
-- rows but at most one owner CI per access_target / ops_profile / ops_playbook.
DEFINE TABLE IF NOT EXISTS cmdb_link SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS ci_key ON cmdb_link TYPE string;
DEFINE FIELD IF NOT EXISTS ref_kind ON cmdb_link TYPE string ASSERT $value INSIDE ['access_target', 'doc', 'ops_profile', 'ops_playbook'];
DEFINE FIELD IF NOT EXISTS ref_key ON cmdb_link TYPE string;
DEFINE FIELD IF NOT EXISTS role ON cmdb_link TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS source ON cmdb_link TYPE string DEFAULT 'manual' ASSERT $value INSIDE ['manual', 'imported'];
DEFINE FIELD IF NOT EXISTS single_ref ON cmdb_link TYPE option<string> VALUE IF $this.ref_kind = 'doc' THEN NONE ELSE $this.ref_kind + ':' + $this.ref_key END;
-- 0.17.0 起 role=credential 的共享凭据 link 与属主 link 并存：由 schema/0038_cmdb_link_credential.surql 以 DEFINE FIELD OVERWRITE 重写本字段定义（上行为 0031 原文）。
DEFINE FIELD IF NOT EXISTS created_at ON cmdb_link TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON cmdb_link TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS cmdb_link_edge ON cmdb_link FIELDS ci_key, ref_kind, ref_key UNIQUE;
DEFINE INDEX IF NOT EXISTS cmdb_link_single ON cmdb_link FIELDS single_ref UNIQUE;
DEFINE INDEX IF NOT EXISTS cmdb_link_ref ON cmdb_link FIELDS ref_kind, ref_key;
DEFINE INDEX IF NOT EXISTS cmdb_link_ci ON cmdb_link FIELDS ci_key;

-- cmdb_event ----------------------------------------------------------------
-- Append-only audit stream. Never updated or deleted.
DEFINE TABLE IF NOT EXISTS cmdb_event SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS ci_key ON cmdb_event TYPE string;
DEFINE FIELD IF NOT EXISTS kind ON cmdb_event TYPE string;
DEFINE FIELD IF NOT EXISTS actor ON cmdb_event TYPE string DEFAULT 'unattributed';
DEFINE FIELD IF NOT EXISTS detail ON cmdb_event TYPE object FLEXIBLE DEFAULT {};
DEFINE FIELD IF NOT EXISTS at ON cmdb_event TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS cmdb_event_ci ON cmdb_event FIELDS ci_key, at;
DEFINE INDEX IF NOT EXISTS cmdb_event_at ON cmdb_event FIELDS at;
```

设计说明：

- **不改任何现有表**。`access_target`、`doc`、`ops_profile` 均不加列，绑定全部落在 `cmdb_link`——access 与 kb 的 schema 零风险，回滚只需不读 `cmdb_*`。
- **`cmdb_link.single_ref` 计算字段**承担"access_target 至多一个 CI、doc 可以多个"的基数约束：doc 行为 NONE，UNIQUE 索引允许多个 NONE 并存；非 doc 行为 `<ref_kind>:<ref_key>`，第二个 CI 绑定同一 target 会被 `cmdb_link_single` 拒绝。`cmdb_link_edge` 再挡住同一 `(ci_key, ref_kind, ref_key)` 的重复。
- **`ops_profile` / `ops_playbook`** 在 schema 的白名单里预留，但 M1 的 `validateLink` 只接受 `access_target` 与 `doc`，M2 开放时不需要改 schema。
- `cmdb_event` 不设外键，`detail` 用 `FLEXIBLE object` 承载结构化补充（如 `{"rel":"runs_on","other":"host:web-01","rev":2}`）。

### 3.2 约束到规则的映射

| 规则 | 落点 |
|---|---|
| R1 key 不可改、唯一 | `cmdb_ci_key` 唯一索引 + Service 校验正则；更新接口不含 key / type |
| R2 type 白名单 | schema `ASSERT INSIDE` + Service `validateCI`（双层） |
| R4 乐观锁 | 单语句 CAS：`UPDATE cmdb_ci SET …, rev = rev + 1 WHERE key = $key AND rev = $rev RETURN …`，返回空数组即冲突；**不用显式事务** |
| R5 来源不覆盖 | 种子走 `INSERT IGNORE INTO cmdb_ci {…} RETURN …`，返回空数组即"已存在，跳过" |
| R7 关系唯一 / 白名单 | `cmdb_rel_edge` 唯一索引 + `ASSERT INSIDE` + Service 校验 |
| R8 绑定基数 / 唯一 | `cmdb_link_single`、`cmdb_link_edge` 两个唯一索引 + Service 校验 |

### 3.3 验证记录（`surreal 4.0.2`，memory 模式，`surreal sql --endpoint memory`）

| 验证项 | 结果 |
|---|---|
| 整个 `0031_cmdb.surql` 连续执行两遍（幂等） | 两遍均 0 错误（`DEFINE … IF NOT EXISTS` 全部通过） |
| `cmdb_ci.type = 'rack'` | 被 `ASSERT INSIDE` 拒绝：`Found 'rack' for field type … must conform to` |
| `cmdb_ci.status = 'retired'` | 接受；`rev` 默认 1，`source` 默认 `manual` |
| `INSERT IGNORE INTO cmdb_ci { key: 'host:web-01', … }` 第二次 | 返回 `[]`，原记录不被覆盖（`name` / `project` 保持首值） |
| CAS：`UPDATE cmdb_ci SET … rev = rev + 1 … WHERE key = 'host:web-01' AND rev = 1 RETURN …` 第二次 | 返回 `[]`，记录停留 `rev = 2`，`name` 未被改 |
| `cmdb_rel_edge` 重复插入同一 `(from, rel, to)` | 被拒：`Database index cmdb_rel_edge already contains [...]` |
| `cmdb_link_single`：同一 `access_target` 绑到第二个 CI | 被拒：`Database index cmdb_link_single already contains 'access_target:web-01'` |
| `cmdb_link_edge`：同一 `(ci, doc, doc:abc)` 重复 | 被拒：`Database index cmdb_link_edge already contains [...]` |
| `doc` 绑到两个 CI（两条 NONE `single_ref`） | 允许共存（两条记录均写入，`single_ref: NONE`） |
| `labels[$lk] = $lv` 标签等值过滤、`'tier' INSIDE labels` 键存在判断 | 均返回预期记录 |
| 搜索：`SELECT key, key != $q AS miss FROM cmdb_ci WHERE … ORDER BY miss ASC, key ASC LIMIT $limit` | 精确命中 key 排最前；`ORDER BY (key = $q)` 报解析错误，故用计算列 `miss` |
| 边查询：`SELECT … FROM cmdb_rel WHERE from_key IN $keys OR to_key IN $keys` | 返回预期边集 |
| `cmdb_event` 写入 + `detail` 默认 `{}`、`actor` 默认 `unattributed` | 正常 |

未在 CLI 模式验证、留给 T1/T3 Go 集成测试的：多语句在 Go SDK 下的错误映射（索引冲突错误串 → `ErrConflict`）、并发写下的唯一索引行为。实现刻意让所有写都是**单语句**（CAS / UNIQUE 约束 / INSERT IGNORE），不依赖显式事务。

---

## 四、`internal/cmdb` 包设计

### 4.1 文件

| 文件 | 内容 |
|---|---|
| `types.go` | 常量（类型 / 谓词 / 引用种类 / 来源 / 状态 / 事件种类）、结构体 `CI` `CISummary` `Rel` `Link` `Event` `Filter` `NeighborOpts` `Graph` `TargetRef` `DocRef` `ContextPack` `TargetInfo` `DocInfo` `SeedResult`、接口 `TargetSource` `DocLookup` |
| `errors.go` | `ErrValidation` `ErrNotFound` `ErrConflict` `ErrRevConflict`（`errors.Is(err, ErrConflict)` 为真）`ErrRetired` |
| `validate.go` | `validateCI` `validateKey` `validateRel` `validateLink` `validatePatch` |
| `store.go` | `Store`：全部 SurrealQL 与行解码（`ciRow` `relRow` `linkRow` `eventRow`） |
| `service.go` | `Service`：业务规则、CAS、事件、邻居 BFS、context 组装、seed |
| `seed.go` | 纯函数 `proposeSeed([]TargetInfo) ([]seedProposal, []string)`（第二返回值为跳过原因） |

### 4.2 校验（`validate.go`）

| 对象 | 规则 |
|---|---|
| `key` | `^[a-z0-9][a-z0-9:._-]{1,63}$`（2–64 字符）；不做类型前缀强校验 |
| `type` | 7 种白名单之一 |
| `name` | trim，空则取 `key`，≤ 120 字符 |
| `project` / `env` / `owner` | trim，≤ 64 字符，不含控制字符 |
| `labels` | ≤ 32 项；键 `^[a-z0-9][a-z0-9._/-]{0,31}$`；值 ≤ 64 字符 |
| `attrs` | ≤ 32 项；值仅 `string`（≤ 256）/ 数值 / 布尔；嵌套对象与数组拒绝（C3） |
| `confidence` | 缺省 1.0；`[0, 1]` |
| `rel` | 5 种白名单；`from != to` |
| `ref_kind`（M1） | `access_target` / `doc`；`ref_key` 非空、≤ 160 字符；`role` ≤ 32 字符 |
| `patch` | 仅 `name` `project` `env` `owner` `labels` `attrs`；`labels` / `attrs` 为整表替换；`rev` 必须 ≥ 1 |

### 4.3 结构体要点

```go
type CI struct {
    ID        string            `json:"id,omitempty"`
    Key       string            `json:"key"`
    Type      string            `json:"type"`
    Name      string            `json:"name,omitempty"`
    Project   string            `json:"project,omitempty"`
    Env       string            `json:"env,omitempty"`
    Owner     string            `json:"owner,omitempty"`
    Status    string            `json:"status"`
    Labels    map[string]string `json:"labels,omitempty"`
    Attrs     map[string]any    `json:"attrs,omitempty"`
    Source    string            `json:"source"`
    Rev       int               `json:"rev"`
    CreatedAt time.Time         `json:"created_at"`
    CreatedBy string            `json:"created_by,omitempty"`
    UpdatedAt time.Time         `json:"updated_at"`
    UpdatedBy string            `json:"updated_by,omitempty"`
}

type CISummary struct { // 搜索结果、邻居节点：不含 attrs，labels 保留
    Key, Type, Name, Project, Env, Owner, Status string
    Labels map[string]string `json:"labels,omitempty"`
    UpdatedAt time.Time `json:"updated_at"`
}

type Rel struct {
    FromKey, Rel, ToKey string
    Confidence          float64
    Source              string
    Attrs               map[string]any `json:"attrs,omitempty"`
    CreatedAt           time.Time; CreatedBy string
    UpdatedAt           time.Time; UpdatedBy string
}

type Link struct {
    CIKey, RefKind, RefKey, Role, Source string
    CreatedAt time.Time; CreatedBy string
}

type Event struct {
    ID     string         `json:"id,omitempty"`
    CIKey  string         `json:"ci_key"`
    Kind   string         `json:"kind"`
    Actor  string         `json:"actor"`
    Detail map[string]any `json:"detail,omitempty"`
    At     time.Time      `json:"at"`
}

type TargetInfo struct { // access.Target 的 cmdb 侧投影；不含 gateway/账号/凭据
    Key, Kind, Name, Project, Env, Address, Engine, Database, KubeContext string
    Port    int
    Enabled bool
}

type TargetRef struct { // context 包中的 target 摘要
    Key, Kind, Address, Engine, Database string
    Port    int
    Enabled bool
    Missing bool `json:"missing,omitempty"` // link 指向的 target 已不存在
}

type DocRef struct {
    DocID, Title, Scope, Role string
    Missing                   bool `json:"missing,omitempty"`
}

type ContextPack struct {
    CI           CI          `json:"ci"`
    Neighbors    Graph       `json:"neighbors"`
    Targets      []TargetRef `json:"targets"`
    Docs         []DocRef    `json:"docs"`
    RecentEvents []Event     `json:"recent_events"`
}

type Graph struct {
    Root      string      `json:"root"`
    Nodes     []CISummary `json:"nodes"`
    Edges     []Rel       `json:"edges"`
    Truncated bool        `json:"truncated"`
}
```

### 4.4 `Store` 方法（SurrealQL 均已验证或为已验证语句的直接变体）

| 方法 | SurrealQL 要点 |
|---|---|
| `CreateCI(ctx, ci)` | `CREATE cmdb_ci CONTENT { … }`；唯一索引错误串含 `already contains` → `ErrConflict` |
| `GetCI(ctx, key)` | `SELECT * FROM cmdb_ci WHERE key = $key LIMIT 1`；空 → `ErrNotFound` |
| `UpdateCI(ctx, key, rev, sets, actor)` | `UPDATE cmdb_ci SET <patch 字段>, rev = rev + 1, updated_at = time::now(), updated_by = $actor WHERE key = $key AND rev = $rev RETURN …`；空数组 → 重读区分 `ErrNotFound` / `ErrRevConflict` |
| `SetCIStatus(ctx, key, rev, status, actor)` | 同 CAS 形式，仅改 `status` |
| `InsertImportedCI(ctx, ci)` | `INSERT IGNORE INTO cmdb_ci { … } RETURN key`；`[]` = 已存在（跳过） |
| `SearchCIs(ctx, f)` | 见 4.6 搜索语句 |
| `CreateRel(ctx, rel)` | `CREATE cmdb_rel CONTENT { … }`；唯一索引错误 → `ErrConflict` |
| `DeleteRel(ctx, from, rel, to)` | `DELETE cmdb_rel WHERE from_key = $from AND rel = $rel AND to_key = $to RETURN BEFORE`；空 → `ErrNotFound` |
| `ListRels(ctx, keys, rel)` | `SELECT … FROM cmdb_rel WHERE from_key IN $keys OR to_key IN $keys [AND rel = $rel] ORDER BY from_key, rel, to_key LIMIT $limit` |
| `CIsByKeys(ctx, keys)` | `SELECT key, type, name, project, env, owner, status, labels, updated_at FROM cmdb_ci WHERE key IN $keys LIMIT 500`（邻居节点与 target 摘要回填用） |
| `CreateLink(ctx, link)` | `CREATE cmdb_link CONTENT { … }`；`cmdb_link_edge` / `cmdb_link_single` 冲突 → `ErrConflict`（错误信息区分 `target_already_linked` / `link_exists`） |
| `DeleteLink(ctx, ci, kind, ref)` | `DELETE cmdb_link WHERE ci_key = $ci AND ref_kind = $kind AND ref_key = $ref RETURN BEFORE`；空 → `ErrNotFound` |
| `LinksByCI(ctx, ci)` | `SELECT … FROM cmdb_link WHERE ci_key = $ci ORDER BY ref_kind, ref_key LIMIT 200` |
| `LinkedTargetKeys(ctx, ci)` | `SELECT VALUE ref_key FROM cmdb_link WHERE ci_key = $ci AND ref_kind = 'access_target'` |
| `LinkExists(ctx, kind, ref)` | `SELECT ci_key FROM cmdb_link WHERE ref_kind = $kind AND ref_key = $ref LIMIT 1` |
| `AppendEvent(ctx, ev)` | `CREATE cmdb_event CONTENT { … }` |
| `ListEvents(ctx, ci, limit)` | `SELECT … FROM cmdb_event WHERE ci_key = $ci ORDER BY at DESC LIMIT $limit` |

```go
type Store struct{ db *store.Store }
func NewStore(db *store.Store) *Store
```

### 4.5 `Service` 方法

```go
type Options struct {
    Targets TargetSource // 可为 nil（仅 Seed / link 校验 / context.targets 需要）
    Docs    DocLookup    // 可为 nil（context 中 doc 标题退化为空）
    Now     func() time.Time
}
func NewService(st *Store, opts Options) *Service

func (s *Service) CreateCI(ctx context.Context, actor string, ci CI) (CI, error)       // 忽略 ci.Rev / Status / Source：rev=1，status=active，source=manual
func (s *Service) UpdateCI(ctx context.Context, actor, key string, rev int, patch CIPatch) (CI, error)
func (s *Service) SetStatus(ctx context.Context, actor, key string, rev int, status string) (CI, error) // active<->retired
func (s *Service) GetCI(ctx context.Context, key string) (CI, error)
func (s *Service) Search(ctx context.Context, f Filter) ([]CISummary, bool, error)    // bool = truncated（limit 被钳到 100）
func (s *Service) AddRel(ctx context.Context, actor string, in RelInput) (Rel, error)
func (s *Service) RemoveRel(ctx context.Context, actor, from, rel, to string) error
func (s *Service) ListRels(ctx context.Context, ci, rel string, limit int) ([]Rel, error)
func (s *Service) AddLink(ctx context.Context, actor string, in LinkInput) (Link, error)
func (s *Service) RemoveLink(ctx context.Context, actor, ciKey, refKind, refKey string) error
func (s *Service) ListLinks(ctx context.Context, ci, refKind, refKey string) ([]Link, error)
func (s *Service) LinkedTargetKeys(ctx context.Context, ciKey string) ([]string, error) // 供 /api/access/targets?ci= 过滤
func (s *Service) Neighbors(ctx context.Context, key string, opts NeighborOpts) (Graph, error)
func (s *Service) Context(ctx context.Context, key string) (ContextPack, error)
func (s *Service) Events(ctx context.Context, key string, limit int) ([]Event, error)
func (s *Service) Seed(ctx context.Context, actor string, apply bool) (SeedResult, error)
```

各方法的规则落点：

- **`CreateCI`**：校验（4.2）→ `CreateCI` → 事件 `ci_created`（detail `{type, source, rev:1}`）。
- **`UpdateCI`**：校验 patch → 读当前（不存在 → `ErrNotFound`）→ 若所有字段与现值相同，**直接返回当前 CI，不递增 rev、不写事件**（避免无效版本噪音）→ CAS → 事件 `ci_updated`（detail `{fields:[…], rev}`）。`type` / `key` / `source` 不可 patch。
- **`SetStatus`**：校验 `rev` → CAS；目标状态与当前相同视为幂等（返回当前，不写事件）；成功写 `ci_retired` / `ci_restored`。
- **`Search`**：`Filter{Q, Type, Project, Env, Owner, LabelKey, LabelValue, Status, Limit}`；`Status` 空 = `active`，`all` = 不过滤；`LabelKey/LabelValue` 由 `label=k:v` 解析（k 空或 v 空 → 校验错误）；`Limit` 缺省 20，钳到 [1,100]；`truncated = len(rows) == limit`。返回摘要。
- **`AddRel`**：校验 rel / from != to → 读两端 CI（不存在 → `ErrNotFound`；任一端 retired → `ErrRetired`）→ `CreateRel` → 对两端各写一条 `rel_added` 事件（`ci_key = 端点`，detail `{rel, from, to, other, confidence}`）。
- **`RemoveRel`**：`DeleteRel` → 对两端各写一条 `rel_removed` 事件。retired 端点的关系允许删除（只读约束针对新增）。
- **`AddLink`**：校验 ref_kind ∈ {access_target, doc} → CI 存在且 active（retired → `ErrRetired`）→ `access_target` 时先用 `TargetSource` 确认 target 存在（不存在 → `ErrNotFound`；`Targets == nil` 时跳过该检查）→ `CreateLink` → 事件 `link_added`（`ci_key = ciKey`，detail `{ref_kind, ref_key, role}`）。
- **`RemoveLink`**：`DeleteLink` → 事件 `link_removed`。
- **`Neighbors`**：见 4.7。
- **`Context`**：见 4.8。
- **`Seed`**：见 4.9。

### 4.6 搜索语句（已验证）

```surql
SELECT key, type, name, project, env, owner, status, labels, updated_at, key != $q AS miss
FROM cmdb_ci
WHERE status = $status
  AND ($type = '' OR type = $type)
  AND ($project = '' OR project = $project)
  AND ($env = '' OR env = $env)
  AND ($owner = '' OR owner = $owner)
  AND ($lk = '' OR labels[$lk] = $lv)
  AND ($q = '' OR string::lowercase(key) CONTAINS $q
              OR string::lowercase(name) CONTAINS $q
              OR string::lowercase(owner) CONTAINS $q
              OR string::lowercase(project) CONTAINS $q)
ORDER BY miss ASC, key ASC
LIMIT $limit;
```

- `$q` 在 Go 侧先 `strings.ToLower(strings.TrimSpace(q))`；`$status` 由 `status` 参数换算：空 / `active` → `'active'`，`retired` → `'retired'`，`all` → `%` 不用——`all` 时换成 `($status = '' OR status = $status)` 并用 `$status = ''`，或拆成两条语句（实现选后者，SQL 更直白）。
- 排序：精确命中 key 的 `miss = false` 排前，其余按 key 字典序；同分不做相关度打分（几百 CI 规模不需要，C1）。
- 没有全文索引：`CONTAINS` 在 `key/name/owner/project` 上；M2 前按 §7 的调研项再评估 FULLTEXT。
- `truncated`：查询取 `limit + 1` 条，多出第 `limit+1` 条则 `truncated = true` 并丢弃。

### 4.7 邻居 BFS（`Neighbors`）

```
输入：root key，opts{Depth 1|2（缺省 1，>2 钳到 2，<1 钳到 1）, Rel（可空，5 种白名单之一）, MaxNodes=200, MaxEdges=500}
1. GetCI(root)；不存在 → ErrNotFound（retired 允许）
2. visited = {root}; frontier = [root]; edges = []; truncated = false
3. for d := 1; d <= depth; d++ {
      rows := ListRels(ctx, frontier, opts.Rel, MaxEdges+1)   // ← 已验证的 IN $keys 查询
      按 id 去重；丢弃已在 edges 中的 id
      for _, e := range rows {
          if len(edges) == MaxEdges { truncated = true; break outer }
          edges = append(edges, e)
          for _, k := range {e.FromKey, e.ToKey} {
              if !visited[k] {
                  if len(visited) == MaxNodes { truncated = true; break outer }
                  visited[k] = true; next = append(next, k)
              }
          }
      }
      frontier = next；若为空则 break
   }
4. `CIsByKeys(visited)` → 摘要节点，按 key 排序
5. 边按 (from_key, rel, to_key) 排序；返回 Graph{Root: root, Nodes, Edges, Truncated}
```

- 有向边双向都算邻居（`from_key IN $frontier OR to_key IN $frontier`），`Graph` 保留原始方向。
- CI 不存在物理删除（R6），节点查询必然命中；若仍有缺失（数据被手工改动），节点以 `key` + `status: "missing"` 占位并照常返回，不报错。
- 复杂度上限由 `MaxEdges` / `MaxNodes` 兜底，单次请求不会超过 2 次 500 条边查询。

### 4.8 上下文包（`Context`）

1. `GetCI(key)`（retired 允许；不存在 → `ErrNotFound`）。
2. `Neighbors(key, {Depth: 1})`。
3. `LinksByCI(key)` 按 `ref_kind` 分组：
   - `access_target`：对每个 `ref_key` 用 `TargetSource.ListTargets` 查一次（一次取全量后建 map，多于一次调用），映射成 `TargetRef`；`Targets == nil` 或找不到 → `Missing: true` 且只填 `Key`。
   - `doc`：`DocLookup.DocTitles(ctx, ids)` 批量取标题；`Docs == nil` 或找不到 → `Missing: true`。
   - `ops_profile` / `ops_playbook`：M1 不出现（validateLink 拒绝），读到也忽略。
4. `ListEvents(key, 10)`。
5. 返回 `ContextPack`。**不包含**：`attrs` 以外的 target 凭据类字段（`gateway_key`、账号、`secret_ref` 都不在 `TargetInfo` / `TargetRef` 里）；事件 detail 只含 rel / ref 名称（R11）。

### 4.9 种子回填（`Seed`）

纯函数 `proposeSeed(targets []TargetInfo) (proposals []seedProposal, skipped []string)`：

| target.kind | CI type | CI key | attrs |
|---|---|---|---|
| `ssh` | `host` | `host:<target.key>` | `address`、`port`（非 0 时） |
| `db` | `database` | `db:<target.key>` | `engine`、`database`、`address`、`port`（非 0 时） |
| `k8s` | `kube_cluster` | `k8s:<target.key>` | `kube_context`（非空时） |
| 其他 | —— | —— | 跳过，原因 `"unknown target kind"` |

- CI 的 `name` 取 `target.Name`（空则 `target.Key`）；`project` / `env` 继承 target；`source = imported`；`labels` 空。
- 派生 key 超过 64 字符 → 跳过并记原因 `"derived key too long"`。
- `targets` 按 key 排序后生成，保证 dry-run 输出稳定。

`Seed(ctx, actor, apply)`：

1. `TargetSource == nil` → `ErrValidation`（"access 未启用"）。取全量 target。
2. `proposeSeed` → 对每个 proposal 标注 `ExistingCI`（`GetCI` 命中）与 `ExistingLink`（`LinkExists("access_target", target.Key)` 命中）。
3. `apply == false`：只返回 `SeedResult{Applied:false, Proposed:[…], Skipped:[…]}`，不写任何东西。
4. `apply == true`：逐个 proposal：
   - `InsertImportedCI` → 返回行则 `CreatedCIs++` 并写 `ci_created` 事件（detail `{type, source:"imported", rev:1}`）；空则 `Skipped++`（**不修改**已存在 CI，无论其 source）；
   - 若未 `ExistingLink`：`CreateLink(ci_key = proposal CI key, ref_kind="access_target", ref_key=target.Key, role="access", source="imported")` → 成功 `CreatedLinks++` 并写 `link_added` 事件；冲突（并发下另一请求已建）计 `Skipped++`。
5. 返回 `SeedResult{Applied:true, Proposed, CreatedCIs, CreatedLinks, Skipped}`。

幂等性：第二次 `--apply` 时 `InsertImportedCI` 全空、`LinkExists` 全真 → `CreatedCIs = 0`、`CreatedLinks = 0`（验收 A1）。

### 4.10 事件写入约定

- 成功变更后**同步**追加事件；事件写入失败不吞错——记录 `zap`/日志并把该次响应的 `warning` 字段置为 `"event_write_failed"`，主操作仍算成功（避免客户端重试造成重复冲突）。集成测试断言正常路径下事件必然落库。
- 事件种类与 detail：

| kind | ci_key | detail |
|---|---|---|
| `ci_created` | 新 CI | `{type, source, rev:1}` |
| `ci_updated` | CI | `{fields:[…], rev}` |
| `ci_retired` / `ci_restored` | CI | `{rev}` |
| `rel_added` / `rel_removed` | 两端各一条 | `{rel, from, to, other, confidence}` |
| `link_added` / `link_removed` | CI | `{ref_kind, ref_key, role}` |

---

## 五、Gateway HTTP API（`internal/gateway/cmdb_api.go`）

与服务装配：

- `Server` 新增字段 `cmdb CMDBService` 与 `SetCMDB(svc CMDBService)`（仿 `SetKB` / access 的装配方式，`internal/gateway/server.go:89` 附近）。
- `CMDBService` 是 `cmdb.Service` 方法子集的接口（与 `AccessService` 同风格，`internal/gateway/access_api.go`），便于 handler 测试用假实现。
- 在 `server.go` 的 mux 注册处（`/api/access/targets` 在 `server.go:776-777` 附近）追加路由。路径参数 `{key}` 允许 `:` `.`，与 access 的 `/api/access/sessions/{key}` 一致。
- actor 取值与 access 相同：`r.Header.Get("X-Silphium-Actor")`，空则 `unattributed`（`access_api.go` 的常量 `accessActorHeader` 等已定义，直接复用）。
- 错误映射：`ErrValidation → 400`、`ErrNotFound → 404`、`ErrRetired → 409`、`ErrRevConflict → 409`（响应带当前 `rev`）、`ErrConflict → 409`；JSON 形式沿用现有 `writeAPIError`。

| Method | Path | 请求 | 响应 |
|---|---|---|---|
| GET | `/api/cmdb/cis` | `q, type, project, env, owner, label(k:v), status, limit` | `{items:[CISummary], truncated}` |
| POST | `/api/cmdb/cis` | `{key, type, name?, project?, env?, owner?, labels?, attrs?}` | `201 {ci:CI, warning?}` |
| GET | `/api/cmdb/cis/{key}` | —— | `{ci:CI, links:[Link]}` |
| POST | `/api/cmdb/cis/{key}` | `{rev, patch:{name?, project?, env?, owner?, labels?, attrs?}}` | `{ci:CI, warning?}` |
| POST | `/api/cmdb/cis/{key}/retire` | `{rev}` | `{ci:CI, warning?}` |
| POST | `/api/cmdb/cis/{key}/restore` | `{rev}` | `{ci:CI, warning?}` |
| GET | `/api/cmdb/cis/{key}/neighbors` | `depth(1\|2), rel, limit` | `Graph` |
| GET | `/api/cmdb/cis/{key}/context` | —— | `ContextPack` |
| GET | `/api/cmdb/cis/{key}/events` | `limit`（缺省 20，上限 200） | `{items:[Event]}` |
| GET | `/api/cmdb/rels` | `ci, rel, limit` | `{items:[Rel]}` |
| POST | `/api/cmdb/rels` | `{from, rel, to, confidence?, attrs?}` | `201 {rel, warning?}` |
| DELETE | `/api/cmdb/rels` | `from, rel, to`（query） | `{ok:true, warning?}` |
| GET | `/api/cmdb/links` | `ci, ref_kind, ref_key` | `{items:[Link]}` |
| POST | `/api/cmdb/links` | `{ci_key, ref_kind, ref_key, role?}` | `201 {link, warning?}` |
| DELETE | `/api/cmdb/links` | `ci_key, ref_kind, ref_key`（query） | `{ok:true, warning?}` |
| POST | `/api/cmdb/seed` | `{apply: bool}` | `SeedResult` |

请求体上限沿用 access 的 `accessBodyLimit`（16 MiB）以内的小 JSON 即可，实现取 1 MiB。

---

## 六、access 集成

CI / 关系 / 绑定的集成不改 `internal/access` 的 Service 与 Store，全部在 gateway 与 CLI/MCP 参数层完成。`cmdb://` 密钥引用例外：见第十四节。

### 6.1 `/api/access/targets` GET 过滤

`handleAccessTargets` 读取查询参数 `ci, project, env, kind, q`（全部可选）：

1. `ci != ""`：`keys, err := s.cmdb.LinkedTargetKeys(ctx, ci)`（`LinkedTargetKeys` 为 `CMDBService` 接口新增方法，内部读 `cmdb_link`）。未知 CI 或无绑定 → 空集合 → 返回 `{items: []}`；`s.cmdb == nil`（未启用）时忽略 `ci` 并照旧返回全量。
2. 取 `s.access.Targets(ctx)` 后按条件过滤：`keys` 集合、`project` / `env` / `kind` 精确匹配、`q` 对 `key` / `name` / `address` 小写子串匹配。
3. 响应结构不变（去掉被过滤掉的项），旧客户端无感。

### 6.2 `POST /api/access/targets` 与 `--ci`

- 请求体新增可选 `ci_key`（JSON `ci_key,omitempty`）。
- 处理顺序：`ci_key != ""` 时先 `cmdb.GetCI` 校验存在且 active（不存在 → 404，retired → 409，**在写入 target 之前**）；再 `PutTarget`；再 `cmdb.AddLink(actor, {CIKey: ci_key, RefKind: "access_target", RefKey: target.Key, Role: "access"})`。
- 残余风险：`AddLink` 在 `PutTarget` 之后失败（例如并发下同 key 已被别的 CI 绑定）。此时返回 500 并在错误信息里带 target key，提示人工执行 `silphium cmdb link add <ci> access_target <target>`；`single_ref` 唯一索引保证不会出现两条绑定。
- `silphium access target add` 增加 `--ci <ci_key>`；usage 行在 `cmd/silphium/access.go:182` 的 `target add` 说明里补 `[--ci <cmdb ci key>]`。

### 6.3 `silphium mcp access`

- `accessMCPTools()`（`cmd/silphium/access_mcp.go:29`）中 `access_list_targets` 的 `inputSchema` 增加可选参数 `ci, project, env, kind, q`；`callAccessMCPTool`（同文件 :108）把非空参数拼到 `/api/access/targets?…` 查询串上。
- 说明文案 `accessMCPInstructions`（同文件 :27）追加一句：先 `cmdb_search` / `cmdb_context` 定位 CI 与已绑定的 target key，不要把全量 `access_list_targets` 当作默认入口。

---

## 七、`silphium mcp cmdb`（只读）

- `runMCP`（`cmd/silphium/mcp.go:22-36`）的 switch 增加 `case "cmdb": return runCMDBMCP(args[1:])`，usage 与 `main.go` 的 `silphium mcp` 帮助同步改为 `<kb|ops|access|cmdb>`。
- 新文件 `cmd/silphium/cmdb_mcp.go`：复用 `access_mcp.go` 的 HTTP 客户端模式（`--endpoint`、token / 配置解析与 `access mcp` 相同）。若抽取共享类型成本低，可把 `accessGatewayClient` 的通用部分抽为 `gatewayClient` 供两者共用；M1 不强求，允许先复制最小客户端。
- 协议与 `access_mcp.go` 一致：JSON-RPC over stdio，`initialize` / `tools/list` / `tools/call`；每个工具结果是一个 JSON 文本块。
- 工具（全部只读，无任何写工具，R10）：

| 工具 | 输入 | 输出 |
|---|---|---|
| `cmdb_search` | `{q?, type?, project?, env?, owner?, label?("k:v"), status?("active"\|"retired"\|"all"), limit?}` | `{items:[CISummary], truncated}` |
| `cmdb_get` | `{key}` | `{ci:CI, links:[{ref_kind, ref_key, role}]}`（不含邻居与文档正文） |
| `cmdb_neighbors` | `{key, depth?(1\|2), rel?, limit?}` | `Graph` |
| `cmdb_context` | `{key}` | `ContextPack` |

- 说明文案（`cmdbMCPInstructions`）：
  > Silphium CMDB（只读）。先用 `cmdb_search` 按服务名 / 环境 / 标签 / 负责人定位 CI，再用 `cmdb_context` 一次性拿到邻居、绑定的 access target 摘要与文档；拿到 target key 后再调用 `access_exec`。不要凭猜测拼 target key；CMDB 不返回任何凭据。

- 参数校验在 MCP 层做类型检查后原样透传给 GET 查询串；非法参数由 gateway 返回 400，MCP 包装为工具错误文本（与 `formatAccessMCPError` 同风格）。

---

## 八、CLI（`cmd/silphium/cmdb.go`）

与 `access` CLI 一致：全部经 gateway HTTP API；`main.go` 的 switch 增加 `case "cmdb": return runCMDB(args[1:])`。

```
silphium cmdb 参数:
  ci        list [--type <t>] [--project <p>] [--env <e>] [--owner <o>] [--status active|retired|all]
            show <key>
            add --key <key> --type <type> [--name <n>] [--project <p>] [--env <e>] [--owner <o>] [--label k=v]... [--attr k=v]...
            set <key> --rev <n> [--name <n>] [--project <p>] [--env <e>] [--owner <o>] [--label k=v]... [--attr k=v]...
            retire <key> --rev <n>
            restore <key> --rev <n>
  rel       add <from> <rel> <to> [--confidence <0..1>]
            list [--ci <key>] [--rel <rel>]
            rm <from> <rel> <to>
  link      add <ci> <access_target|doc> <ref> [--role <role>]
            list [--ci <key>] [--ref-kind <k>] [--ref <ref_key>]
            rm <ci> <ref_kind> <ref_key>
  search    <q> [--type <t>] [--project <p>] [--env <e>] [--owner <o>] [--label k:v] [--status active|retired|all] [--limit <n>] [--json]
  neighbors <key> [--depth 1|2] [--rel <rel>] [--json]
  context   <key> [--json]
  events    <key> [--limit 20] [--json]
  seed      [--apply] [--json]
```

- `--label` / `--attr` 可重复；`--attr` 值解析为 JSON 标量（数字 / 布尔），否则按字符串。
- `seed` 默认 dry-run，输出表头 `ACTION\tCI\tTARGET\tREASON`（`create` / `link` / `skip`）；`--apply` 后输出汇总 `created_ci=N created_link=N skipped=N`。
- `context <key>` 的人类可读输出：CI 摘要、`TARGETS`（key / kind / address:port / enabled）、`DOCS`（doc id / title / role）、`NEIGHBORS`（edge 列表）、`EVENTS`（最近几条）。
- `--json` 输出原始响应体，便于脚本与验收。

---

## 九、兼容、迁移与回滚

- **schema**：纯增量文件 `0031_cmdb.surql`，`ApplySchema` 自动拾取；重复启动幂等（已验证两遍应用）。现有表零改动。
- **数据迁移**：无。`seed` 是显式、可预览、可重复的操作，不是启动时自动迁移。
- **API 兼容**：`/api/access/targets` 的 GET 响应结构、POST 原有字段都不变；新查询参数与 `ci_key` 均可选。MCP `access_list_targets` 只增可选参数。
- **回滚**：回退代码即可；`cmdb_*` 表留着不读无副作用。若需彻底清理，`REMOVE TABLE cmdb_ci, cmdb_rel, cmdb_link, cmdb_event` 由人手工执行（不提供 API）。
- **未跟踪脚本**：仓库里现有的 `scripts/ct-gate-run.py`、`scripts/ct-gate-semgrep.yaml` 与本设计无关，保持不动。

---

## 十、M2 / M3 预留（只定接口，不实现）

### 10.1 M2：只读发现

`schema/0032_cmdb_obs.surql` 草案（**未验证**，M2 开工时先跑集成测试确认 `value` 字段类型）：

```surql
USE NS silphium DB main;

DEFINE TABLE IF NOT EXISTS cmdb_obs SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS ci_key ON cmdb_obs TYPE string;
DEFINE FIELD IF NOT EXISTS collector ON cmdb_obs TYPE string;
DEFINE FIELD IF NOT EXISTS field ON cmdb_obs TYPE string;
DEFINE FIELD IF NOT EXISTS value ON cmdb_obs TYPE object FLEXIBLE DEFAULT {};
DEFINE FIELD IF NOT EXISTS session_key ON cmdb_obs TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS observed_at ON cmdb_obs TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS cmdb_obs_ci_field ON cmdb_obs FIELDS ci_key, field, observed_at;
```

Go 侧接口：

```go
type Observation struct {
    CIKey, Collector, Field string
    Value                   any
    SessionKey              string // access_session.key，采集留痕
}

// ReadOnlyExec 由 gateway 用 access.Service.Exec(effect=read) 适配。
type ReadOnlyExec interface {
    ExecRead(ctx context.Context, targetKey string, argv []string, timeoutSec int) (stdout, sessionKey string, err error)
}

type Collector interface {
    Kind() string // "host" | "database" | "kubernetes"
    Collect(ctx context.Context, t TargetInfo, exec ReadOnlyExec) ([]Observation, []RelInput, error)
}
```

规则：发现只以 `effect=read` 调用 access，每条采集命令都落在 `access_session` 里；`source=discovered` 的关系 `confidence ≤ 0.9`；发现不修改 manual CI 的字段与关系，与人工值不一致时写 `cmdb_event{kind:"drift_detected"}`；`silphium cmdb discover` / `drift` 的 CLI 与 MCP 写工具（若开放）在 M2 再定。

### 10.2 M3：根因排查输入

只约定取数面，不建表：

| 输入 | 来源 | 过滤 |
|---|---|---|
| 拓扑 | `Neighbors(ci, Depth 2)` | —— |
| 变更 | `cmdb_event` | `[since, until]`，按 CI 或邻居集合 |
| 访问会话 | `access_session` | `target_key ∈ 绑定 target` 且 `created_at ∈ 窗口`（`access_session_target` / `access_session_created_at` 索引已存在） |
| 运维证据 | `ops_run` / `ops_evidence` | 按 `project + env`（`ops_profile`）与时间窗 |
| 文档 | `cmdb_link` → `doc` | role 为 `runbook` / `postmortem` |

输出结构预留 `TimelineEntry{At, Kind, Ref, CIKey, Summary}`，由 M3 的排查流程填充。

---

## 十一、测试计划

### 11.1 单元测试（无数据库）

- `validate_test.go`：key 正则边界（长度 2 / 64 / 65、非法字符、大写）；type / rel / ref_kind 白名单；attrs 拒绝嵌套对象与数组；label 键值规则；patch 不可含 key/type/source。
- `seed_test.go`：`proposeSeed` 对 ssh / db / k8s / 未知 kind / 超长 key 的映射与跳过原因；输入乱序时输出稳定。
- `neighbors` 的 BFS 在假 `Store` 接口（或把 BFS 抽为接收 `listRels` 函数的纯函数）上测：depth 1 / 2、rel 过滤、环形图不重复、节点上限 / 边上限置 `truncated`。
- `context` 组装：`TargetSource` / `DocLookup` 为 nil 时的 `missing` 降级；事件条数上限 10。

### 11.2 集成测试（真 SurrealDB，沿用现有 `*_integration_test.go` 的跳过模式）

- `0031_cmdb.surql` 连续应用两遍无错；断言各表字段与索引存在（含 `single_ref` 计算字段）。
- 约束：type 非法被拒；rel 重复冲突；`access_target` 绑第二个 CI 冲突；doc 绑多个 CI 允许、重复冲突；CI key 重复冲突。
- CAS：`UpdateCI` 错误 rev → `ErrRevConflict` 且数据不变；成功 rev +1；无变化 patch 不增 rev、不写事件。
- `retire` / `restore` 与 R6：retired 后 `AddLink` / `AddRel` → `ErrRetired`；`RemoveRel` 仍可用。
- `Seed`：dry-run 零写入；`--apply` 两次后 `CreatedCIs=0, CreatedLinks=0`；对已存在的手工 CI 不覆盖。
- 事件：按 §4.10 的表逐类断言（含关系两端各一条）。
- 搜索：`q` 大小写 / 精确 key 优先 / label 等值 / status 过滤 / limit 与 truncated。
- 邻居：depth 1 与 2 的节点边集合、rel 过滤、上限截断。

### 11.3 Gateway 测试（`internal/gateway/cmdb_api_test.go`，仿 `access_api_test.go`）

- 各路由的状态码与 JSON 形状；错误映射 400 / 404 / 409。
- `/api/access/targets?ci=`：有绑定、无绑定、未知 CI（空列表）、与 `project/env/kind/q` 组合；无参数时响应与改动前逐字段一致。
- `POST /api/access/targets` 带 `ci_key`：CI 不存在时 target 不写入（404）；成功后存在 link；CI retired 时 409。

### 11.4 CLI / MCP 往返

- `cmdb_mcp_test.go`（仿 `access_mcp_test.go`）：`tools/list` 恰好 4 个只读工具；调用写工具名返回 unknown tool；4 个工具经 httptest gateway 正常往返；`access mcp` 的 `access_list_targets` 新参数透传。
- 验收 A1–A9 逐条手动或脚本走一遍，写进 M1 的验收记录。

### 11.5 质量门禁

`make check`（fmt-check + vet + test + lint）与覆盖率门槛；新增包的单测覆盖率目标 ≥ 70%（`validate` / `seed` / BFS / service 规则分支），集成测试不依赖是否本地起库。

---

## 十二、实现顺序

| 任务 | 产出 | 完成标志 |
|---|---|---|
| T1 | `schema/0031_cmdb.surql` + 约束集成测试 | 连跑两遍无错；§3.3 约束全部由 Go 测试复现 |
| T2 | `internal/cmdb` 的 `types.go` `errors.go` `validate.go` + 单测 | `validate_test` 全绿 |
| T3 | `store.go`（CRUD、CAS、唯一冲突映射、事件） | 集成测试通过 |
| T4 | `service.go` + `seed.go`（CI / Rel / Link / Search / Neighbors / Context / Events / Seed） | 服务集成测试与 BFS / seed 单测通过 |
| T5 | `gateway/cmdb_api.go` + `Server.SetCMDB` + 装配（`TargetSource` / `DocLookup` 适配器） | handler 测试通过；A1–A2、A5–A8 可走 |
| T6 | `cmd/silphium/cmdb.go` CLI + `main.go` 路由 | `silphium cmdb …` 全命令可用，`--json` 输出正确 |
| T7 | access 集成：targets 过滤、`ci_key`、`access target add --ci`、MCP 参数与文案 | A3 通过；旧行为回归通过 |
| T8 | `cmd/silphium/cmdb_mcp.go` + `mcp.go` 路由 | A9 通过 |
| T9 | 文档：`AGENTS.md` 架构要点（CMDB 一条）、README / 帮助文本；发版时 `docs/CHANGELOG.md` 0.8.0 条目 | 与仓库既有文档风格一致 |
| T10 | （P1）Web `/ui/cmdb` 只读页 | 可浏览、搜索、看详情 |
| T11 | 验收 A1–A9 全量走查 | 记录附在 0.8.0 发布说明或 `docs/cmdb/` 下 |

T1–T4 不依赖 gateway，可与 T5–T8 的接口定义并行；T7 只碰 `access_api.go` / `access_mcp.go` / `access.go` 的参数层，冲突面小。

---

## 十三、风险与待确认项

| 编号 | 风险 / 未知 | 应对 |
|---|---|---|
| K1 | 并发下 `UpdateCI` 的 CAS 语义依赖 Go SDK 下单语句 UPDATE 的原子性（CLI 模式已验证语句形状） | T1 / T3 的并发集成测试（两个 goroutine 同 rev）确认；失败则退回 `store/context_lock.go` 的 `BEGIN…THROW…COMMIT` 模式（该模式已在压缩生命周期中实测） |
| K2 | `POST /api/access/targets` 带 `ci_key` 时 target 与 link 不是原子写 | 先校验 CI 再写 target；link 失败返回带 target key 的错误提示人工补链；`single_ref` 保证不会出现重复绑定 |
| K3 | 事件追加在主操作之后，极端情况下可能丢失审计 | 同步写入；失败时响应带 `warning` 并记日志；T3 断言正常路径必落库 |
| K4 | 种子 key 规则（`host:<target.key>`）可能与已存在的手工 CI 撞名，seed 会把它当作"已存在"并直接绑 link | dry-run 默认、输出中显示 `ExistingCI`；碰撞时人工先改名或跳过该 target |
| K5 | `INSERT IGNORE` 的"返回空数组"在 Go SDK 解码下需要确认（CLI 已验证返回 `[]`） | T3 集成测试覆盖；若 SDK 行为不同，改为"先 `GetCI` 再 `CREATE`，冲突视为已存在" |
| K6 | `labels` / `attrs` 的语义（整表替换）容易被误用为局部更新 | CLI 文档写明替换语义；`set` 前先 `show` 当前值（与 kb 的 rev 口径一致） |
| K7 | `doc` 引用的记录 id（`doc:<随机>`）在文档被重建后会失效 | R8 / Q5：不校验存在，context 标 `Missing: true`；M3 前再评估是否需要稳定 doc key |
| K8 | 搜索在 CI 数量增长后 `CONTAINS` 变慢 | 当前规模（数百）足够；M2 前按调研项评估 FULLTEXT |
| K9 | `project` / `env` 三处口径（access 字符串、ops 字符串、kb `record<project>`）未收敛 | 本设计统一取 access / ops 的字符串口径（Q1）；收敛留给后续迁移，不在 M1 做 |

---

## 十四、CMDB 密钥（`cmdb_secret`，0.10.0）

M1 的「不存凭据」在 0.10.0 放宽为：**值可以封存进 CMDB 的独立表，但只以引用形式被绑定到该 CI 的 access target 使用**。PRD 的 G5 / 非目标 / R11 / R13 / F14 与验收 A10–A11 已同步修订。

### 14.1 安全边界

- 值不进提示词、MCP、命令行参数、日志、事件、导出：CLI 只接受交互式 TTY 明文输入（明文显示便于核对，两次，需一致）或 `--from-stdin`，**没有 `--value`**；模型可达的 HTTP 接口只返回元数据（`name / kind / fingerprint / rev` 与时间戳），没有 MCP 工具。
- 主密钥复用 access 的本地主密钥（`~/.silphium/access/master.key`，0600；或 `SILPHIUM_ACCESS_MASTER_KEY`）。`cmdb` 不 import `access`，由 gateway 注入 `cmdb.Options.SecretKey`；取不到主密钥时只禁用密钥读写，CMDB 其余功能照常。
- 加密：AES-256-GCM。加密子钥 = HKDF-SHA256(masterKey, info `silphium-cmdb-secret-seal-v1`)，AAD = `ci_key + "\x00" + name`（密文行被搬移到别的条目即解不开）；指纹 = HMAC-SHA256(另一派生子钥 `silphium-cmdb-secret-fingerprint-v1`, 值) 取前 16 位十六进制，用于核对是否轮换。`sealed` 存 `base64(nonce || ciphertext)`，每次写入随机 nonce。
- 诚实边界：主密钥与数据库在同一台机器上，本方案防的是数据库文件 / 备份 / 导出 / 日志里的明文，以及模型或普通 API 调用方读不到值；防不了同机同时拿到主密钥与库文件的人，也防不了能直接在本机跑 shell 的 agent 绕过 TTY 限制。交互式输入按设计明文回显，值会留在终端回滚区 / 录屏里；在意时改用 `--from-stdin`（如从密码管理器管道喂入）。
- 授权模型仍然只有 access：能否读某条密钥 = 是否有绑定到该 CI 的 `access_target`。不新增逐条密钥的授权规则。

### 14.2 Schema（`schema/0032_cmdb_secret.surql`）

`cmdb_secret`（SCHEMAFULL）：`ci_key`、`name`、`kind`（`password` / `token` / `ssh_key` / `kubeconfig`）、`sealed`、`fingerprint`、`rev`、`created_at/by`、`updated_at/by`；唯一索引 `(ci_key, name)`。增量且幂等，不动既有表。

### 14.3 `internal/cmdb`

| 文件 | 内容 |
|---|---|
| `secret.go` | 常量（`SecretRefScheme="cmdb://"`、`SecretKind*`、`EventSecretAdded/Rotated/Deleted/Used`、`MaxSecretValueBytes=64KiB`）、`ParseSecretRef`、`sealSecretValue` / `openSecretValue` / `secretFingerprint`（HKDF + AES-GCM + HMAC） |
| `secret_store.go` | `CreateSecret` `GetSecretSealed` `UpdateSecretSealed` `ListSecrets` `DeleteSecret`（元数据行与 `sealed` 行分离解码） |
| `secret_service.go` | `SetSecret`（新增 / 轮换，写 `secret_added` / `secret_rotated`）、`ListSecrets`、`DeleteSecret`（`secret_deleted`）、`ResolveSecret`、`ResolveSecretForTarget`、`ResolveSecretForFeature` |

- 事件 detail 只有 `name / kind / fingerprint / rev`（`secret_used` 另加 `target`），从不含值或 `sealed`。
- `ResolveSecretForTarget(ctx, ciKey, name, targetKey)`：先查 `cmdb_link` 是否存在 `(ci_key=ciKey, ref_kind=access_target, ref_key=targetKey)`；不存在直接 `ErrSecretUnavailable`（与“密钥名不存在”在绑定前不可区分——绑定前不泄露条目是否存在；绑定后的不存在为 `ErrNotFound`）；解开后追加一条 `secret_used` 事件（actor `unattributed`）。
- `ResolveSecretForFeature(ctx, ciKey, name, feature)`：gateway 功能路径（当前只有百炼用量）。不查 `cmdb_link`；`feature` 必填（空为 `ErrSecretUnavailable`），解开后追加 `secret_used` 事件，`target` 记 `gateway:<feature>`；条目不存在仍为 `ErrNotFound`，无主密钥仍为 `ErrSecretUnavailable`。授权来自运维显式写入 gateway 配置的 `cmdb://` 引用本身，不新增授权面。
- `errors.go` 新增 `ErrSecretUnavailable`；gateway 将其映射为 503 `kind=secret_unavailable`。

### 14.4 Gateway HTTP API（`internal/gateway/cmdb_secret_api.go`）

| Method | Path | 请求 | 响应 |
|---|---|---|---|
| GET | `/api/cmdb/cis/{key}/secrets` | —— | `{items:[SecretMeta]}`（无 `sealed`、无明文） |
| POST | `/api/cmdb/cis/{key}/secrets` | `{name, kind?, value}`，body 上限 `MaxSecretValueBytes + 8 KiB` | `201 {secret:SecretMeta, warning?}`；已有同名即轮换 |
| DELETE | `/api/cmdb/cis/{key}/secrets/{name}` | —— | `{ok:true, warning?}` |

未知 CI 为 404；未配置主密钥为 503 `secret_unavailable`；方法不匹配时对 `/api/cmdb/cis/{key}/secrets` 与 `.../secrets/{name}` 返回 405。页面与 MCP 没有写密钥的入口。

### 14.5 CLI（`cmd/silphium/cmdb_secret.go`）

- `silphium cmdb secret set <ci-key> <name> [--kind password|token|ssh_key|kubeconfig] [--from-stdin]`：默认在交互式终端里明文显示输入两次（终端回显，便于核对；`readCMDBSecretInteractive` 自身只打提示、不打印也不屏蔽值）、不一致拒写；值按单行读取，为空或超 64 KiB 拒写，多行内容（如 kubeconfig）用 `--from-stdin`；非 TTY 且未带 `--from-stdin` 直接报错；`--value` 未定义。
- `silphium cmdb secret ls <ci-key> [--json]`；`silphium cmdb secret rm <ci-key> <name>`。
- 回执只打印 `name / kind / fingerprint / rev`。

### 14.6 access 运行时解析（`cmdb://<ci-key>/<name>`）

- `internal/access/secret.go`：新增 `CMDBSecretResolver func(ctx, ciKey, name, targetKey) (string, error)`、`IsCMDBSecretRef`、`SecretProvider.SetCMDBResolver`、`SecretProvider.ResolveForTarget`。`Resolve(ref)` 不带 target，遇到 `cmdb://` 一律 `ErrSecretUnavailable`；`ResolveForTarget` 校验引用形状（`cmdb://<ci-key>/<name>`，`name` 同 `^[a-z][a-z0-9_]{0,47}$`）、要求非空 target、要求已设置 resolver，再交由 resolver（由 cmdb 做绑定校验）。解出的值按既有规则映射为 `SecretMaterial`（密码 / token / PEM 私钥 / kubeconfig），`String()` / `GoString()` 仍为 `[REDACTED]`，并进入会话脱敏列表。
- `internal/access/service.go`：两处解析（跳板机网关密钥、目标账号密钥）改用 `ResolveForTarget(ctx, ref, target.Key)`；新增 `Service.SetCMDBSecretResolver`。跳板机密钥也按“本次要访问的 target”判定绑定。
- `internal/access/store.go`：account 与 gateway 的 `secret_ref` 校验接受 `cmdb://` 前缀（形状在解析时校验）。
- `cmd/silphium/access.go`：`--secret-ref` 校验与 usage 文案接受 `cmdb://`。
- `cmd/silphium/gateway.go`：`attachCMDB` 返回 `*cmdb.Service` 后，若 access 已装配，注入 `accessSvc.SetCMDBSecretResolver(cmdbSvc.ResolveSecretForTarget)`。未启用 CMDB 或主密钥缺失时 resolver 仍存在但解析返回 `ErrSecretUnavailable`，access 其余 `secret_ref` 方案不受影响。
- 未做：`ops` profile 的 `secret_refs` 仍只认 `env://` 等既有方案（`cmdb://` 会被其校验拒绝）；`reveal` 明文回显命令、Web 表单、逐条密钥授权、主密钥轮换时重加密。

### 14.7 百炼用量密钥（`gateway.bailian_usage_secret_ref` / `provider.usage_secret_ref`）

- `internal/service/config.go`：`GatewayConfig.BailianUsageSecretRef`（TOML `bailian_usage_secret_ref`，位于 `Providers` 之前）与 `ProviderConfig.UsageSecretRef`（TOML `usage_secret_ref`，`Normalized` 去空白）；`Validate` 非空时都要求 `cmdb.ParseSecretRef` 通过（必须是 `cmdb://<ci-key>/<name>`，错误分别为 `gateway.bailian_usage_secret_ref must be …` 与 `gateway.providers[i] (<name>): usage_secret_ref must be …`）。厂商级引用只对该厂商的用量查询生效，优先于网关默认；网关默认留给未单独配置的厂商（单百炼账户场景）。
- `internal/gateway/bailian_usage.go`：`bailianUsageFetcher` 增加请求级字段 `secretRef` / `resolveSecret`。配置了生效引用时 `loadCredentials` 只走 CMDB：解析引用 → `resolveSecret(ctx, ciKey, name, "bailian_usage")` → `parseAliyunAccessKeyPair`（接受 `AccessKeyId,AccessKeySecret`、空白/换行分隔、或 JSON `access_key_id / access_key_secret`，错误不回显值）→ 每次查询都用 `GenerateCLIAccessToken` 现换控制台 token（`accessToken` 留空，不读缓存 bl / OAuth token、环境变量或 `~/.aliyun`）。未配置时保持原有凭据顺序（含 14.0 之后的 OAuth 会话读取）。引用无效、reader 未注入、解析失败或格式错误都直接报错，不静默回退；缺少凭据与 `Team.NotAuthorised` 的错误文案会指出 `bailian_usage_secret_ref` / `usage_secret_ref` 与 `bl workspace init --yes`。
- `internal/gateway/providers_api.go`：`handleProviderUsage` 每次按当前配置复制一份 fetcher，`secretRef` 取 `provider.UsageSecretRef`，为空再取 `cfg.Gateway.BailianUsageSecretRef`；再填 `Server.bailianUsageSecretReader`，共享 fetcher 只读。`providerAPIView` 暴露 `usage_secret_ref`，`gatewayAPIView` 暴露 `bailian_usage_secret_ref`（都是引用元数据，不含密钥值）；`POST/PUT /api/providers` 接受 `usage_secret_ref`（指针字段：省略保留原值、空串清空、非法引用 400）。`cmd/silphium/gateway.go` 在 `attachCMDB` 后注入 `cmdbSvc.ResolveSecretForFeature`（`Server.SetBailianUsageSecretReader`）；`silphium gateway providers set --usage-secret-ref` 写该字段（空值清空），`providers list` 打印已配置的引用。
- Web：`web/src/components/ProviderModal.tsx` 在识别为百炼 Token Plan / Coding Plan 或编辑已有百炼用量厂商时渲染 `#bailian-usage-guide`「百炼用量查询配置」：状态徽标（未配置 / 网关默认 / 本厂商引用）、三步清单（`bl workspace init --yes`、`silphium cmdb secret set`、引用配置）、`#p-usage-secret-ref` 输入框（只填 `cmdb://` 引用）；`web/src/pages/ModelsPage.tsx` 传入 `gateway.bailian_usage_secret_ref`，用量条失败时的提示指向该清单。配置步骤写入 `docs/readme/src/{zh,en}.md`（`### 百炼 Token Plan / Coding Plan 用量配置`）。

### 14.8 测试与验证

- 无库单测：`TestSealOpenRoundTrip`、`TestOpenSecretFailsClosed`、`TestParseSecretRef*`（`internal/cmdb/secret_test.go`）；`TestSecretProviderCMDBRef`、`TestCMDBSecretRefAcceptedByValidation`（`internal/access/secret_test.go`）。
- Gateway：`internal/gateway/cmdb_secret_api_test.go`、`cmdb_api_test.go`（只回元数据、405、503、未知 CI）；`bailian_usage_test.go` 的 `TestBailianUsageFetchUsesCMDBSecretRef`（忽略缓存 bl token、每次现换 token、AK 来自密钥）、`TestBailianUsageFetchSecretRefErrors`（坏引用 / 未注入 reader / 解析失败 / 格式错误且不回显值）、`TestParseAliyunAccessKeyPair`、`TestBailianUsageHandlerUsesCMDBSecretRef`（配置引用 + reader 注入的端到端 handler）、`TestBailianUsageHandlerProviderSecretRefOverridesGateway`（厂商 `usage_secret_ref` 覆盖网关默认，未配置的厂商回退网关默认，各自用对应 AK 换 token）。
- `internal/gateway/providers_api_test.go`：`TestProviderAPIUsageSecretRefAndGatewayDefault`（列表返回 `gateway.bailian_usage_secret_ref` 与 `usage_secret_ref`，更新省略保留、空串清空、非法 400 且不落盘）。
- `internal/service/config_test.go`：`TestGatewayConfigValidateBailianUsageSecretRef`（合法 / 非法引用、TOML 往返）、`TestGatewayConfigValidateProviderUsageSecretRef`（厂商级引用合法 / 非法、`Normalized` 去空白、TOML 往返）。
- CLI：`TestCMDBSecretCLI`、`TestCMDBSecretInteractivePlaintextPrompts`（`cmd/silphium/cmdb_secret_cli_test.go`：明文提示、两次一致 / 不一致 / 为空 / 未读到输入 / 超限 / 恰好 64 KiB / 保留空格）、`TestValidateAccessSecretRefAcceptsCMDB`、`TestGatewayProvidersCLIUsageSecretRef`（`--usage-secret-ref` 写入 / 非法拒绝且不改动 / 空值清空）。
- 真库集成：`TestCMDBSecretLifecycleIntegration`（写入 / 轮换 / 删除 / 行搬移拒解 / 导出与事件无明文）、`TestCMDBSecretTargetScopeIntegration`（未绑定 target 拒绝、绑定后解析成功、其它 target 仍拒绝、`secret_used` 仅元数据、解绑后再次拒绝）、`TestCMDBSecretFeatureScopeIntegration`（免绑定解析、`feature` 必填、缺条目 `ErrNotFound`、`secret_used` target 为 `gateway:bailian_usage` 且无明文），`SILPHIUM_TEST_ENDPOINT=ws://127.0.0.1:20180 go test ./internal/cmdb/ -run TestCMDBSecret -count=1 -v`。
- access 端到端：`TestAccessServiceCMDBSecretRef`（`internal/access/cmdb_secret_integration_test.go`，真库 + 测试 SSH 服务器：未注入 resolver 拒连；注入后 `cmdb://` 引用按 target 解析成功、认证通过、输出脱敏；resolver 拒绝的 target 在拨号前 `ErrSecretUnavailable`）。
- 隔离实验室走查记录见 `docs/cmdb/acceptance-0.10.0.md`。
