// Package repomap builds read-only, budget-bounded symbol maps of a source
// repository. It is pure Go and local: it never writes to the repository,
// never executes repository content, and never touches the network.
package repomap

import (
	"errors"
	"time"
)

const (
	DefaultTokens      = 1024
	MinTokens          = 200
	MaxTokens          = 8000
	MaxFocusRunes      = 2000
	MaxQueryRunes      = 128
	DefaultSearchLimit = 20
	MaxSearchLimit     = 100
	MaxFiles           = 20000
	MaxFileBytes       = 1 << 20 // 1 MiB
	MaxSignatureRunes  = 120
	DefaultTimeout     = 15 * time.Second
	CacheVersion       = 1
	MaxGraphEdges      = 200_000
)

// Sentinel errors. Callers (CLI / MCP) map these to user-facing messages.
var (
	ErrNotDir      = errors.New("不是目录")
	ErrNotFile     = errors.New("不是文件")
	ErrOutsideRoot = errors.New("路径超出仓库根")
	ErrNoPath      = errors.New("路径不存在")
	ErrBadTokens   = errors.New("tokens 超出范围")
	ErrBadQuery    = errors.New("参数不合法")
	ErrTimeout     = errors.New("索引超时")
)

// Options is one normalized Build input. Root is the repository root used for
// relative paths in the result; Path is the directory to map (Root itself or
// a subdirectory inside it). When Root is empty it defaults to Path.
type Options struct {
	Root   string
	Path   string
	Focus  string
	Tokens int
}

// Result is the output of Build.
type Result struct {
	Root         string       `json:"root"`
	Scope        string       `json:"scope"` // relative to root; "." for the root itself
	Map          string       `json:"map"`   // rendered text map
	Budget       int          `json:"budget"`
	Tokens       int          `json:"tokens"` // EstimateTokens(Map)
	Truncated    bool         `json:"truncated"`
	FilesIndexed int          `json:"files_indexed"`
	FilesShown   int          `json:"files_shown"`
	SymbolsShown int          `json:"symbols_shown"`
	Skipped      int          `json:"skipped"`
	ElapsedMS    int64        `json:"elapsed_ms"`
	Files        []FileResult `json:"files,omitempty"`
}

// FileResult lists the symbols of one file that made it into the map.
type FileResult struct {
	Path    string   `json:"path"`
	Symbols []Symbol `json:"symbols"`
}

// Symbol is one definition in a map or outline.
type Symbol struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Line      int    `json:"line"`
	EndLine   int    `json:"end_line"`
	Signature string `json:"signature"`
	Scope     string `json:"scope,omitempty"`
}

// Outline is the output of OutlineFile.
type Outline struct {
	Root      string       `json:"root"`
	File      string       `json:"file"`
	Language  string       `json:"language"`
	Supported bool         `json:"supported"`
	Lines     int          `json:"lines"`
	Budget    int          `json:"budget"`
	Tokens    int          `json:"tokens"`
	Truncated bool         `json:"truncated"`
	Total     int          `json:"total"`
	Text      string       `json:"text"`
	Symbols   []OutlineSym `json:"symbols,omitempty"`
}

// OutlineSym is one symbol in an outline, flattened in document order.
type OutlineSym struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Signature string `json:"signature"`
	Line      int    `json:"line"`
	EndLine   int    `json:"end_line"`
	Depth     int    `json:"depth"`
	Scope     string `json:"scope,omitempty"`
}

// SearchOptions is the input of Search.
type SearchOptions struct {
	Root        string
	Scope       string // relative to root; "" means the whole root
	Query       string
	Kind        string // "" means no filter
	IncludeRefs bool
	Limit       int // 0 → DefaultSearchLimit
}

// Hit is one definition or reference match.
type Hit struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Kind      string `json:"kind"`
	Signature string `json:"signature"`
	Name      string `json:"name"`
	Ref       bool   `json:"ref,omitempty"`
}

// SearchResult is the output of Search.
type SearchResult struct {
	Root         string `json:"root"`
	Scope        string `json:"scope"`
	Query        string `json:"query"`
	Matches      int    `json:"matches"`
	Truncated    bool   `json:"truncated"`
	FilesIndexed int    `json:"files_indexed"`
	DefsIndexed  int    `json:"defs_indexed"`
	Skipped      int    `json:"skipped"`
	Hits         []Hit  `json:"hits"`
	Text         string `json:"text"`
}

// sourceFile is one supported source file found by walk.
type sourceFile struct {
	rel  string // slash path relative to root
	abs  string
	lang string
}

// defTag is one definition extracted from a file.
type defTag struct {
	Name, Kind, Signature, Scope string
	Line, EndLine                int
}

// fileTags is the per-file extraction result.
type fileTags struct {
	Rel      string           `json:"rel,omitempty"`
	Defs     []defTag         `json:"defs,omitempty"`
	Refs     map[string]int   `json:"refs,omitempty"`
	RefLines map[string][]int `json:"ref_lines,omitempty"`
}

// validSearchKind reports whether kind is in the public filter whitelist.
func validSearchKind(kind string) bool {
	switch kind {
	case "function", "method", "class", "interface", "type", "struct", "enum", "const", "var", "module":
		return true
	}
	return false
}
