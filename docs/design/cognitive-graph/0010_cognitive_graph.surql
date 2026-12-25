-- silphium schema migration 0010 — 认知图谱（cognitive graph）
--
-- 状态：设计草案，尚未嵌入 schema/ 目录。启用前需要先修复与 0001 的关系表命名冲突，
-- 并补上实际读写这些表的 Go 代码；当前不要直接放入 schema/。
--
-- 目的：把「文本反思」换成「可计算的结构」。文本只能被读，不能被约束；
-- 图可以被遍历、被前置校验、被权重调整。这一层才是决策能被验证的地方。
--
-- 设计原则（与 0001 / 0006 一致）：
--   1. 每条语句幂等：IF NOT EXISTS 对已存在的定义静默跳过。
--   2. 一个字段只能挂一个 FULLTEXT analyzer，中英混排统一走 zh。
--   3. 关系表 IN/OUT 各只能指一个表，所以按对象拆表。
--   4. surf CLI 按行走 stdin：一条语句必须在一行内，跨行会被当成两条执行。
--
-- 四类节点 + 四类边，构成一个「强化 / 抑制」网络：
--
--    situation ──applies_to──▶ decision ──produces──▶ outcome ──▶ task_run
--        ▲                        │
--        │                     requires
--        │                        ▼
--     refines                 evidence
--
--   边带权重 w ∈ [-1, 1]：正=强化（做了有用），负=抑制（做了有害）。
--   权重由 outcome 的终态驱动，不由模型自述驱动。

USE NS silphium DB main;

-- ─────────────────────────────── 节点 ───────────────────────────────

-- situation：一次「遇到什么情况」的快照。fingerprint 是稳定摘要，
-- 把多次相同情境折叠到同一节点——这是「条件反射」的物理基础：
-- 同一情境反复出现，指向同一批决策，权重不断累积。
DEFINE TABLE IF NOT EXISTS situation SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS fingerprint ON situation TYPE string;
DEFINE FIELD IF NOT EXISTS summary ON situation TYPE string;
DEFINE FIELD IF NOT EXISTS project ON situation TYPE option<string>;
DEFINE FIELD IF NOT EXISTS created_at ON situation TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS situation_fingerprint ON situation FIELDS fingerprint UNIQUE;
DEFINE INDEX IF NOT EXISTS situation_ft ON situation FIELDS summary FULLTEXT ANALYZER zh BM25;

-- decision：一次「在这种情况下选择了什么」。kind 与 plan 的三类决策对应：
-- select（注入什么/预算）、constrain（哪些动作先问）、terminate（何时算做完）。
-- confidence 是决策路径的置信度，不是记忆的 importance。
DEFINE TABLE IF NOT EXISTS decision SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS kind ON decision TYPE string ASSERT $value INSIDE ['select', 'constrain', 'terminate'];
DEFINE FIELD IF NOT EXISTS action ON decision TYPE string;
DEFINE FIELD IF NOT EXISTS rationale ON decision TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS confidence ON decision TYPE float DEFAULT 0.5 ASSERT $value >= 0.0 AND $value <= 1.0;
DEFINE FIELD IF NOT EXISTS support ON decision TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS refute ON decision TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS status ON decision TYPE string DEFAULT 'active' ASSERT $value INSIDE ['active', 'dormant', 'retired'];
DEFINE FIELD IF NOT EXISTS created_at ON decision TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON decision TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS decision_kind ON decision FIELDS kind;
DEFINE INDEX IF NOT EXISTS decision_action_ft ON decision FIELDS action FULLTEXT ANALYZER zh BM25;

-- evidence：一条前置证据，是「硬约束」的载体。决策触发前必须满足，
-- 不满足就不触发——而不是提示模型「最好看看」。
DEFINE TABLE IF NOT EXISTS evidence SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS kind ON evidence TYPE string ASSERT $value INSIDE ['test_pass', 'file_exists', 'human_confirm', 'observation'];
DEFINE FIELD IF NOT EXISTS command ON evidence TYPE option<string>;
DEFINE FIELD IF NOT EXISTS path ON evidence TYPE option<string>;
DEFINE FIELD IF NOT EXISTS statement ON evidence TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS verified_at ON evidence TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS created_at ON evidence TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS evidence_kind ON evidence FIELDS kind;

-- outcome：一次执行的真实结果。不复制 task_run.status，只指向它——
-- 终态只有一个真相来源，图只做索引。
DEFINE TABLE IF NOT EXISTS outcome SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS task_run ON outcome TYPE record<task_run>;
DEFINE FIELD IF NOT EXISTS verdict ON outcome TYPE string ASSERT $value INSIDE ['success', 'failure', 'aborted', 'unknown'];
DEFINE FIELD IF NOT EXISTS evidence_seen ON outcome TYPE array<record<evidence>> DEFAULT [];
DEFINE FIELD IF NOT EXISTS summary ON outcome TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON outcome TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS outcome_task_run ON outcome FIELDS task_run;
DEFINE INDEX IF NOT EXISTS outcome_verdict ON outcome FIELDS verdict;

-- ─────────────────────────────── 边 ───────────────────────────────
-- 所有带权边共用同一语义：w ∈ [-1, 1]
--   w > 0 强化：这条路径导致过成功，下次更容易触发
--   w < 0 抑制：这条路径导致过失败，下次更难触发
--   w = 0 中性 / 未验证
-- 用同一区间而不是各自定义，因为决策时要比较不同进边的总权重。

DEFINE TABLE IF NOT EXISTS applies_to TYPE RELATION IN situation OUT decision SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS weight ON applies_to TYPE float DEFAULT 0.0 ASSERT $value >= -1.0 AND $value <= 1.0;
DEFINE FIELD IF NOT EXISTS hits ON applies_to TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS last_hit_at ON applies_to TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS created_at ON applies_to TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS applies_to_weight ON applies_to FIELDS weight;

-- requires：decision → evidence。hard = true 时，证据未验证则该决策不可触发。
DEFINE TABLE IF NOT EXISTS requires TYPE RELATION IN decision OUT evidence SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS hard ON requires TYPE bool DEFAULT true;
DEFINE FIELD IF NOT EXISTS weight ON requires TYPE float DEFAULT 0.0 ASSERT $value >= -1.0 AND $value <= 1.0;
DEFINE FIELD IF NOT EXISTS created_at ON requires TYPE datetime DEFAULT time::now();

-- produces：decision → outcome。verdict 由 outcome 决定，不由模型说。
DEFINE TABLE IF NOT EXISTS produces TYPE RELATION IN decision OUT outcome SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS weight ON produces TYPE float DEFAULT 0.0 ASSERT $value >= -1.0 AND $value <= 1.0;
DEFINE FIELD IF NOT EXISTS created_at ON produces TYPE datetime DEFAULT time::now();

-- outcome_from_turn：outcome → turn。把图与对话原文连起来，保证每个结论能回到原话。
-- 原名 derived_from 与 0001 中 memory → turn 的关系表冲突，故改用独立表名。
DEFINE TABLE IF NOT EXISTS outcome_from_turn TYPE RELATION IN outcome OUT turn SCHEMAFULL;

-- refines：situation → decision。更具体的情境收窄更泛的决策。
DEFINE TABLE IF NOT EXISTS refines TYPE RELATION IN situation OUT decision SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS weight ON refines TYPE float DEFAULT 0.0 ASSERT $value >= -1.0 AND $value <= 1.0;
