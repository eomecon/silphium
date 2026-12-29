package memory

import (
	"sort"
	"time"

	"github.com/eomecon/silphium/internal/core"
)

// Reciprocal rank fusion, the ranking half of memory-redesign 3.4:
//
//	score = Σ_i 1 / (k + rank_i)
//
// Why ranks and not scores: BM25's search::score is unbounded and has its own
// unit, cosine similarity has a different unit again, importance is 0..1, and
// recency is a timestamp. Weighting those into one number means inventing a
// conversion factor and a weight for each, and getting either wrong silently
// reorders the prompt. RRF consumes only order, so adding a signal — the
// semantic route included — costs one ranking and no tuning.
//
// k damps the top of each list: with k=0 the first place of every route would
// dominate, and one route's opinion would decide the result. 60 is the value the
// IR literature settled on and what the design doc specifies.
const rrfK = 60

// fuse reorders candidates by fused rank and returns at most limit of them.
//
// candidates must arrive in full-text order (the query already sorted by BM25):
// that order is the first route, so the incoming slice is the input, not an
// accident. Ties in the fused score fall back to the incoming order, which keeps
// the result stable across runs.
func fuse(candidates []core.Item, limit int) []core.Item {
	return fuseHybrid(candidates, nil, limit)
}

// fuseHybrid fuses the BM25 candidates (in BM25 order) with the semantic hits
// (in cosine order). Semantic hits that BM25 did not return are appended to the
// candidate set: they receive no BM25 vote, only the vector route and the
// auxiliary routes. This is how a paraphrase or a cross-language question with
// zero lexical overlap can still enter the ranking.
func fuseHybrid(bm25 []core.Item, vector []vectorHit, limit int) []core.Item {
	if len(bm25) == 0 && len(vector) == 0 {
		return nil
	}
	candidates := make([]core.Item, 0, len(bm25)+len(vector))
	candidates = append(candidates, bm25...)
	pos := make(map[string]int, len(bm25))
	for i, c := range candidates {
		pos[c.ID] = i
	}
	vectorRoute := make([]int, 0, len(vector))
	vectorScores := make([]float64, 0, len(vector))
	for _, hit := range vector {
		idx, ok := pos[hit.Item.ID]
		if !ok {
			idx = len(candidates)
			candidates = append(candidates, hit.Item)
			pos[hit.Item.ID] = idx
		}
		vectorRoute = append(vectorRoute, idx)
		vectorScores = append(vectorScores, hit.Score)
	}
	if len(candidates) <= 1 {
		return candidates
	}

	routes := make([][]int, 0, 4)
	if len(bm25) > 0 {
		// Position among the BM25 hits is the BM25 rank; vector-only rows are
		// absent from this route rather than tacked onto its end.
		routes = append(routes, sequence(len(bm25)))
	}
	if informativeVector(vectorRoute, vectorScores) {
		routes = append(routes, vectorRoute)
	}
	routes = append(routes, auxRoutes(candidates)...)
	return fuseOrder(candidates, routes, limit)
}

// fuseOrder sorts candidates by the RRF score of the given routes, breaking
// exact ties with the auxiliary signals, most specific to least: something used
// a minute ago beats something never used; failing that, importance. The stable
// sort keeps the incoming order as the last tie-breaker.
func fuseOrder(candidates []core.Item, routes [][]int, limit int) []core.Item {
	scores := rrfScores(len(candidates), routes)
	order := sequence(len(candidates))
	sort.SliceStable(order, func(a, b int) bool {
		left, right := candidates[order[a]], candidates[order[b]]
		if scores[order[a]] != scores[order[b]] {
			return scores[order[a]] > scores[order[b]]
		}
		if cmp := compareUsed(left.LastUsedAt, right.LastUsedAt); cmp != 0 {
			return cmp < 0
		}
		if cmp := compareFloat(left.Importance, right.Importance); cmp != 0 {
			return cmp < 0
		}
		return false
	})
	if limit > 0 && limit < len(order) {
		order = order[:limit]
	}
	out := make([]core.Item, 0, len(order))
	for _, idx := range order {
		out = append(out, candidates[idx])
	}
	return out
}

// rrfScores sums one 1/(k+rank) term per informative route for each candidate.
// A candidate absent from a route simply gets no term from it.
func rrfScores(n int, routes [][]int) []float64 {
	scores := make([]float64, n)
	for _, route := range routes {
		for pos, idx := range route {
			if idx >= 0 && idx < n {
				scores[idx] += 1 / float64(rrfK+pos+1)
			}
		}
	}
	return scores
}

// informativeVector reports whether the semantic route distinguishes anything:
// with every similarity equal it cannot rank, and letting it vote anyway would
// mean voting for its tie order. A single hit still counts — it is the only
// semantic match.
func informativeVector(route []int, scores []float64) bool {
	if len(route) == 0 {
		return false
	}
	if len(route) == 1 {
		return true
	}
	for i := 1; i < len(scores); i++ {
		if scores[i] != scores[0] {
			return true
		}
	}
	return false
}

// auxRoutes lists the signals that say something about this candidate set.
// Importance and recency only count when they differ between candidates — a
// route where every value is equal (say, no row has been recalled yet, so
// last_used_at is NONE everywhere) cannot rank anything, and letting it vote
// anyway would mean voting for the tie order, which is just the newest row.
func auxRoutes(items []core.Item) [][]int {
	routes := make([][]int, 0, 2)
	if rank, ok := rankBy(items, func(a, b core.Item) int {
		return compareFloat(a.Importance, b.Importance)
	}); ok {
		routes = append(routes, rank)
	}
	if rank, ok := rankBy(items, func(a, b core.Item) int {
		return compareUsed(a.LastUsedAt, b.LastUsedAt)
	}); ok {
		routes = append(routes, rank)
	}
	return routes
}

// sequence is the identity ranking: 0, 1, 2, ... in the given order.
func sequence(n int) []int {
	rank := make([]int, n)
	for i := range rank {
		rank[i] = i
	}
	return rank
}

// rankBy sorts indices with less (a before b) and reports whether the route
// distinguishes anything: a route whose comparison never returns non-zero has
// one value across the set and is not a ranking at all.
func rankBy(items []core.Item, less func(a, b core.Item) int) ([]int, bool) {
	rank := sequence(len(items))
	if len(rank) < 2 {
		return rank, false
	}

	// Decide informativeness on the sorted order: adjacent comparisons cover
	// every pair's distinctness without an O(n²) scan.
	sorted := make([]int, len(rank))
	copy(sorted, rank)
	sort.SliceStable(sorted, func(a, b int) bool {
		return less(items[sorted[a]], items[sorted[b]]) < 0
	})
	informative := false
	for i := 1; i < len(sorted); i++ {
		if less(items[sorted[i-1]], items[sorted[i]]) != 0 {
			informative = true
			break
		}
	}
	if !informative {
		return rank, false
	}
	return sorted, true
}

// compareFloat orders a before b when a is larger.
func compareFloat(a, b float64) int {
	switch {
	case a > b:
		return -1
	case a < b:
		return 1
	default:
		return 0
	}
}

// compareUsed orders the more recently used value first. NONE (never used)
// sorts last: a row that has never been recalled is the least useful signal,
// and it is what /mem stale-suggest looks for.
func compareUsed(a, b *time.Time) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return 1 // a is nil, so a comes after b
	case b == nil:
		return -1 // b is nil, so b comes before a
	case a.After(*b):
		return -1 // a is more recent, so a comes before b
	case a.Before(*b):
		return 1 // a is older, so a comes after b
	default:
		return 0
	}
}
