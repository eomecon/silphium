-- 0028: database access broker fields — SQL allow/deny policy on grants and
-- optional TLS on database targets. Additive and idempotent.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS query_allow ON access_grant TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS query_deny ON access_grant TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS tls ON access_target TYPE bool DEFAULT false;
