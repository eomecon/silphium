-- B2: session activity.
--
-- A session list needs two things the table never had: when the conversation
-- last moved, and when it was archived. created_at answers neither — it is the
-- day the row was born, so a session used an hour ago would sort under one
-- created yesterday and never opened again.
--
-- last_active_at is maintained by AppendTurn, one UPDATE per turn. Keeping it on
-- the row instead of deriving max(turn.created_at) on every list and every prune
-- keeps those queries to a single index scan; the price is one write per turn.
--
-- Both fields are option<...>, so this migration rewrites no row: the backfill
-- below fills them once, and a row that never gets touched keeps null.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS last_active_at ON session TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS archived_at ON session TYPE option<datetime>;
DEFINE INDEX IF NOT EXISTS session_last_active ON session FIELDS last_active_at;

-- Backfill: a session's last activity is its newest turn, or its own creation
-- time when it never had one.
--
-- math::max rejects datetimes in SurrealDB 4.0 — it expects array<number> and
-- fails with "Expected array<number> but found d'...'" — while array::max orders
-- whatever it is given. The `??` covers the empty result of a session with no
-- turns, so an empty session keeps its created_at instead of dropping out of
-- every list sorted by this field.
--
-- The IS NONE guard is what makes this idempotent in the sense that matters:
-- AppendTurn moves last_active_at to time::now(), so an unguarded recompute
-- would pull the activity time back to the newest turn's created_at on every
-- schema replay. The guard fills rows that were never filled and nothing else.
UPDATE session SET last_active_at = array::max((SELECT VALUE created_at FROM turn WHERE session = $parent.id)) ?? created_at WHERE last_active_at IS NONE;
