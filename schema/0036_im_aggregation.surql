-- 0036: IM 按会话聚合（2027-01-01）. IM events become conversation segments:
-- event_item holds one row per segment (message_count, occurred_at = latest
-- message time), event_message holds every message inside the segment
-- (UNIQUE per message id), event_maintenance records the one-off legacy ledger
-- wipe, and triage remembers how many messages its current run saw.
--
-- Additive and idempotent: startup applies this file on every boot through
-- store.ApplySchema. The only removal is the old UNIQUE index on
-- triage_case.event_id (a re-opened segment may close again; earlier case
-- rows stay as archive), replaced by an ordinary index under a new name.

USE NS silphium DB main;

-- event_item: segment message count + per-conversation lookup index ----------
DEFINE FIELD IF NOT EXISTS message_count ON event_item TYPE int DEFAULT 1 MIGRATE EXISTING ROWS AS event_item_message_count_default USING 1 FALLBACK 1;
DEFINE INDEX IF NOT EXISTS event_item_conv ON event_item FIELDS source, conversation_id, occurred_at;

-- event_message: one IM message inside a segment ------------------------------
DEFINE TABLE IF NOT EXISTS event_message SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS source ON event_message TYPE string ASSERT $value INSIDE ['im'];
DEFINE FIELD IF NOT EXISTS external_id ON event_message TYPE string;
DEFINE FIELD IF NOT EXISTS event_id ON event_message TYPE string;
DEFINE FIELD IF NOT EXISTS sender_name ON event_message TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS sender_id ON event_message TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS body ON event_message TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS occurred_at ON event_message TYPE datetime;
DEFINE FIELD IF NOT EXISTS received_at ON event_message TYPE datetime;
DEFINE FIELD IF NOT EXISTS mentioned ON event_message TYPE bool DEFAULT false;
DEFINE INDEX IF NOT EXISTS event_message_ext ON event_message FIELDS source, external_id UNIQUE;
DEFINE INDEX IF NOT EXISTS event_message_event ON event_message FIELDS event_id, occurred_at;

-- event_maintenance: one-off maintenance markers (legacy ledger wipe) --------
DEFINE TABLE IF NOT EXISTS event_maintenance SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON event_maintenance TYPE string;
DEFINE FIELD IF NOT EXISTS done_at ON event_maintenance TYPE datetime;
DEFINE INDEX IF NOT EXISTS event_maintenance_key ON event_maintenance FIELDS key UNIQUE;

-- triage: how many segment messages this run saw -----------------------------
DEFINE FIELD IF NOT EXISTS message_count ON triage TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS triage_message_count_default USING 0 FALLBACK 0;

-- triage_case.event_id is no longer unique (re-opened segment may close again)
REMOVE INDEX IF EXISTS triage_case_event ON triage_case;
DEFINE INDEX IF NOT EXISTS triage_case_event_idx ON triage_case FIELDS event_id;
