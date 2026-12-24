package store

import (
	"strings"
	"testing"
)

func TestSchemaStatusDescribe(t *testing.T) {
	status := SchemaStatus{
		MissingTables:  []string{"task_run"},
		MissingIndexes: []string{"turn.turn_content_ft"},
		MissingFields:  []string{"turn.memories"},
	}

	got := status.Describe("ws://db.internal:9000", "silphium_test", "eval")

	// Every missing item and the connection it was read from must be in the
	// text: a `make schema` against another database is otherwise invisible.
	for _, want := range []string{
		"task_run",
		"turn.turn_content_ft",
		"turn.memories",
		"ws://db.internal:9000",
		"silphium_test",
		"eval",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Describe missing %q in:\n%s", want, got)
		}
	}

	// The repair hint has to name something that really writes to this ns/db.
	// `make schema NS=x DB=y` does not: the migrations' USE line wins.
	for _, want := range []string{"scripts/install-surreal.sh", "grep -v '^USE '", "--ns silphium_test", "--db eval", "ws://db.internal:9000"} {
		if !strings.Contains(got, want) {
			t.Errorf("Describe repair hint missing %q in:\n%s", want, got)
		}
	}
}

func TestSchemaStatusDescribeDefaultTargetSuggestsMakeSchema(t *testing.T) {
	status := SchemaStatus{MissingIndexes: []string{"turn.turn_content_ft"}}
	got := status.Describe("ws://127.0.0.1:20180", "silphium", "main")
	if !strings.Contains(got, "make schema ENDPOINT=ws://127.0.0.1:20180") {
		t.Errorf("default target should suggest make schema, got:\n%s", got)
	}
}

func TestSchemaStatusDescribeReady(t *testing.T) {
	got := SchemaStatus{}.Describe("ws://127.0.0.1:20180", "silphium", "main")
	if !strings.Contains(got, "已应用") {
		t.Errorf("ready status should say 已应用, got:\n%s", got)
	}
	for _, want := range []string{"ws://127.0.0.1:20180", "silphium", "main"} {
		if !strings.Contains(got, want) {
			t.Errorf("ready description missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "缺少") {
		t.Errorf("ready description should list nothing missing, got:\n%s", got)
	}
}

// TestRequiredFieldsCoverLockColumns: the 0012 locked-version columns and the
// unique lock-slot index must be part of what doctor checks, otherwise a
// database missing them reports Ready and the first locked write fails.
func TestRequiredFieldsCoverLockColumns(t *testing.T) {
	fields := map[string]bool{}
	for _, f := range requiredFields["conversation_summary"] {
		fields[f] = true
	}
	for _, want := range []string{"version", "locked", "locked_slot", "kind", "stub_map", "input_hash", "cache_key", "prompt_version", "watermark_pct"} {
		if !fields[want] {
			t.Errorf("requiredFields[conversation_summary] missing %q: %v", want, requiredFields["conversation_summary"])
		}
	}
	sessionFields := map[string]bool{}
	for _, f := range requiredFields["session"] {
		sessionFields[f] = true
	}
	for _, want := range []string{"compact_version", "compact_version_at", "compact_version_reason", "last_sent_version"} {
		if !sessionFields[want] {
			t.Errorf("requiredFields[session] missing %q: %v", want, requiredFields["session"])
		}
	}
	found := false
	for _, idx := range requiredIndexes["conversation_summary"] {
		if idx == "conversation_summary_locked_slot" {
			found = true
		}
	}
	if !found {
		t.Errorf("requiredIndexes[conversation_summary] missing conversation_summary_locked_slot: %v", requiredIndexes["conversation_summary"])
	}
}
