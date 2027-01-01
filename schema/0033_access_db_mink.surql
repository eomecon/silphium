-- 0033: database access through mink — per-target TLS mode and TLS server
-- name. Additive and idempotent; applied at startup by store.ApplySchema.
-- access_target is SCHEMAFULL and already has rows on upgraded installs, so
-- the new non-option fields carry MIGRATE EXISTING ROWS with an empty-string
-- backfill.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS tls_mode ON access_target TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS access_target_tls_mode_default USING '' FALLBACK '';
DEFINE FIELD IF NOT EXISTS tls_name ON access_target TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS access_target_tls_name_default USING '' FALLBACK '';
