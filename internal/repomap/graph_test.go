package repomap

import (
	"math"
	"testing"
)

// mkSource builds a synthetic sourceFile slice from rel paths.
func mkSources(rels ...string) []sourceFile {
	out := make([]sourceFile, len(rels))
	for i, r := range rels {
		out[i] = sourceFile{rel: r, lang: "go"}
	}
	return out
}

func TestGraphWeightsSelfLoopAndNoise(t *testing.T) {
	sources := mkSources("a.go", "b.go", "c.go")
	tags := []fileTags{
		{Rel: "a.go", Defs: []defTag{{Name: "Alpha", Kind: "function", Line: 1}}, Refs: map[string]int{"Beta": 4, "Noise": 1, "Missing": 3}},
		{Rel: "b.go", Defs: []defTag{{Name: "Beta", Kind: "function", Line: 1}}},
		{Rel: "c.go", Defs: []defTag{{Name: "Gamma", Kind: "function", Line: 1}}},
	}
	// Make "Noise" a k>20 name: define it in 21 files.
	for i := 0; i < 21; i++ {
		sources = append(sources, sourceFile{rel: "n" + string(rune('a'+i)) + ".go", lang: "go"})
		tags = append(tags, fileTags{Defs: []defTag{{Name: "Noise", Kind: "function", Line: 1}}})
	}
	total := 0
	g := buildGraph(sources, tags, nil, "", &total)
	if total != 3+21 {
		t.Fatalf("totalDefs=%d", total)
	}
	if len(g.files) != 24 {
		t.Fatalf("vertices=%d, want 24", len(g.files))
	}
	// Ranking: a.go refs Beta (c=4, k=1 → w=sqrt(4)=2), so Beta must outrank
	// Gamma (only self-loop) and the Noise defs must not get an edge from a.go.
	pos := map[string]int{}
	for i, r := range g.ranked {
		pos[g.tags[r.fileIdx].Defs[r.defIdx].Name+"@"+g.files[r.fileIdx].rel] = i
	}
	if pos["Beta@b.go"] >= pos["Gamma@c.go"] {
		t.Errorf("Beta should outrank Gamma: %+v", pos)
	}
	// Noise defs only have their self-loop; a.go's reference must be ignored
	// (k > 20), so total Noise score is tiny compared with Beta.
	var betaScore, gammaScore float64
	for _, r := range g.ranked {
		d := g.tags[r.fileIdx].Defs[r.defIdx]
		switch d.Name {
		case "Beta":
			betaScore = r.score
		case "Gamma":
			gammaScore = r.score
		case "Noise":
			// Each Noise file only keeps its own self-loop share; the a.go
			// reference is ignored because k > 20.
			if r.score >= betaScore {
				t.Errorf("noise def %s score %.6f should stay below beta %.6f (k>20 ignored)", g.files[r.fileIdx].rel, r.score, betaScore)
			}
		}
	}
	if betaScore <= gammaScore {
		t.Errorf("beta %.6f should exceed gamma %.6f", betaScore, gammaScore)
	}
	if math.IsNaN(betaScore) || math.IsInf(betaScore, 0) {
		t.Errorf("non-finite score %v", betaScore)
	}
}

func TestGraphFocusPersonalization(t *testing.T) {
	sources := mkSources("cmd/app/main.go", "internal/cmdb/service.go", "internal/cmdb/types.go", "internal/web/handler.go")
	tags := []fileTags{
		{Rel: "cmd/app/main.go", Defs: []defTag{{Name: "main", Line: 1}}, Refs: map[string]int{"NewService": 1, "Handler": 1}},
		{Rel: "internal/cmdb/service.go", Defs: []defTag{{Name: "NewService", Line: 1}}, Refs: map[string]int{"CI": 2}},
		{Rel: "internal/cmdb/types.go", Defs: []defTag{{Name: "CI", Line: 1}}},
		{Rel: "internal/web/handler.go", Defs: []defTag{{Name: "Handler", Line: 1}}, Refs: map[string]int{"CI": 1}},
	}
	cmdbScores := func(focus string) map[string]float64 {
		total := 0
		g := buildGraph(sources, tags, nil, focus, &total)
		out := map[string]float64{}
		for _, r := range g.ranked {
			rel := g.files[r.fileIdx].rel
			if rel == "internal/cmdb/service.go" || rel == "internal/cmdb/types.go" {
				out[g.tags[r.fileIdx].Defs[r.defIdx].Name] = r.score
			}
		}
		return out
	}
	plain := cmdbScores("")
	focused := cmdbScores("cmdb export CI")
	sumPlain, sumFocused := 0.0, 0.0
	for _, name := range []string{"NewService", "CI"} {
		if _, ok := plain[name]; !ok {
			t.Fatalf("missing def %s", name)
		}
		sumPlain += plain[name]
		sumFocused += focused[name]
	}
	if sumFocused <= sumPlain {
		t.Errorf("focus should raise total cmdb def score: plain=%.6f focused=%.6f", sumPlain, sumFocused)
	}
	topRel := func(focus string) string {
		total := 0
		g := buildGraph(sources, tags, nil, focus, &total)
		return g.files[g.ranked[0].fileIdx].rel
	}
	if got := topRel("cmdb export CI"); got != "internal/cmdb/service.go" && got != "internal/cmdb/types.go" {
		t.Errorf("focused top file = %q, want a cmdb file", got)
	}
	if got := topRel(""); got == "internal/cmdb/service.go" || got == "internal/cmdb/types.go" {
		t.Logf("note: unfocused top is already %q on this tiny graph", got)
	}
	// Same input twice → identical ranking (determinism).
	total := 0
	g1 := buildGraph(sources, tags, nil, "cmdb", &total)
	g2 := buildGraph(sources, tags, nil, "cmdb", &total)
	for i := range g1.ranked {
		if g1.ranked[i] != g2.ranked[i] {
			t.Fatalf("non-deterministic ranking at %d: %+v vs %+v", i, g1.ranked[i], g2.ranked[i])
		}
	}
}

func TestGraphNoFocusMatchesUniformSeed(t *testing.T) {
	// With focus empty, the seed vector is uniform; a focus that matches
	// nothing must fall back to the same ranking.
	sources := mkSources("a.go", "b.go")
	tags := []fileTags{
		{Rel: "a.go", Defs: []defTag{{Name: "A", Line: 1}}, Refs: map[string]int{"B": 1}},
		{Rel: "b.go", Defs: []defTag{{Name: "B", Line: 1}}},
	}
	total := 0
	g0 := buildGraph(sources, tags, nil, "", &total)
	g1 := buildGraph(sources, tags, nil, "zzz-nothing-matches", &total)
	for i := range g0.ranked {
		if g0.ranked[i] != g1.ranked[i] {
			t.Fatalf("unmatched focus should equal uniform ranking: %+v vs %+v", g0.ranked[i], g1.ranked[i])
		}
	}
}

func TestGraphOthersRankedAfterDefsWithFocus(t *testing.T) {
	sources := mkSources("a.go")
	tags := []fileTags{{Rel: "a.go", Defs: []defTag{{Name: "A", Line: 1}}}}
	others := []string{"tools/z.rs", "tools/cmdb.rs", "tools/b.rs"}
	total := 0
	g := buildGraph(sources, tags, others, "cmdb", &total)
	items := mapItems(g)
	if len(items) != 4 || items[0].other {
		t.Fatalf("items order wrong: %+v", items)
	}
	if g.others[0] != "tools/cmdb.rs" {
		t.Errorf("focused other should come first: %v", g.others)
	}
}
