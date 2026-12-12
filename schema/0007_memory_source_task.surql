-- M5b: a memory can come from a finished exec_task, not only from a turn.
--
-- The conclusion of a task_run is a distinct provenance: the row it is extracted
-- from is the task, and the task already knows its turn. A new column is the
-- smaller change than overloading source_turn (which points at a turn) with a
-- second record type, and the doctor checks it like the rest.
--
-- option<...>, so no MIGRATE EXISTING ROWS: old rows simply have no value.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS source_task ON memory TYPE option<record<task_run>>;
