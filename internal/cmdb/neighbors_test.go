package cmdb

import (
	"context"
	"testing"
)

type fakeEdge struct {
	id, from, rel, to string
}

func fakeLister(edges []fakeEdge, gotRel *string) relLister {
	return func(_ context.Context, keys []string, rel string, limit int) ([]Rel, error) {
		if gotRel != nil {
			*gotRel = rel
		}
		in := map[string]bool{}
		for _, k := range keys {
			in[k] = true
		}
		out := make([]Rel, 0)
		for _, e := range edges {
			if rel != "" && e.rel != rel {
				continue
			}
			if in[e.from] || in[e.to] {
				out = append(out, Rel{ID: e.id, FromKey: e.from, Rel: e.rel, ToKey: e.to})
				if len(out) == limit {
					break
				}
			}
		}
		return out, nil
	}
}

func nodeKeys(visited map[string]bool) map[string]bool { return visited }

func TestWalkNeighborsDepth(t *testing.T) {
	edges := []fakeEdge{
		{"e1", "service:a", RelRunsOn, "host:h1"},
		{"e2", "host:h1", RelMemberOf, "cluster:c1"},
		{"e3", "service:b", RelDependsOn, "service:a"},
	}
	ctx := context.Background()

	visited, got, truncated, err := walkNeighbors(ctx, "service:a", 1, "", 200, 500, fakeLister(edges, nil))
	if err != nil || truncated {
		t.Fatalf("depth1: err=%v truncated=%v", err, truncated)
	}
	if len(got) != 2 {
		t.Errorf("depth1 edges = %d, want 2", len(got))
	}
	if len(nodeKeys(visited)) != 3 { // a, h1, b
		t.Errorf("depth1 visited = %v, want a/h1/b", visited)
	}
	if visited["cluster:c1"] {
		t.Errorf("depth1 must not reach cluster:c1")
	}

	visited, got, truncated, err = walkNeighbors(ctx, "service:a", 2, "", 200, 500, fakeLister(edges, nil))
	if err != nil || truncated {
		t.Fatalf("depth2: err=%v truncated=%v", err, truncated)
	}
	if len(got) != 3 {
		t.Errorf("depth2 edges = %d, want 3", len(got))
	}
	if !visited["cluster:c1"] {
		t.Errorf("depth2 should reach cluster:c1: %v", visited)
	}
}

func TestWalkNeighborsCycleNoDuplicates(t *testing.T) {
	edges := []fakeEdge{
		{"e1", "a:x", RelConnectsTo, "a:y"},
		{"e2", "a:y", RelConnectsTo, "a:z"},
		{"e3", "a:z", RelConnectsTo, "a:x"},
	}
	_, got, _, err := walkNeighbors(context.Background(), "a:x", 2, "", 200, 500, fakeLister(edges, nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Errorf("cycle should yield each edge once, got %d: %+v", len(got), got)
	}
}

func TestWalkNeighborsRelFilterPassed(t *testing.T) {
	edges := []fakeEdge{
		{"e1", "service:a", RelRunsOn, "host:h1"},
		{"e2", "service:a", RelDependsOn, "service:b"},
	}
	var seen string
	visited, got, _, err := walkNeighbors(context.Background(), "service:a", 1, RelRunsOn, 200, 500, fakeLister(edges, &seen))
	if err != nil {
		t.Fatal(err)
	}
	if seen != RelRunsOn {
		t.Errorf("lister got rel %q, want %q", seen, RelRunsOn)
	}
	if len(got) != 1 || got[0].Rel != RelRunsOn {
		t.Errorf("filtered edges = %+v", got)
	}
	if visited["service:b"] {
		t.Errorf("rel-filtered walk must not visit service:b")
	}
}

func TestWalkNeighborsTruncatedByEdges(t *testing.T) {
	edges := []fakeEdge{
		{"e1", "service:a", RelRunsOn, "host:h1"},
		{"e2", "service:a", RelRunsOn, "host:h2"},
		{"e3", "service:a", RelRunsOn, "host:h3"},
	}
	_, got, truncated, err := walkNeighbors(context.Background(), "service:a", 1, "", 200, 2, fakeLister(edges, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !truncated {
		t.Errorf("maxEdges=2 with 3 edges must set truncated")
	}
	if len(got) != 2 {
		t.Errorf("edges = %d, want 2", len(got))
	}
}

func TestWalkNeighborsTruncatedByNodes(t *testing.T) {
	edges := []fakeEdge{
		{"e1", "service:a", RelRunsOn, "host:h1"},
		{"e2", "service:a", RelRunsOn, "host:h2"},
		{"e3", "service:a", RelRunsOn, "host:h3"},
	}
	visited, got, truncated, err := walkNeighbors(context.Background(), "service:a", 1, "", 3, 500, fakeLister(edges, nil))
	if err != nil {
		t.Fatal(err)
	}
	if !truncated {
		t.Errorf("maxNodes=3 with 4 reachable nodes must set truncated")
	}
	if len(visited) != 3 {
		t.Errorf("visited = %d, want 3 (root + 2 hosts): %v", len(visited), visited)
	}
	if len(got) != 2 {
		t.Errorf("edges = %d, want 2 before hitting node cap: %+v", len(got), got)
	}
}

func TestWalkNeighborsIsolatedRoot(t *testing.T) {
	visited, got, truncated, err := walkNeighbors(context.Background(), "service:solo", 2, "", 200, 500, fakeLister(nil, nil))
	if err != nil || truncated {
		t.Fatalf("err=%v truncated=%v", err, truncated)
	}
	if len(got) != 0 || len(visited) != 1 || !visited["service:solo"] {
		t.Errorf("isolated root: visited=%v edges=%v", visited, got)
	}
}
