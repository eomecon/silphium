-- 0035: 事件研判（triage）— after an event lands in the inbox ledger, a triage
-- record holds the AI's structured reading (category, evidence, draft, metrics,
-- acceptance checks, verdict). The human decides: adopted / corrected / ignored.
-- Adopted and corrected decisions are appended to triage_case (the case ledger,
-- append-only) so the next same-category event's metrics can be computed.
--
-- Additive and idempotent: startup applies this file on every boot through
-- store.ApplySchema. New tables only; no existing table is altered.

USE NS silphium DB main;

-- triage ---------------------------------------------------------------------
-- One row per triage run; a rerun sets the old row current = false and creates
-- a new current = true row. At most one current row per event is kept by code
-- (the rerun runs in a transaction).
DEFINE TABLE IF NOT EXISTS triage SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS event_id ON triage TYPE string;
DEFINE FIELD IF NOT EXISTS event_kind ON triage TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS current ON triage TYPE bool DEFAULT true;
DEFINE FIELD IF NOT EXISTS state ON triage TYPE string DEFAULT 'running' ASSERT $value INSIDE ['running', 'done', 'failed'];
DEFINE FIELD IF NOT EXISTS error ON triage TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS category ON triage TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS category_def ON triage TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS evidence ON triage TYPE array DEFAULT [];
DEFINE FIELD IF NOT EXISTS draft ON triage TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS metrics ON triage TYPE object FLEXIBLE DEFAULT {};
DEFINE FIELD IF NOT EXISTS checks ON triage TYPE array DEFAULT [];
DEFINE FIELD IF NOT EXISTS verdict ON triage TYPE string DEFAULT 'unknown' ASSERT $value INSIDE ['yes', 'no', 'unknown'];
DEFINE FIELD IF NOT EXISTS ai_verdict ON triage TYPE string DEFAULT 'unknown' ASSERT $value INSIDE ['yes', 'no', 'unknown'];
DEFINE FIELD IF NOT EXISTS decision ON triage TYPE string DEFAULT 'open' ASSERT $value INSIDE ['open', 'adopted', 'corrected', 'ignored'];
DEFINE FIELD IF NOT EXISTS corrections ON triage TYPE array DEFAULT [];
DEFINE FIELD IF NOT EXISTS send_state ON triage TYPE string DEFAULT 'not_sent' ASSERT $value INSIDE ['not_sent', 'sent', 'failed', 'not_applicable'];
DEFINE FIELD IF NOT EXISTS send_error ON triage TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON triage TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS started_at ON triage TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS finished_at ON triage TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS decided_at ON triage TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS sent_at ON triage TYPE option<datetime>;
DEFINE INDEX IF NOT EXISTS triage_event_id ON triage FIELDS event_id;
DEFINE INDEX IF NOT EXISTS triage_event_current ON triage FIELDS event_id, current;
DEFINE INDEX IF NOT EXISTS triage_state ON triage FIELDS state;
DEFINE INDEX IF NOT EXISTS triage_decision ON triage FIELDS decision;

-- triage_case ------------------------------------------------------------------
-- The case ledger: append-only. Ignored decisions are not written here (they
-- stay on triage.decision), so they never count as a same-category case.
DEFINE TABLE IF NOT EXISTS triage_case SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS event_id ON triage_case TYPE string;
DEFINE FIELD IF NOT EXISTS triage_id ON triage_case TYPE string;
DEFINE FIELD IF NOT EXISTS category ON triage_case TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS category_def ON triage_case TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS decision ON triage_case TYPE string ASSERT $value INSIDE ['adopted', 'corrected'];
DEFINE FIELD IF NOT EXISTS answer ON triage_case TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS verdict ON triage_case TYPE string DEFAULT 'unknown';
DEFINE FIELD IF NOT EXISTS ai_verdict ON triage_case TYPE string DEFAULT 'unknown';
DEFINE FIELD IF NOT EXISTS checks ON triage_case TYPE array DEFAULT [];
DEFINE FIELD IF NOT EXISTS evidence_snapshot ON triage_case TYPE array DEFAULT [];
DEFINE FIELD IF NOT EXISTS metrics_snapshot ON triage_case TYPE object FLEXIBLE DEFAULT {};
DEFINE FIELD IF NOT EXISTS event_occurred_at ON triage_case TYPE datetime;
DEFINE FIELD IF NOT EXISTS closed_at ON triage_case TYPE datetime DEFAULT time::now();
-- triage_case_event: 2027-01-01 起不再唯一（见 0036_im_aggregation.surql：同一段可多次结案，旧记录留档）
DEFINE INDEX IF NOT EXISTS triage_case_category ON triage_case FIELDS category;
DEFINE INDEX IF NOT EXISTS triage_case_category_at ON triage_case FIELDS category, event_occurred_at;
