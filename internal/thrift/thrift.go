// Package thrift reads what devkit wants to know of a Thrift file: its
// namespaces, includes, constants, structs with their fields and services with
// their methods, each with the lines it stands on. The lint rules about the IDL
// and devkit report share it.
//
// It reads tokens, not lines. Every rule used to match lines with a pattern of
// its own, and for such a pattern a file laid out in another way is not wrong,
// it is empty: a comment behind `service X {` made three of the four readers
// see a service without a method, and their rules passed.
package thrift

import (
	"os"
	"regexp"
	"strings"
)

// File is a Thrift file.
type File struct {
	Lines      []string // the text
	Namespaces []Namespace
	Includes   []Include
	Consts     []Const
	Typedefs   []Typedef
	Structs    []Struct
	Services   []Service
	Enums      []string
	EnumDecls  []Enum

	comment map[int]bool // the lines that hold a comment and nothing else
}

// Namespace is a `namespace <scope> <name>` directive.
type Namespace struct {
	Scope string
	Name  string
	Line  int
}

// Include is an `include "<path>"` directive.
type Include struct {
	Path   string
	Line   int
	Source string
}

// Const is a `const <type> <name> = <value>` declaration.
type Const struct {
	Type    string
	Name    string
	Value   string
	Line    int
	Source  string
	Comment []string
}

// Typedef is a `typedef <type> <name>` declaration.
type Typedef struct {
	Type string
	Name string
	Line int
}

// Enum is an `enum <name> { ... }` declaration.
type Enum struct {
	Name string
	Line int
}

// Struct is a struct, a union or an exception.
type Struct struct {
	Kind   string // "struct", "union", "exception"
	Name   string
	Line   int // of the keyword, 1-based like every line here
	Fields []Field
}

// Field is a field of a struct.
type Field struct {
	ID       string
	Optional bool
	Type     string // "i64", "common.Money", "map<string, i64>"
	Name     string
	Line     int
	Source   string // the text it stands on, comments included
}

// Service is a service block.
type Service struct {
	Name    string
	Line    int
	Source  string // from the keyword to the opening brace, comments included
	Methods []Method
}

// Method is a method of a service.
type Method struct {
	Service string
	Name    string
	Returns string
	Request string // the type of the first argument, "" when it takes none
	Routes  []Route
	Line    int
	Source  string // the text it stands on, comments included
	// Comment is the block of comment lines directly above it, as written; a
	// blank line ends the block.
	Comment []string
	// Commented says whether a comment stands above it at all, blank lines
	// between them or not.
	Commented bool
}

// Route is a route annotation of a gateway method: api.post="/v1/auth/login"
// is {"post", "/v1/auth/login"}.
type Route struct{ Verb, Path string }

// Read parses the file at path.
func Read(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(string(data)), nil
}

// Parse reads a Thrift file. It does not judge it, the generators do that:
// what it does not understand it skips.
func Parse(src string) *File {
	return parse(src, false)
}

// ParseFragment reads a snippet of Thrift such as the added or removed lines of
// a unified diff, where methods of a service block may appear without the
// enclosing `service X {` header.
func ParseFragment(src string) *File {
	return parse(src, true)
}

func parse(src string, fragment bool) *File {
	f := &File{Lines: strings.Split(src, "\n")}
	p := parser{file: f}
	p.toks, f.comment = scan(src)
	var orphans []Method
	for !p.end() {
		at := p.at
		switch t := p.peek(); {
		case t.quoted:
			p.at++
		case t.text == "struct", t.text == "union", t.text == "exception":
			p.at++
			p.structure(t)
		case t.text == "service":
			p.at++
			p.service(t)
		case t.text == "enum", t.text == "senum":
			p.at++
			name := p.next()
			if name.text != "" {
				f.Enums = append(f.Enums, name.text)
				f.EnumDecls = append(f.EnumDecls, Enum{Name: name.text, Line: t.line})
			}
			p.skipTo("{")
			p.group()
		case t.text == "namespace":
			p.at++
			scope := p.next()
			name := p.next()
			if scope.text != "" && name.text != "" {
				f.Namespaces = append(f.Namespaces, Namespace{Scope: scope.text, Name: name.text, Line: t.line})
			}
		case t.text == "include":
			p.at++
			inc := p.next()
			if inc.quoted {
				f.Includes = append(f.Includes, Include{Path: inc.text, Line: t.line, Source: f.text(t.line, inc.line)})
			}
		case t.text == "cpp_include":
			p.at += 2
		case t.text == "const":
			p.at++
			p.constant(t)
		case t.text == "typedef":
			p.at++
			p.typedef(t)
		default:
			if fragment {
				if m, ok := p.fragmentMethod(); ok {
					orphans = append(orphans, m)
					continue
				}
			}
			if p.at == at {
				p.at++
			}
		}
	}
	if len(orphans) > 0 {
		f.Services = append(f.Services, Service{Methods: orphans})
	}
	return f
}

// Methods returns the methods of every service in the file, none for nil.
func (f *File) Methods() []Method {
	if f == nil {
		return nil
	}
	var out []Method
	for _, s := range f.Services {
		out = append(out, s.Methods...)
	}
	return out
}

// Tag looks for the directive @name of a method: a comment line directly above
// it that starts with the tag. arg is what follows the tag on the line. A
// sentence that mentions the tag is not a directive, and neither is one that a
// blank line separates from the method: kit-common's cmd/apidoc, which writes
// the tags into the gateway's OpenAPI document, reads them the same way.
func (m Method) Tag(name string) (arg string, ok bool) {
	for _, line := range m.Comment {
		text, isLine := strings.CutPrefix(line, "//")
		if !isLine {
			continue
		}
		rest, found := strings.CutPrefix(strings.TrimSpace(text), "@"+name)
		if found && !partOfName(rest) {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

// partOfName says whether rest continues the word before it: @public is not in
// @publicity.
func partOfName(rest string) bool {
	return rest != "" && (rest[0] == '-' || rest[0] == '_' || isLetter(rest[0]) && rest[0] < 0x80 || isDigit(rest[0]))
}

// ---- the parser ----

type parser struct {
	file *File
	toks []token
	at   int
}

func (p *parser) end() bool { return p.at >= len(p.toks) }

func (p *parser) peek() token {
	if p.end() {
		return token{}
	}
	return p.toks[p.at]
}

func (p *parser) next() token {
	t := p.peek()
	p.at++
	return t
}

// is says whether the next token is this mark or word.
func (p *parser) is(text string) bool { return p.peek().is(text) }

// skipTo moves to the next one of these marks.
func (p *parser) skipTo(marks ...string) {
	for ; !p.end(); p.at++ {
		for _, m := range marks {
			if p.is(m) {
				return
			}
		}
	}
}

// group returns what is between the bracket p is at and the one that closes
// it, and moves behind that.
func (p *parser) group() []token {
	from, depth := p.at+1, 0
	for !p.end() {
		switch t := p.next(); {
		case t.quoted:
		case strings.Contains("([{", t.text):
			depth++
		case strings.Contains(")]}", t.text):
			if depth--; depth == 0 {
				return p.toks[from : p.at-1]
			}
		}
	}
	return p.toks[min(from, len(p.toks)):]
}

func (p *parser) readType() string {
	if p.end() {
		return ""
	}
	typ := p.at
	p.at++
	if p.is("<") {
		for depth := 0; !p.end(); {
			if t := p.next(); t.is("<") {
				depth++
			} else if t.is(">") {
				if depth--; depth == 0 {
					break
				}
			}
		}
	}
	return join(p.toks[typ:min(p.at, len(p.toks))])
}

func (p *parser) constant(keyword token) {
	typ := p.readType()
	name := p.next()
	val := ""
	if p.is("=") {
		p.at++
		if p.is("[") || p.is("{") {
			val = join(p.group())
		} else if !p.end() {
			val = p.next().text
		}
	}
	if p.is(",") || p.is(";") {
		p.at++
	}
	if typ != "" && name.text != "" {
		end := keyword.line
		if p.at > 0 && p.at-1 < len(p.toks) {
			end = p.toks[p.at-1].line
		}
		p.file.Consts = append(p.file.Consts, Const{
			Type:    typ,
			Name:    name.text,
			Value:   val,
			Line:    keyword.line,
			Source:  p.file.text(keyword.line, end),
			Comment: p.file.commentAbove(keyword.line),
		})
	}
}

func (p *parser) typedef(keyword token) {
	typ := p.readType()
	if p.is("(") {
		p.group()
	}
	name := p.next()
	if p.is("(") {
		p.group()
	}
	if p.is(",") || p.is(";") {
		p.at++
	}
	if typ != "" && name.text != "" {
		p.file.Typedefs = append(p.file.Typedefs, Typedef{Type: typ, Name: name.text, Line: keyword.line})
	}
}

func (p *parser) structure(keyword token) {
	name := p.next()
	p.skipTo("{")
	p.file.Structs = append(p.file.Structs, Struct{Kind: keyword.text, Name: name.text, Line: keyword.line, Fields: p.file.fields(p.group())})
}

func (p *parser) service(keyword token) {
	name := p.next()
	p.skipTo("{") // past `extends other.Service`
	s := Service{Name: name.text, Line: keyword.line, Source: p.file.text(keyword.line, p.peek().line)}
	body := parser{file: p.file, toks: p.group()}
	for !body.end() {
		if m, ok := body.method(); ok {
			m.Service = s.Name
			s.Methods = append(s.Methods, m)
		}
	}
	p.file.Services = append(p.file.Services, s)
}

var thriftKeywords = map[string]bool{
	"struct": true, "union": true, "exception": true, "service": true,
	"enum": true, "senum": true, "const": true, "typedef": true,
	"include": true, "cpp_include": true, "namespace": true,
	"throws": true, "extends": true, "required": true, "optional": true,
	"oneway": true, "async": true,
}

// fragmentMethod parses a top-level method inside a diff fragment when the
// tokens up to `(` form `[oneway|async] <Type> <MethodName>(<params>)` rather
// than a struct field (`1: string x (api.vd = "...")`) or enum value.
func (p *parser) fragmentMethod() (Method, bool) {
	saved := p.at
	for p.is(",") || p.is(";") {
		p.at++
	}
	from := p.at
	for i := from; i < len(p.toks); i++ {
		t := p.toks[i]
		if t.is("(") {
			head := p.toks[from:i]
			if len(head) > 0 && (head[0].is("oneway") || head[0].is("async")) {
				head = head[1:]
			}
			if !validMethodHead(head) {
				p.at = saved + 1
				return Method{}, false
			}
			// Check the parenthesised group is parameters, not a field annotation (k = "v").
			probe := parser{file: p.file, toks: p.toks, at: i}
			inner := probe.group()
			if len(inner) >= 2 && inner[1].is("=") {
				p.at = saved + 1
				return Method{}, false
			}
			m, ok := p.method()
			if !ok {
				p.at = max(p.at, saved+1)
			}
			return m, ok
		}
		if t.quoted || t.is("{") || t.is("}") || t.is(":") || t.is("=") || t.is(";") {
			p.at = saved + 1
			return Method{}, false
		}
	}
	p.at = saved + 1
	return Method{}, false
}

func validMethodHead(head []token) bool {
	if len(head) < 2 {
		return false
	}
	name := head[len(head)-1]
	if name.quoted || thriftKeywords[name.text] || !isPlainIdent(name.text) {
		return false
	}
	depth := 0
	for _, t := range head[:len(head)-1] {
		if t.quoted {
			return false
		}
		switch t.text {
		case "<":
			depth++
		case ">":
			depth--
			if depth < 0 {
				return false
			}
		case ",":
			if depth == 0 {
				return false
			}
		default:
			if thriftKeywords[t.text] || !isTypeIdent(t.text) {
				return false
			}
		}
	}
	return depth == 0
}

func isPlainIdent(s string) bool {
	if s == "" || !isLetter(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isLetter(s[i]) && !isDigit(s[i]) {
			return false
		}
	}
	return true
}

func isTypeIdent(s string) bool {
	if s == "" || !isLetter(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isLetter(s[i]) && !isDigit(s[i]) && s[i] != '.' {
			return false
		}
	}
	return true
}

// method reads [oneway] type Name(arguments) [throws (...)] [(annotations)].
func (p *parser) method() (Method, bool) {
	for p.is(",") || p.is(";") {
		p.at++
	}
	if p.end() {
		return Method{}, false
	}
	from := p.at
	p.skipTo("(")
	head := p.toks[from:p.at]
	if len(head) > 0 && (head[0].is("oneway") || head[0].is("async")) {
		head = head[1:]
	}
	if p.end() || len(head) < 2 {
		p.group()
		return Method{}, false
	}
	m := Method{Name: head[len(head)-1].text, Returns: join(head[:len(head)-1]), Line: p.toks[from].line}
	if args := p.file.fields(p.group()); len(args) > 0 {
		m.Request = args[0].Type
	}
	if p.is("throws") {
		p.at++
		p.group()
	}
	if p.is("(") {
		m.Routes = routes(p.group())
	}
	if p.is(",") || p.is(";") {
		p.at++
	}
	m.Source = p.file.text(m.Line, p.toks[p.at-1].line)
	m.Comment = p.file.commentAbove(m.Line)
	above := m.Line - 1
	for above > 0 && strings.TrimSpace(p.file.Lines[above-1]) == "" {
		above--
	}
	m.Commented = p.file.comment[above]
	return m, true
}

// fields reads the fields of a struct or the arguments of a method:
// [id:] [required|optional] type name [= value] [(annotations)], with a comma,
// a semicolon or nothing between them.
func (f *File) fields(toks []token) []Field {
	p := parser{file: f, toks: toks}
	var out []Field
	for !p.end() {
		for p.is(",") || p.is(";") {
			p.at++
		}
		if p.end() {
			break
		}
		from := p.at
		var fd Field
		if p.at+1 < len(p.toks) && p.toks[p.at+1].is(":") {
			fd.ID = p.next().text
			p.at++
		}
		if p.is("required") || p.is("optional") {
			fd.Optional = p.next().text == "optional"
		}
		fd.Type = p.readType()
		if p.is("(") { // annotations of the type
			p.group()
		}
		if p.is("&") {
			p.at++
		}
		name := p.next()
		if p.is("=") {
			p.at++
			if p.is("[") || p.is("{") {
				p.group()
			} else {
				p.at++
			}
		}
		if p.is("(") {
			p.group()
		}
		if p.is(",") || p.is(";") {
			p.at++
		}
		p.at = min(p.at, len(p.toks))
		if name.text != "" {
			fd.Name, fd.Line = name.text, p.toks[from].line
			fd.Source = f.text(fd.Line, p.toks[p.at-1].line)
			out = append(out, fd)
		}
	}
	return out
}

var routeKey = regexp.MustCompile(`^api\.(get|post|put|delete|patch|options|head|any)$`)

// routes picks the routes out of a method's annotations.
func routes(toks []token) []Route {
	var out []Route
	for i := 0; i+2 < len(toks); i++ {
		if m := routeKey.FindStringSubmatch(toks[i].text); m != nil && !toks[i].quoted && toks[i+1].is("=") && toks[i+2].quoted {
			out = append(out, Route{Verb: m[1], Path: toks[i+2].text})
		}
	}
	return out
}

// text is the source from one line to another.
func (f *File) text(from, to int) string {
	return strings.Join(f.Lines[from-1:min(max(from, to), len(f.Lines))], "\n")
}

// commentAbove is the block of comment lines that ends right above line.
func (f *File) commentAbove(line int) []string {
	from := line - 1
	for f.comment[from] {
		from--
	}
	var out []string
	for _, l := range f.Lines[from : line-1] {
		out = append(out, strings.TrimSpace(l))
	}
	return out
}

// ---- the scanner ----

// token is a word (service, common.Money, 12), a mark ({, <, =) or the content
// of a quoted string.
type token struct {
	text   string
	quoted bool
	line   int
}

func (t token) is(text string) bool { return !t.quoted && t.text == text }

// join writes the tokens of a type the way everybody writes one.
func join(toks []token) string {
	var b strings.Builder
	for _, t := range toks {
		b.WriteString(t.text)
		if t.is(",") {
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// scan splits src into tokens. comments are the lines on which a comment
// stands alone.
func scan(src string) (toks []token, comments map[int]bool) {
	comments = map[int]bool{}
	line := 1
	for i := 0; i < len(src); {
		from := i
		switch c := src[i]; {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '#' || strings.HasPrefix(src[i:], "//"):
			i = until(src, i, "\n")
			comments[line] = true
		case strings.HasPrefix(src[i:], "/*"):
			i = min(until(src, i+2, "*/")+2, len(src))
			for end := line + strings.Count(src[from:i], "\n"); ; line++ {
				comments[line] = true
				if line == end {
					break
				}
			}
		case c == '"' || c == '\'':
			for i++; i < len(src) && src[i] != c; i++ {
				if src[i] == '\\' {
					i++
				}
			}
			i = min(i, len(src))
			toks = append(toks, token{text: src[from+1 : i], quoted: true, line: line})
			line += strings.Count(src[from:i], "\n")
			i = min(i+1, len(src))
		case isLetter(c) || isDigit(c) || (c == '-' || c == '+') && i+1 < len(src) && isDigit(src[i+1]):
			for i++; i < len(src) && (isLetter(src[i]) || isDigit(src[i]) || src[i] == '.' || exponent(src[from:i], src[i])); i++ {
			}
			toks = append(toks, token{text: src[from:i], line: line})
		default:
			i++
			toks = append(toks, token{text: src[from:i], line: line})
		}
	}
	for _, t := range toks {
		delete(comments, t.line)
	}
	return toks, comments
}

// until is the position of the next mark in src from i on, the end of src when
// there is none.
func until(src string, i int, mark string) int {
	if n := strings.Index(src[min(i, len(src)):], mark); n >= 0 {
		return i + n
	}
	return len(src)
}

func isLetter(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// exponent says whether c is the sign in 1e-9; number is what stands before it.
func exponent(number string, c byte) bool {
	return (c == '-' || c == '+') && isDigit(number[0]) && strings.ContainsAny(number[len(number)-1:], "eE")
}
