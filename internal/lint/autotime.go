package lint

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
)

// autoTimeRule: a column GORM fills with the time has no number as its
// default. GORM writes the default into a zero field first and only then asks
// whether it is an automatic time, so `default:0` wins and every row is
// created at 0, that is in 1970 (GORM v1.31.2 callbacks/create.go). The tag is
// not even needed: a field called CreatedAt or UpdatedAt is automatic by its
// name.
//
// auto-time-default：由 GORM 自动填时间的列不能带数字默认值。GORM 先把默认值填进零值字段，再看它是不是自动
// 时间，所以写了 `default:0` 就永远是 0。不写标签也会中：字段叫 CreatedAt / UpdatedAt 就按名字算自动时间。
const autoTimeRule = "auto-time-default"

// checkAutoTimeDefault looks at the service's own structs and at those of the
// project's lib/. A lib struct is reported to the service that owns its table
// (lint.model_owners), or to every service when the project has no such list.
func checkAutoTimeDefault(root, libDir, service string, goFiles []string, owners map[string][]string) []Finding {
	var out []Finding
	for _, rel := range goFiles {
		out = append(out, autoTimeFindings(filepath.Join(root, rel), filepath.ToSlash(rel), nil)...)
	}
	if libDir == "" {
		return out
	}
	var mine map[string]bool
	if len(owners) > 0 {
		mine = setOf(owners[service])
	}
	_ = filepath.WalkDir(libDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // no lib/: nothing to read
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(libDir, p)
		out = append(out, autoTimeFindings(p, "lib/"+filepath.ToSlash(rel), mine)...)
		return nil
	})
	return out
}

// autoTimeFindings reads one file. only limits it to these structs; nil means
// all of them.
func autoTimeFindings(path, rel string, only map[string]bool) []Finding {
	src, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(src), "default:") {
		return nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil // the compiler's finding
	}
	lines := strings.Split(string(src), "\n")
	var out []Finding
	ast.Inspect(f, func(n ast.Node) bool {
		ts, ok := n.(*ast.TypeSpec)
		if !ok {
			return true
		}
		st, ok := ts.Type.(*ast.StructType)
		if !ok || (only != nil && !only[ts.Name.Name]) {
			return true
		}
		for _, field := range st.Fields.List {
			if field.Tag == nil {
				continue
			}
			raw, err := strconv.Unquote(field.Tag.Value)
			if err != nil {
				continue
			}
			set := gormSettings(reflect.StructTag(raw).Get("gorm"))
			if _, err := strconv.ParseInt(set["DEFAULT"], 0, 64); err != nil {
				continue // none, or a function MySQL runs
			}
			line := fset.Position(field.Tag.Pos()).Line
			for _, name := range field.Names {
				off := autoTimeOff(name.Name, field.Type, set)
				if off == "" || ignored(lines[line-1], autoTimeRule) {
					continue
				}
				out = append(out, Finding{rel, line, autoTimeRule, fmt.Sprintf(
					"%s.%s is filled with the time by GORM and has default:%s: GORM takes the default first, so a row created without a value gets %s instead of the time. Remove `default:%s` from the tag; if the code always sets the time itself, say so with `%s:false`",
					ts.Name.Name, name.Name, set["DEFAULT"], set["DEFAULT"], set["DEFAULT"], off)})
			}
		}
		return true
	})
	return out
}

// autoTimeOff returns the setting that makes GORM fill the field with the
// time ("autoCreateTime" or "autoUpdateTime"), or "" when GORM does not. The
// rules are GORM's (schema/field.go): the tag, unless it says false, and
// without the tag the names CreatedAt and UpdatedAt on an integer.
func autoTimeOff(name string, typ ast.Expr, set map[string]string) string {
	id, _ := typ.(*ast.Ident)
	integer := id != nil && (strings.HasPrefix(id.Name, "int") || strings.HasPrefix(id.Name, "uint"))
	for _, a := range []struct{ key, setting, byName string }{
		{"AUTOCREATETIME", "autoCreateTime", "CreatedAt"},
		{"AUTOUPDATETIME", "autoUpdateTime", "UpdatedAt"},
	} {
		v, tagged := set[a.key]
		if (tagged && !strings.EqualFold(v, "false")) || (!tagged && name == a.byName && integer) {
			return a.setting
		}
	}
	return ""
}

// gormSettings splits a gorm tag the way GORM does: "key:value" pairs between
// semicolons, the key upper-cased; a key alone has itself as its value.
func gormSettings(tag string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(tag, ";") {
		k, v, ok := strings.Cut(part, ":")
		k = strings.ToUpper(strings.TrimSpace(k))
		if !ok {
			v = k
		}
		if k != "" {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out
}
