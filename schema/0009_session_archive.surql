-- B3: session archival and pruning
--
-- archived_summary stores a one-line summary of what the session was about,
-- generated when the session is archived. This lets users see what they lost
-- without having to read the exported JSONL.
--
-- purged_at marks a turn whose content was released. The row stays: id, seq,
-- role and created_at keep memory.source_turn, conversation_summary.to_seq and
-- /history pointing at something that exists.

USE NS silphium DB main;

DEFINE FIELD IF NOT EXISTS archived_summary ON session TYPE option<string>;
DEFINE FIELD IF NOT EXISTS purged_at ON turn TYPE option<datetime>;
