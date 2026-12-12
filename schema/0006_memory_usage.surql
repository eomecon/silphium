-- M5: memory usage signals — use_count, last_used_at, tags, valid_from
--
-- Same three rules as 0005, all of them learned the hard way:
--   1. A non-option field on a SCHEMAFULL table that already holds rows needs
--      MIGRATE EXISTING ROWS saying what the old rows get, or the statement is
--      rejected outright.
--   2. MIGRATE only combines with IF NOT EXISTS; OVERWRITE + MIGRATE is a
--      syntax error. Adding a field therefore uses IF NOT EXISTS + MIGRATE.
--   3. The MIGRATE clause is `AS <name> USING <value> FALLBACK <value>`, not
--      SET. `USING` is what existing rows are filled with, `FALLBACK` is what a
--      later insert that omits the field gets (the DEFAULT covers the rest).
--
-- One statement per line: the surf CLI applies stdin line by line, and a
-- statement continued on the next line is executed as two.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS use_count ON memory TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS memory_use_count_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS last_used_at ON memory TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS tags ON memory TYPE array<string> DEFAULT [] MIGRATE EXISTING ROWS AS memory_tags_default USING [] FALLBACK [];
DEFINE FIELD IF NOT EXISTS valid_from ON memory TYPE option<datetime>;
