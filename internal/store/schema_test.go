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
