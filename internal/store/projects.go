package store

import (
	"context"
	"strings"
	"time"

	"github.com/surrealdb/surrealdb.go/v2/pkg/models"
)

// SessionBinding is a session record id paired with its bound project
// directory. Only sessions with a non-empty path are returned.
type SessionBinding struct {
	ID   string
	Path string
}

// DebugCallToolRow is the slice of one debug_call row used for repo-map call
// attribution: who called, when, and the raw tool_calls JSON.
type DebugCallToolRow struct {
	SessionID string    `json:"session_id"`
	CreatedAt time.Time `json:"created_at"`
	ToolCalls string    `json:"tool_calls"`
}

type workspaceRow struct {
	ID        *models.RecordID `json:"id"`
	Name      string           `json:"name"`
	Path      string           `json:"path"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
}

// ListWorkspaces returns workspaces newest first (read-only).
func (s *Store) ListWorkspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := list[workspaceRow](ctx, s.db,
		`SELECT id, name, path, created_at, updated_at FROM workspace ORDER BY created_at DESC LIMIT 500;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]Workspace, 0, len(rows))
	for _, r := range rows {
		out = append(out, Workspace{
			ID:        recordID(r.ID),
			Name:      r.Name,
			Path:      r.Path,
			CreatedAt: r.CreatedAt,
			UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

type sessionBindingRow struct {
	ID   *models.RecordID `json:"id"`
	Path string           `json:"path"`
}

// SessionBindings returns sessions that are bound to a project directory,
// newest first. It feeds both the session source of the project list and the
// call attribution table.
func (s *Store) SessionBindings(ctx context.Context) ([]SessionBinding, error) {
	rows, err := list[sessionBindingRow](ctx, s.db,
		`SELECT id, path FROM session WHERE path != NONE AND path != '' ORDER BY created_at DESC LIMIT 2000;`, nil)
	if err != nil {
		return nil, err
	}
	out := make([]SessionBinding, 0, len(rows))
	for _, r := range rows {
		id := recordID(r.ID)
		if id == "" || strings.TrimSpace(r.Path) == "" {
			continue
		}
		out = append(out, SessionBinding{ID: id, Path: r.Path})
	}
	return out, nil
}

type workItemWorkspaceRow struct {
	Workspace string `json:"workspace"`
}

// WorkItemWorkspaces returns the distinct non-empty workspace directories
// referenced by work items.
func (s *Store) WorkItemWorkspaces(ctx context.Context) ([]string, error) {
	rows, err := list[workItemWorkspaceRow](ctx, s.db,
		`SELECT workspace FROM work_item WHERE workspace != NONE AND workspace != '' LIMIT 2000;`, nil)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		p := strings.TrimSpace(r.Workspace)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out, nil
}

// DebugCallToolRows returns debug_call rows since the given time whose
// tool_calls mention silphium-repo, newest first.
func (s *Store) DebugCallToolRows(ctx context.Context, since time.Time) ([]DebugCallToolRow, error) {
	rows, err := list[DebugCallToolRow](ctx, s.db,
		`SELECT session_id, created_at, tool_calls FROM debug_call WHERE created_at >= $since AND string::contains(tool_calls ?? '', 'silphium-repo') ORDER BY created_at DESC LIMIT 2000;`,
		map[string]any{"since": since})
	if err != nil {
		return nil, err
	}
	return rows, nil
}
