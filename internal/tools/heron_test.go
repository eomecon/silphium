package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/eomecon/heron"
)

// TestHeronOptionsTokenNeverEmpty is the regression test for the M3 failure:
// heron refuses to run when Options.Client is nil and Options.Token is empty,
// so an unauthenticated local gateway must still produce a non-empty token.
func TestHeronOptionsTokenNeverEmpty(t *testing.T) {
	tests := []struct {
		name  string
		token string
		want  string
	}{
		{"no key configured", "", localNoAuthToken},
		{"real key is kept", "sk-real", "sk-real"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := NewHeronRunner("http://127.0.0.1:10178/v1", tc.token, "xylem-auto-1.1")
			got := h.heronOptions(context.Background(), Options{MaxSteps: 10})
			if got.Token != tc.want {
				t.Fatalf("Token = %q, want %q", got.Token, tc.want)
			}
			if got.Client != nil {
				t.Fatal("Client must stay nil: the default client is what carries heron's bash tool schema")
			}
			if got.Gateway != h.Gateway || got.Model != h.Model || got.MaxSteps != 10 {
				t.Fatalf("options = %+v", got)
			}
		})
	}
}

// TestHeronOptionsAlwaysYolo checks the event adapter and that heron is
// asked for no per-command approval: the dispatch was approved once at the
// tool boundary, so every run is yolo.
func TestHeronOptionsAlwaysYolo(t *testing.T) {
	h := NewHeronRunner("http://gw/v1", "", "")
	var seen []string
	opts := h.heronOptions(context.Background(), Options{
		OnEvent: func(e Event) { seen = append(seen, e.Kind) },
	})
	if opts.OnEvent == nil || opts.Confirm != nil || opts.Mode != heron.ModeYolo {
		t.Fatalf("options = %+v", opts)
	}
	opts.OnEvent(heron.Event{Kind: "assistant", Detail: "ls"})
	if len(seen) != 1 || seen[0] != "assistant" {
		t.Fatalf("events = %v", seen)
	}

	// A bare Options still asks heron for yolo, not its zero value.
	bare := h.heronOptions(context.Background(), Options{})
	if bare.OnEvent != nil || bare.Confirm != nil || bare.Mode != heron.ModeYolo {
		t.Fatalf("bare options = %+v", bare)
	}
}

// TestHeronRunnerRunsAgainstGateway drives the real heron.Run against a fake
// OpenAI-compatible endpoint. It proves the arguments pass heron's validation
// with no API key configured, and that the placeholder is what gets sent.
func TestHeronRunnerRunsAgainstGateway(t *testing.T) {
	var (
		mu       sync.Mutex
		auth     []string
		requests int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		var body struct {
			Model    string           `json:"model"`
			Messages []map[string]any `json:"messages"`
			Tools    []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		mu.Lock()
		auth = append(auth, r.Header.Get("Authorization"))
		requests++
		step := requests
		mu.Unlock()

		// Step 1 asks for a command; step 2 submits. The submission is only the
		// text after the marker line, so the marker is echoed first.
		var reply string
		if step == 1 {
			reply = `{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"bash","arguments":"{\"command\":\"echo hello\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
		} else {
			reply = `{"choices":[{"message":{"role":"assistant","content":"All done.","tool_calls":[{"id":"call_2","type":"function","function":{"name":"bash","arguments":"{\"command\":\"echo COMPLETE_TASK_AND_SUBMIT_FINAL_OUTPUT; echo hello\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	defer srv.Close()

	h := NewHeronRunner(srv.URL+"/v1", "", "test-model")
	var kinds []string
	res, err := h.Run(context.Background(), Task{Instruction: "say hello", Workdir: t.TempDir()},
		Options{MaxSteps: 5, OnEvent: func(e Event) { kinds = append(kinds, e.Kind) }})

	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if strings.TrimSpace(res.Output) != "hello" {
		t.Fatalf("Output = %q, want %q", res.Output, "hello")
	}
	if res.Steps != 2 {
		t.Fatalf("Steps = %d, want 2", res.Steps)
	}
	// The caller learns how the run ended and what the last command
	// printed; the submission on its own says nothing about either.
	if res.Status != "Submitted" || strings.TrimSpace(res.LastOutput) != "hello" || res.Message != "All done." {
		t.Fatalf("Status = %q, LastOutput = %q, Message = %q", res.Status, res.LastOutput, res.Message)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(auth) != 2 || auth[0] != "Bearer "+localNoAuthToken || auth[1] != auth[0] {
		t.Fatalf("Authorization headers = %q, want the placeholder on every request", auth)
	}
	// heron reports the whole trajectory: prompts, then one pair per step.
	want := "system user assistant tool assistant tool exit done"
	if got := strings.Join(kinds, " "); got != want {
		t.Fatalf("event kinds = %q, want %q", got, want)
	}
}

// TestRunTrackerKeepsEvidenceBeforeMarker: the last command of a submitted run
// usually only echoes the completion marker. Its output is empty then, so the
// evidence the task asked for is the command before it, not "".
func TestRunTrackerKeepsEvidenceBeforeMarker(t *testing.T) {
	track := &runTracker{}
	track.observe(Event{Kind: kindTool, Detail: "A simple test project.\nBuilt with silphium\n"})
	track.observe(Event{Kind: kindTool, Detail: submitMarker + "\n"})
	track.observe(Event{Kind: kindExit, Detail: "Submitted"})
	if !strings.Contains(track.lastOutput, "Built with silphium") {
		t.Fatalf("lastOutput = %q, want the output before the bare marker", track.lastOutput)
	}

	// A marker command that prints real output keeps that output.
	track = &runTracker{}
	track.observe(Event{Kind: kindTool, Detail: "old output"})
	track.observe(Event{Kind: kindTool, Detail: submitMarker + "\nhello\n"})
	track.observe(Event{Kind: kindExit, Detail: "Submitted"})
	if got := strings.TrimSpace(track.lastOutput); got != "hello" {
		t.Fatalf("lastOutput = %q, want %q", got, "hello")
	}
}
