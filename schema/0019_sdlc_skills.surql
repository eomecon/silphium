USE NS silphium DB main;

-- SDLC skills. Installed skill metadata lives in SurrealDB; the copied
-- package contents live under the local Silphium skill library.

DEFINE FIELD IF NOT EXISTS skill_keys ON bot TYPE array<string> DEFAULT [] MIGRATE EXISTING ROWS AS bot_skill_keys_default USING [] FALLBACK [];

DEFINE TABLE IF NOT EXISTS skill SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS key ON skill TYPE string;
DEFINE FIELD IF NOT EXISTS name ON skill TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS description ON skill TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS path ON skill TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS source ON skill TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS source_path ON skill TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS created_at ON skill TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS updated_at ON skill TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS skill_key ON skill FIELDS key UNIQUE;
