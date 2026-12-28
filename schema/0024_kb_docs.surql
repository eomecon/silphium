-- 0024: KB documents, attachments, and projects share the governance surface.
--
-- doc gains the same rev/status/tags/source metadata as memory so every write
-- can be optimistic-locked, soft-deleted, and audited in kb_event. attach.turn
-- becomes optional so a local document import does not need a chat turn, and
-- attach.doc links the attachment row to the searchable doc row. project gains
-- description/rev/updated_by so kb_project_save can optimistic-lock edits.
--
-- Same rules as 0005/0006: additive non-option fields on populated tables use
-- IF NOT EXISTS + MIGRATE EXISTING ROWS; relaxing an existing field uses
-- OVERWRITE without MIGRATE; one statement per line.

USE NS silphium DB main;

-- doc -----------------------------------------------------------------------

DEFINE FIELD IF NOT EXISTS rev ON doc TYPE int DEFAULT 1 MIGRATE EXISTING ROWS AS doc_rev_default USING 1 FALLBACK 1;
DEFINE FIELD IF NOT EXISTS status ON doc TYPE string DEFAULT 'adopted' MIGRATE EXISTING ROWS AS doc_status_default USING 'adopted' FALLBACK 'adopted';
DEFINE FIELD IF NOT EXISTS source ON doc TYPE string DEFAULT 'manual' MIGRATE EXISTING ROWS AS doc_source_default USING 'manual' FALLBACK 'manual';
DEFINE FIELD IF NOT EXISTS tags ON doc TYPE array<string> DEFAULT [] MIGRATE EXISTING ROWS AS doc_tags_default USING [] FALLBACK [];
DEFINE FIELD IF NOT EXISTS project ON doc TYPE option<record<project>>;
DEFINE FIELD IF NOT EXISTS updated_by ON doc TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS doc_updated_by_default USING '' FALLBACK '';
DEFINE FIELD IF NOT EXISTS updated_at ON doc TYPE option<datetime>;
DEFINE FIELD IF NOT EXISTS deleted_at ON doc TYPE option<datetime>;
DEFINE INDEX IF NOT EXISTS doc_scope_status ON doc FIELDS scope, status;
DEFINE INDEX IF NOT EXISTS doc_project ON doc FIELDS project;
DEFINE INDEX IF NOT EXISTS doc_created_at ON doc FIELDS created_at;

-- attach --------------------------------------------------------------------

DEFINE FIELD OVERWRITE turn ON attach TYPE option<record<turn>>;
DEFINE FIELD IF NOT EXISTS doc ON attach TYPE option<record<doc>>;
DEFINE FIELD IF NOT EXISTS source ON attach TYPE string DEFAULT 'manual' MIGRATE EXISTING ROWS AS attach_source_default USING 'manual' FALLBACK 'manual';
DEFINE INDEX IF NOT EXISTS attach_doc ON attach FIELDS doc;
DEFINE INDEX IF NOT EXISTS attach_sha256 ON attach FIELDS sha256;

-- project -------------------------------------------------------------------

DEFINE FIELD IF NOT EXISTS description ON project TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS project_description_default USING '' FALLBACK '';
DEFINE FIELD IF NOT EXISTS rev ON project TYPE int DEFAULT 1 MIGRATE EXISTING ROWS AS project_rev_default USING 1 FALLBACK 1;
DEFINE FIELD IF NOT EXISTS updated_by ON project TYPE string DEFAULT '' MIGRATE EXISTING ROWS AS project_updated_by_default USING '' FALLBACK '';
