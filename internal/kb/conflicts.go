package kb

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/eomecon/silphium/internal/core"
	"github.com/eomecon/silphium/internal/driver"
	"github.com/eomecon/silphium/internal/memory"
	"github.com/eomecon/silphium/internal/store"
)

// Conflict detection combines two families of findings, both deterministic and
// read-only:
//
//   - duplicate: near-identical or paraphrased statements (Restated / Similar
//     bigram overlap), the original conflict check;
//   - contradiction: statements that cannot both hold — a slot key with two
//     different values, the same numeric entity with two different values in a
//     compatible unit, or the same topic stated once negatively and once
//     affirmatively.
//
// Contradictions carry a confidence and evidence. Low-confidence findings stay
// in the list only; kb_conflicts never mutates memory or documents, so any
// follow-up state change still goes through the existing audited, reversible
// kb_merge / kb_edit / kb_doc_save / kb_forget tools.
const (
	defaultConflictScanLimit = 200
	maxConflictScanLimit     = 500
	conflictDocCompareRunes  = 1500
	conflictPairBudget       = 500_000
	conflictMaxEvidence      = 8
	conflictSlotValueRunes   = 60
	conflictSlotKeyRunes     = 24

	conflictLowConfidence      = 0.8
	conflictSlotConfidence     = 0.8
	conflictNumericSlotConf    = 0.9
	conflictNumericConfidence  = 0.85
	conflictPolarityConfidence = 0.7

	conflictPolarityTopicOverlap = 0.6

	categoryDuplicate     = "duplicate"
	categoryContradiction = "contradiction"
)

type conflictView struct {
	Kind          string   `json:"kind"`
	AID           string   `json:"a_id"`
	BID           string   `json:"b_id"`
	AStatus       string   `json:"a_status"`
	BStatus       string   `json:"b_status"`
	Scope         string   `json:"scope"`
	Type          string   `json:"type"`
	Match         string   `json:"match"`
	Category      string   `json:"category"`
	Confidence    float64  `json:"confidence,omitempty"`
	LowConfidence bool     `json:"low_confidence,omitempty"`
	Evidence      []string `json:"evidence,omitempty"`
}

// conflictItem is the normalized row the pure analyzer works on. Content is
// the full text used for contradiction feature extraction; Comparable is the
// (possibly truncated) text used for duplicate bigram matching.
type conflictItem struct {
	ID         string
	Status     string
	Scope      string
	Type       string
	ProjectID  string
	Content    string
	Comparable string
	Kind       string
	Doc        bool
}

func docComparable(d store.KBDoc) string {
	return truncateRunes(strings.TrimSpace(d.Title+"\n"+d.Body), conflictDocCompareRunes)
}

func memoryConflictItem(it core.Item) conflictItem {
	return conflictItem{
		ID:         it.ID,
		Status:     it.Status,
		Scope:      it.Scope,
		Type:       it.Type,
		Content:    it.Content,
		Comparable: it.Content,
		Kind:       "memory",
	}
}

func docConflictItem(d store.KBDoc) conflictItem {
	full := strings.TrimSpace(d.Title + "\n" + d.Body)
	return conflictItem{
		ID:         d.ID,
		Status:     d.Status,
		Scope:      d.Scope,
		Type:       "doc",
		ProjectID:  d.ProjectID,
		Content:    full,
		Comparable: docComparable(d),
		Kind:       "doc",
		Doc:        true,
	}
}

func conflictScanLimit(args map[string]any) int {
	limit := intArg(args, "limit")
	if limit <= 0 {
		return defaultConflictScanLimit
	}
	if limit > maxConflictScanLimit {
		return maxConflictScanLimit
	}
	return limit
}

// ---- conflict features ---------------------------------------------------

type numberValue struct {
	Dimension string // "time", "bytes", "percent", "count:次", ...
	Base      float64
	Unit      string
	Canonical string
}

type slotFact struct {
	Key   string
	Value string
	Raw   string
	Num   *numberValue
}

type numericFact struct {
	Entity string
	Raw    string
	Value  numberValue
}

type polarityFact struct {
	Negated bool
	Marker  string
	Topic   string
	Grams   map[string]struct{}
}

type conflictFeatures struct {
	slots      []slotFact
	nums       []numericFact
	polarities []polarityFact
	dupGrams   map[string]struct{}
}

var (
	conflictClauseSplitter = regexp.MustCompile(`[，,；;。!！?？\n]+`)
	conflictSlotPattern    = regexp.MustCompile(`(?i)^(.+?)\s*(设置为|配置为|设为|设成|改成|改为|默认是|默认为|=|:|：|\bis\b|为|是)\s*(.+)$`)
	conflictNumberPattern  = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(tb|gb|mb|kb|milliseconds|millisecond|毫秒|ms|seconds|second|secs|sec|s|minutes|minute|mins|min|分钟|hours|hour|hrs|hr|小时|h|days|day|天|d|次|个|条|人|％|%)`)
	conflictWordPattern    = regexp.MustCompile(`[a-z']+`)
)

var conflictNegationMarkers = []string{
	"不建议", "不推荐", "不允许", "不使用",
	"不要", "禁用", "禁止", "不得", "不能", "不可", "避免", "无需", "不用", "不是", "没有",
	"勿", "别用", "别再", "别把",
}

// Compounds ending in 为/是 that are not slot separators ("作为存储",
// "因为超时", "但是要", ...). Without this guard ordinary prose turns into
// bogus "key: value" slots and near-duplicates look like contradictions.
var conflictWeiCompounds = []string{
	"作", "因", "认", "行", "成", "以", "视", "称", "较", "更", "最", "尤", "到", "特", "极",
	"无", "有", "仅", "专", "身", "转", "化", "变", "分", "合", "组", "构", "当", "看", "听",
	"说", "想", "算", "做", "用", "所", "会", "能", "可", "需", "应", "要",
}

var conflictShiCompounds = []string{
	"但", "还", "只", "于", "可", "总", "或", "就", "若", "要", "算", "倒", "正", "不", "凡",
}

var conflictNegationWords = map[string]bool{
	"never": true, "avoid": true, "don't": true, "dont": true, "not": true, "no": true,
	"forbid": true, "forbidden": true, "banned": true, "ban": true,
	"disable": true, "disabled": true, "disallow": true, "disallowed": true,
	"without": true, "shouldn't": true, "cannot": true, "can't": true, "won't": true, "mustn't": true,
}

var genericSlotKeys = map[string]bool{
	"这是": true, "那是": true, "这个": true, "那个": true, "原因": true, "理由": true,
	"结果": true, "问题": true, "结论": true, "说明": true, "备注": true, "注意": true,
	"例如": true, "比如": true, "其中": true, "目标": true, "背景": true, "现状": true,
	"计划": true, "进展": true, "目前": true, "现在": true, "今天": true, "明天": true,
}

func extractConflictFeatures(content string) conflictFeatures {
	var f conflictFeatures
	for _, clause := range conflictClauseSplitter.Split(content, -1) {
		c := strings.TrimSpace(clause)
		if c == "" {
			continue
		}
		if sl, ok := parseConflictSlot(c); ok {
			f.slots = append(f.slots, sl)
		}
		if nf, ok := parseConflictNumber(c); ok {
			f.nums = append(f.nums, nf)
		}
		if pf, ok := parseConflictPolarity(c); ok {
			f.polarities = append(f.polarities, pf)
		}
	}
	f.dupGrams = conflictBigrams(memory.Normalize(content))
	return f
}

func conflictDuplicateFeatures(content string) map[string]struct{} {
	return conflictBigrams(memory.Normalize(content))
}

func parseConflictSlot(clause string) (slotFact, bool) {
	if strings.Contains(clause, "://") {
		return slotFact{}, false
	}
	m := conflictSlotPattern.FindStringSubmatch(clause)
	if m == nil {
		return slotFact{}, false
	}
	rawKey := strings.TrimSpace(m[1])
	sep := strings.ToLower(strings.TrimSpace(m[2]))
	rawVal := strings.TrimSpace(m[3])
	if rawKey == "" || rawVal == "" {
		return slotFact{}, false
	}
	switch sep {
	case "为":
		if hasAnySuffix(rawKey, conflictWeiCompounds) {
			return slotFact{}, false
		}
	case "是":
		if hasAnySuffix(rawKey, conflictShiCompounds) {
			return slotFact{}, false
		}
	}
	if utf8.RuneCountInString(rawVal) > 120 {
		return slotFact{}, false
	}
	key := normalizeConflictToken(rawKey)
	if !validConflictSlotKey(key) {
		return slotFact{}, false
	}
	val := normalizeConflictSlotValue(rawVal)
	if val == "" || utf8.RuneCountInString(val) > conflictSlotValueRunes {
		return slotFact{}, false
	}
	sf := slotFact{Key: key, Value: val, Raw: truncateRunes(rawVal, conflictSlotValueRunes)}
	if nv, ok := parseWholeNumber(val); ok {
		sf.Num = &nv
		sf.Value = nv.Canonical
	}
	return sf, true
}

func hasAnySuffix(s string, suffixes []string) bool {
	for _, suf := range suffixes {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	return false
}

func validConflictSlotKey(key string) bool {
	n := utf8.RuneCountInString(key)
	if n < 2 || n > conflictSlotKeyRunes {
		return false
	}
	if genericSlotKeys[key] {
		return false
	}
	for _, r := range key {
		if !unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func parseConflictNumber(clause string) (numericFact, bool) {
	locs := conflictNumberPattern.FindAllStringSubmatchIndex(clause, -1)
	if len(locs) != 1 {
		return numericFact{}, false
	}
	loc := locs[0]
	if loc[1] < len(clause) && asciiLetterByte(clause[loc[1]]) {
		return numericFact{}, false
	}
	numStr := clause[loc[2]:loc[3]]
	unitStr := clause[loc[4]:loc[5]]
	nv, ok := parseNumberValue(numStr, unitStr)
	if !ok {
		return numericFact{}, false
	}
	entity := normalizeConflictEntity(clause[:loc[0]] + clause[loc[1]:])
	if utf8.RuneCountInString(entity) < 2 {
		return numericFact{}, false
	}
	return numericFact{
		Entity: entity,
		Raw:    truncateRunes(clause[loc[0]:loc[1]], conflictSlotValueRunes),
		Value:  nv,
	}, true
}

func parseWholeNumber(val string) (numberValue, bool) {
	trimmed := strings.TrimSpace(val)
	loc := conflictNumberPattern.FindStringSubmatchIndex(trimmed)
	if loc == nil || loc[0] != 0 || loc[1] != len(trimmed) {
		return numberValue{}, false
	}
	return parseNumberValue(trimmed[loc[2]:loc[3]], trimmed[loc[4]:loc[5]])
}

func parseNumberValue(numStr, unitStr string) (numberValue, bool) {
	num, err := strconv.ParseFloat(numStr, 64)
	if err != nil {
		return numberValue{}, false
	}
	switch strings.ToLower(strings.TrimSpace(unitStr)) {
	case "ms", "毫秒":
		return makeNumberValue("time", num*0.001, "ms"), true
	case "s", "sec", "secs", "second", "seconds", "秒":
		return makeNumberValue("time", num, "s"), true
	case "min", "mins", "minute", "minutes", "分钟":
		return makeNumberValue("time", num*60, "min"), true
	case "h", "hr", "hrs", "hour", "hours", "小时":
		return makeNumberValue("time", num*3600, "h"), true
	case "d", "day", "days", "天":
		return makeNumberValue("time", num*86400, "d"), true
	case "kb":
		return makeNumberValue("bytes", num*1024, "kb"), true
	case "mb":
		return makeNumberValue("bytes", num*1024*1024, "mb"), true
	case "gb":
		return makeNumberValue("bytes", num*1024*1024*1024, "gb"), true
	case "tb":
		return makeNumberValue("bytes", num*1024*1024*1024*1024, "tb"), true
	case "次", "个", "条", "人":
		u := strings.ToLower(strings.TrimSpace(unitStr))
		return makeNumberValue("count:"+u, num, u), true
	case "%", "％":
		return makeNumberValue("percent", num, "%"), true
	}
	return numberValue{}, false
}

func makeNumberValue(dim string, base float64, unit string) numberValue {
	return numberValue{
		Dimension: dim,
		Base:      base,
		Unit:      unit,
		Canonical: dim + ":" + formatConflictNumber(base),
	}
}

func formatConflictNumber(v float64) string {
	r := math.Round(v*1e9) / 1e9
	return strconv.FormatFloat(r, 'f', -1, 64)
}

func parseConflictPolarity(clause string) (polarityFact, bool) {
	negated, marker := findConflictNegation(clause)
	topic := conflictNegationTopic(clause)
	if utf8.RuneCountInString(topic) < 2 {
		return polarityFact{}, false
	}
	grams := conflictBigrams(topic)
	if len(grams) == 0 {
		return polarityFact{}, false
	}
	return polarityFact{Negated: negated, Marker: marker, Topic: topic, Grams: grams}, true
}

func findConflictNegation(s string) (bool, string) {
	for _, m := range conflictNegationMarkers {
		if strings.Contains(s, m) {
			return true, m
		}
	}
	for _, tok := range conflictWordPattern.FindAllString(strings.ToLower(s), -1) {
		if conflictNegationWords[tok] {
			return true, tok
		}
	}
	return false, ""
}

func conflictNegationTopic(clause string) string {
	s := clause
	for _, m := range conflictNegationMarkers {
		s = strings.ReplaceAll(s, m, " ")
	}
	s = conflictWordPattern.ReplaceAllStringFunc(strings.ToLower(s), func(tok string) string {
		if conflictNegationWords[tok] {
			return " "
		}
		return tok
	})
	return normalizeConflictToken(s)
}

// normalizeConflictToken lowercases and strips whitespace, punctuation and
// symbols so equivalent keys/entities/topics compare equal.
func normalizeConflictToken(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func normalizeConflictEntity(s string) string {
	e := normalizeConflictToken(s)
	for {
		trimmed := e
		for _, suf := range []string{"设置为", "配置为", "设为", "默认为", "默认是", "为", "是"} {
			if strings.HasSuffix(trimmed, suf) && utf8.RuneCountInString(trimmed) > utf8.RuneCountInString(suf) {
				trimmed = strings.TrimSuffix(trimmed, suf)
				break
			}
		}
		if trimmed == e {
			break
		}
		e = trimmed
	}
	return e
}

func normalizeConflictSlotValue(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, " \t\r\n\"'`“”‘’。.，,；;")
	return s
}

func conflictSlotValueKey(sf slotFact) string {
	if sf.Num != nil {
		return "num:" + sf.Num.Canonical
	}
	return "val:" + sf.Value
}

func asciiLetterByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// ---- analyzer -------------------------------------------------------------

type conflictAnalyzer struct {
	contra    map[string]*conflictView
	dups      map[string]*conflictView
	budget    int
	pairs     int
	budgetHit bool
}

type conflictResult struct {
	conflicts []conflictView
	budgetHit bool
}

func analyzeConflicts(items []conflictItem) conflictResult {
	return analyzeConflictsWithBudget(items, conflictPairBudget)
}

func analyzeConflictsWithBudget(items []conflictItem, budget int) conflictResult {
	a := &conflictAnalyzer{
		contra: map[string]*conflictView{},
		dups:   map[string]*conflictView{},
		budget: budget,
	}
	feats := make([]conflictFeatures, len(items))
	for i := range items {
		feats[i] = extractConflictFeatures(items[i].Content)
		// Duplicate matching uses Comparable (docs are capped at 1500 runes);
		// contradiction features always come from the full text.
		feats[i].dupGrams = conflictDuplicateFeatures(items[i].Comparable)
	}

	memBuckets := map[string][]int{}
	docBuckets := map[string][]int{}
	for i, it := range items {
		if it.Doc {
			docBuckets[it.Scope] = append(docBuckets[it.Scope], i)
			continue
		}
		k := it.Scope + "\x00" + it.Type
		memBuckets[k] = append(memBuckets[k], i)
	}
	for _, k := range sortedStringKeys(memBuckets) {
		a.analyzeBucket(items, feats, memBuckets[k])
		if a.budgetHit {
			break
		}
	}
	for _, k := range sortedStringKeys(docBuckets) {
		if a.budgetHit {
			break
		}
		a.analyzeBucket(items, feats, docBuckets[k])
	}

	out := make([]conflictView, 0, len(a.contra)+len(a.dups))
	for _, v := range a.contra {
		v.LowConfidence = v.Confidence < conflictLowConfidence
		out = append(out, *v)
	}
	for k, v := range a.dups {
		if a.contra[k] != nil {
			continue
		}
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return conflictKindOrder(out[i].Kind) < conflictKindOrder(out[j].Kind)
		}
		if out[i].Scope != out[j].Scope {
			return out[i].Scope < out[j].Scope
		}
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		if out[i].AID != out[j].AID {
			return out[i].AID < out[j].AID
		}
		if out[i].BID != out[j].BID {
			return out[i].BID < out[j].BID
		}
		return out[i].Match < out[j].Match
	})
	return conflictResult{conflicts: out, budgetHit: a.budgetHit}
}

func conflictKindOrder(kind string) int {
	if kind == "doc" {
		return 1
	}
	return 0
}

func (a *conflictAnalyzer) analyzeBucket(items []conflictItem, feats []conflictFeatures, idxs []int) {
	if len(idxs) < 2 {
		return
	}
	a.slotContradictions(items, feats, idxs)
	if a.budgetHit {
		return
	}
	a.numericContradictions(items, feats, idxs)
	if a.budgetHit {
		return
	}
	a.polarityContradictions(items, feats, idxs)
	if a.budgetHit {
		return
	}
	a.duplicates(items, feats, idxs)
}

func (a *conflictAnalyzer) spendPair() bool {
	if a.budget > 0 && a.pairs >= a.budget {
		a.budgetHit = true
		return false
	}
	a.pairs++
	return true
}

func (a *conflictAnalyzer) slotContradictions(items []conflictItem, feats []conflictFeatures, idxs []int) {
	type slotEntry struct {
		item int
		fact slotFact
	}
	groups := map[string][]slotEntry{}
	for _, idx := range idxs {
		for _, sf := range feats[idx].slots {
			k := items[idx].Scope + "\x00" + items[idx].Type + "\x00" + sf.Key
			groups[k] = append(groups[k], slotEntry{item: idx, fact: sf})
		}
	}
	for _, k := range sortedStringKeys(groups) {
		if a.budgetHit {
			return
		}
		entries := groups[k]
		byValue := map[string][]slotEntry{}
		for _, e := range entries {
			vk := conflictSlotValueKey(e.fact)
			byValue[vk] = append(byValue[vk], e)
		}
		if len(byValue) < 2 {
			continue
		}
		vkeys := sortedStringKeys(byValue)
		for i := 0; i < len(vkeys); i++ {
			for j := i + 1; j < len(vkeys); j++ {
				for _, ea := range byValue[vkeys[i]] {
					for _, eb := range byValue[vkeys[j]] {
						if !pairAllowed(&items[ea.item], &items[eb.item]) {
							continue
						}
						if !a.spendPair() {
							return
						}
						conf := conflictSlotConfidence
						if ea.fact.Num != nil && eb.fact.Num != nil && ea.fact.Num.Dimension == eb.fact.Num.Dimension {
							conf = conflictNumericSlotConf
						}
						ev := fmt.Sprintf("slot %s: %s vs %s", ea.fact.Key, ea.fact.Raw, eb.fact.Raw)
						a.addContradiction(items, ea.item, eb.item, conf, ev)
					}
				}
			}
		}
	}
}

func (a *conflictAnalyzer) numericContradictions(items []conflictItem, feats []conflictFeatures, idxs []int) {
	type numEntry struct {
		item int
		fact numericFact
	}
	groups := map[string][]numEntry{}
	for _, idx := range idxs {
		for _, nf := range feats[idx].nums {
			k := items[idx].Scope + "\x00" + items[idx].Type + "\x00" + nf.Entity
			groups[k] = append(groups[k], numEntry{item: idx, fact: nf})
		}
	}
	for _, k := range sortedStringKeys(groups) {
		if a.budgetHit {
			return
		}
		byDim := map[string][]numEntry{}
		for _, e := range groups[k] {
			byDim[e.fact.Value.Dimension] = append(byDim[e.fact.Value.Dimension], e)
		}
		for _, dim := range sortedStringKeys(byDim) {
			byBase := map[string][]numEntry{}
			entries := byDim[dim]
			for _, e := range entries {
				byBase[e.fact.Value.Canonical] = append(byBase[e.fact.Value.Canonical], e)
			}
			if len(byBase) < 2 {
				continue
			}
			bkeys := sortedStringKeys(byBase)
			for i := 0; i < len(bkeys); i++ {
				for j := i + 1; j < len(bkeys); j++ {
					for _, ea := range byBase[bkeys[i]] {
						for _, eb := range byBase[bkeys[j]] {
							if !pairAllowed(&items[ea.item], &items[eb.item]) {
								continue
							}
							if !a.spendPair() {
								return
							}
							ev := fmt.Sprintf("numeric %s: %s vs %s", ea.fact.Entity, ea.fact.Raw, eb.fact.Raw)
							a.addContradiction(items, ea.item, eb.item, conflictNumericConfidence, ev)
						}
					}
				}
			}
		}
	}
}

func (a *conflictAnalyzer) polarityContradictions(items []conflictItem, feats []conflictFeatures, idxs []int) {
	type polEntry struct {
		item    int
		factIdx int
		fact    polarityFact
	}
	affIndex := map[string][]polEntry{}
	var negEntries []polEntry
	for _, idx := range idxs {
		for fi, pf := range feats[idx].polarities {
			e := polEntry{item: idx, factIdx: fi, fact: pf}
			if pf.Negated {
				negEntries = append(negEntries, e)
				continue
			}
			for g := range pf.Grams {
				affIndex[g] = append(affIndex[g], e)
			}
		}
	}
	if len(negEntries) == 0 || len(affIndex) == 0 {
		return
	}
	for _, ne := range negEntries {
		if a.budgetHit {
			return
		}
		seen := map[[2]int]bool{}
		for g := range ne.fact.Grams {
			for _, ae := range affIndex[g] {
				key := [2]int{ae.item, ae.factIdx}
				if seen[key] {
					continue
				}
				seen[key] = true
				if !pairAllowed(&items[ne.item], &items[ae.item]) {
					continue
				}
				ratio, ok := polarityTopicMatch(ne.fact, ae.fact)
				if !ok {
					continue
				}
				if !a.spendPair() {
					return
				}
				ev := fmt.Sprintf("polarity: negation(%s) vs affirmative, topic %q ~ %q (overlap %.2f)",
					ne.fact.Marker, truncateRunes(ne.fact.Topic, 40), truncateRunes(ae.fact.Topic, 40), ratio)
				a.addContradiction(items, ne.item, ae.item, conflictPolarityConfidence, ev)
			}
		}
	}
}

func polarityTopicMatch(neg, aff polarityFact) (float64, bool) {
	if neg.Topic == aff.Topic {
		return 1, true
	}
	shared := 0
	for g := range neg.Grams {
		if _, ok := aff.Grams[g]; ok {
			shared++
		}
	}
	minLen := len(neg.Grams)
	if len(aff.Grams) < minLen {
		minLen = len(aff.Grams)
	}
	if minLen == 0 || shared < 2 {
		return 0, false
	}
	ratio := float64(shared) / float64(minLen)
	return ratio, ratio >= conflictPolarityTopicOverlap
}

func (a *conflictAnalyzer) duplicates(items []conflictItem, feats []conflictFeatures, idxs []int) {
	index := map[string][]int{}
	for _, idx := range idxs {
		for g := range feats[idx].dupGrams {
			index[g] = append(index[g], idx)
		}
	}
	for _, i := range idxs {
		if a.budgetHit {
			return
		}
		seen := map[int]bool{}
		for g := range feats[i].dupGrams {
			for _, j := range index[g] {
				if j <= i || seen[j] {
					continue
				}
				seen[j] = true
				if !pairAllowed(&items[i], &items[j]) {
					continue
				}
				if !a.spendPair() {
					return
				}
				match := conflictDuplicateMatch(items[i].Comparable, items[j].Comparable)
				if match == "" {
					continue
				}
				a.addDuplicate(items, i, j, match)
			}
		}
	}
}

func conflictDuplicateMatch(a, b string) string {
	switch {
	case memory.Restated(a, b):
		return "restated"
	case memory.Similar(a, b):
		return "similar"
	default:
		return ""
	}
}

func pairAllowed(a, b *conflictItem) bool {
	if a.ID == b.ID || a.Doc != b.Doc {
		return false
	}
	if a.Scope != b.Scope || a.Type != b.Type {
		return false
	}
	if a.Doc {
		if a.ProjectID != "" && b.ProjectID != "" && a.ProjectID != b.ProjectID {
			return false
		}
		return a.Status == "adopted" && b.Status == "adopted"
	}
	if a.Status == "candidate" && b.Status == "candidate" {
		return false
	}
	return true
}

// orderedPair fixes the A/B orientation so the same pair gets the same key
// regardless of which rule or scan order found it: candidate before adopted,
// otherwise by ID.
func orderedPair(a, b *conflictItem) (*conflictItem, *conflictItem) {
	if a.Status == "candidate" && b.Status != "candidate" {
		return a, b
	}
	if b.Status == "candidate" && a.Status != "candidate" {
		return b, a
	}
	if b.ID < a.ID {
		return b, a
	}
	return a, b
}

func conflictPairID(kind string, a, b *conflictItem) string {
	return kind + "\x00" + a.ID + "\x00" + b.ID
}

func (a *conflictAnalyzer) addContradiction(items []conflictItem, i, j int, conf float64, evidence string) {
	ai, bi := orderedPair(&items[i], &items[j])
	key := conflictPairID(ai.Kind, ai, bi)
	v := a.contra[key]
	if v == nil {
		v = &conflictView{
			Kind:       ai.Kind,
			AID:        ai.ID,
			BID:        bi.ID,
			AStatus:    ai.Status,
			BStatus:    bi.Status,
			Scope:      ai.Scope,
			Type:       ai.Type,
			Match:      categoryContradiction,
			Category:   categoryContradiction,
			Confidence: conf,
		}
		a.contra[key] = v
	}
	if conf > v.Confidence {
		v.Confidence = conf
	}
	if evidence == "" || len(v.Evidence) >= conflictMaxEvidence {
		return
	}
	for _, existing := range v.Evidence {
		if existing == evidence {
			return
		}
	}
	v.Evidence = append(v.Evidence, evidence)
}

func (a *conflictAnalyzer) addDuplicate(items []conflictItem, i, j int, match string) {
	ai, bi := orderedPair(&items[i], &items[j])
	key := conflictPairID(ai.Kind, ai, bi)
	if a.contra[key] != nil || a.dups[key] != nil {
		return
	}
	a.dups[key] = &conflictView{
		Kind:     ai.Kind,
		AID:      ai.ID,
		BID:      bi.ID,
		AStatus:  ai.Status,
		BStatus:  bi.Status,
		Scope:    ai.Scope,
		Type:     ai.Type,
		Match:    match,
		Category: categoryDuplicate,
	}
}

func sortedStringKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func conflictBigrams(s string) map[string]struct{} {
	runes := []rune(s)
	out := make(map[string]struct{}, len(runes))
	if len(runes) == 0 {
		return out
	}
	if len(runes) == 1 {
		out[string(runes)] = struct{}{}
		return out
	}
	for i := 0; i+1 < len(runes); i++ {
		out[string(runes[i:i+2])] = struct{}{}
	}
	return out
}

// ---- service entry --------------------------------------------------------

func (s *Service) conflicts(ctx context.Context, actor driver.Actor, args map[string]any) (any, error) {
	start := time.Now()
	ev := s.baseEvent(actor, "conflicts")
	limit := conflictScanLimit(args)

	cands, candTrunc, err := s.listConflictMemories(ctx, "candidate", limit)
	if err != nil {
		s.logError(ctx, ev, args, "load candidates", err)
		return nil, err
	}
	adopted, adoptedTrunc, err := s.listConflictMemories(ctx, "adopted", limit)
	if err != nil {
		s.logError(ctx, ev, args, "load adopted memories", err)
		return nil, err
	}
	docs, docTrunc, err := s.listConflictDocs(ctx, limit)
	if err != nil {
		s.logError(ctx, ev, args, "load documents", err)
		return nil, err
	}

	items := make([]conflictItem, 0, len(cands)+len(adopted)+len(docs))
	for _, it := range cands {
		items = append(items, memoryConflictItem(it))
	}
	for _, it := range adopted {
		items = append(items, memoryConflictItem(it))
	}
	for _, d := range docs {
		items = append(items, docConflictItem(d))
	}

	res := analyzeConflicts(items)

	var truncatedSources []string
	if candTrunc {
		truncatedSources = append(truncatedSources, "candidate")
	}
	if adoptedTrunc {
		truncatedSources = append(truncatedSources, "adopted")
	}
	if docTrunc {
		truncatedSources = append(truncatedSources, "doc")
	}
	if res.budgetHit {
		truncatedSources = append(truncatedSources, "pair_budget")
	}
	truncated := len(truncatedSources) > 0

	byKind := map[string]int{}
	byCategory := map[string]int{}
	byMatch := map[string]int{}
	for _, c := range res.conflicts {
		byKind[c.Kind]++
		byCategory[c.Category]++
		byMatch[c.Match]++
	}
	scanned := map[string]int{
		"candidate": len(cands),
		"adopted":   len(adopted),
		"doc":       len(docs),
	}
	payload := map[string]any{
		"count":       len(res.conflicts),
		"by_kind":     byKind,
		"by_category": byCategory,
		"by_match":    byMatch,
		"limit":       limit,
		"scanned":     scanned,
		"truncated":   truncated,
	}
	if truncated {
		payload["truncated_sources"] = truncatedSources
	}
	ev.Payload = payload
	s.logRead(ctx, ev, start)

	if truncated {
		// A cap that hides rows is recorded as its own event, not silently
		// dropped: the conflict list is truncated and the audit trail says so.
		tev := s.baseEvent(actor, "conflicts_truncated")
		tev.Payload = map[string]any{
			"limit":   limit,
			"sources": truncatedSources,
		}
		s.logRead(ctx, tev, start)
	}

	out := map[string]any{
		"count":       len(res.conflicts),
		"by_kind":     byKind,
		"by_category": byCategory,
		"by_match":    byMatch,
		"limit":       limit,
		"scanned":     scanned,
		"truncated":   truncated,
		"conflicts":   res.conflicts,
	}
	if truncated {
		out["truncated_sources"] = truncatedSources
	}
	return out, nil
}

func (s *Service) listConflictMemories(ctx context.Context, status string, limit int) ([]core.Item, bool, error) {
	items, err := s.mem.ListItems(ctx, memory.ListFilter{Status: status, Limit: limit})
	if err != nil {
		return nil, false, err
	}
	if len(items) < limit {
		return items, false, nil
	}
	// Probe one row past the cap so truncation is reported exactly, not guessed.
	probe, err := s.mem.ListItems(ctx, memory.ListFilter{Status: status, Limit: 1, Offset: limit})
	if err != nil {
		return nil, false, err
	}
	return items, len(probe) > 0, nil
}

func (s *Service) listConflictDocs(ctx context.Context, limit int) ([]store.KBDoc, bool, error) {
	docs, err := s.store.ListKBDocs(ctx, store.KBDocFilter{Status: "adopted", Limit: limit})
	if err != nil {
		return nil, false, err
	}
	if len(docs) < limit {
		return docs, false, nil
	}
	probe, err := s.store.ListKBDocs(ctx, store.KBDocFilter{Status: "adopted", Limit: 1, Offset: limit})
	if err != nil {
		return nil, false, err
	}
	return docs, len(probe) > 0, nil
}
