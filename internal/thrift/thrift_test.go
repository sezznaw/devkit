package thrift

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// names is every method as service.method(request).
func names(f *File) string {
	var out []string
	for _, m := range f.Methods() {
		out = append(out, m.Service+"."+m.Name+"("+m.Request+")")
	}
	return strings.Join(out, " ")
}

// However the service block is laid out, its methods are read.
func TestServiceLayouts(t *testing.T) {
	const want = "S.Ping(PingReq) S.Get(GetReq)"
	for _, src := range []string{
		"service S {\n    // a\n    Pong Ping(1: PingReq req)\n    // b\n    GetResp Get(1: GetReq req)\n}\n",
		"service S {   // devkit:lint-ignore upload-method —— why { not }\n    Pong Ping(1: PingReq req),;\n    GetResp Get(1: GetReq req);\n}\n",
		"service S\n{\n    Pong Ping(1: PingReq req)\n    GetResp Get(1: GetReq req)\n}\n",
		"service S extends base.Common { // ok\n    Pong Ping(1: PingReq req)\n    GetResp Get(1: GetReq req)\n}\n",
		"service S { Pong Ping(1: PingReq req) GetResp Get(1: GetReq req) }",
		"namespace go service\nservice S {\r\n    Pong Ping(1: PingReq req)\r\n    GetResp Get(\r\n        1: GetReq req, // who\r\n        2: bool full = true,\r\n    ) throws (1: common.Err e) (api.get=\"/x\")\r\n}\r\n",
		"/* service Old {\n    Pong Gone(1: PingReq req)\n} */\nservice S { # note\n    oneway void Ping(1: required PingReq req)\n    map<string, list<i64>> Get(1: optional GetReq req (go.tag = \"x\"))\n}",
	} {
		if got := names(Parse(src)); got != want {
			t.Errorf("got %q in\n%s", got, src)
		}
	}
	// Two services in a file, and one without a method.
	f := Parse("service A {\n}\nservice B {\n    void X()\n}\n")
	if got := names(f); got != "B.X()" || len(f.Services) != 2 || f.Services[1].Line != 3 {
		t.Errorf("%q, services %+v", got, f.Services)
	}
	// Nil receiver is safe.
	var nilFile *File
	if len(nilFile.Methods()) != 0 {
		t.Errorf("nil Methods: %v", nilFile.Methods())
	}
	// What is no Thrift does not hang or crash.
	for _, src := range []string{"", "service", "service S", "service S {", "service S { X", "service S { X(", "struct A { 1:", "struct A { 1: map<string", "\"", "/*", "@@ -1 +1 @@", "service S { ) } (", "}", "const", "typedef", "include", "namespace"} {
		Parse(src)
		ParseFragment(src)
	}
}

func TestMethod(t *testing.T) {
	f := Parse(`service S {
    // 登录。
    // @limit 30/m
    LoginResp Login(1: LoginReq req) (api.post="/v1/auth/login", api.vd = "x")   // devkit:lint-ignore request-id

    // 说明隔了一个空行

    common.Empty Logout(1: common.Empty req)
    map<string,i64> Counts(
        1: CountsReq req   // devkit:lint-ignore no-float-money
    )
}
`)
	ms := f.Methods()
	if len(ms) != 3 {
		t.Fatalf("%+v", ms)
	}
	login, logout, counts := ms[0], ms[1], ms[2]
	if login.Line != 4 || login.Returns != "LoginResp" || !reflect.DeepEqual(login.Routes, []Route{{"post", "/v1/auth/login"}}) || !login.Commented ||
		!reflect.DeepEqual(login.Comment, []string{"// 登录。", "// @limit 30/m"}) || !strings.HasSuffix(login.Source, "lint-ignore request-id") {
		t.Errorf("login: %+v", login)
	}
	if logout.Returns != "common.Empty" || logout.Request != "common.Empty" || len(logout.Comment) != 0 || !logout.Commented {
		t.Errorf("logout: %+v", logout)
	}
	if counts.Returns != "map<string, i64>" || counts.Line != 9 || !strings.Contains(counts.Source, "no-float-money") || counts.Commented {
		t.Errorf("counts: %+v", counts)
	}
}

// A tag counts where kit-common's apidoc reads it: at the start of a comment
// line directly above the method.
func TestTag(t *testing.T) {
	for _, c := range []struct {
		comment, name, arg string
		ok                 bool
	}{
		{"// @public", "public", "", true},
		{"//@public", "public", "", true},
		{"// 注册\n    // @public（自助注册）\n    // 其余说明", "public", "（自助注册）", true},
		{"// @perm member.view   查看", "perm", "member.view   查看", true},
		{"// 返回广告。Body {}；@public。", "public", "", false},
		{"// 不要写 @public", "public", "", false},
		{"// @publicity", "public", "", false},
		{"// @target-uid", "target", "", false},
		{"// @public\n", "public", "", false}, // a blank line ends the block
		{"/* @public */", "public", "", false},
	} {
		m := Parse("service S {\n    " + c.comment + "\n    Resp X(1: Req req)\n}\n").Methods()[0]
		if arg, ok := m.Tag(c.name); arg != c.arg || ok != c.ok {
			t.Errorf("%q @%s: %q %v, want %q %v", c.comment, c.name, arg, ok, c.arg, c.ok)
		}
	}
}

func TestStruct(t *testing.T) {
	f := Parse(`struct Empty {}
struct A { 1: string request_id, 2: optional map<string, list<i64>> ids = {"a": [1]} }
union B
{
    1: required common.Money amount (go.tag = 'json:"amount"');  // 金额
    -2: double rate = 1.5e-3
    list<common.Decimal> odds = []
    binary body
}
exception C { 1: string why }
enum UploadKind // kinds
{ AVATAR = 1, LOGO }
`)
	var got []string
	for _, s := range f.Structs {
		for _, fd := range s.Fields {
			opt := ""
			if fd.Optional {
				opt = "?"
			}
			got = append(got, s.Kind+":"+s.Name+"."+fd.ID+opt+" "+fd.Type+" "+fd.Name)
		}
	}
	want := []string{
		"struct:A.1 string request_id",
		"struct:A.2? map<string, list<i64>> ids",
		"union:B.1 common.Money amount",
		"union:B.-2 double rate",
		"union:B. list<common.Decimal> odds",
		"union:B. binary body",
		"exception:C.1 string why",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if b := f.Structs[2]; b.Line != 3 || b.Fields[0].Line != 5 || !strings.Contains(b.Fields[0].Source, "金额") {
		t.Errorf("lines: %+v", b)
	}
	if !reflect.DeepEqual(f.Enums, []string{"UploadKind"}) || len(f.EnumDecls) != 1 || f.EnumDecls[0].Line != 11 {
		t.Errorf("enums: %v %+v", f.Enums, f.EnumDecls)
	}
}

func TestDirectivesConstsAndTypedefs(t *testing.T) {
	p := filepath.Join(t.TempDir(), "member.thrift")
	src := `/* include "ignored.thrift"
namespace go ignored
*/
include "../common/common.thrift" // devkit:lint-ignore domain-include
namespace * member.all
namespace go member

typedef map<string, i64> CounterMap

// 会员不存在
const i32 MemberNotFound = 2001
const i32 NoComment = 2002;
const list<string> Tags = ["a", "b"]
`
	if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.Includes, []Include{{Path: "../common/common.thrift", Line: 4, Source: `include "../common/common.thrift" // devkit:lint-ignore domain-include`}}) {
		t.Errorf("includes: %+v", f.Includes)
	}
	if !reflect.DeepEqual(f.Namespaces, []Namespace{{Scope: "*", Name: "member.all", Line: 5}, {Scope: "go", Name: "member", Line: 6}}) {
		t.Errorf("namespaces: %+v", f.Namespaces)
	}
	if !reflect.DeepEqual(f.Typedefs, []Typedef{{Type: "map<string, i64>", Name: "CounterMap", Line: 8}}) {
		t.Errorf("typedefs: %+v", f.Typedefs)
	}
	if len(f.Consts) != 3 {
		t.Fatalf("consts: %+v", f.Consts)
	}
	if f.Consts[0].Name != "MemberNotFound" || f.Consts[0].Value != "2001" || !reflect.DeepEqual(f.Consts[0].Comment, []string{"// 会员不存在"}) {
		t.Errorf("const 0: %+v", f.Consts[0])
	}
	if f.Consts[1].Name != "NoComment" || len(f.Consts[1].Comment) != 0 {
		t.Errorf("const 1: %+v", f.Consts[1])
	}
}

func TestParseFragment(t *testing.T) {
	frag := `
    1: string phone (api.vd = "len($) > 0")
    optional string memo (go.tag = 'json:"memo"')
    string plain_field (api.query = "plain")
    AVATAR = 1 (go.tag = "x")

    // 更新头像
    // @public
    common.Empty UpdateAvatar(
        1: UpdateAvatarReq req,
    ) (
        api.post = "/v1/member/updateAvatar"
    )

    list<common.Money> ListBalances(1: ListReq req)
`
	// Parse rejects orphan methods outside service {}; ParseFragment reads them
	// while ignoring struct fields and enum items from diff hunks.
	if ms := Parse(frag).Methods(); len(ms) != 0 {
		t.Errorf("Parse must not read methods outside service {}: %+v", ms)
	}
	f := ParseFragment(frag)
	ms := f.Methods()
	if len(ms) != 2 {
		t.Fatalf("fragment methods: %+v", ms)
	}
	if ms[0].Name != "UpdateAvatar" || ms[0].Returns != "common.Empty" || ms[0].Request != "UpdateAvatarReq" ||
		!reflect.DeepEqual(ms[0].Routes, []Route{{"post", "/v1/member/updateAvatar"}}) {
		t.Errorf("UpdateAvatar: %+v", ms[0])
	}
	if _, ok := ms[0].Tag("public"); !ok {
		t.Errorf("UpdateAvatar @public missing: %+v", ms[0].Comment)
	}
	if ms[1].Name != "ListBalances" || ms[1].Returns != "list<common.Money>" {
		t.Errorf("ListBalances: %+v", ms[1])
	}
}
