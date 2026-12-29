-- 0030: KB maintenance — candidate expiry stamp and importance decay clock.
--
-- expired_at marks a candidate retired by the TTL sweep so restore can put it
-- back in the candidate pool; a stale row without expired_at was merged or
-- dropped by hand and stays retired. last_decay_at makes importance decay
-- incremental: each pass only charges the idle time since the previous one, so
-- re-running a pass does not double-charge. Both are option fields, so
-- existing rows need no MIGRATE.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS expired_at ON memory TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS last_decay_at ON memory TYPE option<datetime>;
