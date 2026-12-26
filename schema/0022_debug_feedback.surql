USE NS silphium DB main;

-- Human feedback on model calls, used to spot prompt and quality trends.
-- Keyed by the call id shown in the debug view; pruned with the call itself.

DEFINE TABLE IF NOT EXISTS debug_feedback SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS call_id ON debug_feedback TYPE string;
DEFINE FIELD IF NOT EXISTS rating ON debug_feedback TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS tags ON debug_feedback TYPE array<string> DEFAULT [];
DEFINE FIELD IF NOT EXISTS note ON debug_feedback TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS updated_at ON debug_feedback TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS debug_feedback_call_id ON debug_feedback FIELDS call_id UNIQUE;
DEFINE INDEX IF NOT EXISTS debug_feedback_updated_at ON debug_feedback FIELDS updated_at;
