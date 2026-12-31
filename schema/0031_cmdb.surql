-- 0031: CMDB ledger — configuration items, typed relations, links to external
-- objects (access targets, kb docs; ops_* reserved), and an append-only event log.
--
-- Additive and idempotent: startup applies this file on every boot through
-- store.ApplySchema. No existing table is altered; access / ops / kb are untouched.

-- cmdb_ci -------------------------------------------------------------------
DEFINE TABLE IF NOT EXISTS cmdb_ci SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON cmdb_ci TYPE string;
DEFINE FIELD IF NOT EXISTS type ON cmdb_ci TYPE string ASSERT $value INSIDE ['service', 'host', 'database', 'kube_cluster', 'kube_namespace', 'workload', 'domain'];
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
-- "<ref_kind>:<ref_key>" otherwise, so the UNIQUE index allows many doc rows
-- but at most one CI per access_target / ops_profile / ops_playbook.
DEFINE TABLE IF NOT EXISTS cmdb_link SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS ci_key ON cmdb_link TYPE string;
DEFINE FIELD IF NOT EXISTS ref_kind ON cmdb_link TYPE string ASSERT $value INSIDE ['access_target', 'doc', 'ops_profile', 'ops_playbook'];
DEFINE FIELD IF NOT EXISTS ref_key ON cmdb_link TYPE string;
DEFINE FIELD IF NOT EXISTS role ON cmdb_link TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS source ON cmdb_link TYPE string DEFAULT 'manual' ASSERT $value INSIDE ['manual', 'imported'];
DEFINE FIELD IF NOT EXISTS single_ref ON cmdb_link TYPE option<string> VALUE IF $this.ref_kind = 'doc' THEN NONE ELSE $this.ref_kind + ':' + $this.ref_key END;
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
