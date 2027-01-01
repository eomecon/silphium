-- 0034: 事件收件箱（events）— DingTalk events (IM private / group / @me, OA
-- approvals, new mail) come in through dws long-lived listeners, are normalized
-- into event_item (the ledger), and per-source pause / counters live in
-- event_source.
--
-- Additive and idempotent: startup applies this file on every boot through
-- store.ApplySchema. New tables only; no existing table is altered.

USE NS silphium DB main;

-- event_item -----------------------------------------------------------------
DEFINE TABLE IF NOT EXISTS event_item SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS source ON event_item TYPE string ASSERT $value INSIDE ['im', 'oa', 'mail'];
DEFINE FIELD IF NOT EXISTS kind ON event_item TYPE string ASSERT $value INSIDE ['im_private', 'im_group_at', 'im_group', 'oa_approval', 'mail'];
DEFINE FIELD IF NOT EXISTS external_id ON event_item TYPE string;
DEFINE FIELD IF NOT EXISTS title ON event_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS body ON event_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS body_truncated ON event_item TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS sender_name ON event_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS sender_id ON event_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS conversation_name ON event_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS conversation_id ON event_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS occurred_at ON event_item TYPE datetime;
DEFINE FIELD IF NOT EXISTS received_at ON event_item TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS status ON event_item TYPE string DEFAULT 'unread' ASSERT $value INSIDE ['unread', 'read', 'ignored'];
DEFINE FIELD IF NOT EXISTS notify_state ON event_item TYPE string DEFAULT 'not_sent' ASSERT $value INSIDE ['not_sent', 'sent', 'failed'];
DEFINE FIELD IF NOT EXISTS notified_at ON event_item TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS notify_error ON event_item TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS oa_state ON event_item TYPE string DEFAULT '' ASSERT $value INSIDE ['', 'pending', 'done'];
DEFINE FIELD IF NOT EXISTS oa_instance_id ON event_item TYPE string DEFAULT '';
DEFINE INDEX IF NOT EXISTS event_item_source_ext ON event_item FIELDS source, external_id UNIQUE;
DEFINE INDEX IF NOT EXISTS event_item_occurred_at ON event_item FIELDS occurred_at;
DEFINE INDEX IF NOT EXISTS event_item_status ON event_item FIELDS status;
DEFINE INDEX IF NOT EXISTS event_item_kind ON event_item FIELDS kind;

-- event_source ---------------------------------------------------------------
-- Persisted part of a source: the pause switch and drop counters. Connection
-- state (connected / waiting_login / disconnected) is runtime-only and rebuilt
-- by the supervisor on every gateway start.
DEFINE TABLE IF NOT EXISTS event_source SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS source ON event_source TYPE string ASSERT $value INSIDE ['im', 'oa', 'mail'];
DEFINE FIELD IF NOT EXISTS paused ON event_source TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS last_event_at ON event_source TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS dropped_count ON event_source TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS last_drop ON event_source TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS last_drop_at ON event_source TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS updated_at ON event_source TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS event_source_source ON event_source FIELDS source UNIQUE;
