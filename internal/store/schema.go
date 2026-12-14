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
	"session", "turn", "attach", "run_event", "memory", "doc",
	"derived_from", "cites", "about", "task_run",
}

// requiredAnalyzers are the analyzers fulltext indexes depend on.
var requiredAnalyzers = []string{"zh", "en"}

// requiredIndexes maps a table to the indexes doctor expects on it.
var requiredIndexes = map[string][]string{
	"session":   {"session_created_at"},
	"turn":      {"turn_session_seq", "turn_content_ft"},
	"attach":    {"attach_turn"},
	"run_event": {"run_event_run_seq"},
	"memory":    {"memory_dedupe", "memory_content_ft"},
	"doc":       {"doc_title_ft", "doc_body_ft"},
	"task_run":  {"task_run_session", "task_run_turn"},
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
	"session": {"last_active_at", "archived_at", "archived_summary"},
	"memory": {"pinned", "importance", "valid_until", "deleted_at",
		"use_count", "last_used_at", "tags", "valid_from", "source_task"},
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
