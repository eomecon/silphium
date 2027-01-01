// Package projects merges project directory observations from several sources
// into one deduplicated list, discovers local git worktrees by scanning, and
// attributes repo-map tool calls to projects. It is pure Go: no database, no
// HTTP, no gateway types.
package projects

import "time"

// SourceKind is where a project directory was observed.
type SourceKind string

const (
	SourceProject   SourceKind = "project"   // KB project table
	SourceWorkspace SourceKind = "workspace" // workspace table
	SourceSession   SourceKind = "session"   // session.path
	SourceWorkItem  SourceKind = "work_item" // work_item.workspace
	SourceScan      SourceKind = "scan"      // local scan
)

var sourceOrder = []SourceKind{SourceProject, SourceWorkspace, SourceSession, SourceWorkItem, SourceScan}

// Entry is one raw (name, path, source) observation before merging.
type Entry struct {
	Name   string
	Path   string
	Source SourceKind
}

// Project is one deduplicated project row.
type Project struct {
	Name    string   `json:"name"`
	Path    string   `json:"path"`    // canonical: EvalSymlinks(abs) if resolvable, else Clean(abs)
	Sources []string `json:"sources"` // in sourceOrder, deduped
	Exists  bool     `json:"exists"`  // Path is an existing directory
	IsGit   bool     `json:"is_git"`  // Path (or .git entry inside) looks like a git worktree
}

// CallRow is one debug_call row (only rows whose tool_calls mention silphium-repo).
type CallRow struct {
	SessionID string
	CreatedAt time.Time
	ToolCalls string // JSON: [{"id","name","arguments"}]
}

// SessionBinding is a session's bound project directory.
type SessionBinding struct{ ID, Path string }

// CallStats is a per-project (or unattributed) tool-call tally.
type CallStats struct {
	Count  int            `json:"count"`
	LastAt time.Time      `json:"last_at,omitzero"`
	ByTool map[string]int `json:"by_tool"`
}

// RepoTools are the three repo-map tool names that count as calls.
var RepoTools = []string{"repo_map", "repo_outline", "repo_search_symbol"}
