-- M1: event-driven context lock — locked version fields, unique lock slot, context version
--
-- 三条 4.0 规则（同 0005/0011）：
--   1. 给已有行的 SCHEMAFULL 表加非 option 字段必须 MIGRATE EXISTING ROWS。
--   2. locked 不加 DEFAULT：未回填行是 NONE，回填的 WHERE locked IS NONE 只选中它们。
--   3. 回填全体带 IS NONE 守卫，重放零行（0 行受影响）。
-- One statement per line: the surf CLI applies stdin line by line.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS version      ON conversation_summary TYPE option<int>;
DEFINE FIELD IF NOT EXISTS locked       ON conversation_summary TYPE option<bool>;
DEFINE FIELD IF NOT EXISTS locked_at    ON conversation_summary TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS locked_slot  ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS kind         ON conversation_summary TYPE option<string> ASSERT $value IS NONE OR $value INSIDE ['summary', 'stub', 'legacy'];
DEFINE FIELD IF NOT EXISTS stub_map     ON conversation_summary TYPE option<array<object>> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS input_hash   ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS cache_key    ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS prompt_version ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS watermark_pct ON conversation_summary TYPE option<int>;
DEFINE FIELD IF NOT EXISTS files_hash   ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS compact_version ON session TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS session_compact_version_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS compact_version_at ON session TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS compact_version_reason ON session TYPE option<string>;
DEFINE FIELD IF NOT EXISTS last_sent_version ON session TYPE option<int>;
UPDATE conversation_summary SET version = 1, locked = true, kind = 'legacy', locked_at = NONE, locked_slot = <string>session WHERE locked IS NONE AND [session, to_seq, created_at, id] = array::first((SELECT VALUE [session, to_seq, created_at, id] FROM conversation_summary WHERE locked IS NONE AND session = $parent.session ORDER BY to_seq DESC, created_at DESC, id DESC LIMIT 1));
UPDATE conversation_summary SET version = 1, locked = false, kind = 'legacy' WHERE locked IS NONE;
UPDATE session SET compact_version = 1, compact_version_reason = 'legacy', compact_version_at = NONE WHERE (compact_version = 0 OR compact_version IS NONE) AND array::len((SELECT VALUE id FROM conversation_summary WHERE session = $parent.id AND locked = true)) > 0;
DEFINE INDEX IF NOT EXISTS conversation_summary_locked_slot ON conversation_summary FIELDS locked_slot UNIQUE;
