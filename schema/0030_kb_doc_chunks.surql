-- 0030: Documents are chunked for search; doc.body is no longer indexed whole.
--
-- Long bodies are split into doc_chunk rows (heading / paragraph / fixed
-- window with overlap) so BM25 matches land on a section instead of a whole
-- document and the old 20000-rune cap on a single FTS record no longer limits
-- imports. doc_title_ft stays; the whole-body index is dropped because
-- doc_chunk_text_ft replaces it. doc.chunked marks a document whose chunks are
-- current (false triggers a lazy backfill on the next search for old rows).
--
-- Same rules as 0005/0006: additive non-option fields on populated tables use
-- IF NOT EXISTS + MIGRATE EXISTING ROWS; one statement per line.

USE NS silphium DB main;

-- doc -----------------------------------------------------------------------

DEFINE FIELD IF NOT EXISTS chunked ON doc TYPE bool DEFAULT false MIGRATE EXISTING ROWS AS doc_chunked_default USING false FALLBACK false;
REMOVE INDEX IF EXISTS doc_body_ft ON doc;

-- doc_chunk -----------------------------------------------------------------

DEFINE TABLE IF NOT EXISTS doc_chunk SCHEMAFULL;
DEFINE FIELD IF NOT EXISTS doc ON doc_chunk TYPE record<doc>;
DEFINE FIELD IF NOT EXISTS idx ON doc_chunk TYPE int;
DEFINE FIELD IF NOT EXISTS text ON doc_chunk TYPE string;
DEFINE FIELD IF NOT EXISTS heading ON doc_chunk TYPE string DEFAULT '';
DEFINE FIELD IF NOT EXISTS offset ON doc_chunk TYPE int;
DEFINE FIELD IF NOT EXISTS created_at ON doc_chunk TYPE datetime DEFAULT time::now();
DEFINE INDEX IF NOT EXISTS doc_chunk_doc ON doc_chunk FIELDS doc;
DEFINE INDEX IF NOT EXISTS doc_chunk_doc_idx ON doc_chunk FIELDS doc, idx UNIQUE;
DEFINE INDEX IF NOT EXISTS doc_chunk_text_ft ON doc_chunk FIELDS text FULLTEXT ANALYZER zh BM25;
