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
	"derived_from", "cites", "about",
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
}

// SchemaStatus reports what the database is missing.
type SchemaStatus struct {
	MissingTables    []string
	MissingAnalyzers []string
	MissingIndexes   []string
}

// Ready reports whether every table, analyzer and index exists.
func (s SchemaStatus) Ready() bool {
	return len(s.MissingTables) == 0 && len(s.MissingAnalyzers) == 0 && len(s.MissingIndexes) == 0
}

// ApplySchema executes the embedded schema statement by statement, so a failure
// names the statement that broke. Every statement is idempotent.
func (s *Store) ApplySchema(ctx context.Context) (int, error) {
	statements := SplitStatements(root.SchemaV1)
	for i, stmt := range statements {
		if _, err := surrealdb.Query[any](ctx, s.db, stmt, nil); err != nil {
			return i, fmt.Errorf("第 %d 条 schema 语句失败: %w\n%s", i+1, err, stmt)
		}
	}
	return len(statements), nil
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

	tables := make([]string, 0, len(requiredIndexes))
	for table := range requiredIndexes {
		tables = append(tables, table)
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
	}

	return status, nil
}

type infoDB struct {
	Tables    map[string]string `json:"tables"`
	Analyzers map[string]string `json:"analyzers"`
}

type infoTable struct {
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
