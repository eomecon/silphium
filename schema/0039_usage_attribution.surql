-- 0039: 用量归属 — gateway_usage 新增来源归属列（调用方 / 功能 / 厂商 / 账号），
-- 并新增永久日汇总表 gateway_usage_daily（原始明细 30 天超期后滚动进日汇总）。
-- Additive and idempotent.

USE NS silphium DB main;

-- MIGRATE EXISTING ROWS: existing databases already hold gateway_usage rows and
-- the table is SCHEMAFULL, so the new columns must declare what old rows hold
-- (empty string = 未标注). Each migration has its own name so a rerun is a no-op.
DEFINE FIELD IF NOT EXISTS caller   ON gateway_usage TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS gateway_usage_caller_default   USING '' FALLBACK '';
DEFINE FIELD IF NOT EXISTS feature  ON gateway_usage TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS gateway_usage_feature_default  USING '' FALLBACK '';
DEFINE FIELD IF NOT EXISTS provider ON gateway_usage TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS gateway_usage_provider_default USING '' FALLBACK '';
DEFINE FIELD IF NOT EXISTS account  ON gateway_usage TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS gateway_usage_account_default  USING '' FALLBACK '';

DEFINE TABLE IF NOT EXISTS gateway_usage_daily SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS day                ON gateway_usage_daily TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS account            ON gateway_usage_daily TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS provider           ON gateway_usage_daily TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS vendor             ON gateway_usage_daily TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS model              ON gateway_usage_daily TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS caller             ON gateway_usage_daily TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS feature            ON gateway_usage_daily TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS requests           ON gateway_usage_daily TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS prompt_tokens      ON gateway_usage_daily TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS completion_tokens  ON gateway_usage_daily TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS total_tokens       ON gateway_usage_daily TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS cached_tokens      ON gateway_usage_daily TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS cache_write_tokens ON gateway_usage_daily TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS updated_at         ON gateway_usage_daily TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS gateway_usage_daily_day ON gateway_usage_daily FIELDS day;
DEFINE INDEX IF NOT EXISTS gateway_usage_daily_key ON gateway_usage_daily FIELDS day, account, provider, vendor, model, caller, feature UNIQUE;
