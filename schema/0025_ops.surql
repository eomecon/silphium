-- 0025: ops orchestration ledger — capability contracts, environment
-- bindings, playbook versions, runs, gates, evidence, events, and locks.
--
-- All definitions are additive and idempotent: startup applies this file on
-- every boot through store.ApplySchema. Confirmed playbook versions, runs,
-- evidence and events are never physically deleted; status changes and events
-- carry the audit trail.

USE NS silphium DB main;

-- ops_capability ------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_capability SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON ops_capability TYPE string;
DEFINE FIELD IF NOT EXISTS version ON ops_capability TYPE int;
DEFINE FIELD IF NOT EXISTS name ON ops_capability TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS description ON ops_capability TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS input_schema ON ops_capability TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS output_schema ON ops_capability TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS effect ON ops_capability TYPE string ASSERT $value INSIDE ['read', 'write', 'destructive'];
DEFINE FIELD IF NOT EXISTS risk ON ops_capability TYPE string DEFAULT 'low';
DEFINE FIELD IF NOT EXISTS idempotent ON ops_capability TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS timeout_sec ON ops_capability TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS docs ON ops_capability TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS source_skill ON ops_capability TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS package_hash ON ops_capability TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON ops_capability TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON ops_capability TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS ops_capability_key_version ON ops_capability FIELDS key, version UNIQUE;

-- ops_adapter ---------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_adapter SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON ops_adapter TYPE string;
DEFINE FIELD IF NOT EXISTS version ON ops_adapter TYPE int;
DEFINE FIELD IF NOT EXISTS capability ON ops_adapter TYPE string;
DEFINE FIELD IF NOT EXISTS capability_version ON ops_adapter TYPE int;
DEFINE FIELD IF NOT EXISTS kind ON ops_adapter TYPE string ASSERT $value INSIDE ['cli', 'http'];
DEFINE FIELD IF NOT EXISTS command ON ops_adapter TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS args_template ON ops_adapter TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS url ON ops_adapter TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS method ON ops_adapter TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS headers_ref ON ops_adapter TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS env_allowlist ON ops_adapter TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS workdir ON ops_adapter TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS mounts ON ops_adapter TYPE option<array<object>> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS network ON ops_adapter TYPE string DEFAULT 'none';
DEFINE FIELD IF NOT EXISTS image ON ops_adapter TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS timeout_sec ON ops_adapter TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS max_output_bytes ON ops_adapter TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS source_skill ON ops_adapter TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS package_path ON ops_adapter TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS package_hash ON ops_adapter TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON ops_adapter TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON ops_adapter TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS ops_adapter_key_version ON ops_adapter FIELDS key, version UNIQUE;
DEFINE INDEX IF NOT EXISTS ops_adapter_capability ON ops_adapter FIELDS capability, capability_version;

-- ops_profile ---------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_profile SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON ops_profile TYPE string;
DEFINE FIELD IF NOT EXISTS project ON ops_profile TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS env ON ops_profile TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS bindings ON ops_profile TYPE option<array<object>> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS vars ON ops_profile TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS secret_refs ON ops_profile TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS policy ON ops_profile TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS rev ON ops_profile TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS created_at ON ops_profile TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON ops_profile TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS updated_at ON ops_profile TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_by ON ops_profile TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS ops_profile_key ON ops_profile FIELDS key UNIQUE;

-- ops_playbook --------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_playbook SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON ops_playbook TYPE string;
DEFINE FIELD IF NOT EXISTS name ON ops_playbook TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS description ON ops_playbook TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS rev ON ops_playbook TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS created_at ON ops_playbook TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON ops_playbook TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS updated_at ON ops_playbook TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_by ON ops_playbook TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS ops_playbook_key ON ops_playbook FIELDS key UNIQUE;

-- ops_playbook_version ------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_playbook_version SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS playbook_key ON ops_playbook_version TYPE string;
DEFINE FIELD IF NOT EXISTS version ON ops_playbook_version TYPE int;
DEFINE FIELD IF NOT EXISTS status ON ops_playbook_version TYPE string DEFAULT 'draft' ASSERT $value INSIDE ['draft', 'confirmed', 'retired'];
DEFINE FIELD IF NOT EXISTS definition ON ops_playbook_version TYPE object FLEXIBLE;
DEFINE FIELD IF NOT EXISTS content_hash ON ops_playbook_version TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS validation_summary ON ops_playbook_version TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS confirmed_at ON ops_playbook_version TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS confirmed_by ON ops_playbook_version TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS rev ON ops_playbook_version TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS created_at ON ops_playbook_version TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS created_by ON ops_playbook_version TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS ops_playbook_version_key_version ON ops_playbook_version FIELDS playbook_key, version UNIQUE;
DEFINE INDEX IF NOT EXISTS ops_playbook_version_status ON ops_playbook_version FIELDS playbook_key, status;

-- ops_run -------------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_run SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS playbook_key ON ops_run TYPE string;
DEFINE FIELD IF NOT EXISTS playbook_version ON ops_run TYPE int;
DEFINE FIELD IF NOT EXISTS profile_key ON ops_run TYPE string;
DEFINE FIELD IF NOT EXISTS profile_snapshot ON ops_run TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS params ON ops_run TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS status ON ops_run TYPE string DEFAULT 'running' ASSERT $value INSIDE ['running', 'waiting_gate', 'interrupted', 'succeeded', 'failed', 'rolled_back', 'cancelled'];
DEFINE FIELD IF NOT EXISTS idempotency_key ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS target_key ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS current_step ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS failure_step ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS cancel_reason ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS summary ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS started_at ON ops_run TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON ops_run TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS ended_at ON ops_run TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS session_id ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS turn_id ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS bot_key ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS work_item_id ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS stage_run_id ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS dispatch_id ON ops_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS rev ON ops_run TYPE int DEFAULT 1;
DEFINE INDEX IF NOT EXISTS ops_run_profile_status ON ops_run FIELDS profile_key, status;
DEFINE INDEX IF NOT EXISTS ops_run_idempotency ON ops_run FIELDS idempotency_key;
DEFINE INDEX IF NOT EXISTS ops_run_target ON ops_run FIELDS target_key;

-- ops_step_run --------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_step_run SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS run ON ops_step_run TYPE record<ops_run>;
DEFINE FIELD IF NOT EXISTS step_id ON ops_step_run TYPE string;
DEFINE FIELD IF NOT EXISTS capability ON ops_step_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS capability_version ON ops_step_run TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS adapter ON ops_step_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS adapter_version ON ops_step_run TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS attempt ON ops_step_run TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS status ON ops_step_run TYPE string DEFAULT 'pending' ASSERT $value INSIDE ['pending', 'running', 'succeeded', 'failed', 'skipped', 'rolled_back', 'rollback_failed', 'cancelled'];
DEFINE FIELD IF NOT EXISTS input_digest ON ops_step_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS output_summary ON ops_step_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS error_kind ON ops_step_run TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS retryable ON ops_step_run TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS checkpoint ON ops_step_run TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS evidence_refs ON ops_step_run TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS started_at ON ops_step_run TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS ended_at ON ops_step_run TYPE option<datetime>;
DEFINE INDEX IF NOT EXISTS ops_step_run_attempt ON ops_step_run FIELDS run, step_id, attempt UNIQUE;
DEFINE INDEX IF NOT EXISTS ops_step_run_status ON ops_step_run FIELDS run, status;

-- ops_gate ------------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_gate SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS run ON ops_gate TYPE record<ops_run>;
DEFINE FIELD IF NOT EXISTS step_id ON ops_gate TYPE string;
DEFINE FIELD IF NOT EXISTS status ON ops_gate TYPE string DEFAULT 'pending' ASSERT $value INSIDE ['pending', 'approved', 'rejected', 'cancelled'];
DEFINE FIELD IF NOT EXISTS prompt ON ops_gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS risk_summary ON ops_gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS requested_at ON ops_gate TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS decided_at ON ops_gate TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS decided_by ON ops_gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS comment ON ops_gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS session_id ON ops_gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS turn_id ON ops_gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS bot_key ON ops_gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS work_item_id ON ops_gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS stage_run_id ON ops_gate TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS dispatch_id ON ops_gate TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS ops_gate_run_step_status ON ops_gate FIELDS run, step_id, status;
DEFINE INDEX IF NOT EXISTS ops_gate_run_status ON ops_gate FIELDS run, status;

-- ops_evidence --------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_evidence SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS run ON ops_evidence TYPE record<ops_run>;
DEFINE FIELD IF NOT EXISTS step_id ON ops_evidence TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS kind ON ops_evidence TYPE string ASSERT $value INSIDE ['plan', 'stdout', 'stderr', 'snapshot', 'http_response'];
DEFINE FIELD IF NOT EXISTS media_type ON ops_evidence TYPE string DEFAULT 'text/plain';
DEFINE FIELD IF NOT EXISTS content ON ops_evidence TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS original_bytes ON ops_evidence TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS truncated ON ops_evidence TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS content_sha256 ON ops_evidence TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON ops_evidence TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS ops_evidence_run_created ON ops_evidence FIELDS run, created_at;

-- ops_event -----------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_event SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS ts ON ops_event TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS kind ON ops_event TYPE string;
DEFINE FIELD IF NOT EXISTS run ON ops_event TYPE option<record<ops_run>>;
DEFINE FIELD IF NOT EXISTS step_id ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS gate_id ON ops_event TYPE option<record<ops_gate>>;
DEFINE FIELD IF NOT EXISTS playbook_key ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS playbook_version ON ops_event TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS profile_key ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS session_id ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS turn_id ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS bot_key ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS work_item_id ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS stage_run_id ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS dispatch_id ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS reason ON ops_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS payload ON ops_event TYPE option<object> FLEXIBLE;
DEFINE INDEX IF NOT EXISTS ops_event_ts ON ops_event FIELDS ts;
DEFINE INDEX IF NOT EXISTS ops_event_run_ts ON ops_event FIELDS run, ts;
DEFINE INDEX IF NOT EXISTS ops_event_kind_ts ON ops_event FIELDS kind, ts;

-- ops_lock ------------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS ops_lock SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS target_key ON ops_lock TYPE string;
DEFINE FIELD IF NOT EXISTS run_id ON ops_lock TYPE string;
DEFINE FIELD IF NOT EXISTS acquired_at ON ops_lock TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS heartbeat_at ON ops_lock TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS expires_at ON ops_lock TYPE datetime;
DEFINE INDEX IF NOT EXISTS ops_lock_target_key ON ops_lock FIELDS target_key UNIQUE;
DEFINE INDEX IF NOT EXISTS ops_lock_expires ON ops_lock FIELDS expires_at;
