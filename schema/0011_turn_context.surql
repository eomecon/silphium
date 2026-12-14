-- 记录层: what memory was in the prompt, per turn and per task run.
--
-- turn.memories answers "which memories were injected into the prompt this turn
-- sent to the model". task_run.memories answers the same question for the
-- execution a turn dispatched: the run inherited the turn's prompt, so the
-- memories are copied onto the task_run rows of that turn when the turn is
-- stored. Both are arrays of links to memory rows, never copies of their text:
-- the row is the source of truth and follows edits.
--
-- Same three rules as 0005/0006: an array with a DEFAULT still needs MIGRATE
-- EXISTING ROWS on a SCHEMAFULL table that already holds rows, MIGRATE only
-- combines with IF NOT EXISTS, and the clause is AS <name> USING <value>
-- FALLBACK <value>.
--
-- One statement per line: the surf CLI applies stdin line by line.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS memories ON turn TYPE array<record<memory>> DEFAULT [] MIGRATE EXISTING ROWS AS turn_memories_default USING [] FALLBACK [];
DEFINE FIELD IF NOT EXISTS memories ON task_run TYPE array<record<memory>> DEFAULT [] MIGRATE EXISTING ROWS AS task_run_memories_default USING [] FALLBACK [];
