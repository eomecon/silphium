// Package tool provides Silphium's built-in tool registry exposed through
// `silphium tool <name>`.
package tool

import (
	"context"
	"fmt"
	"io"
	"strings"
)

// Streams carries the process I/O available to a built-in tool.
type Streams struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

// Handler runs a built-in tool in-process.
type Handler func(ctx context.Context, args []string, streams Streams) error

// Spec describes a built-in tool exposed under `silphium tool <name>`.
// Built-in tools require no external binary, environment variable, or install.
type Spec struct {
	Name    string
	Summary string
	Run     Handler
}

// Registry stores built-in tool specs.
type Registry struct {
	specs  []Spec
	byName map[string]Spec
}

// NewRegistry validates specs and returns a registry.
func NewRegistry(specs ...Spec) (*Registry, error) {
	r := &Registry{specs: make([]Spec, 0, len(specs)), byName: make(map[string]Spec, len(specs))}
	for _, spec := range specs {
		spec.Name = strings.TrimSpace(spec.Name)
		if spec.Name == "" {
			return nil, fmt.Errorf("tool name is required")
		}
		if spec.Run == nil {
			return nil, fmt.Errorf("tool %q has no handler", spec.Name)
		}
		if _, exists := r.byName[spec.Name]; exists {
			return nil, fmt.Errorf("duplicate tool name %q", spec.Name)
		}
		r.specs = append(r.specs, spec)
		r.byName[spec.Name] = spec
	}
	return r, nil
}

// List returns registered tools in registration order.
func (r *Registry) List() []Spec {
	return append([]Spec(nil), r.specs...)
}

// Get returns the tool with the given name.
func (r *Registry) Get(name string) (Spec, bool) {
	spec, ok := r.byName[name]
	return spec, ok
}

// BuiltinSpecs returns the built-in tools shipped with Silphium.
func BuiltinSpecs() []Spec {
	return []Spec{ocrSpec(), dbSpec()}
}

// DefaultRegistry returns the registry of built-in tools.
func DefaultRegistry() *Registry {
	registry, err := NewRegistry(BuiltinSpecs()...)
	if err != nil {
		panic(err)
	}
	return registry
}
