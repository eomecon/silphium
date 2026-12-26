package orchestrator

import (
	"sync"
)

// Event is one orchestrator change pushed to SSE subscribers.
type Event struct {
	Type       string `json:"type"`
	WorkItemID string `json:"work_item_id"`
	Data       any    `json:"data"`
}

// Hub fans state changes out to subscribers. Publishing never blocks the
// orchestrator; slow subscribers drop events and can reload detail via HTTP.
type Hub struct {
	mu   sync.Mutex
	subs map[chan Event]string
}

func NewHub() *Hub {
	return &Hub{subs: map[chan Event]string{}}
}

// Subscribe returns a channel of events, optionally filtered to one work item.
func (h *Hub) Subscribe(workItemID string) (<-chan Event, func()) {
	ch := make(chan Event, 128)
	h.mu.Lock()
	h.subs[ch] = workItemID
	h.mu.Unlock()
	cancel := func() {
		h.mu.Lock()
		if _, ok := h.subs[ch]; ok {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
	return ch, cancel
}

func (h *Hub) Publish(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch, filter := range h.subs {
		if filter != "" && filter != ev.WorkItemID {
			continue
		}
		select {
		case ch <- ev:
		default:
		}
	}
}
