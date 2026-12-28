package msg

import "github.com/eomecon/heron/internal/jsonx"

// Message is one raw model message: role/content plus any extra keys.
// Keeping it a map (not a struct) means provider-specific fields such as
// tool_calls round-trip untouched, exactly like the Python trajectory format.
type Message map[string]any

// NewMessage builds a message. Bookkeeping goes under the "extra" key so it is
// never sent to a provider and mirrors the upstream message shape.
func NewMessage(role string, content any, extra map[string]any) Message {
	m := Message{"role": role, "content": content}
	if len(extra) > 0 {
		e := map[string]any{}
		for k, v := range extra {
			e[k] = v
		}
		m["extra"] = e
	}
	return m
}

// Role returns the role field ("" when absent).
func (m Message) Role() string {
	r, _ := m["role"].(string)
	return r
}

// ContentString renders content as a string for printing.
func (m Message) ContentString() string {
	switch v := m["content"].(type) {
	case nil:
		return ""
	case string:
		return v
	}
	b, err := jsonx.Marshal(m["content"])
	if err != nil {
		return ""
	}
	return string(b)
}

// Extra returns the bookkeeping dict (never nil).
func (m Message) Extra() map[string]any {
	if v, ok := m["extra"].(map[string]any); ok {
		return v
	}
	return map[string]any{}
}

// WithExtra sets one bookkeeping key and returns a copy of the message.
// Message is a map, so the copy is explicit: callers must not see a mutation
// of the message they passed in (the trajectory keeps immutable history).
func (m Message) WithExtra(k string, v any) Message {
	e := map[string]any{}
	for kk, vv := range m.Extra() {
		e[kk] = vv
	}
	e[k] = v
	out := Message{}
	for kk, vv := range m {
		out[kk] = vv
	}
	out["extra"] = e
	return out
}

// ExtraFloat reads a float from extra (used for cost).
func (m Message) ExtraFloat(k string) float64 {
	v, _ := m.Extra()[k].(float64)
	return v
}

// Wire strips bookkeeping before sending to a provider.
func (m Message) Wire() Message {
	out := Message{}
	for k, v := range m {
		if k == "extra" {
			continue
		}
		out[k] = v
	}
	return out
}

// WireAll strips extra from every message.
func WireAll(msgs []Message) []Message {
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Wire())
	}
	return out
}

// Dump renders messages as JSON (used by tests and debugging).
func Dump(msgs ...Message) string {
	b, _ := jsonx.Marshal(msgs)
	return string(b)
}
