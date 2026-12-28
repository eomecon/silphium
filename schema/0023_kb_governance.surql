-- 0023: KB governance — append-only kb_event stream plus memory attribution
-- counters. kb_event is the single source of truth for who touched the
-- knowledge base and what came out of it; memory counters are a rebuildable
-- derived cache, and rev gives every write an optimistic-concurrency guard.
--
-- Same rules as 0005/0006: non-option fields on a SCHEMAFULL table that already
-- holds rows need MIGRATE EXISTING ROWS; one statement per line.

USE NS silphium DB main;

-- kb_event ------------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS kb_event SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS ts ON kb_event TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS kind ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS tool ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS origin ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS session_id ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS turn_id ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS bot_key ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS work_item_id ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS stage_run_id ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS dispatch_id ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS query ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS target_ids ON kb_event TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS hit_ids ON kb_event TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS payload ON kb_event TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS outcome ON kb_event TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS latency_ms ON kb_event TYPE int DEFAULT 0;
DEFINE INDEX IF NOT EXISTS kb_event_ts ON kb_event FIELDS ts;
DEFINE INDEX IF NOT EXISTS kb_event_session_turn ON kb_event FIELDS session_id, turn_id, ts;
DEFINE INDEX IF NOT EXISTS kb_event_origin_kind ON kb_event FIELDS origin, kind, ts;
DEFINE INDEX IF NOT EXISTS kb_event_target_ids ON kb_event FIELDS target_ids;

-- memory governance fields --------------------------------------------------

DEFINE FIELD IF NOT EXISTS origin ON memory TYPE string DEFAULT 'human' MIGRATE EXISTING ROWS AS memory_origin_default USING 'human' FALLBACK 'human';
DEFINE FIELD IF NOT EXISTS created_by_turn ON memory TYPE option<record<turn>>;
DEFINE FIELD IF NOT EXISTS adopted_by ON memory TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS memory_adopted_by_default USING '' FALLBACK '';
DEFINE FIELD IF NOT EXISTS rev ON memory TYPE int DEFAULT 1 MIGRATE EXISTING ROWS AS memory_rev_default USING 1 FALLBACK 1;
DEFINE FIELD IF NOT EXISTS inject_count ON memory TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS memory_inject_count_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS fetch_count ON memory TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS memory_fetch_count_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS cite_count ON memory TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS memory_cite_count_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS ok_count ON memory TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS memory_ok_count_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS fail_count ON memory TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS memory_fail_count_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS last_accessed_at ON memory TYPE option<datetime>;
