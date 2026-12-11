-- silphium schema v1
--
-- Every statement is idempotent: IF NOT EXISTS leaves an existing definition
-- untouched, so applying this file twice is a no-op.
--
-- SurrealDB 4.0 limits a FULLTEXT index to one field and one analyzer, so
-- doc gets two indexes (title, body) and both reuse the zh analyzer; the en
-- analyzer is defined for English-only corpora and for future per-field use.
--
-- Relation tables can name only one IN table, so `about` leaves IN open and
-- constrains OUT to project: both memory and doc may point at a project.

DEFINE NAMESPACE IF NOT EXISTS silphium;
DEFINE DATABASE IF NOT EXISTS main;
USE NS silphium DB main;

-- Analyzers ----------------------------------------------------------------

DEFINE ANALYZER IF NOT EXISTS zh TOKENIZERS segment(chinese), blank, class FILTERS lowercase;
DEFINE ANALYZER IF NOT EXISTS en TOKENIZERS blank, class FILTERS lowercase, snowball(english);

-- session ------------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS session SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS title ON session TYPE string DEFAULT '新会话';
DEFINE FIELD IF NOT EXISTS created_at ON session TYPE datetime DEFAULT time::now();
DEFINE FIELD IF NOT EXISTS archived ON session TYPE bool DEFAULT false;
DEFINE INDEX IF NOT EXISTS session_created_at ON session FIELDS created_at;

-- turn ---------------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS turn SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS session ON turn TYPE record<session>;
DEFINE FIELD IF NOT EXISTS seq ON turn TYPE int;
DEFINE FIELD IF NOT EXISTS role ON turn TYPE string ASSERT $value INSIDE ['user', 'assistant', 'system'];
DEFINE FIELD IF NOT EXISTS content ON turn TYPE string;
DEFINE FIELD IF NOT EXISTS model ON turn TYPE option<string>;
DEFINE FIELD IF NOT EXISTS usage ON turn TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS created_at ON turn TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS turn_session_seq ON turn FIELDS session, seq UNIQUE;
DEFINE INDEX IF NOT EXISTS turn_content_ft ON turn FIELDS content FULLTEXT ANALYZER zh BM25;

-- attach -------------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS attach SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS turn ON attach TYPE record<turn>;
DEFINE FIELD IF NOT EXISTS name ON attach TYPE string;
DEFINE FIELD IF NOT EXISTS mime ON attach TYPE string;
DEFINE FIELD IF NOT EXISTS size ON attach TYPE int;
DEFINE FIELD IF NOT EXISTS path ON attach TYPE string;
DEFINE FIELD IF NOT EXISTS sha256 ON attach TYPE string;
DEFINE FIELD IF NOT EXISTS created_at ON attach TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS attach_turn ON attach FIELDS turn;

-- run_event ----------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS run_event SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS run ON run_event TYPE string;
DEFINE FIELD IF NOT EXISTS seq ON run_event TYPE int;
DEFINE FIELD IF NOT EXISTS type ON run_event TYPE string ASSERT $value INSIDE ['run.start', 'text.delta', 'memory.proposed', 'run.end', 'error'];
DEFINE FIELD IF NOT EXISTS payload ON run_event TYPE option<object> FLEXIBLE;
DEFINE FIELD IF NOT EXISTS created_at ON run_event TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS run_event_run_seq ON run_event FIELDS run, seq UNIQUE;

-- memory -------------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS memory SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS scope ON memory TYPE string;
DEFINE FIELD IF NOT EXISTS type ON memory TYPE string;
DEFINE FIELD IF NOT EXISTS content ON memory TYPE string;
DEFINE FIELD IF NOT EXISTS status ON memory TYPE string DEFAULT 'candidate' ASSERT $value INSIDE ['candidate', 'adopted', 'stale'];
DEFINE FIELD IF NOT EXISTS source_turn ON memory TYPE option<record<turn>>;
DEFINE FIELD IF NOT EXISTS dedupe ON memory TYPE string;
DEFINE FIELD IF NOT EXISTS superseded_by ON memory TYPE option<record<memory>>;
DEFINE FIELD IF NOT EXISTS created_at ON memory TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS memory_dedupe ON memory FIELDS dedupe UNIQUE;
DEFINE INDEX IF NOT EXISTS memory_content_ft ON memory FIELDS content FULLTEXT ANALYZER zh BM25;

-- doc ----------------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS doc SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS title ON doc TYPE string;
DEFINE FIELD IF NOT EXISTS body ON doc TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS scope ON doc TYPE string;
DEFINE FIELD IF NOT EXISTS version ON doc TYPE int DEFAULT 1;
DEFINE FIELD IF NOT EXISTS created_at ON doc TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS doc_title_ft ON doc FIELDS title FULLTEXT ANALYZER zh BM25;
DEFINE INDEX IF NOT EXISTS doc_body_ft ON doc FIELDS body FULLTEXT ANALYZER zh BM25;

-- relations ----------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS derived_from TYPE RELATION IN memory OUT turn SCHEMAFULL;
DEFINE TABLE IF NOT EXISTS cites TYPE RELATION IN doc OUT memory SCHEMAFULL;
DEFINE TABLE IF NOT EXISTS about TYPE RELATION OUT project SCHEMAFULL;
