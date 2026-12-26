package driver

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

type fakeDriver struct {
	name string
	caps Capabilities
}

func (f fakeDriver) Name() string               { return f.name }
func (f fakeDriver) Capabilities() Capabilities { return f.caps }
func (f fakeDriver) Run(ctx context.Context, req Request) (<-chan Event, error) {
	ch := make(chan Event, 1)
	ch <- Event{Type: EventRunFinished, Status: RunCompleted, Text: req.Prompt}
	close(ch)
	return ch, nil
}

func TestRegistryAndEventJSON(t *testing.T) {
	reg := NewRegistry()
	d := fakeDriver{name: "fake", caps: Capabilities{Streaming: true, ToolEvents: true}}
	if err := reg.Register(d); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := reg.Register(d); err == nil {
		t.Fatal("duplicate register should fail")
	}
	if _, err := reg.Get("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	got, err := reg.Get("fake")
	if err != nil || got.Name() != "fake" {
		t.Fatalf("get: %v %v", got, err)
	}
	descs := reg.Descriptors()
	if len(descs) != 1 || descs[0].Name != "fake" || !descs[0].Capabilities.Streaming {
		t.Fatalf("descriptors: %+v", descs)
	}
	ch, _ := got.Run(context.Background(), Request{Prompt: "hi"})
	ev := <-ch
	if ev.Type != EventRunFinished || ev.Status != RunCompleted {
		t.Fatalf("event: %+v", ev)
	}
	data, err := json.Marshal(Event{Type: EventToolCall, ToolName: "Bash", ToolUseID: "1"})
	if err != nil || string(data) != `{"type":"tool_call","tool_use_id":"1","tool_name":"Bash"}` {
		t.Fatalf("json: %s err=%v", data, err)
	}
}
