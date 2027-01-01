package projects

import (
	"encoding/json"
	"strings"
	"time"
)

// repoCalls maps each counted repo-map tool name to its index in RepoTools.
var repoCalls = func() map[string]int {
	m := make(map[string]int, len(RepoTools))
	for i, name := range RepoTools {
		m[name] = i
	}
	return m
}()

// repoTool reports whether a tool call name is one of the repo-map tools.
// Names may be MCP-qualified ("mcp__silphium-repo__repo_map") or bare.
func repoTool(name string) (string, bool) {
	if i := strings.LastIndex(name, "__"); i >= 0 {
		name = name[i+2:]
	}
	_, ok := repoCalls[name]
	return name, ok
}

func zeroByTool() []int { return make([]int, len(RepoTools)) }

func statsFrom(count int, last time.Time, byTool []int) CallStats {
	m := make(map[string]int, len(RepoTools))
	for i, name := range RepoTools {
		m[name] = byTool[i]
	}
	return CallStats{Count: count, LastAt: last, ByTool: m}
}

type toolCallName struct {
	Name string `json:"name"`
}

// AttributeCalls attributes rows to projects via session bindings. It returns
// per-canonical-path stats for projects that received calls, and the
// unattributed rest (no binding, or a directory not in the project list).
func AttributeCalls(rows []CallRow, bindings []SessionBinding, projects []Project) (map[string]CallStats, CallStats) {
	known := make(map[string]bool, len(projects))
	for _, p := range projects {
		known[p.Path] = true
	}
	sessionPath := make(map[string]string, len(bindings))
	for _, b := range bindings {
		if canon := CanonicalPath(b.Path); canon != "" {
			sessionPath[b.ID] = canon
		}
	}

	type tally struct {
		count  int
		last   time.Time
		byTool []int
	}
	perProject := map[string]*tally{}
	none := &tally{byTool: zeroByTool()}

	for _, row := range rows {
		var calls []toolCallName
		if err := json.Unmarshal([]byte(row.ToolCalls), &calls); err != nil {
			continue
		}
		t := none
		if canon, ok := sessionPath[row.SessionID]; ok && known[canon] {
			t = perProject[canon]
			if t == nil {
				t = &tally{byTool: zeroByTool()}
				perProject[canon] = t
			}
		}
		for _, c := range calls {
			name, ok := repoTool(c.Name)
			if !ok {
				continue
			}
			t.count++
			t.byTool[repoCalls[name]]++
			if row.CreatedAt.After(t.last) {
				t.last = row.CreatedAt
			}
		}
	}

	out := make(map[string]CallStats, len(perProject))
	for path, t := range perProject {
		if t.count > 0 {
			out[path] = statsFrom(t.count, t.last, t.byTool)
		}
	}
	return out, statsFrom(none.count, none.last, none.byTool)
}
