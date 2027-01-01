package repomap

import (
	"go/ast"
	"go/parser"
	"go/token"
	"sort"
	"strings"
)

// goTagger extracts Go definitions and references with go/ast.
type goTagger struct{}

func (goTagger) tags(rel string, src []byte) (fileTags, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, src, 0)
	if err != nil {
		return fileTags{}, err
	}
	ft := fileTags{
		Rel:      rel,
		Refs:     map[string]int{},
		RefLines: map[string][]int{},
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name == nil || d.Name.Name == "_" {
				continue
			}
			kind := "function"
			scope := ""
			if d.Recv != nil && len(d.Recv.List) > 0 {
				kind = "method"
				scope = recvTypeName(d.Recv.List[0].Type)
			}
			sig := ""
			if d.Pos().IsValid() && d.Type.End().IsValid() {
				start, end := fset.Position(d.Pos()).Offset, fset.Position(d.Type.End()).Offset
				if start >= 0 && end <= len(src) && start <= end {
					sig = string(src[start:end])
				}
			}
			ft.Defs = append(ft.Defs, defTag{
				Name:      d.Name.Name,
				Kind:      kind,
				Signature: cleanSignature(sig),
				Scope:     scope,
				Line:      fset.Position(d.Pos()).Line,
				EndLine:   fset.Position(d.End()).Line,
			})
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.TypeSpec:
					if s.Name == nil || s.Name.Name == "_" {
						continue
					}
					kind, sig := "type", "type "+s.Name.Name
					switch s.Type.(type) {
					case *ast.StructType:
						kind, sig = "struct", "type "+s.Name.Name+" struct"
					case *ast.InterfaceType:
						kind, sig = "interface", "type "+s.Name.Name+" interface"
					}
					ft.Defs = append(ft.Defs, defTag{
						Name:      s.Name.Name,
						Kind:      kind,
						Signature: sig,
						Line:      fset.Position(s.Pos()).Line,
						EndLine:   fset.Position(s.End()).Line,
					})
				case *ast.ValueSpec:
					kind := ""
					switch d.Tok {
					case token.CONST:
						kind = "const"
					case token.VAR:
						kind = "var"
					default:
						continue
					}
					for _, name := range s.Names {
						if name == nil || name.Name == "_" {
							continue
						}
						ft.Defs = append(ft.Defs, defTag{
							Name:      name.Name,
							Kind:      kind,
							Signature: kind + " " + name.Name,
							Line:      fset.Position(name.Pos()).Line,
							EndLine:   fset.Position(s.End()).Line,
						})
					}
				}
			}
		}
	}
	sort.SliceStable(ft.Defs, func(i, j int) bool {
		if ft.Defs[i].Line != ft.Defs[j].Line {
			return ft.Defs[i].Line < ft.Defs[j].Line
		}
		return ft.Defs[i].Name < ft.Defs[j].Name
	})

	// Reference counts: identifier uses that can refer to repo-level
	// definitions. Excluded: declaration sites, underscore, predeclared
	// names/keywords, identifiers resolved to function-local objects
	// (locals, params, receivers), and package-qualifier identifiers of
	// selector expressions (e.g. the "context" in context.Context). Without
	// the last two filters, local variables named err/ctx or package names
	// like context/store/turns would create spurious edges into unrelated
	// top-level definitions with the same name.
	declSites := goDeclSites(file)
	localObjs := goLocalObjects(file)
	importNames := goImportNames(file)
	skipSel := map[*ast.Ident]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if id, ok := sel.X.(*ast.Ident); ok && id.Obj == nil && importNames[id.Name] {
				skipSel[id] = true
			}
		}
		id, ok := n.(*ast.Ident)
		if !ok || id == nil {
			return true
		}
		name := id.Name
		if name == "_" || declSites[id] || skipSel[id] || goPredeclared[name] {
			return true
		}
		if id.Obj != nil && localObjs[id.Obj] {
			return true
		}
		ft.Refs[name]++
		ft.RefLines[name] = append(ft.RefLines[name], fset.Position(id.Pos()).Line)
		return true
	})
	return ft, nil
}

// goLocalObjects returns the ast.Objects of identifiers declared inside
// function bodies or signatures (locals, parameters, receivers, results).
// It intentionally relies on the parser's legacy per-file object resolution
// (ast.Object), which is good enough to tell function-local declarations from
// package-level identifiers without running go/types.
//
//nolint:staticcheck // SA1019: legacy ast.Object resolution is used on purpose
func goLocalObjects(file *ast.File) map[*ast.Object]bool {
	locals := map[*ast.Object]bool{} //nolint:staticcheck // SA1019: see above
	mark := func(id *ast.Ident) {
		if id != nil && id.Obj != nil && id.Obj.Decl != nil {
			locals[id.Obj] = true
		}
	}
	var walk func(n ast.Node, inFunc bool)
	walk = func(n ast.Node, inFunc bool) {
		if n == nil {
			return
		}
		switch x := n.(type) {
		case *ast.FuncDecl:
			if x.Recv != nil {
				for _, f := range x.Recv.List {
					for _, id := range f.Names {
						mark(id)
					}
				}
			}
			if x.Type != nil {
				if x.Type.TypeParams != nil {
					for _, f := range x.Type.TypeParams.List {
						for _, id := range f.Names {
							mark(id)
						}
					}
				}
				if x.Type.Params != nil {
					for _, f := range x.Type.Params.List {
						for _, id := range f.Names {
							mark(id)
						}
					}
				}
				if x.Type.Results != nil {
					for _, f := range x.Type.Results.List {
						for _, id := range f.Names {
							mark(id)
						}
					}
				}
			}
			if x.Body != nil {
				walk(x.Body, true)
			}
			return
		case *ast.FuncLit:
			if x.Type != nil && x.Type.Params != nil {
				for _, f := range x.Type.Params.List {
					for _, id := range f.Names {
						mark(id)
					}
				}
			}
			if x.Type != nil && x.Type.Results != nil {
				for _, f := range x.Type.Results.List {
					for _, id := range f.Names {
						mark(id)
					}
				}
			}
			if x.Body != nil {
				walk(x.Body, true)
			}
			return
		case *ast.AssignStmt:
			if inFunc && x.Tok == token.DEFINE {
				for _, e := range x.Lhs {
					if id, ok := e.(*ast.Ident); ok {
						mark(id)
					}
				}
			}
		case *ast.RangeStmt:
			if inFunc && x.Tok == token.DEFINE {
				if id, ok := x.Key.(*ast.Ident); ok {
					mark(id)
				}
				if id, ok := x.Value.(*ast.Ident); ok {
					mark(id)
				}
			}
		case *ast.ValueSpec:
			if inFunc {
				for _, id := range x.Names {
					mark(id)
				}
			}
		case *ast.TypeSpec:
			if inFunc {
				mark(x.Name)
			}
		case *ast.LabeledStmt:
			if inFunc {
				mark(x.Label)
			}
		}
		ast.Inspect(n, func(child ast.Node) bool {
			if child == nil || child == n {
				return true
			}
			// Do not descend into nested function literals twice.
			switch n.(type) {
			case *ast.FuncDecl, *ast.FuncLit, *ast.BlockStmt:
				walk(child, inFunc)
				return false
			}
			walk(child, inFunc)
			return false
		})
	}
	for _, decl := range file.Decls {
		walk(decl, false)
	}
	return locals
}

// goImportNames returns the names under which imported packages are referred
// to in this file (explicit alias, or the last path element).
func goImportNames(file *ast.File) map[string]bool {
	names := map[string]bool{}
	for _, imp := range file.Imports {
		if imp.Name != nil {
			if imp.Name.Name != "_" && imp.Name.Name != "." {
				names[imp.Name.Name] = true
			}
			continue
		}
		path := strings.Trim(imp.Path.Value, "`\"")
		if i := strings.LastIndexByte(path, '/'); i >= 0 {
			path = path[i+1:]
		}
		if i := strings.IndexByte(path, '.'); i > 0 {
			path = path[:i]
		}
		if path != "" {
			names[path] = true
		}
	}
	return names
}

func (goTagger) outline(rel string, src []byte) ([]OutlineSym, error) {
	ft, err := goTagger{}.tags(rel, src)
	if err != nil {
		return nil, err
	}
	syms := make([]OutlineSym, 0, len(ft.Defs))
	for _, d := range ft.Defs {
		syms = append(syms, OutlineSym{
			Name:      d.Name,
			Kind:      d.Kind,
			Signature: d.Signature,
			Line:      d.Line,
			EndLine:   d.EndLine,
			Scope:     d.Scope,
		})
	}
	return syms, nil
}

// recvTypeName extracts the receiver type name, stripping a leading "*".
func recvTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.StarExpr:
		return recvTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return recvTypeName(t.X)
	case *ast.IndexListExpr:
		return recvTypeName(t.X)
	case *ast.ParenExpr:
		return recvTypeName(t.X)
	}
	return ""
}

// goDeclSites collects identifiers that are declaration sites (not uses).
func goDeclSites(file *ast.File) map[*ast.Ident]bool {
	sites := map[*ast.Ident]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.FuncDecl:
			if x.Name != nil {
				sites[x.Name] = true
			}
		case *ast.TypeSpec:
			if x.Name != nil {
				sites[x.Name] = true
			}
		case *ast.ValueSpec:
			for _, id := range x.Names {
				sites[id] = true
			}
		case *ast.Field:
			for _, id := range x.Names {
				sites[id] = true
			}
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, e := range x.Lhs {
					if id, ok := e.(*ast.Ident); ok {
						sites[id] = true
					}
				}
			}
		case *ast.RangeStmt:
			if x.Tok == token.DEFINE {
				if id, ok := x.Key.(*ast.Ident); ok {
					sites[id] = true
				}
				if id, ok := x.Value.(*ast.Ident); ok {
					sites[id] = true
				}
			}
		case *ast.LabeledStmt:
			if x.Label != nil {
				sites[x.Label] = true
			}
		case *ast.ImportSpec:
			if x.Name != nil {
				sites[x.Name] = true
			}
		case *ast.BranchStmt:
			if x.Label != nil {
				sites[x.Label] = true
			}
		}
		return true
	})
	return sites
}

// goPredeclared holds Go predeclared identifiers, keywords and builtin types
// that never count as references.
var goPredeclared = func() map[string]bool {
	names := `
append cap clear close complex copy delete imag len make max min new panic
print println real recover bool byte error float32 float64 int int8 int16
int32 int64 rune string uint uint8 uint16 uint32 uint64 uintptr true false
iota nil any comparable
break default func interface select case defer go map struct chan else goto
package switch const fallthrough if range type continue for import return var`
	m := map[string]bool{}
	for _, n := range strings.Fields(names) {
		m[n] = true
	}
	return m
}()
