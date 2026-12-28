package sdlc

import (
	"encoding/json"
	"testing"
)

func TestBuiltinWorkflowsValid(t *testing.T) {
	workflows := BuiltinWorkflows()
	if len(workflows) != 3 {
		t.Fatalf("expected 3 workflows, got %d", len(workflows))
	}
	for _, wf := range workflows {
		if err := ValidateWorkflow(wf); err != nil {
			t.Fatalf("invalid workflow %s: %v", wf.Key, err)
		}
	}
}

func TestBugfixBackflow(t *testing.T) {
	wf, ok := WorkflowForType(TypeBugfix)
	if !ok {
		t.Fatal("bugfix workflow missing")
	}
	review, _ := wf.Stage(StageReview)
	if next, ok := wf.Next(review, OutcomeChangesRequested); !ok || next != StageImplementation {
		t.Fatalf("changes_requested should go back to implementation, got %s %v", next, ok)
	}
	test, _ := wf.Stage(StageTest)
	if next, ok := wf.Next(test, OutcomeFail); !ok || next != StageImplementation {
		t.Fatalf("test fail should go back to implementation, got %s %v", next, ok)
	}
	release, _ := wf.Stage(StageRelease)
	if !release.HumanGate {
		t.Fatal("release stage must have human gate")
	}
	if next, ok := wf.Next(release, OutcomeRejected); !ok || next != StageImplementation {
		t.Fatalf("release rejection should go back to implementation, got %s %v", next, ok)
	}
	if next, ok := wf.Next(release, OutcomePass); !ok || next != StageDone {
		t.Fatalf("release pass should finish, got %s %v", next, ok)
	}
}

func TestStageOutputSchema(t *testing.T) {
	wf, _ := WorkflowByKey("bugfix")
	review, _ := wf.Stage(StageReview)
	schema := StageOutputSchema(review)
	var decoded map[string]any
	if err := json.Unmarshal(schema, &decoded); err != nil {
		t.Fatalf("schema invalid JSON: %v", err)
	}
	props := decoded["properties"].(map[string]any)
	status := props["status"].(map[string]any)
	enum := status["enum"].([]any)
	got := map[string]bool{}
	for _, v := range enum {
		got[v.(string)] = true
	}
	for _, want := range []string{"pass", "changes_requested", "blocked"} {
		if !got[want] {
			t.Fatalf("review schema missing status %q: %v", want, enum)
		}
	}
	if !got["changes_requested"] {
		t.Fatal("review schema must allow changes_requested")
	}
}

func TestMaintenanceWorkflow(t *testing.T) {
	wf, ok := WorkflowForType(TypeMaintenance)
	if !ok || wf.Key != "maintenance" {
		t.Fatalf("maintenance workflow missing: %+v %v", wf, ok)
	}
	impl, ok := wf.Stage(StageImplementation)
	if !ok {
		t.Fatal("maintenance workflow missing implementation stage")
	}
	if next, ok := wf.Next(impl, OutcomePass); !ok || next != StageReview {
		t.Fatalf("maintenance implementation pass should go to review, got %s %v", next, ok)
	}
}
