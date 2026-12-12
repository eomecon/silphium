-- M4: pinned, importance, valid_until, deleted_at + conversation_summary
--
-- 三条 4.0 的规则，都是踩过的：
--   1. 给 SCHEMAFULL 表加非 option 字段，若表里已有行，必须 MIGRATE EXISTING ROWS
--      说明旧行填什么，否则整条语句被拒。
--   2. MIGRATE 只能跟 IF NOT EXISTS 用；OVERWRITE + MIGRATE 是语法错误。
--      所以「加字段」用 IF NOT EXISTS + MIGRATE，「放宽已有字段的约束」用 OVERWRITE。
--   3. MIGRATE 的语法是 AS <名字> USING <值> FALLBACK <值>，不是 SET。
--
-- One statement per line: the surf CLI applies stdin line by line. A statement
-- continued on the next line is executed as two, and the tail is a parse error.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS pinned ON memory TYPE bool DEFAULT false MIGRATE EXISTING ROWS AS memory_pinned_default USING false FALLBACK false;
DEFINE FIELD IF NOT EXISTS importance ON memory TYPE float DEFAULT 0.5 MIGRATE EXISTING ROWS AS memory_importance_default USING 0.5 FALLBACK 0.5;
DEFINE FIELD IF NOT EXISTS valid_until ON memory TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS deleted_at ON memory TYPE option<datetime>;
DEFINE FIELD OVERWRITE status ON memory TYPE string DEFAULT 'candidate' ASSERT $value INSIDE ['candidate', 'adopted', 'stale', 'deleted'];

DEFINE TABLE IF NOT EXISTS conversation_summary SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS session ON conversation_summary TYPE record<session>;
DEFINE FIELD IF NOT EXISTS from_seq ON conversation_summary TYPE int;
DEFINE FIELD IF NOT EXISTS to_seq ON conversation_summary TYPE int;
DEFINE FIELD IF NOT EXISTS content ON conversation_summary TYPE string;
DEFINE FIELD IF NOT EXISTS turns ON conversation_summary TYPE int;
DEFINE FIELD IF NOT EXISTS focus ON conversation_summary TYPE option<string>;
DEFINE FIELD IF NOT EXISTS model ON conversation_summary TYPE string;
DEFINE FIELD IF NOT EXISTS supersedes ON conversation_summary TYPE option<record<conversation_summary>>;
DEFINE FIELD IF NOT EXISTS created_at ON conversation_summary TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS conversation_summary_session ON conversation_summary FIELDS session, to_seq;
