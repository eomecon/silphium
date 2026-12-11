-- silphium schema v2
--
-- turn.interrupted marks an assistant reply that stopped early: a model error,
-- Ctrl-C, a killed process. The row stays for audit, but history assembly skips
-- it, so half an answer can never be replayed as a complete one.
--
-- SurrealDB 4.0 refuses a non-optional field on a SCHEMAFULL table that already
-- holds rows unless the statement says what those rows become. Every existing
-- turn is a complete answer by definition, so the migration gives them false;
-- naming it also makes running this file again a no-op.
--
-- One statement per line: the surf CLI applies stdin line by line.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS interrupted ON turn TYPE bool DEFAULT false MIGRATE EXISTING ROWS AS turn_interrupted_default USING false FALLBACK false;
