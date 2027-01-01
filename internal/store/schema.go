package store

import (
	"context"
	"fmt"
	"sort"
	"strings"

	root "github.com/eomecon/silphium"
	surrealdb "github.com/surrealdb/surrealdb.go/v2"
)

// requiredTables are the tables schema/0001_init.surql must have created.
var requiredTables = []string{
	"session", "turn", "attach", "run_event", "memory", "doc", "doc_chunk",
	"derived_from", "cites", "about", "task_run", "gateway_usage", "gateway_route_event",
	"project", "bot", "agent_driver_profile", "workflow_template", "work_item",
	"stage_run", "task", "gate", "artifact", "dispatch", "dispatch_event",
	"inbox_message", "prompt_template", "prompt_version", "skill", "mcp_server",
	"debug_call", "debug_feedback", "kb_event",
	"ops_capability", "ops_adapter", "ops_profile", "ops_playbook", "ops_playbook_version",
	"ops_run", "ops_step_run", "ops_gate", "ops_evidence", "ops_event", "ops_lock",
	"access_target", "access_account", "access_grant", "access_ticket", "access_session",
	"access_event", "access_recording", "access_host_key", "access_gateway",
	"event_item", "event_source", "event_message", "event_maintenance",
	"triage", "triage_case",
}

// requiredAnalyzers are the analyzers fulltext indexes depend on.
var requiredAnalyzers = []string{"zh", "en"}

// requiredIndexes maps a table to the indexes doctor expects on it.
var requiredIndexes = map[string][]string{
	"session":   {"session_created_at"},
	"turn":      {"turn_session_seq", "turn_content_ft"},
	"attach":    {"attach_turn", "attach_doc", "attach_sha256"},
	"run_event": {"run_event_run_seq"},
	"memory":    {"memory_dedupe", "memory_content_ft"},
	"doc":       {"doc_title_ft", "doc_scope_status", "doc_project", "doc_created_at"},
	// 0030: chunked fulltext search replaces the whole-body doc index.
	"doc_chunk": {"doc_chunk_doc", "doc_chunk_doc_idx", "doc_chunk_text_ft"},
	"task_run":  {"task_run_session", "task_run_turn"},
	// 0012: one locked row per session is enforced by this unique index.
	"conversation_summary": {"conversation_summary_locked_slot"},
	// 0014: retention queries filter and prune by created_at.
	"gateway_usage": {"gateway_usage_created_at"},
	// 0015: route switch/decision history filters and prunes by created_at.
	"gateway_route_event": {"gateway_route_event_created_at"},
	// 0018: SDLC control plane.
	"project":              {"project_key"},
	"bot":                  {"bot_key"},
	"agent_driver_profile": {"agent_driver_profile_key"},
	"workflow_template":    {"workflow_template_key"},
	"work_item":            {"work_item_created_at", "work_item_status"},
	"stage_run":            {"stage_run_work_item", "stage_run_attempt"},
	"task":                 {"task_work_item", "task_stage_run"},
	"gate":                 {"gate_work_item", "gate_status"},
	"artifact":             {"artifact_work_item", "artifact_stage_run"},
	"dispatch":             {"dispatch_work_item", "dispatch_stage_run", "dispatch_status"},
	"dispatch_event":       {"dispatch_event_dispatch_seq", "dispatch_event_work_item"},
	"inbox_message":        {"inbox_message_work_item"},
	"prompt_template":      {"prompt_template_key"},
	"prompt_version":       {"prompt_version_version", "prompt_version_hash"},
	// 0019: SDLC skill library and bot bindings.
	"skill": {"skill_key"},
	// 0020: SDLC MCP server registry.
	"mcp_server": {"mcp_server_key"},
	// 0021: model call debug captures.
	"debug_call": {"debug_call_created_at", "debug_call_executor_created_at"},
	// 0022: human feedback on debug captures.
	"debug_feedback": {"debug_feedback_call_id", "debug_feedback_updated_at"},
	// 0023: KB governance event stream and attribution counters.
	"kb_event": {"kb_event_ts", "kb_event_session_turn", "kb_event_origin_kind", "kb_event_target_ids"},
	// 0025: ops orchestration ledger.
	"ops_capability":       {"ops_capability_key_version"},
	"ops_adapter":          {"ops_adapter_key_version", "ops_adapter_capability"},
	"ops_profile":          {"ops_profile_key"},
	"ops_playbook":         {"ops_playbook_key"},
	"ops_playbook_version": {"ops_playbook_version_key_version", "ops_playbook_version_status"},
	"ops_run":              {"ops_run_profile_status", "ops_run_idempotency", "ops_run_target"},
	"ops_step_run":         {"ops_step_run_attempt", "ops_step_run_status"},
	"ops_gate":             {"ops_gate_run_step_status", "ops_gate_run_status"},
	"ops_evidence":         {"ops_evidence_run_created"},
	"ops_event":            {"ops_event_ts", "ops_event_run_ts", "ops_event_kind_ts"},
	"ops_lock":             {"ops_lock_target_key", "ops_lock_expires"},
	// 0027: access broker ledger.
	"access_target":    {"access_target_key"},
	"access_account":   {"access_account_key", "access_account_target"},
	"access_grant":     {"access_grant_key", "access_grant_target"},
	"access_ticket":    {"access_ticket_key", "access_ticket_token_hash", "access_ticket_session"},
	"access_session":   {"access_session_key", "access_session_trace", "access_session_target", "access_session_status", "access_session_created_at"},
	"access_event":     {"access_event_session_seq", "access_event_session_kind"},
	"access_recording": {"access_recording_key", "access_recording_session"},
	"access_host_key":  {"access_host_key_key", "access_host_key_address", "access_host_key_session"},
	"access_gateway":   {"access_gateway_key"},
	// 0034: event inbox (events).
	// 0036: IM 按会话聚合新增 event_item_conv，以及事件消息表与维护标记表。
	"event_item":        {"event_item_source_ext", "event_item_occurred_at", "event_item_status", "event_item_kind", "event_item_conv"},
	"event_source":      {"event_source_source"},
	"event_message":     {"event_message_ext", "event_message_event"},
	"event_maintenance": {"event_maintenance_key"},
	// 0035: 事件研判（triage）.
	"triage": {"triage_event_id", "triage_event_current", "triage_state", "triage_decision"},
	// 0036: triage_case.event_id 不再唯一，旧索引 triage_case_event 删除，改名重建为 triage_case_event_idx。
	"triage_case": {"triage_case_event_idx", "triage_case_category", "triage_case_category_at"},
}

// requiredFields maps a table to fields doctor expects on it. Fields added by a
// later migration belong here too: a SCHEMAFULL table rejects writes to an
// undefined field, so a missing one breaks the app, not just a query.
var requiredFields = map[string][]string{
	// memories is what the prompt of this turn carried. It is written by
	// SetTurnMemories right after the core assembles the prompt, so a missing
	// field means the injection record is silently lost.
	"turn": {"interrupted", "purged_at", "memories"},
	// memories is the same set for the execution a turn dispatched; a task_run
	// created without the field would record no link back to what it used.
	"task_run": {"memories"},
	// session is SCHEMAFULL: without these, AppendTurn's best-effort
	// last_active_at update fails silently and the list keeps created_at order,
	// and an archive cannot record what the session was about.
	"session": {"last_active_at", "archived_at", "archived_summary",
		"compact_version", "compact_version_at", "compact_version_reason", "last_sent_version"},
	"memory": {"pinned", "importance", "valid_until", "deleted_at",
		"use_count", "last_used_at", "tags", "valid_from", "source_task",
		"origin", "created_by_turn", "adopted_by", "rev",
		"inject_count", "fetch_count", "cite_count", "ok_count", "fail_count",
		"last_accessed_at", "expired_at", "last_decay_at"},
	// 0012 locked-version fields: without them a SCHEMAFULL conversation_summary
	// rejects every locked write and the 0012 backfill cannot mark a row.
	"conversation_summary": {"version", "locked", "locked_slot", "kind", "stub_map",
		"input_hash", "cache_key", "prompt_version", "watermark_pct"},
	// 0014 gateway token/cache history: every field is written on each row, so
	// a missing definition rejects the insert on a SCHEMAFULL table.
	"gateway_usage": {"created_at", "endpoint", "vendor", "model",
		"prompt_tokens", "completion_tokens", "total_tokens",
		"cached_tokens", "cache_write_tokens"},
	// 0015 route switch/decision history: every field is written on each row.
	"gateway_route_event": {"created_at", "event_id", "endpoint", "requested_model",
		"intent", "intent_reason", "estimated_tokens", "has_tools", "provider", "model",
		"billing", "billing_class", "billing_fallback", "switched", "switch_kind",
		"previous_provider", "previous_model", "previous_billing_class", "score",
		"latency_ms", "status", "upstream_error", "breakdown_json", "rejected_json"},
	// 0018 SDLC control plane. Each row is written with all of these fields;
	// SCHEMAFULL rejects an insert that names an undefined field.
	"doc": {"rev", "status", "source", "tags", "updated_by", "updated_at", "deleted_at", "chunked"},
	// 0030 chunked search: doc_chunk rows are written by ReplaceKBDocChunks.
	"doc_chunk":            {"doc", "idx", "text", "heading", "offset", "created_at"},
	"attach":               {"doc", "source"},
	"project":              {"key", "name", "path", "description", "rev", "updated_by", "created_at", "updated_at"},
	"bot":                  {"key", "name", "role", "description", "system_prompt", "driver_profile_key", "allowed_tools", "skill_keys", "enabled"},
	"agent_driver_profile": {"key", "name", "driver", "model", "permission_mode", "timeout_seconds"},
	"workflow_template":    {"key", "name", "description", "type", "version", "workflow"},
	"work_item":            {"project", "title", "description", "type", "workflow_key", "workspace", "status", "current_stage", "intent", "intent_confidence", "summary", "error", "completed_at"},
	"stage_run":            {"work_item", "stage", "attempt", "role", "status", "outcome", "summary", "output", "error", "started_at", "completed_at"},
	"task":                 {"work_item", "stage_run", "title", "role", "status", "summary"},
	"gate":                 {"work_item", "stage_run", "stage", "kind", "status", "title", "description", "decision_note", "decided_by", "decided_at"},
	"artifact":             {"work_item", "stage_run", "kind", "name", "content", "data"},
	"dispatch":             {"work_item", "stage_run", "task", "bot", "bot_key", "bot_role", "driver_key", "workflow_key", "stage", "status", "session_id", "model", "permission_mode", "cwd", "prompt_version", "prompt_hash", "prompt_text", "error", "usage", "started_at", "completed_at"},
	"dispatch_event":       {"dispatch", "work_item", "seq", "type", "payload"},
	"inbox_message":        {"work_item", "sender", "recipient", "kind", "content", "data"},
	"prompt_template":      {"key", "name", "description"},
	"prompt_version":       {"template", "template_key", "version", "hash", "text", "layers"},
	"skill":                {"key", "name", "description", "path", "source", "source_path"},
	"mcp_server":           {"key", "name", "description", "transport", "command", "args", "url", "env", "headers", "enabled"},
	// 0021 debug captures: SCHEMAFULL rejects inserts naming undefined fields.
	"debug_call": {"created_at", "executor", "session_id", "turn_id", "model", "endpoint",
		"status", "error_code", "error_message", "latency_ms", "ttft_ms", "finish_reason",
		"prompt_chars", "system_chars", "messages_count", "tools_count", "output_chars",
		"tool_call_count", "prompt_tokens",
		"completion_tokens", "total_tokens", "cached_tokens", "cache_write_tokens",
		"raw_request", "raw_response", "output_text", "tool_calls",
		"request_truncated", "response_truncated", "reasoning_redacted"},
	"debug_feedback": {"call_id", "rating", "tags", "note", "updated_at"},
	// 0023 KB governance events: every field is written with defaults by the
	// event writer, so a missing definition rejects the insert on SCHEMAFULL.
	"kb_event": {"ts", "kind", "tool", "origin", "session_id", "turn_id", "bot_key",
		"work_item_id", "stage_run_id", "dispatch_id", "query", "target_ids",
		"hit_ids", "payload", "outcome", "latency_ms"},
	// 0025 ops orchestration ledger.
	"ops_capability": {"key", "version", "name", "description", "input_schema", "output_schema",
		"effect", "risk", "idempotent", "timeout_sec", "docs", "source_skill", "package_hash",
		"created_at", "created_by"},
	"ops_adapter": {"key", "version", "capability", "capability_version", "kind", "command",
		"args_template", "url", "method", "headers_ref", "env_allowlist", "workdir", "mounts",
		"network", "image", "timeout_sec", "max_output_bytes", "source_skill", "package_path",
		"package_hash", "created_at", "created_by"},
	"ops_profile": {"key", "project", "env", "bindings", "vars", "secret_refs", "policy", "rev",
		"created_at", "created_by", "updated_at", "updated_by"},
	"ops_playbook": {"key", "name", "description", "rev", "created_at", "created_by",
		"updated_at", "updated_by"},
	"ops_playbook_version": {"playbook_key", "version", "status", "definition", "content_hash",
		"validation_summary", "confirmed_at", "confirmed_by", "rev", "created_at", "created_by"},
	"ops_run": {"playbook_key", "playbook_version", "profile_key", "profile_snapshot", "params",
		"status", "idempotency_key", "target_key", "current_step", "failure_step", "cancel_reason",
		"summary", "started_at", "updated_at", "ended_at", "session_id", "turn_id", "bot_key",
		"work_item_id", "stage_run_id", "dispatch_id", "rev"},
	"ops_step_run": {"run", "step_id", "capability", "capability_version", "adapter",
		"adapter_version", "attempt", "status", "input_digest", "output_summary", "error_kind",
		"retryable", "checkpoint", "evidence_refs", "started_at", "ended_at"},
	"ops_gate": {"run", "step_id", "status", "prompt", "risk_summary", "requested_at",
		"decided_at", "decided_by", "comment", "session_id", "turn_id", "bot_key",
		"work_item_id", "stage_run_id", "dispatch_id"},
	"ops_evidence": {"run", "step_id", "kind", "media_type", "content", "original_bytes",
		"truncated", "content_sha256", "created_at"},
	"ops_event": {"ts", "kind", "run", "step_id", "gate_id", "playbook_key", "playbook_version",
		"profile_key", "session_id", "turn_id", "bot_key", "work_item_id", "stage_run_id",
		"dispatch_id", "reason", "payload"},
	"ops_lock": {"target_key", "run_id", "acquired_at", "heartbeat_at", "expires_at"},
	"access_target": {"key", "kind", "name", "project", "env", "address", "port", "engine",
		"database", "kube_context", "gateway_key", "tls", "labels", "enabled", "created_at",
		"created_by", "updated_at", "updated_by"},
	"access_account": {"key", "target_key", "auth_type", "username", "secret_ref", "is_default",
		"enabled", "created_at", "created_by", "updated_at", "updated_by"},
	"access_grant": {"key", "target_key", "account_key", "profile_key", "effect", "argv_allow",
		"argv_deny", "query_allow", "query_deny", "kube_namespaces", "kube_resources",
		"kube_verbs", "kube_deny", "allow_shell", "allow_pty", "allow_sftp",
		"require_approval", "enabled", "created_at", "created_by", "updated_at", "updated_by"},
	"access_ticket": {"key", "token_hash", "session_key", "target_key", "account_key", "effect",
		"expires_at", "used_at", "created_at"},
	"access_session": {"key", "trace_session", "trace_turn", "trace_run", "trace_step", "actor",
		"profile_key", "target_key", "account_key", "protocol", "mode", "status", "effect",
		"command", "policy_snapshot", "approval_ref", "host_key_fingerprint", "host_key_address",
		"gateway_key", "started_at", "ended_at", "exit_code", "error_kind", "error", "bytes_in",
		"bytes_out", "truncated", "recording_key", "event_seq", "created_at", "updated_at"},
	"access_event": {"session_key", "seq", "ts", "kind", "actor", "payload"},
	"access_recording": {"key", "session_key", "format", "path", "sha256", "size", "encrypted",
		"key_id", "wrapped_key", "duration_ms", "truncated", "created_at"},
	"access_host_key": {"key", "session_key", "target_key", "address", "algorithm", "fingerprint",
		"status", "first_seen", "approved_at", "approved_by"},
	"access_gateway": {"key", "name", "address", "port", "username", "auth_type", "secret_ref",
		"enabled", "created_at", "updated_at"},
	"event_item": {"source", "kind", "external_id", "title", "body", "body_truncated",
		"sender_name", "sender_id", "conversation_name", "conversation_id", "message_count",
		"occurred_at", "received_at", "status", "notify_state", "notified_at", "notify_error",
		"oa_state", "oa_instance_id"},
	"event_message": {"source", "external_id", "event_id", "sender_name", "sender_id", "body",
		"occurred_at", "received_at", "mentioned"},
	"event_maintenance": {"key", "done_at"},
	"event_source": {"source", "paused", "last_event_at", "dropped_count", "last_drop",
		"last_drop_at", "updated_at"},
	"triage": {"event_id", "event_kind", "current", "state", "message_count", "error", "category",
		"category_def", "evidence", "draft", "metrics", "checks", "verdict", "ai_verdict",
		"decision", "corrections", "send_state", "send_error", "created_at", "started_at",
		"finished_at", "decided_at", "sent_at"},
	"triage_case": {"event_id", "triage_id", "category", "category_def", "decision", "answer",
		"verdict", "ai_verdict", "checks", "evidence_snapshot", "metrics_snapshot",
		"event_occurred_at", "closed_at"},
}

// SchemaStatus reports what the database is missing.
type SchemaStatus struct {
	MissingTables    []string
	MissingAnalyzers []string
	MissingIndexes   []string
	MissingFields    []string
}

// Ready reports whether every table, analyzer, index and field exists.
func (s SchemaStatus) Ready() bool {
	return len(s.MissingTables) == 0 && len(s.MissingAnalyzers) == 0 &&
		len(s.MissingIndexes) == 0 && len(s.MissingFields) == 0
}

// Describe renders the schema verdict in one place: which database was
// inspected, what is missing, and the command that fixes it. chat, doctor and
// the tests all print this string, so the wording of "缺少…" cannot fork.
//
// endpoint, ns and db are the values the caller actually connected with, not
// the defaults. When `make schema` wrote to a different database, that
// difference is the only thing in the message that explains the failure.
func (s SchemaStatus) Describe(endpoint, ns, db string) string {
	var b strings.Builder
	if s.Ready() {
		fmt.Fprintf(&b, "schema: 已应用（%s ns=%s db=%s）", endpoint, ns, db)
		return b.String()
	}

	fmt.Fprintf(&b, "schema 未应用（%s ns=%s db=%s）\n", endpoint, ns, db)
	if len(s.MissingTables) > 0 {
		fmt.Fprintf(&b, "  缺少表: %s\n", strings.Join(s.MissingTables, ", "))
	}
	if len(s.MissingAnalyzers) > 0 {
		fmt.Fprintf(&b, "  缺少 analyzer: %s\n", strings.Join(s.MissingAnalyzers, ", "))
	}
	if len(s.MissingIndexes) > 0 {
		fmt.Fprintf(&b, "  缺少索引: %s\n", strings.Join(s.MissingIndexes, ", "))
	}
	if len(s.MissingFields) > 0 {
		fmt.Fprintf(&b, "  缺少字段: %s\n", strings.Join(s.MissingFields, ", "))
	}
	b.WriteString(repairHint(endpoint, ns, db))
	return b.String()
}

// repairHint names a command that actually writes to the database that failed
// the check.
//
// `make schema` takes ENDPOINT, NS and DB, but NS and DB do not survive: every
// migration opens with `USE NS silphium DB main;`, and SurrealDB lets that
// statement override the CLI's --ns/--db, so `make schema NS=x DB=y` records
// the schema in silphium/main all the same. Suggesting it for any other
// namespace or database would repeat the mistake this message exists to catch,
// so the non-default case strips the USE lines instead.
func repairHint(endpoint, ns, db string) string {
	if ns == "silphium" && db == "main" {
		return fmt.Sprintf("先运行: make schema ENDPOINT=%s\n", endpoint)
	}
	return fmt.Sprintf(
		"schema/*.surql 每份都以 `USE NS silphium DB main;` 开头，会压过 make schema 的 NS=/DB=；"+
			"要写进 ns=%s db=%s，去掉这些行再应用（在仓库根目录执行）:\n"+
			"  bin=$(scripts/install-surreal.sh) && for f in schema/*.surql; do grep -v '^USE ' \"$f\" | \"$bin\" sql -e %s -u \"${SILPHIUM_USER:-root}\" -p \"${SILPHIUM_PASS:-root}\" --ns %s --db %s || exit 1; done\n",
		ns, db, endpoint, ns, db)
}

// ApplySchema executes the embedded migrations in file order, statement by
// statement, so a failure names the file and statement that broke. Every
// statement is idempotent, so applying the whole set again is a no-op.
func (s *Store) ApplySchema(ctx context.Context) (int, error) {
	migrations, err := root.Migrations()
	if err != nil {
		return 0, err
	}

	applied := 0
	for _, migration := range migrations {
		for i, stmt := range SplitStatements(migration.SQL) {
			if _, err := surrealdb.Query[any](ctx, s.db, stmt, nil); err != nil {
				return applied, fmt.Errorf("%s 第 %d 条语句失败: %w\n%s", migration.Name, i+1, err, stmt)
			}
			applied++
		}
	}
	return applied, nil
}

// SchemaStatus reads the live definitions and lists what is missing.
func (s *Store) SchemaStatus(ctx context.Context) (SchemaStatus, error) {
	var status SchemaStatus

	var info infoDB
	var err error
	if info, err = single[infoDB](ctx, s.db, "INFO FOR DB;", nil); err != nil {
		return status, fmt.Errorf("读取库结构失败: %w", err)
	}

	for _, table := range requiredTables {
		if _, ok := info.Tables[table]; !ok {
			status.MissingTables = append(status.MissingTables, table)
		}
	}
	for _, analyzer := range requiredAnalyzers {
		if _, ok := info.Analyzers[analyzer]; !ok {
			status.MissingAnalyzers = append(status.MissingAnalyzers, analyzer)
		}
	}

	// One INFO FOR TABLE per table feeds both the index and the field checks.
	tables := make([]string, 0, len(requiredIndexes)+len(requiredFields))
	seen := make(map[string]bool, len(requiredIndexes)+len(requiredFields))
	for table := range requiredIndexes {
		if !seen[table] {
			seen[table] = true
			tables = append(tables, table)
		}
	}
	for table := range requiredFields {
		if !seen[table] {
			seen[table] = true
			tables = append(tables, table)
		}
	}
	sort.Strings(tables)

	for _, table := range tables {
		var got infoTable
		if got, err = single[infoTable](ctx, s.db, "INFO FOR TABLE "+table+";", nil); err != nil {
			return status, fmt.Errorf("读取表 %s 的结构失败: %w", table, err)
		}
		for _, index := range requiredIndexes[table] {
			if _, ok := got.Indexes[index]; !ok {
				status.MissingIndexes = append(status.MissingIndexes, table+"."+index)
			}
		}
		for _, field := range requiredFields[table] {
			if _, ok := got.Fields[field]; !ok {
				status.MissingFields = append(status.MissingFields, table+"."+field)
			}
		}
	}

	return status, nil
}

type infoDB struct {
	Tables    map[string]string `json:"tables"`
	Analyzers map[string]string `json:"analyzers"`
}

type infoTable struct {
	Fields  map[string]string `json:"fields"`
	Indexes map[string]string `json:"indexes"`
}

// SplitStatements strips -- and # comments and splits a schema file into
// statements. The schema files are ours, so a plain split on ";" is enough:
// comments carry the only free-form text, and no statement holds a literal ";".
func SplitStatements(src string) []string {
	var b strings.Builder
	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "--") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}

	var statements []string
	for _, raw := range strings.Split(b.String(), ";") {
		if stmt := strings.TrimSpace(raw); stmt != "" {
			statements = append(statements, stmt+";")
		}
	}
	return statements
}
