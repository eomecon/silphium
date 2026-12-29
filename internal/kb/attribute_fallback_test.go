package kb

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/store"
)

// alignEventSink extends fakeEventSink with the event listing the fallback and
// task_run binding use.
type alignEventSink struct {
	events []store.KBEvent
}

func (f *alignEventSink) InsertKBEvent(_ context.Context, ev store.KBEvent) (string, error) {
	f.events = append(f.events, ev)
	return "kb_event:1", nil
}

func (f *alignEventSink) ListKBEvents(_ context.Context, filter store.KBEventFilter) ([]store.KBEvent, error) {
	out := make([]store.KBEvent, 0, len(f.events))
	for i := len(f.events) - 1; i >= 0; i-- {
		ev := f.events[i]
		if filter.Kind != "" && ev.Kind != filter.Kind {
			continue
		}
		if filter.Tool != "" && ev.Tool != filter.Tool {
			continue
		}
		if filter.TurnID != "" && ev.TurnID != filter.TurnID {
			continue
		}
		out = append(out, ev)
	}
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

// alignAttributor implements MemoryAttributor plus the Get the alignment path
// needs, keeping contents in memory.
type alignAttributor struct {
	items    map[string]string
	cites    []string
	outcomes map[string][]bool
}

func (f *alignAttributor) BumpCite(_ context.Context, id string) (bool, error) {
	if _, ok := f.items[id]; !ok {
		return false, nil
	}
	f.cites = append(f.cites, id)
	return true, nil
}

func (f *alignAttributor) RecordOutcome(_ context.Context, id string, ok bool) error {
	if f.outcomes == nil {
		f.outcomes = map[string][]bool{}
	}
	f.outcomes[id] = append(f.outcomes[id], ok)
	return nil
}

func (f *alignAttributor) Get(_ context.Context, id string) (core.Item, error) {
	content, ok := f.items[id]
	if !ok {
		return core.Item{}, errors.New("not found")
	}
	return core.Item{ID: id, Content: content}, nil
}

func eventsOfTool(events []store.KBEvent, tool string) []store.KBEvent {
	var out []store.KBEvent
	for _, ev := range events {
		if ev.Tool == tool {
			out = append(out, ev)
		}
	}
	return out
}

const alignMemory = "发布前必须运行 make test 并确认全部测试通过"

func TestAttributeReplyFallbackHighConfidence(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{"memory:a": alignMemory}}
	actor := driver.Actor{SessionID: "s1", TurnID: "t1"}
	if err := LogInjection(context.Background(), sink, actor, "发版流程", []string{"memory:a"}); err != nil {
		t.Fatal(err)
	}
	reply := "按之前说好的，发布前必须运行 make test 并确认全部测试通过，然后再打标签。"
	cited := AttributeReply(context.Background(), sink, mem, actor, reply, true)
	if !reflect.DeepEqual(cited, []string{"memory:a"}) {
		t.Fatalf("cited = %v", cited)
	}
	if !reflect.DeepEqual(mem.cites, []string{"memory:a"}) {
		t.Fatalf("cites = %v", mem.cites)
	}
	if got := mem.outcomes["memory:a"]; len(got) != 1 || !got[0] {
		t.Fatalf("outcomes = %v", mem.outcomes)
	}
	align := eventsOfTool(sink.events, "auto_align")
	if len(align) != 1 {
		t.Fatalf("align events = %+v, want one inferred cite", align)
	}
	ev := align[0]
	if ev.Kind != "cite" || ev.Outcome != "ok" {
		t.Fatalf("align event = %+v", ev)
	}
	if ev.Payload["source"] != "inferred_citation" || ev.Payload["confidence"] != "high" || ev.Payload["counted"] != true {
		t.Fatalf("align payload = %+v", ev.Payload)
	}
	if ev.Payload["who"] != "auto" || ev.Payload["why"] == nil {
		t.Fatalf("align audit payload = %+v", ev.Payload)
	}
	autoOutcome := eventsOfTool(sink.events, "auto_outcome")
	if len(autoOutcome) != 1 || autoOutcome[0].Payload["source"] != "inferred_citation" || autoOutcome[0].Payload["who"] != "auto" {
		t.Fatalf("outcome events = %+v", autoOutcome)
	}
}

func TestAttributeReplyFallbackUsesRecallEvent(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{"memory:a": alignMemory}}
	actor := driver.Actor{SessionID: "s1", TurnID: "t1"}
	sink.events = append(sink.events, store.KBEvent{
		Kind: "search", Tool: "kb_search", SessionID: "s1", TurnID: "t1",
		HitIDs: []string{"memory:a"}, Outcome: "ok",
	})
	reply := "按之前说好的，发布前必须运行 make test 并确认全部测试通过，然后再打标签。"
	if cited := AttributeReply(context.Background(), sink, mem, actor, reply, true); !reflect.DeepEqual(cited, []string{"memory:a"}) {
		t.Fatalf("cited = %v", cited)
	}
}

func TestAttributeReplyFallbackLowConfidenceRecordsEventOnly(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{
		"memory:a": "回复里不要使用中文全角标点",
	}}
	actor := driver.Actor{SessionID: "s1", TurnID: "t1"}
	if err := LogInjection(context.Background(), sink, actor, "标点", []string{"memory:a"}); err != nil {
		t.Fatal(err)
	}
	cited := AttributeReply(context.Background(), sink, mem, actor, "我会注意中文全角标点的使用。", true)
	if len(cited) != 0 {
		t.Fatalf("cited = %v, want none", cited)
	}
	if len(mem.cites) != 0 || len(mem.outcomes) != 0 {
		t.Fatalf("low confidence moved counters: cites=%v outcomes=%v", mem.cites, mem.outcomes)
	}
	align := eventsOfTool(sink.events, "auto_align")
	if len(align) != 1 {
		t.Fatalf("align events = %+v, want one low-confidence note", align)
	}
	ev := align[0]
	if ev.Kind != "align" || ev.Outcome != "skipped" || ev.Payload["confidence"] != "low" || ev.Payload["counted"] != false {
		t.Fatalf("align event = %+v", ev)
	}
	if ev.Payload["who"] != "auto" || ev.Payload["why"] == nil {
		t.Fatalf("align audit payload = %+v", ev.Payload)
	}
}

func TestAttributeReplyFallbackUnrelatedReplyDoesNotMatch(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{"memory:a": alignMemory}}
	actor := driver.Actor{SessionID: "s1", TurnID: "t1"}
	if err := LogInjection(context.Background(), sink, actor, "发版流程", []string{"memory:a"}); err != nil {
		t.Fatal(err)
	}
	cited := AttributeReply(context.Background(), sink, mem, actor, "今天天气不错，适合出门散步。", true)
	if len(cited) != 0 || len(mem.cites) != 0 || len(mem.outcomes) != 0 {
		t.Fatalf("unrelated reply attributed: cited=%v cites=%v outcomes=%v", cited, mem.cites, mem.outcomes)
	}
	if align := eventsOfTool(sink.events, "auto_align"); len(align) != 0 {
		t.Fatalf("unrelated reply left align events: %+v", align)
	}
}

func TestAttributeReplyExplicitCitationSkipsFallback(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{
		"memory:a": alignMemory,
		"memory:b": "另一条无关的记忆内容",
	}}
	actor := driver.Actor{SessionID: "s1", TurnID: "t1"}
	if err := LogInjection(context.Background(), sink, actor, "发版流程", []string{"memory:a", "memory:b"}); err != nil {
		t.Fatal(err)
	}
	reply := "按之前说好的，发布前必须运行 make test 并确认全部测试通过，然后再打标签 [kb:memory:b]。"
	cited := AttributeReply(context.Background(), sink, mem, actor, reply, true)
	if !reflect.DeepEqual(cited, []string{"memory:b"}) {
		t.Fatalf("cited = %v", cited)
	}
	if !reflect.DeepEqual(mem.cites, []string{"memory:b"}) {
		t.Fatalf("cites = %v", mem.cites)
	}
	if align := eventsOfTool(sink.events, "auto_align"); len(align) != 0 {
		t.Fatalf("fallback ran alongside explicit citation: %+v", align)
	}
}

func TestInferCitationsLimitsAndBounds(t *testing.T) {
	candidates := []AlignmentCandidate{
		{ID: "memory:a", Content: alignMemory},
		{ID: "memory:b", Content: alignMemory},
		{ID: "memory:c", Content: alignMemory},
		{ID: "memory:d", Content: alignMemory},
		{ID: "memory:short", Content: "太短"},
		{ID: "", Content: alignMemory},
	}
	reply := "按之前说好的，发布前必须运行 make test 并确认全部测试通过，然后再打标签。"
	matches := InferCitations(reply, candidates)
	if len(matches) != 4 {
		t.Fatalf("matches = %+v, want four valid candidates", matches)
	}
	if matches[0].ID != "memory:a" || matches[1].ID != "memory:b" {
		t.Fatalf("tie order changed: %+v", matches[:2])
	}
	if matches := InferCitations("好的收到", candidates); len(matches) != 0 {
		t.Fatalf("short reply matched: %+v", matches)
	}

	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{
		"memory:a": alignMemory, "memory:b": alignMemory,
		"memory:c": alignMemory, "memory:d": alignMemory,
	}}
	actor := driver.Actor{SessionID: "s1", TurnID: "t1"}
	if err := LogInjection(context.Background(), sink, actor, "发版流程", []string{"memory:a", "memory:b", "memory:c", "memory:d"}); err != nil {
		t.Fatal(err)
	}
	cited := AttributeReply(context.Background(), sink, mem, actor, reply, true)
	if len(cited) != alignTopK {
		t.Fatalf("cited %d ids, want top-k %d", len(cited), alignTopK)
	}
}

func TestAttributeReplyFallbackNeedsTurn(t *testing.T) {
	sink := &alignEventSink{}
	mem := &alignAttributor{items: map[string]string{"memory:a": alignMemory}}
	reply := "按之前说好的，发布前必须运行 make test 并确认全部测试通过，然后再打标签。"
	if cited := AttributeReply(context.Background(), sink, mem, driver.Actor{SessionID: "s1"}, reply, true); len(cited) != 0 {
		t.Fatalf("fallback without turn attributed %v", cited)
	}
	if cited := AttributeReply(context.Background(), sink, mem, driver.Actor{SessionID: "s1", TurnID: "t1"}, reply, true); len(cited) != 0 {
		t.Fatalf("fallback without injected candidates attributed %v", cited)
	}
}
