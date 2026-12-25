package report

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/devkit-infra/devkit/internal/thrift"
)

// IDLChanges is what changed in the Thrift files of the IDL repository,
// read from the diff so the report names interfaces, not line numbers.
type IDLChanges struct {
	Methods []IDLMethod `json:"methods"`
	Structs []IDLItem   `json:"structs"`
	Codes   []IDLCode   `json:"codes"`
	Removed []IDLItem   `json:"removed"`
	// Flags are added annotation lines that a person must have agreed to
	// (@public, @perm, @limit, @audit) with the file they appear in.
	Flags []IDLItem `json:"flags"`
}

// IDLMethod is one added service method.
type IDLMethod struct {
	File    string `json:"file"`
	Service string `json:"service,omitempty"`
	Name    string `json:"name"`
	Route   string `json:"route,omitempty"`
}

// IDLItem is a named thing in a file (struct, removed line, annotation).
type IDLItem struct {
	File string `json:"file"`
	Kind string `json:"kind,omitempty"`
	Name string `json:"name"`
}

// IDLCode is one added error code with the comment line above it, which
// is the message the frontend shows.
type IDLCode struct {
	File    string `json:"file"`
	Name    string `json:"name"`
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

var (
	reDiffFile = regexp.MustCompile(`^\+\+\+ (?:b/)?(.+)$`)
	reFlag     = regexp.MustCompile(`(@public\b|@perm\s+[\w.]+|@limit\s+\S+|@audit\b)`)
)

// parseThriftDiff reads a unified diff (git diff -U0) of thrift files using
// internal/thrift so multiline signatures and trailing service comments are
// parsed accurately. serviceOf resolves which service a method belongs to by
// reading the current file; it may be nil.
func parseThriftDiff(diff string, serviceOf func(file, method string) string) *IDLChanges {
	ch, _ := parseThriftDiffCount(diff, serviceOf)
	return ch
}

func parseThriftDiffCount(diff string, serviceOf func(file, method string) string) (*IDLChanges, int) {
	ch := &IDLChanges{
		Methods: []IDLMethod{},
		Structs: []IDLItem{},
		Codes:   []IDLCode{},
		Removed: []IDLItem{},
		Flags:   []IDLItem{},
	}
	type fileDiff struct {
		file        string
		plus, minus strings.Builder
	}
	var files []*fileDiff
	var cur *fileDiff
	for _, line := range strings.Split(diff, "\n") {
		if m := reDiffFile.FindStringSubmatch(line); m != nil {
			path := strings.TrimSpace(m[1])
			if path == "/dev/null" {
				cur = nil
				continue
			}
			cur = &fileDiff{file: path}
			files = append(files, cur)
			continue
		}
		if strings.HasPrefix(line, "---") || strings.HasPrefix(line, "diff ") || strings.HasPrefix(line, "index ") {
			continue
		}
		if cur == nil || !strings.HasSuffix(cur.file, ".thrift") {
			continue
		}
		if strings.HasPrefix(line, "@@") {
			cur.plus.WriteByte('\n')
			cur.minus.WriteByte('\n')
			continue
		}
		switch {
		case strings.HasPrefix(line, "+"):
			cur.plus.WriteString(line[1:])
			cur.plus.WriteByte('\n')
			cur.minus.WriteByte('\n')
		case strings.HasPrefix(line, "-"):
			cur.minus.WriteString(line[1:])
			cur.minus.WriteByte('\n')
			cur.plus.WriteByte('\n')
		default:
			cur.plus.WriteByte('\n')
			cur.minus.WriteByte('\n')
		}
	}

	for _, fd := range files {
		plusSrc := fd.plus.String()
		added := thrift.ParseFragment(plusSrc)
		removed := thrift.ParseFragment(fd.minus.String())

		pingCommentLines := map[int]bool{}
		for _, m := range added.Methods() {
			meth := IDLMethod{File: fd.file, Service: m.Service, Name: m.Name}
			if len(m.Routes) > 0 {
				meth.Route = m.Routes[0].Path
			}
			if meth.Service == "" && serviceOf != nil {
				meth.Service = serviceOf(fd.file, m.Name)
			} else if serviceOf != nil && m.Service == "" {
				meth.Service = serviceOf(fd.file, m.Name)
			} else if m.Service != "" && serviceOf != nil {
				// Prefer the serviceOf callback if provided when the diff had no service header.
			}
			if m.Service == "" && serviceOf != nil {
				meth.Service = serviceOf(fd.file, m.Name)
			}
			ch.Methods = append(ch.Methods, meth)
			if m.Name == "Ping" {
				for ln := m.Line - len(m.Comment); ln < m.Line; ln++ {
					pingCommentLines[ln] = true
				}
			}
		}
		for _, s := range added.Structs {
			ch.Structs = append(ch.Structs, IDLItem{File: fd.file, Kind: s.Kind, Name: s.Name})
		}
		for _, e := range added.EnumDecls {
			ch.Structs = append(ch.Structs, IDLItem{File: fd.file, Kind: "enum", Name: e.Name})
		}
		for _, td := range added.Typedefs {
			ch.Structs = append(ch.Structs, IDLItem{File: fd.file, Kind: "typedef", Name: td.Name})
		}
		for _, c := range added.Consts {
			if c.Type != "i32" {
				continue
			}
			code, err := strconv.Atoi(c.Value)
			if err != nil {
				continue
			}
			msg := ""
			if len(c.Comment) > 0 {
				msg = cleanCommentText(c.Comment[len(c.Comment)-1])
			}
			ch.Codes = append(ch.Codes, IDLCode{File: fd.file, Name: c.Name, Code: code, Message: msg})
		}

		// Added @public / @perm / @limit / @audit comment directives (excluding Ping's template @public).
		for i, line := range added.Lines {
			ln := i + 1
			if pingCommentLines[ln] {
				continue
			}
			t := strings.TrimSpace(line)
			if !strings.HasPrefix(t, "//") && !strings.HasPrefix(t, "#") {
				continue
			}
			if f := reFlag.FindStringSubmatch(t); f != nil {
				// Avoid matching prose like "// 不要写 @public" by requiring directive position or @flag.
				body := strings.TrimSpace(strings.TrimLeft(t, "/#"))
				if strings.HasPrefix(body, f[1]) {
					ch.Flags = append(ch.Flags, IDLItem{File: fd.file, Kind: "annotation", Name: strings.TrimSpace(f[1])})
				}
			}
		}

		for _, m := range removed.Methods() {
			ch.Removed = append(ch.Removed, IDLItem{File: fd.file, Kind: "method", Name: m.Name})
		}
		for _, s := range removed.Structs {
			ch.Removed = append(ch.Removed, IDLItem{File: fd.file, Kind: s.Kind, Name: s.Name})
		}
		for _, e := range removed.EnumDecls {
			ch.Removed = append(ch.Removed, IDLItem{File: fd.file, Kind: "enum", Name: e.Name})
		}
		for _, td := range removed.Typedefs {
			ch.Removed = append(ch.Removed, IDLItem{File: fd.file, Kind: "typedef", Name: td.Name})
		}
		for _, c := range removed.Consts {
			if c.Type == "i32" {
				ch.Removed = append(ch.Removed, IDLItem{File: fd.file, Kind: "const", Name: c.Name})
			}
		}
	}

	// Something removed here and added somewhere (edited signature, or moved
	// to another file in a split) is a change, not a removal.
	addedSet := map[string]bool{}
	for _, m := range ch.Methods {
		addedSet["method/"+m.Name] = true
	}
	for _, s := range ch.Structs {
		addedSet[s.Kind+"/"+s.Name] = true
	}
	for _, c := range ch.Codes {
		addedSet["const/"+c.Name] = true
	}
	keptRemoved := []IDLItem{}
	for _, r := range ch.Removed {
		if !addedSet[r.Kind+"/"+r.Name] {
			keptRemoved = append(keptRemoved, r)
		}
	}
	ch.Removed = keptRemoved

	// The same annotation in one file once.
	seen := map[string]bool{}
	keptFlags := []IDLItem{}
	for _, f := range ch.Flags {
		k := f.File + "/" + f.Name
		if !seen[k] {
			seen[k] = true
			keptFlags = append(keptFlags, f)
		}
	}
	ch.Flags = keptFlags
	return ch, len(files)
}

func cleanCommentText(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, "/#")
	return strings.TrimSpace(s)
}

// serviceOfMethod finds the `service X {` that encloses the first
// definition of method in the thrift file at path.
func serviceOfMethod(path, method string) string {
	f, err := thrift.Read(path)
	if err != nil {
		return ""
	}
	for _, m := range f.Methods() {
		if m.Name == method {
			return m.Service
		}
	}
	return ""
}

// Empty says whether nothing changed in the IDL.
func (c *IDLChanges) Empty() bool {
	return c == nil || len(c.Methods)+len(c.Structs)+len(c.Codes)+len(c.Removed)+len(c.Flags) == 0
}
