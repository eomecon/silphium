-- M4: pinned, importance, valid_until, deleted_at
-- status 的 ASSERT 必须 OVERWRITE，否则 IF NOT EXISTS 静默跳过（0003 踩过）

USE NS silphium DB main;

DEFINE FIELD OVERWRITE pinned ON memory TYPE bool DEFAULT false;
DEFINE FIELD OVERWRITE importance ON memory TYPE float DEFAULT 0.5;
DEFINE FIELD OVERWRITE valid_until ON memory TYPE option<datetime>;
DEFINE FIELD OVERWRITE deleted_at ON memory TYPE option<datetime>;

-- status 枚举加 deleted
DEFINE FIELD OVERWRITE status ON memory TYPE string DEFAULT 'candidate' ASSERT $value INSIDE ['candidate', 'adopted', 'stale', 'deleted'];

-- conversation_summary 表（M6 用，M4 先建空表）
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
