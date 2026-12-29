-- 0030: semantic recall — per-memory embedding vector and the model that
-- produced it. Both are option<> fields (like valid_until in 0005), so tables
-- that already hold rows accept the definition without MIGRATE EXISTING ROWS;
-- old rows stay NONE and are backfilled lazily by the next recall.
--
-- The vector is a rebuildable cache, not governance state: writes never bump
-- rev, and switching embedding.model recomputes rows instead of comparing
-- vectors from two different spaces.
--
-- One statement per line: the surf CLI applies stdin line by line.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS embedding ON memory TYPE option<array<float>>;
DEFINE FIELD IF NOT EXISTS embedding_model ON memory TYPE option<string>;
