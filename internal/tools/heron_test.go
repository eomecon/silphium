package tools

import (
	"context"
	"encoding/json"
	"errors"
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

// TestHeronOptionsWiresCallbacks checks the confirm and event adapters, which
// are the two things silphium adds on top of heron.Run.
func TestHeronOptionsWiresCallbacks(t *testing.T) {
	h := NewHeronRunner("http://gw/v1", "", "")
	var (
		seen   []string
		asked  []Action
		answer = true
	)
	opts := h.heronOptions(context.Background(), Options{
		Mode:    "confirm",
		OnEvent: func(e Event) { seen = append(seen, e.Kind) },
		Confirm: func(_ context.Context, a Action) (bool, error) {
			asked = append(asked, a)
			return answer, nil
		},
	})
	if opts.OnEvent == nil || opts.Confirm == nil || opts.Mode != "confirm" {
		t.Fatalf("callbacks not wired: %+v", opts)
	}
	opts.OnEvent(heron.Event{Kind: "assistant", Detail: "ls"})
	if len(seen) != 1 || seen[0] != "assistant" {
		t.Fatalf("events = %v", seen)
	}
	ok, err := opts.Confirm(context.Background(), heron.Action{Kind: "shell", Target: "ls"})
	if err != nil || !ok || len(asked) != 1 || asked[0].Target != "ls" {
		t.Fatalf("confirm = %v, %v, asked %+v", ok, err, asked)
	}

	// Without callbacks heron gets none, and the mode is heron's zero value,
	// which it treats as yolo.
	bare := h.heronOptions(context.Background(), Options{})
	if bare.OnEvent != nil || bare.Confirm != nil || bare.Mode != "" {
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

// TestExtractRejectedAction checks the command text survives heron's %q
// formatting, since it is what the model is told was refused.
func TestExtractRejectedAction(t *testing.T) {
	tests := []struct {
		name, err, want string
	}{
		{"plain", `heron: action rejected: shell "ls -la"`, "ls -la"},
		{"inner quotes", `heron: action rejected: shell "echo \"Built with silphium\" >> README.md"`, `echo "Built with silphium" >> README.md`},
		{"not a rejection", `heron: run ended with exit status "LimitsExceeded" after 5 model call(s)`, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractRejectedAction(errors.New(tc.err)); got != tc.want {
				t.Fatalf("extractRejectedAction = %q, want %q", got, tc.want)
			}
		})
	}
}
