package memory

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/store"
)

// Consolidation (memory-redesign 3.3): near-duplicates that survived the
// per-turn gates are merged by a human-triggered pass, not silently.
//
// Three rules live here and nowhere else:
//
//  1. Clusters never cross status. A candidate and an adopted row that say the
//     same thing are at different stages of a human decision; staling one
//     because of the other would either retire a rule nobody confirmed or
//     resurrect a proposal that was rejected.
//  2. A cluster needs three members and 200 characters of text. Two sentences
//     are what Propose's paraphrase gate is for; merging two short ones just
//     produces a sentence that says less than either.
//  3. type=rule never merges. Two rules rewritten into one usually loses the
//     boundary between them, and a rule is exactly the kind of memory that must
//     keep its original wording.
const (
	// MinClusterSize is the smallest group worth a model call.
	MinClusterSize = 3
	// MinClusterRunes is the smallest total text worth rewriting: below it the
	// members are short notes that merging would flatten.
	MinClusterRunes = 200
	// maxClusterScan bounds one tidy pass over each status.
	maxClusterScan = 200
)

// Cluster is one group of memories that say nearly the same thing.
type Cluster struct {
	// Status is shared by every member: "candidate" or "adopted".
	Status string
	Scope  string
	Type   string
	// Items are in the order they were written, oldest first.
	Items []core.Item
}

// Runes is the total text length of the cluster, the number the 200 threshold
// is measured on.
func (c Cluster) Runes() int {
	total := 0
	for _, item := range c.Items {
		total += len([]rune(item.Content))
	}
	return total
}

// Ids lists the member ids, for the merge call.
func (c Cluster) Ids() []string {
	ids := make([]string, 0, len(c.Items))
	for _, item := range c.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

// Mergeable reports whether the cluster passes both thresholds.
func (c Cluster) Mergeable() bool {
	return c.Type != "rule" && len(c.Items) >= MinClusterSize && c.Runes() >= MinClusterRunes
}

// Clusters groups items into mergeable near-duplicate clusters.
//
// The grouping is by status, scope and type, then a connected-component pass
// with Similar() inside each group: a restatement chain (A~B, B~C, but A!~C)
// belongs to one cluster, because the rewrite has to see the whole chain to
// produce one sentence that covers it.
//
// The caller passes the rows of one status at a time (Candidates and Adopted are
// separate queries), and the status is part of the key anyway so a mixed input
// cannot merge across it.
func Clusters(items []core.Item) []Cluster {
	groups := make(map[string][]core.Item)
	keys := make([]string, 0, len(items))
	for _, item := range items {
		if item.Status != "candidate" && item.Status != "adopted" {
			continue
		}
		// Pinned rows are the always-on channel's content: they are already in
		// every prompt, and a merge would produce an unpinned candidate, which
		// silently drops the row out of the always-on block until someone pins
		// it again. Rules are excluded for a different reason (see above).
		if item.Type == "rule" || item.Pinned || item.DeletedAt != nil {
			continue
		}
		key := item.Status + "|" + item.Scope + "|" + item.Type
		if _, ok := groups[key]; !ok {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], item)
	}
	sort.Strings(keys)

	var out []Cluster
	for _, key := range keys {
		members := groups[key]
		if len(members) < MinClusterSize {
			continue
		}
		sort.SliceStable(members, func(i, j int) bool {
			if members[i].CreatedAt.Equal(members[j].CreatedAt) {
				return members[i].ID < members[j].ID
			}
			return members[i].CreatedAt.Before(members[j].CreatedAt)
		})
		for _, cluster := range components(members) {
			if cluster.Mergeable() {
				out = append(out, cluster)
			}
		}
	}
	return out
}

// components finds connected components of the similarity graph.
func components(members []core.Item) []Cluster {
	parent := make([]int, len(members))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		if parent[i] != i {
			parent[i] = find(parent[i])
		}
		return parent[i]
	}
	for i := range members {
		for j := i + 1; j < len(members); j++ {
			if Similar(members[i].Content, members[j].Content) {
				parent[find(j)] = find(i)
			}
		}
	}

	// Gather in first-member order so the output is stable.
	order := make([]int, 0, len(members))
	buckets := make(map[int][]core.Item)
	for i := range members {
		root := find(i)
		if _, ok := buckets[root]; !ok {
			order = append(order, root)
		}
		buckets[root] = append(buckets[root], members[i])
	}
	out := make([]Cluster, 0, len(order))
	for _, root := range order {
		first := buckets[root][0]
		out = append(out, Cluster{
			Status: first.Status,
			Scope:  first.Scope,
			Type:   first.Type,
			Items:  buckets[root],
		})
	}
	return out
}

// Tidy writes the merged form of a cluster as one candidate and retires its
// members.
//
// It never adopts: a rewrite can change what a rule means, so the merged row
// waits for the same /adopt every other candidate waits for. The members are
// marked stale with superseded_by pointing at the new row, which keeps them
// readable (/mem show) and leaves the trail of what was merged.
//
// Provenance: the new row takes the oldest member's source turn and task, and
// records every member id in tags (merge-source:<id>), so "which three notes
// became this one" is answerable later.
func (m *Memory) Tidy(ctx context.Context, ids []string, scope, typ, content string) (string, error) {
	if len(ids) < 2 {
		return "", fmt.Errorf("合并至少需要两条记忆")
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return "", fmt.Errorf("合并后的正文为空")
	}
	if typ == "rule" {
		return "", fmt.Errorf("规则类记忆不参与合并")
	}

	members, err := m.loadForMerge(ctx, ids)
	if err != nil {
		return "", err
	}

	// One status per cluster: mixing them is the bug this guards against.
	status := members[0].Status
	for _, member := range members[1:] {
		if member.Status != status {
			return "", fmt.Errorf("不能跨状态合并：%s 是 %s，%s 是 %s",
				members[0].ID, status, member.ID, member.Status)
		}
	}

	vars := map[string]any{
		"scope":   scope,
		"type":    typ,
		"content": content,
		"dedupe":  Dedupe(scope, typ, content),
		"tags":    mergeTags(ids),
	}
	sets := []string{
		`status = 'candidate'`,
		`created_at = time::now()`,
		`importance = $importance`,
	}
	// The merge inherits the highest importance it merged, never the default:
	// a cluster of one important note and two ordinary ones should not come
	// out less important than the note it replaces.
	vars["importance"] = highestImportance(members)
	if turn := earliestTurn(members); turn != "" {
		sets = append(sets, `source_turn = type::record($turn)`)
		vars["turn"] = turn
	}
	if task := earliestTask(members); task != "" {
		sets = append(sets, `source_task = type::record($task)`)
		vars["task"] = task
	}

	create := `CREATE memory SET scope = $scope, type = $type, content = $content,
		dedupe = $dedupe, tags = $tags, ` + strings.Join(sets, ", ")
	rows, err := store.QueryMany[row](ctx, m.store, create+` RETURN `+selectFields+`;`, vars)
	if err != nil {
		return "", fmt.Errorf("写入合并条目失败: %w", err)
	}
	if len(rows) == 0 {
		return "", fmt.Errorf("写入合并条目没有返回记录")
	}
	newID := idString(rows[0].ID)

	for _, member := range members {
		if member.Status == "stale" || member.Status == "deleted" {
			continue
		}
		if _, err := store.QueryMany[row](ctx, m.store,
			`UPDATE type::record($id) SET status = 'stale', superseded_by = type::record($new);`,
			map[string]any{"id": member.ID, "new": newID}); err != nil {
			return "", fmt.Errorf("作废旧条目 %s 失败: %w", member.ID, err)
		}
	}
	return newID, nil
}

// loadForMerge reads the rows of one cluster, in id order, and refuses an
// unknown id.
func (m *Memory) loadForMerge(ctx context.Context, ids []string) ([]core.Item, error) {
	members := make([]core.Item, 0, len(ids))
	for _, id := range ids {
		item, err := m.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if item.Status == "deleted" {
			return nil, fmt.Errorf("记忆 %s 已软删，不能合并", id)
		}
		if item.Status == "stale" {
			return nil, fmt.Errorf("记忆 %s 已作废，不能合并", id)
		}
		members = append(members, item)
	}
	return members, nil
}

// mergeTags records where a merged row came from: one tag per source id.
func mergeTags(ids []string) []string {
	tags := make([]string, 0, len(ids))
	for _, id := range ids {
		tags = append(tags, "merge-source:"+id)
	}
	return tags
}

// MergeSources lists the ids a merged row was built from.
func MergeSources(tags []string) []string {
	var ids []string
	for _, tag := range tags {
		if id, ok := strings.CutPrefix(tag, "merge-source:"); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func highestImportance(members []core.Item) float64 {
	best := 0.0
	for _, member := range members {
		if member.Importance > best {
			best = member.Importance
		}
	}
	return best
}

func earliestTurn(members []core.Item) string {
	for _, member := range members {
		if member.SourceTurn != "" {
			return member.SourceTurn
		}
	}
	return ""
}

func earliestTask(members []core.Item) string {
	for _, member := range members {
		if member.SourceTask != "" {
			return member.SourceTask
		}
	}
	return ""
}
