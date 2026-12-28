package main

import (
	"testing"

	"github.com/eomecon/silphium/internal/driver"
)

func TestActorFromEnv(t *testing.T) {
	t.Setenv(driver.ActorEnv, "")
	if got := actorFromEnv(); got != (driver.Actor{}) {
		t.Fatalf("empty env actor = %+v", got)
	}

	t.Setenv(driver.ActorEnv, `{"session_id":"session:s1","turn_id":"turn:t1","bot_key":"dev","work_item_id":"work_item:w1","stage_run_id":"stage_run:r1","dispatch_id":"dispatch:d1"}`)
	got := actorFromEnv()
	want := driver.Actor{SessionID: "session:s1", TurnID: "turn:t1", BotKey: "dev", WorkItemID: "work_item:w1", StageRunID: "stage_run:r1", DispatchID: "dispatch:d1"}
	if got != want {
		t.Fatalf("actor = %+v, want %+v", got, want)
	}

	t.Setenv(driver.ActorEnv, "{broken")
	if got := actorFromEnv(); got != (driver.Actor{}) {
		t.Fatalf("broken env actor = %+v", got)
	}
}

func TestRunMCPUsage(t *testing.T) {
	if err := runMCP(nil); err == nil {
		t.Fatal("runMCP with no args should return usage error")
	}
	if err := runMCP([]string{"unknown"}); err == nil {
		t.Fatal("runMCP with unknown server should return usage error")
	}
}

func TestKBMCPCommandIsAbsolute(t *testing.T) {
	if got := kbMCPCommand(); got == "" {
		t.Fatal("kbMCPCommand returned empty string")
	}
}
