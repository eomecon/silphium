package driver

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

type EventType string

const (
	EventRunStarted  EventType = "run_started"
	EventTextDelta   EventType = "text_delta"
	EventText        EventType = "text"
	EventThinking    EventType = "thinking"
	EventToolCall    EventType = "tool_call"
	EventToolResult  EventType = "tool_result"
	EventSession     EventType = "session"
	EventResult      EventType = "result"
	EventError       EventType = "error"
	EventRunFinished EventType = "run_finished"
)

type RunStatus string

const (
	RunCompleted RunStatus = "completed"
	RunFailed    RunStatus = "failed"
	RunCanceled  RunStatus = "canceled"
	RunTimeout   RunStatus = "timeout"
)

// Event is the normalized event emitted by every Agent Driver.
type Event struct {
	Type      EventType      `json:"type"`
	Text      string         `json:"text,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
	ToolUseID string         `json:"tool_use_id,omitempty"`
	ToolName  string         `json:"tool_name,omitempty"`
	Input     map[string]any `json:"input,omitempty"`
	Output    string         `json:"output,omitempty"`
	Status    RunStatus      `json:"status,omitempty"`
	Error     string         `json:"error,omitempty"`
	Usage     map[string]any `json:"usage,omitempty"`
}

// Skill is a skill package made available to a driver run.
type Skill struct {
	Key string
	Dir string
}

// MCP is an MCP server configuration made available to a driver run.
type MCP struct {
	Key       string
	Transport string
	Command   string
	Args      []string
	URL       string
	Env       map[string]string
	Headers   map[string]string
}

// Request is the input to a driver run.
type Request struct {
	Prompt         string
	Cwd            string
	SessionID      string
	Model          string
	Thinking       string
	PermissionMode string
	AllowedTools   []string
	Skills         []Skill
	MCP            []MCP
	ConfigScope    string
	Env            map[string]string
	Timeout        time.Duration
}

// Capabilities describes what a driver supports.
type Capabilities struct {
	Streaming  bool `json:"streaming"`
	Resume     bool `json:"resume"`
	ToolEvents bool `json:"tool_events"`
	Sessions   bool `json:"sessions"`
	Models     bool `json:"models"`
}

// Driver runs one agent turn and returns a channel of normalized events. The
// channel is closed after a terminal run_finished event (or on failure).
type Driver interface {
	Name() string
	Capabilities() Capabilities
	Run(ctx context.Context, req Request) (<-chan Event, error)
}

// Descriptor is a driver's public identity and capabilities.
type Descriptor struct {
	Name         string       `json:"name"`
	Capabilities Capabilities `json:"capabilities"`
}

var ErrNotFound = errors.New("driver not found")

// Registry holds registered drivers by name.
type Registry struct {
	mu      sync.RWMutex
	drivers map[string]Driver
}

func NewRegistry() *Registry {
	return &Registry{drivers: map[string]Driver{}}
}

func (r *Registry) Register(d Driver) error {
	if d == nil {
		return fmt.Errorf("driver 不能为空")
	}
	name := d.Name()
	if name == "" {
		return fmt.Errorf("driver 名称不能为空")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.drivers == nil {
		r.drivers = map[string]Driver{}
	}
	if _, exists := r.drivers[name]; exists {
		return fmt.Errorf("driver %q 已注册", name)
	}
	r.drivers[name] = d
	return nil
}

func (r *Registry) Get(name string) (Driver, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	d, ok := r.drivers[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, name)
	}
	return d, nil
}

func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.drivers))
	for name := range r.drivers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func (r *Registry) Descriptors() []Descriptor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Descriptor, 0, len(r.drivers))
	for _, d := range r.drivers {
		out = append(out, Descriptor{Name: d.Name(), Capabilities: d.Capabilities()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
