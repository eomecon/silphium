USE NS silphium DB main;

-- Model call debug captures, retained for 7 days.
-- One row per built-in Silphium chat model call. Raw response frames are
-- sanitized before they reach this table; provider reasoning never lands here.

DEFINE TABLE IF NOT EXISTS debug_call SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS created_at ON debug_call TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS executor ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS session_id ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS turn_id ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS model ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS endpoint ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS status ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS error_code ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS error_message ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS latency_ms ON debug_call TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS ttft_ms ON debug_call TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS debug_call_ttft_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS finish_reason ON debug_call TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS debug_call_finish_reason_default USING '' FALLBACK '';
DEFINE FIELD IF NOT EXISTS prompt_chars ON debug_call TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS debug_call_prompt_chars_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS system_chars ON debug_call TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS debug_call_system_chars_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS messages_count ON debug_call TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS debug_call_messages_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS tools_count ON debug_call TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS debug_call_tools_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS output_chars ON debug_call TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS debug_call_output_chars_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS tool_call_count ON debug_call TYPE int DEFAULT 0 MIGRATE EXISTING ROWS AS debug_call_tool_call_count_default USING 0 FALLBACK 0;
DEFINE FIELD IF NOT EXISTS prompt_tokens ON debug_call TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS completion_tokens ON debug_call TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS total_tokens ON debug_call TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS cached_tokens ON debug_call TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS cache_write_tokens ON debug_call TYPE int DEFAULT 0;
DEFINE FIELD IF NOT EXISTS raw_request ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS raw_response ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS output_text ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS tool_calls ON debug_call TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS request_truncated ON debug_call TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS response_truncated ON debug_call TYPE bool DEFAULT false;
DEFINE FIELD IF NOT EXISTS reasoning_redacted ON debug_call TYPE bool DEFAULT false;
DEFINE INDEX IF NOT EXISTS debug_call_created_at ON debug_call FIELDS created_at;
DEFINE INDEX IF NOT EXISTS debug_call_executor_created_at ON debug_call FIELDS executor, created_at;
