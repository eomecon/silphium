package repomap

import (
	"math"
	"sort"
	"strings"
	"unicode"
)

// selfLoopWeight is the weight of each definition's self edge. It was
// checked against the silphium repository during the T3 quality pass: values
// from 0.1 up to 30 were compared and did not improve the default map (leaf
// files keep their own rank regardless), so the designed value 0.1 is kept.
var selfLoopWeight = 0.1

// graphEdge is one weighted ident edge between two file vertices.
type graphEdge struct {
	to    int
	ident string
	w     float64
}

// rankedDef is a scored definition candidate for the map.
type rankedDef struct {
	fileIdx int
	defIdx  int
	score   float64
}

// graphResult carries the ranked definitions and the ordered list of
// "other code files" (files without extracted symbols).
type graphResult struct {
	files        []sourceFile // vertex files (those with at least one def), sorted by rel
	tags         []fileTags   // aligned with files
	ranked       []rankedDef
	others       []string // rel paths in ranked order
	edgeLimitHit bool
}

// buildGraph builds the reference graph, runs personalized PageRank and
// returns ranked definitions. sources and tags are parallel slices (same
// order).
func buildGraph(sources []sourceFile, tags []fileTags, others []string, focus string, totalDefs *int) graphResult {
	res := graphResult{}
	// Deterministic vertex order regardless of input order.
	type pair struct {
		sf sourceFile
		ft fileTags
	}
	vp := make([]pair, 0, len(sources))
	for i, sf := range sources {
		*totalDefs += len(tags[i].Defs)
		if len(tags[i].Defs) > 0 {
			vp = append(vp, pair{sf, tags[i]})
		}
	}
	sort.SliceStable(vp, func(i, j int) bool { return vp[i].sf.rel < vp[j].sf.rel })
	n := len(vp)
	for _, p := range vp {
		res.files = append(res.files, p.sf)
		res.tags = append(res.tags, p.ft)
	}

	words, paths := focusTokens(focus)
	seedWeights := make([]float64, n)
	for v := 0; v < n; v++ {
		seedWeights[v] = seedWeight(res.files[v].rel, res.tags[v].Defs, words, paths)
	}

	// others ranking: raw seed weight desc, then path asc.
	sortedOthers := append([]string(nil), others...)
	otherWeight := make(map[string]float64, len(sortedOthers))
	for _, rel := range sortedOthers {
		if len(words) > 0 || len(paths) > 0 {
			otherWeight[rel] = seedWeight(rel, nil, words, paths)
		}
	}
	sort.SliceStable(sortedOthers, func(i, j int) bool {
		wi, wj := otherWeight[sortedOthers[i]], otherWeight[sortedOthers[j]]
		if wi != wj {
			return wi > wj
		}
		return sortedOthers[i] < sortedOthers[j]
	})
	res.others = sortedOthers

	if n == 0 {
		return res
	}

	// Index definitions by name.
	type defLoc struct{ v, d int }
	byName := map[string][]defLoc{}
	for v := 0; v < n; v++ {
		for d, def := range res.tags[v].Defs {
			byName[def.Name] = append(byName[def.Name], defLoc{v, d})
		}
	}

	// Per-source edge accumulator: to → ident → weight.
	acc := make([]map[int]map[string]float64, n)
	edgeCount := 0
	addEdge := func(from, to int, ident string, w float64) {
		if acc[from] == nil {
			acc[from] = map[int]map[string]float64{}
		}
		m := acc[from][to]
		if m == nil {
			m = map[string]float64{}
			acc[from][to] = m
		}
		if _, exists := m[ident]; !exists {
			if edgeCount >= MaxGraphEdges {
				res.edgeLimitHit = true
				return
			}
			edgeCount++
		}
		m[ident] += w
	}

	// Self loops: each name defined in a file gets a small self edge whose
	// weight is selfLoopWeight (tuned on the silphium repository).
	for v := 0; v < n; v++ {
		seen := map[string]bool{}
		for _, def := range res.tags[v].Defs {
			if seen[def.Name] {
				continue
			}
			seen[def.Name] = true
			addEdge(v, v, def.Name, selfLoopWeight)
		}
	}

	// Reference edges.
	for v := 0; v < n; v++ {
		names := make([]string, 0, len(res.tags[v].Refs))
		for name := range res.tags[v].Refs {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			c := res.tags[v].Refs[name]
			if c <= 0 {
				continue
			}
			locs := byName[name]
			k := len(locs)
			if k == 0 || k > 20 {
				continue
			}
			mul := 1.0
			if k != 1 {
				mul = 1.0 / float64(k)
			}
			w := math.Sqrt(float64(c)) * mul
			for _, b := range locs {
				addEdge(v, b.v, name, w)
			}
		}
	}

	// Materialize sorted edges and out-sums.
	edges := make([][]graphEdge, n)
	outSum := make([]float64, n)
	for u := 0; u < n; u++ {
		var list []graphEdge
		tos := make([]int, 0, len(acc[u]))
		for to := range acc[u] {
			tos = append(tos, to)
		}
		sort.Ints(tos)
		for _, to := range tos {
			m := acc[u][to]
			idents := make([]string, 0, len(m))
			for ident := range m {
				idents = append(idents, ident)
			}
			sort.Strings(idents)
			for _, ident := range idents {
				w := m[ident]
				if w <= 0 {
					continue
				}
				list = append(list, graphEdge{to: to, ident: ident, w: w})
				outSum[u] += w
			}
		}
		edges[u] = list
	}

	// Personalized PageRank (power iteration, deterministic).
	r := make([]float64, n)
	var s []float64
	total := 0.0
	for _, w := range seedWeights {
		total += w
	}
	if total > 0 {
		s = make([]float64, n)
		for v := range seedWeights {
			s[v] = seedWeights[v] / total
		}
	} else {
		s = make([]float64, n)
		for v := range s {
			s[v] = 1.0 / float64(n)
		}
	}
	copy(r, s)
	const (
		damping = 0.85
		tol     = 1e-6
		maxIter = 50
	)
	rNext := make([]float64, n)
	for iter := 0; iter < maxIter; iter++ {
		for v := range rNext {
			rNext[v] = 0
		}
		dangling := 0.0
		for u := 0; u < n; u++ {
			if outSum[u] == 0 {
				dangling += r[u]
				continue
			}
			ru := r[u] / outSum[u]
			for _, e := range edges[u] {
				rNext[e.to] += ru * e.w
			}
		}
		diff := 0.0
		for v := 0; v < n; v++ {
			// Personalized teleport: (1-d)·s[v] (s is the normalized seed
			// vector; uniform 1/N when focus is empty). Dangling mass is
			// redistributed according to the same seed vector.
			nv := (1-damping)*s[v] + damping*(rNext[v]+s[v]*dangling)
			rNext[v] = nv
			diff += math.Abs(nv - r[v])
		}
		r, rNext = rNext, r
		if diff < tol {
			break
		}
	}

	// Score each (file, ident): distribute a source's rank over its edges.
	type scoreKey struct {
		v     int
		ident string
	}
	scoreByKey := map[scoreKey]float64{}
	for u := 0; u < n; u++ {
		if outSum[u] == 0 {
			continue
		}
		ru := r[u] / outSum[u]
		for _, e := range edges[u] {
			scoreByKey[scoreKey{e.to, e.ident}] += ru * e.w
		}
	}
	res.ranked = make([]rankedDef, 0, len(byName))
	for v := 0; v < n; v++ {
		for d, def := range res.tags[v].Defs {
			res.ranked = append(res.ranked, rankedDef{
				fileIdx: v,
				defIdx:  d,
				score:   scoreByKey[scoreKey{v, def.Name}],
			})
		}
	}
	sort.SliceStable(res.ranked, func(i, j int) bool {
		a, b := res.ranked[i], res.ranked[j]
		if a.score != b.score {
			return a.score > b.score
		}
		pa, pb := res.files[a.fileIdx].rel, res.files[b.fileIdx].rel
		if pa != pb {
			return pa < pb
		}
		la := res.tags[a.fileIdx].Defs[a.defIdx].Line
		lb := res.tags[b.fileIdx].Defs[b.defIdx].Line
		if la != lb {
			return la < lb
		}
		return a.defIdx < b.defIdx
	})
	return res
}

// focusTokens splits focus into case-preserved word tokens (length >= 2) and
// lowercased path fragments (raw pieces containing "/" or ".").
func focusTokens(focus string) (words []string, paths []string) {
	focus = strings.TrimSpace(focus)
	if focus == "" {
		return nil, nil
	}
	for _, w := range strings.FieldsFunc(focus, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if len([]rune(w)) >= 2 {
			words = append(words, w)
		}
	}
	for _, raw := range strings.Fields(focus) {
		frag := strings.Trim(raw, ".,;:()[]{}\"'`")
		frag = strings.Trim(frag, "，。；：（）【】「」")
		if frag == "" {
			continue
		}
		if strings.ContainsAny(frag, "/.") && len([]rune(frag)) >= 2 {
			paths = append(paths, strings.ToLower(frag))
		}
	}
	return words, paths
}

// seedWeight computes the personalization weight of one file for focus.
func seedWeight(rel string, defs []defTag, words, paths []string) float64 {
	if len(words) == 0 && len(paths) == 0 {
		return 0
	}
	pLow := strings.ToLower(rel)
	w := 0.0
	segs := strings.Split(pLow, "/")
	base := segs[len(segs)-1]
	baseNoExt := strings.TrimSuffix(base, pathExt(base))
	segNames := make([]string, 0, len(segs)*2)
	for _, seg := range segs {
		segNames = append(segNames, seg)
		if noExt := strings.TrimSuffix(seg, pathExt(seg)); noExt != seg {
			segNames = append(segNames, noExt)
		}
	}
	segNames = append(segNames, base, baseNoExt)
outer:
	for _, word := range words {
		wLow := strings.ToLower(word)
		for _, sn := range segNames {
			if sn == wLow {
				w += 1
				continue outer
			}
		}
		for _, def := range defs {
			if def.Name == word {
				w += 1
				continue outer
			}
		}
	}
	for _, frag := range paths {
		if strings.Contains(pLow, frag) {
			w += 1
		}
	}
	return w
}

// pathExt returns the extension of a path segment (including the dot).
func pathExt(seg string) string {
	i := strings.LastIndexByte(seg, '.')
	if i <= 0 {
		return ""
	}
	return seg[i:]
}
