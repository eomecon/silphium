-- Gateway token/cache usage history, retained for 30 days.
--
-- One row per proxied request that returned token usage. The gateway prunes
-- rows older than store.GatewayUsageTTL on startup and hourly, and only reads
-- rows inside that window. One statement per line: the surf CLI applies stdin
-- line by line.

USE NS silphium DB main;

DEFINE TABLE IF NOT EXISTS gateway_usage SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS created_at         ON gateway_usage TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS endpoint           ON gateway_usage TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS vendor             ON gateway_usage TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS model              ON gateway_usage TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS prompt_tokens      ON gateway_usage TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS completion_tokens  ON gateway_usage TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS total_tokens       ON gateway_usage TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS cached_tokens      ON gateway_usage TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS cache_write_tokens ON gateway_usage TYPE int DEFAULT 0;
DEFINE INDEX IF NOT EXISTS gateway_usage_created_at ON gateway_usage FIELDS created_at;
