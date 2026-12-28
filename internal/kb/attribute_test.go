package kb

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/store"
)

func TestCitationIDs(t *testing.T) {
	text := "依据 [kb:memory:a] 和 [kb:memory:b]，再提一次 [kb:memory:a]。不合法：[kb:] [kb:bad id]"
	got := CitationIDs(text)
	want := []string{"memory:a", "memory:b"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CitationIDs = %v, want %v", got, want)
	}
	if got := CitationIDs("没有引用"); got != nil {
		t.Fatalf("CitationIDs(no cites) = %v, want nil", got)
	}
}

type fakeEventSink struct {
	events []store.KBEvent
}

func (f *fakeEventSink) InsertKBEvent(_ context.Context, ev store.KBEvent) (string, error) {
	f.events = append(f.events, ev)
	return "kb_event:1", nil
}

type fakeAttributor struct {
	existing map[string]bool
	cites    []string
	outcomes map[string]int
}

func (f *fakeAttributor) BumpCite(_ context.Context, id string) (bool, error) {
	if !f.existing[id] {
		return false, nil
	}
	f.cites = append(f.cites, id)
	return true, nil
}

func (f *fakeAttributor) RecordOutcome(_ context.Context, id string, ok bool) error {
	if f.outcomes == nil {
		f.outcomes = map[string]int{}
	}
	if ok {
		f.outcomes[id]++
	} else {
		f.outcomes[id]--
	}
	return nil
}

func TestLogInjectionEvent(t *testing.T) {
	sink := &fakeEventSink{}
	actor := driver.Actor{SessionID: "s1", TurnID: "t1"}
	if err := LogInjection(context.Background(), sink, actor, "中文标点", []string{"memory:a", "memory:a", "memory:b"}); err != nil {
		t.Fatalf("LogInjection: %v", err)
	}
	if len(sink.events) != 1 {
		t.Fatalf("events = %d, want 1", len(sink.events))
	}
	ev := sink.events[0]
	if ev.Kind != "inject" || ev.Tool != "recall" || ev.Origin != "chat" {
		t.Fatalf("event = %+v", ev)
	}
	if ev.SessionID != "s1" || ev.TurnID != "t1" || ev.Query != "中文标点" {
		t.Fatalf("attribution = %+v", ev)
	}
	if !reflect.DeepEqual(ev.HitIDs, []string{"memory:a", "memory:b"}) {
		t.Fatalf("hit ids = %v", ev.HitIDs)
	}
	if ev.Outcome != "ok" {
		t.Fatalf("outcome = %q", ev.Outcome)
	}
}

func TestAttributeReplyWritesCiteAndOutcome(t *testing.T) {
	sink := &fakeEventSink{}
	mem := &fakeAttributor{existing: map[string]bool{"memory:a": true, "memory:b": true}}
	actor := driver.Actor{SessionID: "s1", TurnID: "t1"}
	cited := AttributeReply(context.Background(), sink, mem, actor, "结论 [kb:memory:a] 以及 [kb:memory:missing]", true)
	if !reflect.DeepEqual(cited, []string{"memory:a"}) {
		t.Fatalf("cited = %v", cited)
	}
	if !reflect.DeepEqual(mem.cites, []string{"memory:a"}) {
		t.Fatalf("cites = %v", mem.cites)
	}
	if mem.outcomes["memory:a"] != 1 {
		t.Fatalf("outcomes = %v", mem.outcomes)
	}
	if len(sink.events) != 2 {
		t.Fatalf("events = %d, want cite + outcome", len(sink.events))
	}
	if sink.events[0].Kind != "cite" || sink.events[0].TargetIDs[0] != "memory:a" || sink.events[0].Outcome != "ok" {
		t.Fatalf("cite event = %+v", sink.events[0])
	}
	if sink.events[1].Kind != "outcome" || sink.events[1].Tool != "auto_outcome" || sink.events[1].TargetIDs[0] != "memory:a" {
		t.Fatalf("outcome event = %+v", sink.events[1])
	}

	// A failed turn attributes the citation but must not backfill a failure
	// outcome on its own.
	sink = &fakeEventSink{}
	mem = &fakeAttributor{existing: map[string]bool{"memory:a": true}}
	cited = AttributeReply(context.Background(), sink, mem, actor, "结论 [kb:memory:a]", false)
	if !reflect.DeepEqual(cited, []string{"memory:a"}) || len(mem.outcomes) != 0 {
		t.Fatalf("failed reply attributed=%v outcomes=%v", cited, mem.outcomes)
	}
	if !reflect.DeepEqual(mem.cites, []string{"memory:a"}) {
		t.Fatalf("failed reply cites = %v", mem.cites)
	}
}

func TestBuiltinSkillDirPreservesEdits(t *testing.T) {
	base := t.TempDir()
	dir, err := BuiltinSkillDir(base)
	if err != nil {
		t.Fatalf("BuiltinSkillDir: %v", err)
	}
	if dir != filepath.Join(base, "silphium-kb") {
		t.Fatalf("dir = %q", dir)
	}
	path := filepath.Join(dir, "SKILL.md")
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		t.Fatalf("SKILL.md missing: %v", err)
	}
	if err := os.WriteFile(path, []byte("custom"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := BuiltinSkillDir(base); err != nil {
		t.Fatalf("BuiltinSkillDir second: %v", err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "custom" {
		t.Fatalf("existing skill overwritten: %q", data)
	}
}
