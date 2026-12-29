package kb

// ToolDef is one MCP tool definition: name, human description (which is also
// the agent-facing workflow guidance) and JSON Schema for arguments.
type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func objectSchema(required []string, props map[string]any) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func enumProp(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func floatProp(desc string) map[string]any {
	return map[string]any{"type": "number", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func strArrayProp(desc string) map[string]any {
	return map[string]any{
		"type": "array", "description": desc,
		"items": map[string]any{"type": "string"},
	}
}

func reasonProp() map[string]any {
	return strProp("Why this governance change is being made (required; stored in the audit event)")
}

func revProp() map[string]any {
	return intProp("Optimistic-lock check: the row's rev from your last read; mismatch rejects the change")
}

// Tools is the full built-in knowledge-base tool surface, in a stable order.
func Tools() []ToolDef {
	return []ToolDef{
		{
			Name: "kb_search",
			Description: "Search adopted knowledge-base memories by text. Returns rows with ids, scope/type, content and attribution counters. " +
				"Stable host-compatibility alias: memory_search (same schema and handler; do not remove). " +
				"Searches are logged in kb_event; cite the ones you actually relied on as [kb:<id>] in your answer.",
			InputSchema: objectSchema([]string{"query"}, map[string]any{
				"query":  strProp("Search text (Chinese or English)"),
				"scope":  enumProp("Restrict to one scope", "person", "project"),
				"scopes": strArrayProp("Restrict to several scopes (default: person + project)"),
				"limit":  intProp("Max rows (default 5, max 50)"),
			}),
		},
		{
			Name: "kb_get",
			Description: "Fetch one memory row by id (any status), bump its fetch counter, and record a get event. " +
				"Use before editing when you need the latest rev.",
			InputSchema: objectSchema([]string{"id"}, map[string]any{
				"id": strProp("Memory record id, e.g. memory:abc123"),
			}),
		},
		{
			Name:        "kb_list",
			Description: "List memory rows, newest first, optionally filtered by status/scope/type.",
			InputSchema: objectSchema(nil, map[string]any{
				"status": enumProp("Filter by status (default: all except deleted)", "candidate", "adopted", "stale", "deleted"),
				"scope":  enumProp("Filter by scope", "person", "project"),
				"type":   strProp("Filter by type, e.g. fact / preference / rule / decision"),
				"limit":  intProp("Max rows (default 50, max 500)"),
				"offset": intProp("Rows to skip"),
			}),
		},
		{
			Name: "kb_propose",
			Description: "Propose a new candidate memory. Candidates are never auto-adopted; an agent or the user must call kb_adopt. " +
				"Duplicate or restated candidates collapse into the existing row. Secrets and national ids are rejected.",
			InputSchema: objectSchema([]string{"content", "reason"}, map[string]any{
				"content": strProp("The memory text to remember (max 8000 chars)"),
				"scope":   enumProp("Who/what the memory is about (default person)", "person", "project"),
				"type":    strProp("Memory type, e.g. fact / preference / rule / decision (default fact)"),
				"origin":  enumProp("Who produced this candidate (default agent)", "agent", "extractor", "human"),
				"reason":  reasonProp(),
			}),
		},
		{
			Name: "kb_adopt",
			Description: "Adopt a candidate into the knowledge base. Similar adopted rows are marked stale and linked to the new one; nothing is deleted. " +
				"Record the reason in the audit trail.",
			InputSchema: objectSchema([]string{"id", "reason"}, map[string]any{
				"id":     strProp("Candidate memory id"),
				"rev":    revProp(),
				"reason": reasonProp(),
			}),
		},
		{
			Name:        "kb_drop",
			Description: "Retire a candidate without adopting it (status → stale, row kept). Adopted rows cannot be dropped; use kb_forget instead.",
			InputSchema: objectSchema([]string{"id", "reason"}, map[string]any{
				"id":     strProp("Candidate memory id"),
				"rev":    revProp(),
				"reason": reasonProp(),
			}),
		},
		{
			Name:        "kb_edit",
			Description: "Replace an adopted memory's content. The old row becomes stale with valid_until=now and links to the new adopted row; the lineage is preserved.",
			InputSchema: objectSchema([]string{"id", "content", "reason"}, map[string]any{
				"id":      strProp("Adopted memory id"),
				"content": strProp("New content (max 8000 chars)"),
				"rev":     revProp(),
				"reason":  reasonProp(),
			}),
		},
		{
			Name:        "kb_merge",
			Description: "Merge multiple adopted memories into one new adopted row. All old rows stay as stale with superseded_by pointing to the new row.",
			InputSchema: objectSchema([]string{"ids", "content", "reason"}, map[string]any{
				"ids":     strArrayProp("Adopted memory ids to merge (at least 2)"),
				"content": strProp("Merged content (max 8000 chars)"),
				"revs": map[string]any{
					"type": "object", "description": "Optional optimistic-lock map of id → rev",
					"additionalProperties": map[string]any{"type": "integer"},
				},
				"reason": reasonProp(),
			}),
		},
		{
			Name:        "kb_pin",
			Description: "Pin an adopted memory so it is injected every turn (within the pinned budget).",
			InputSchema: objectSchema([]string{"id", "reason"}, map[string]any{
				"id":     strProp("Adopted memory id"),
				"rev":    revProp(),
				"reason": reasonProp(),
			}),
		},
		{
			Name:        "kb_unpin",
			Description: "Remove the pinned flag from an adopted memory.",
			InputSchema: objectSchema([]string{"id", "reason"}, map[string]any{
				"id":     strProp("Adopted memory id"),
				"rev":    revProp(),
				"reason": reasonProp(),
			}),
		},
		{
			Name:        "kb_forget",
			Description: "Forget a memory (soft delete). The row is kept and can be restored with kb_restore.",
			InputSchema: objectSchema([]string{"id", "reason"}, map[string]any{
				"id":     strProp("Memory id"),
				"rev":    revProp(),
				"reason": reasonProp(),
			}),
		},
		{
			Name:        "kb_restore",
			Description: "Restore a forgotten memory back to adopted.",
			InputSchema: objectSchema([]string{"id", "reason"}, map[string]any{
				"id":     strProp("Memory id"),
				"rev":    revProp(),
				"reason": reasonProp(),
			}),
		},
		{
			Name: "kb_tidy",
			Description: "Find near-duplicate clusters that never cross status and never include rules or pinned rows. " +
				"Dry-run by default; with apply=true each cluster is merged into one candidate row (old rows become stale with merge-source tags).",
			InputSchema: objectSchema(nil, map[string]any{
				"apply":  boolProp("Actually merge clusters (default false = dry run)"),
				"reason": reasonProp(),
			}),
		},
		{
			Name: "kb_maintain",
			Description: "Full KB maintenance pass: stale list, conflicts, near-duplicate clusters, candidate TTL sweep " +
				"(untouched candidates older than candidate_ttl_days become stale with an expiry stamp and can be restored), " +
				"and time-based importance decay (incremental, floored, capped). Dry-run by default; apply=true performs all mutations with a reason.",
			InputSchema: objectSchema(nil, map[string]any{
				"apply":              boolProp("Actually merge clusters, expire candidates and apply decay (default false = dry run)"),
				"age_days":           intProp("Stale window in days (default 30)"),
				"candidate_ttl_days": intProp("Retire untouched candidates older than this many days (default 30)"),
				"expire":             boolProp("Run the candidate TTL sweep (default true)"),
				"decay":              boolProp("Run importance decay (default true)"),
				"decay_rate_per_day": floatProp("Importance lost per idle day (default 0.005)"),
				"decay_floor":        floatProp("Lowest importance decay may reach (default 0.05)"),
				"decay_max_step":     floatProp("Maximum drop per pass (default 0.2)"),
				"limit":              intProp("Max rows per mutation step (default 500)"),
				"reason":             reasonProp(),
			}),
		},
		{
			Name:        "kb_record",
			Description: "Record whether a memory helped (ok) or misled (fail) the current task. Feeds ok_count / fail_count attribution metrics.",
			InputSchema: objectSchema([]string{"id", "outcome"}, map[string]any{
				"id":      strProp("Memory id"),
				"outcome": enumProp("Whether using the memory helped", "ok", "fail"),
				"note":    strProp("Optional short note"),
			}),
		},
		{
			Name:        "kb_stale",
			Description: "List adopted memories that were never recalled since they were created and are older than age_days; candidates for forgetting or rewriting.",
			InputSchema: objectSchema(nil, map[string]any{
				"age_days": intProp("Minimum age in days (default 30)"),
			}),
		},
		{
			Name:        "kb_doc_save",
			Description: "Create a knowledge-base document (omit id; title required) or update one (include id), with optimistic rev locking. Documents are searchable and governed in the same kb_event stream as memories.",
			InputSchema: objectSchema([]string{"reason"}, map[string]any{
				"id":      strProp("Existing doc id to update (omit to create)"),
				"title":   strProp("Document title (max 200 chars; required on create)"),
				"body":    strProp("Document body (chunked for search; whole body max 2 MiB chars)"),
				"scope":   enumProp("Document scope", "person", "project"),
				"project": strProp("Project key or project id to link"),
				"tags":    strArrayProp("Optional tags"),
				"source":  strProp("Source label (default manual)"),
				"rev":     revProp(),
				"reason":  reasonProp(),
			}),
		},
		{
			Name:        "kb_doc_search",
			Description: "Full-text search knowledge-base documents by title and chunks. Returns adopted docs unless status asks otherwise; hits carries the matching chunks (parent doc_id, index, heading, rune offset, text) plus title-only matches. Logs a doc_search event.",
			InputSchema: objectSchema([]string{"query"}, map[string]any{
				"query":   strProp("Search text (Chinese or English)"),
				"status":  enumProp("Status filter", "adopted", "deleted", "all"),
				"scope":   enumProp("Scope filter", "person", "project"),
				"project": strProp("Project key or project id filter"),
				"limit":   intProp("Max rows (default 5, max 50)"),
				"offset":  intProp("Offset (default 0)"),
			}),
		},
		{
			Name:        "kb_doc_get",
			Description: "Fetch one document by id (including soft-deleted rows) and record a doc_get event.",
			InputSchema: objectSchema([]string{"id"}, map[string]any{
				"id": strProp("Document id, e.g. doc:abc123"),
			}),
		},
		{
			Name:        "kb_doc_list",
			Description: "List documents newest first with optional status/scope/project filters; deleted documents are hidden unless requested.",
			InputSchema: objectSchema(nil, map[string]any{
				"status":  enumProp("Status filter", "adopted", "deleted", "all"),
				"scope":   enumProp("Scope filter", "person", "project"),
				"project": strProp("Project key or project id filter"),
				"limit":   intProp("Max rows (default 20, max 200)"),
				"offset":  intProp("Offset (default 0)"),
			}),
		},
		{
			Name:        "kb_doc_forget",
			Description: "Soft-delete a document (status -> deleted, row kept) with a reason; reversible via kb_doc_restore.",
			InputSchema: objectSchema([]string{"id", "reason"}, map[string]any{
				"id":     strProp("Document id"),
				"rev":    revProp(),
				"reason": reasonProp(),
			}),
		},
		{
			Name:        "kb_doc_restore",
			Description: "Restore a soft-deleted document (status -> adopted) with a reason.",
			InputSchema: objectSchema([]string{"id", "reason"}, map[string]any{
				"id":     strProp("Document id"),
				"rev":    revProp(),
				"reason": reasonProp(),
			}),
		},
		{
			Name:        "kb_attach_import",
			Description: "Import a local file as a knowledge-base attachment and searchable document, hashing it with sha256 and linking doc/attach. UTF-8 text, PDF (via local pdftotext when present) and DOCX bodies become chunked doc text; other binaries get a metadata body. Never stores secrets.",
			InputSchema: objectSchema([]string{"path", "reason"}, map[string]any{
				"path":    strProp("Local file path (absolute or ~/...)"),
				"title":   strProp("Document title (default file name)"),
				"scope":   enumProp("Scope", "person", "project"),
				"project": strProp("Project key or project id to link"),
				"tags":    strArrayProp("Optional tags"),
				"turn_id": strProp("Optional chat turn id to link"),
				"reason":  reasonProp(),
			}),
		},
		{
			Name:        "kb_attach_get",
			Description: "Fetch one attachment row by id and record an attach_get event.",
			InputSchema: objectSchema([]string{"id"}, map[string]any{
				"id": strProp("Attachment id, e.g. attach:abc123"),
			}),
		},
		{
			Name:        "kb_attach_list",
			Description: "List imported attachments newest first, optionally filtered by doc_id or turn_id.",
			InputSchema: objectSchema(nil, map[string]any{
				"doc_id":  strProp("Document id filter"),
				"turn_id": strProp("Turn id filter"),
				"limit":   intProp("Max rows (default 20, max 200)"),
				"offset":  intProp("Offset (default 0)"),
			}),
		},
		{
			Name:        "kb_project_save",
			Description: "Create a project profile (key required; omit existing key to create) or update it with optimistic rev locking. Projects anchor project-scoped docs and attachments.",
			InputSchema: objectSchema([]string{"key", "reason"}, map[string]any{
				"key":         strProp("Unique project key"),
				"name":        strProp("Display name (default key on create)"),
				"description": strProp("Project description (max 4000 chars)"),
				"path":        strProp("Optional local project path"),
				"rev":         revProp(),
				"reason":      reasonProp(),
			}),
		},
		{
			Name:        "kb_project_get",
			Description: "Fetch one project by key or id and record a project_get event.",
			InputSchema: objectSchema(nil, map[string]any{
				"key": strProp("Project key"),
				"id":  strProp("Project id, e.g. project:abc123"),
			}),
		},
		{
			Name:        "kb_project_list",
			Description: "List project profiles newest first.",
			InputSchema: objectSchema(nil, map[string]any{
				"limit":  intProp("Max rows (default 20, max 200)"),
				"offset": intProp("Offset (default 0)"),
			}),
		},
		{
			Name:        "kb_conflicts",
			Description: "Read-only conflict scan: near-duplicates (restated/similar) and contradictions (same slot key with different values, same numeric entity/unit with different values, or negation vs affirmative on the same topic), across memory candidate-vs-adopted/adopted-vs-adopted pairs and adopted document pairs. Contradictions carry confidence/evidence; low-confidence findings are listed only and never change state.",
			InputSchema: objectSchema(nil, map[string]any{
				"limit": intProp("Max rows scanned per source (candidate/adopted/doc); default 200, max 500; truncation is recorded"),
			}),
		},
		{
			Name:        "kb_stats",
			Description: "Knowledge-base governance metrics: memory counters, document/attachment/project counts, plus kb_event totals by kind, tool and origin for the window.",
			InputSchema: objectSchema(nil, map[string]any{
				"days": intProp("Event window in days (default 7, max 180)"),
			}),
		},
		{
			Name:        "kb_events",
			Description: "List recent kb_event audit entries, newest first, filtered by kind/tool/origin/session/turn/target.",
			InputSchema: objectSchema(nil, map[string]any{
				"kind":       strProp("Event kind, e.g. search / adopt / edit / forget"),
				"tool":       strProp("Tool name, e.g. kb_search"),
				"origin":     enumProp("Actor origin", "chat", "sdlc", "direct"),
				"session_id": strProp("Chat session id"),
				"turn_id":    strProp("Turn id"),
				"target_id":  strProp("Record id that the event targeted (memory/doc/attach/project)"),
				"since_days": intProp("Window in days (default 7, max 180)"),
				"limit":      intProp("Max events (default 50, max 500)"),
			}),
		},
		{
			// memory_search is a stable alias of kb_search for MCP hosts (e.g.
			// Alma's MCP memory source) that pick their memory tool by name.
			// Do not remove it as redundant: hosts depend on this name.
			Name: "memory_search",
			Description: "Stable alias of kb_search for MCP hosts that discover their memory tool by a memory_* name; same schema and handler, do not remove. " +
				"Search adopted knowledge-base memories by text. Returns rows with ids, scope/type, content and attribution counters. " +
				"Searches are logged in kb_event; cite the ones you actually relied on as [kb:<id>] in your answer.",
			InputSchema: objectSchema([]string{"query"}, map[string]any{
				"query":  strProp("Search text (Chinese or English)"),
				"scope":  enumProp("Restrict to one scope", "person", "project"),
				"scopes": strArrayProp("Restrict to several scopes (default: person + project)"),
				"limit":  intProp("Max rows (default 5, max 50)"),
			}),
		},
	}
}
