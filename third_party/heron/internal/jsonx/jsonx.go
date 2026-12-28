// Package jsonx is the single JSON entry point for heron.
//
// It uses bytedance/sonic, which is JIT-accelerated on amd64/arm64 and
// transparently falls back to encoding/json on other architectures (sonic
// ships that fallback behind a build tag, so no arch check is needed here).
//
// The config is sonic.ConfigStd, which matches encoding/json byte-for-byte on
// HTML escaping and map key ordering. That matters: trajectory files are read
// by the upstream mini-swe-agent inspector, and any divergence in key order or
// escaping would silently change what reviewers see.
//
// Every call site imports this package instead of encoding/json directly, so
// changing the backend is a one-file edit.
package jsonx

import (
	"encoding/json"
	"io"

	"github.com/bytedance/sonic"
)

// Default is the active implementation. sonic.ConfigStd is the
// encoding/json-compatible configuration: EscapeHTML and SortMapKeys are on,
// matching what the stdlib does.
var Default = sonic.ConfigStd

// Marshal encodes v as JSON.
func Marshal(v any) ([]byte, error) {
	return Default.Marshal(v)
}

// MarshalIndent encodes v as JSON with the given prefix and indent.
func MarshalIndent(v any, prefix, indent string) ([]byte, error) {
	return Default.MarshalIndent(v, prefix, indent)
}

// MarshalString encodes v as a JSON string.
func MarshalString(v any) (string, error) {
	b, err := Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// Unmarshal decodes JSON into v.
func Unmarshal(data []byte, v any) error {
	return Default.Unmarshal(data, v)
}

// UnmarshalString decodes a JSON string into v.
func UnmarshalString(str string, v any) error {
	return Default.UnmarshalFromString(str, v)
}

// NewDecoder returns a streaming decoder over r.
func NewDecoder(r io.Reader) sonic.Decoder {
	return Default.NewDecoder(r)
}

// Valid reports whether data is valid JSON.
func Valid(data []byte) bool {
	return Default.Valid(data)
}

// RawMessage is a raw encoded JSON value. It mirrors json.RawMessage: the
// bytes are emitted verbatim rather than re-encoded.
type RawMessage = json.RawMessage
