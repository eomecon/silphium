-- M2: compression cache — content-addressed reuse of folded summaries
--
-- key is the sha256 hex of the canonical byte string (internal/compact/cache.go).
-- Entries are append-only in value; hits/last_hit_at are the only fields updated.
-- One statement per line: the surf CLI applies stdin line by line.

USE NS silphium DB main;

DEFINE TABLE IF NOT EXISTS compression_cache SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key            ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS scheme         ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS kind           ON compression_cache TYPE string ASSERT $value INSIDE ['summary'];
DEFINE FIELD IF NOT EXISTS content        ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS model          ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS prompt_version ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS limit_runes    ON compression_cache TYPE int;
DEFINE FIELD IF NOT EXISTS focus          ON compression_cache TYPE option<string>;
DEFINE FIELD IF NOT EXISTS prev_hash      ON compression_cache TYPE option<string>;
DEFINE FIELD IF NOT EXISTS input_hash     ON compression_cache TYPE string;
DEFINE FIELD IF NOT EXISTS files_count    ON compression_cache TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS tokens_after   ON compression_cache TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS hits           ON compression_cache TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS last_hit_at    ON compression_cache TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS created_at     ON compression_cache TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS compression_cache_key ON compression_cache FIELDS key UNIQUE;
DEFINE INDEX IF NOT EXISTS compression_cache_last_hit ON compression_cache FIELDS last_hit_at;
