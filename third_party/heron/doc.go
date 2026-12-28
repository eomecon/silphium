// Package heron runs an agent loop behind a gateway: send a model request,
// execute the actions it returns, feed the results back, repeat until the
// task submits. The only runtime dependency is the heron module itself
// (github.com/eomecon/heron); no vendor SDK is required.
//
// # Minimal usage
//
// The default client talks to any OpenAI-compatible gateway. Options carries
// the gateway address and a token; no vendor API key lives in Options — the
// secret stays on the gateway side.
//
//	res, err := heron.Run(ctx, heron.Task{Instruction: "add a README"},
//	    heron.Options{
//	        Gateway:  "https://gw.example.com/v1",
//	        Token:    "device-token",
//	        MaxSteps: 20,
//	    })
//
// # Injecting a custom client
//
// Implement the Client interface and pass it via Options.Client. When Client
// is set, Gateway, Token and Model are all ignored.
//
//	type MyClient struct{}
//
//	func (MyClient) Query(msgs []heron.Message) (heron.Message, error) {
//	    // call your own model, return a heron.Message
//	}
//
//	res, err := heron.Run(ctx, task, heron.Options{Client: MyClient{}, MaxSteps: 20})
//
// # Approval mode
//
// By default, actions run without asking (ModeYolo). To require approval
// before each action executes, set Mode to ModeConfirm and provide a Confirm
// callback. The callback receives an Action describing what the agent wants
// to do; returning false aborts the run with an error naming the rejected
// action. ModeConfirm without a Confirm callback fails fast before any model
// request is made.
//
// Mode only accepts ModeYolo or ModeConfirm; any other value (including
// misspellings like "confrim" or CLI-only values like "human") is rejected
// by Run, never silently treated as yolo.
//
// The Confirm callback is invoked synchronously for each command in the
// batch: the task blocks until Confirm returns, so do not perform long-running
// interaction without a timeout. Action.Kind is always "shell" (the internal
// confirmation hook only handles shell commands); Action.Target is the command
// text.
//
//	res, err := heron.Run(ctx, task, heron.Options{
//	    Client:   myClient,
//	    MaxSteps: 20,
//	    Mode:     heron.ModeConfirm,
//	    Confirm: func(ctx context.Context, a heron.Action) (bool, error) {
//	        // a.Kind is "shell", a.Target is the command text
//	        return askUser("Run %s?", a.Target)
//	    },
//	})
//
// # Wire contract for tool calls
//
// If the custom client's reply should trigger command execution, tool_calls
// must appear at the top level of the returned Message, in OpenAI shape,
// with arguments as a JSON-encoded string:
//
//	heron.Message{
//	    "role": "assistant",
//	    "tool_calls": []any{map[string]any{
//	        "id":   "call_1",
//	        "type": "function",
//	        "function": map[string]any{
//	            "name":      "bash",
//	            "arguments": "{\"command\":\"ls\"}",
//	        },
//	    }},
//	}
//
// Any other shape — tool_calls nested under a different key, arguments as a
// map instead of a JSON string — will not be recognized. The loop will skip
// command execution and end the run with an error.
package heron
