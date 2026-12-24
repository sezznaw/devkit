package lint

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// Every rule name a Finding can carry is listed in Rules, exactly once, and
// Rules lists no name that no Finding carries: `devkit lint --rules` is where
// a developer reads what to write after //devkit:lint-ignore and in
// devkit.yaml's disable.
//
// The names are read from the package's own source, in each of the forms a
// rule is written in: a string literal in the Finding, one of the package's
// string constants (confYAMLRule), an entry of the goPatterns table. Until
// 2026-12-24 this test only looked for string literals between the braces of
// a Finding, so it did not see a rule written as a constant, and conf-yaml
// stayed out of the list. A Finding whose rule is written in a form the test
// does not know fails it, instead of passing unseen.
func TestRulesListEveryFindingName(t *testing.T) {
	listed := map[string]int{}
	for _, r := range Rules {
		listed[r.Name]++
		if r.Summary == "" {
			t.Errorf("%s has no summary", r.Name)
		}
	}
	for name, n := range listed {
		if n > 1 {
			t.Errorf("%s listed %d times", name, n)
		}
	}

	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		t.Fatal("no source files here: the test reads the package's own directory")
	}

	// The package's string constants, and a check that goPatterns is still
	// the only table of rules: a second struct with a `rule` field would be
	// one this test does not read.
	consts := map[string]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range g.Specs {
				switch s := spec.(type) {
				case *ast.ValueSpec:
					for i, n := range s.Names {
						if g.Tok != token.CONST || i >= len(s.Values) {
							continue
						}
						if v, ok := stringLit(s.Values[i]); ok {
							consts[n.Name] = v
						}
					}
				case *ast.TypeSpec:
					if st, ok := s.Type.(*ast.StructType); ok && s.Name.Name != "pattern" && hasField(st, "rule") {
						t.Errorf("%s: struct %s has a rule field; this test only reads the rules of goPatterns ([]pattern), teach it this table",
							fset.Position(s.Pos()), s.Name.Name)
					}
				}
			}
		}
	}

	used := map[string]string{} // rule name -> where a Finding carries it
	for _, p := range goPatterns {
		used[p.rule] = "lint.go (goPatterns)"
	}
	field, ok := reflect.TypeFor[Finding]().FieldByName("Rule")
	if !ok {
		t.Fatal("Finding has no Rule field")
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			for _, fl := range findingLits(lit.Type, lit) {
				if len(fl.Elts) == 0 {
					continue // Finding{}: the zero value carries nothing
				}
				where := fset.Position(fl.Pos()).String()
				name, ok := "", false
				switch e := ruleOf(fl, field.Index[0]).(type) {
				case *ast.BasicLit:
					name, ok = stringLit(e)
				case *ast.Ident:
					name, ok = consts[e.Name]
				case *ast.SelectorExpr:
					if e.Sel.Name == "rule" {
						continue // p.rule: an entry of goPatterns, taken above
					}
				}
				if !ok {
					t.Errorf("%s: cannot tell which rule this Finding carries; write it as a string literal or as a constant of the package, or teach this test the new form", where)
					continue
				}
				used[name] = where
			}
			return true
		})
	}

	for name, where := range used {
		if listed[name] == 0 {
			t.Errorf("%s: a Finding carries rule %q, which Rules (rules.go) does not list", where, name)
		}
	}
	for _, r := range Rules {
		if _, ok := used[r.Name]; !ok {
			t.Errorf("Rules lists %q, but no Finding carries it", r.Name)
		}
	}
}

// findingLits returns the Finding literals that lit, a literal of type typ,
// is made of: lit itself, or the elements of a []Finding or map[...]Finding
// literal, which are written without their type. (An element that names its
// type is a literal the walk reaches by itself.)
func findingLits(typ ast.Expr, lit *ast.CompositeLit) []*ast.CompositeLit {
	var elem ast.Expr
	switch typ := typ.(type) {
	case *ast.Ident:
		if typ.Name == "Finding" {
			return []*ast.CompositeLit{lit}
		}
		return nil
	case *ast.ArrayType:
		elem = typ.Elt
	case *ast.MapType:
		elem = typ.Value
	default:
		return nil
	}
	var out []*ast.CompositeLit
	for _, e := range lit.Elts {
		if kv, ok := e.(*ast.KeyValueExpr); ok {
			e = kv.Value
		}
		if inner, ok := e.(*ast.CompositeLit); ok && inner.Type == nil {
			out = append(out, findingLits(elem, inner)...)
		}
	}
	return out
}

// ruleOf returns what a Finding literal has in its Rule field, the field
// number index of the struct: Finding{file, line, rule, message} or
// Finding{Rule: rule, ...}. nil when the literal does not set it.
func ruleOf(lit *ast.CompositeLit, index int) ast.Expr {
	for _, e := range lit.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			if index < len(lit.Elts) {
				return lit.Elts[index]
			}
			return nil
		}
		if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Rule" {
			return kv.Value
		}
	}
	return nil
}

func stringLit(e ast.Expr) (string, bool) {
	b, ok := e.(*ast.BasicLit)
	if !ok || b.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(b.Value)
	return s, err == nil
}

func hasField(st *ast.StructType, name string) bool {
	for _, f := range st.Fields.List {
		for _, n := range f.Names {
			if n.Name == name {
				return true
			}
		}
	}
	return false
}
