package repomap

import (
	"fmt"
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

// treeLangSpec describes one gotreesitter-backed language.
type treeLangSpec struct {
	lang  func() *gotreesitter.Language
	query func() string
}

var treeLangSpecs = map[string]treeLangSpec{
	"typescript": {lang: typescript.Language, query: typescript.TagsQuery},
	"tsx":        {lang: tsx.Language, query: tsx.TagsQuery},
	"javascript": {lang: javascript.Language, query: javascript.TagsQuery},
	"python":     {lang: python.Language, query: python.TagsQuery},
}

// treeTagger is the per-language gotreesitter tagger/outliner singleton.
type treeTagger struct {
	name string

	once    sync.Once
	lang    *gotreesitter.Language
	tg      *gotreesitter.Tagger
	ol      *gotreesitter.Outliner
	initErr error
}

var (
	treeTaggersMu sync.Mutex
	treeTaggers   = map[string]*treeTagger{}
)

// treeTaggerFor returns the singleton for a gotreesitter-backed language, or
// nil when the language is unsupported.
func treeTaggerFor(lang string) tagger {
	if _, ok := treeLangSpecs[lang]; !ok {
		return nil
	}
	treeTaggersMu.Lock()
	defer treeTaggersMu.Unlock()
	t, ok := treeTaggers[lang]
	if !ok {
		t = &treeTagger{name: lang}
		treeTaggers[lang] = t
	}
	return t
}

func (t *treeTagger) compile() (*gotreesitter.Language, *gotreesitter.Tagger, *gotreesitter.Outliner, error) {
	t.once.Do(func() {
		spec, ok := treeLangSpecs[t.name]
		if !ok {
			t.initErr = fmt.Errorf("不支持的树解析语言: %s", t.name)
			return
		}
		lang := spec.lang()
		tg, err := gotreesitter.NewTagger(lang, spec.query(), gotreesitter.WithTaggerTimeoutMicros(2_000_000))
		if err != nil {
			t.initErr = fmt.Errorf("%s tagger 初始化失败: %w", t.name, err)
			return
		}
		ol, err := gotreesitter.NewOutliner(lang, spec.query())
		if err != nil {
			t.initErr = fmt.Errorf("%s outliner 初始化失败: %w", t.name, err)
			return
		}
		t.lang, t.tg, t.ol = lang, tg, ol
	})
	return t.lang, t.tg, t.ol, t.initErr
}

func (t *treeTagger) isPython() bool { return t.name == "python" }

// alignEntry carries outline data used to enrich tag definitions.
type alignEntry struct {
	endLine int
	scope   string
}

// alignedOutline parses src once and returns the outline symbols plus a
// lookup keyed by (name, line).
func (t *treeTagger) alignedOutline(src []byte) ([]OutlineSym, map[string]alignEntry, []gotreesitter.Tag, error) {
	lang, tg, ol, err := t.compile()
	if err != nil {
		return nil, nil, nil, err
	}
	parser := gotreesitter.NewParser(lang)
	tree, err := parser.Parse(src)
	if err != nil {
		return nil, nil, nil, err
	}
	defer tree.Release()
	raw, _ := ol.OutlineTree(tree)
	tags := tg.TagTree(tree)
	python := t.isPython()
	var syms []OutlineSym
	align := map[string]alignEntry{}
	var walk func(list []gotreesitter.OutlineSymbol, depth int, parent string)
	walk = func(list []gotreesitter.OutlineSymbol, depth int, parent string) {
		for _, s := range list {
			line := int(s.Range.StartPoint.Row) + 1
			endLine := int(s.Range.EndPoint.Row) + 1
			if s.Range.EndPoint.Column == 0 && endLine > line {
				endLine--
			}
			scope := s.Owner
			if scope == "" && depth > 0 {
				scope = parent
			}
			osym := OutlineSym{
				Name:      s.Name,
				Kind:      normalizeKind(s.Kind),
				Signature: signatureAtLine(src, int(s.Range.StartPoint.Row), python),
				Line:      line,
				EndLine:   endLine,
				Depth:     depth,
				Scope:     scope,
			}
			syms = append(syms, osym)
			key := fmt.Sprintf("%s\x00%d", s.Name, line)
			if _, exists := align[key]; !exists {
				align[key] = alignEntry{endLine: endLine, scope: scope}
			}
			walk(s.Children, depth+1, s.Name)
		}
	}
	walk(raw, 0, "")
	return syms, align, tags, nil
}

func (t *treeTagger) tags(rel string, src []byte) (fileTags, error) {
	_, align, tags, err := t.alignedOutline(src)
	if err != nil {
		return fileTags{}, err
	}
	ft := fileTags{
		Rel:      rel,
		Refs:     map[string]int{},
		RefLines: map[string][]int{},
	}
	python := t.isPython()
	for _, tag := range tags {
		name := strings.TrimSpace(tag.Name)
		if name == "" {
			continue
		}
		line := int(tag.NameRange.StartPoint.Row) + 1
		if strings.HasPrefix(tag.Kind, "reference.") {
			ft.Refs[name]++
			ft.RefLines[name] = append(ft.RefLines[name], line)
			continue
		}
		if !strings.HasPrefix(tag.Kind, "definition.") {
			continue
		}
		kind := normalizeKind(tag.Kind)
		if kind == "" {
			continue
		}
		def := defTag{
			Name:      name,
			Kind:      kind,
			Signature: signatureAtLine(src, int(tag.Range.StartPoint.Row), python),
			Line:      line,
			EndLine:   line,
		}
		key := fmt.Sprintf("%s\x00%d", name, line)
		if a, ok := align[key]; ok {
			def.EndLine = a.endLine
			if kind == "method" {
				def.Scope = a.scope
			}
		}
		ft.Defs = append(ft.Defs, def)
	}
	sortDefs(ft.Defs)
	return ft, nil
}

func (t *treeTagger) outline(rel string, src []byte) ([]OutlineSym, error) {
	syms, _, _, err := t.alignedOutline(src)
	return syms, err
}

// sortDefs orders definitions by line, then name (stable).
func sortDefs(defs []defTag) {
	// insertion sort keeps this allocation-free for small slices
	for i := 1; i < len(defs); i++ {
		for j := i; j > 0; j-- {
			a, b := defs[j-1], defs[j]
			if a.Line < b.Line || (a.Line == b.Line && a.Name <= b.Name) {
				break
			}
			defs[j-1], defs[j] = b, a
		}
	}
}
