package lint

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/devkit-infra/devkit/internal/thrift"
)

// thrift.Parse 要认出返回类型带包名或是容器的方法：以前 `common.Empty X(...)`、`list<Item> X(...)` 整行被跳过，
// 这些方法的注释、标题、@limit、request_id 检查都没跑。
func TestThriftMethodSignatures(t *testing.T) {
	cases := []struct {
		line, ret, name, req, route string
	}{
		{`    PingResp Ping(1: PingReq req)`, "PingResp", "Ping", "PingReq", ""},
		{`    common.Empty Logout(1: LogoutReq req) (api.post="/v1/auth/logout")`, "common.Empty", "Logout", "LogoutReq", "/v1/auth/logout"},
		{`    list<Item> ListItems(1: ListItemsReq req)`, "list<Item>", "ListItems", "ListItemsReq", ""},
		{`    map<string, i64> Counts(1: common.PageReq req)   // devkit:lint-ignore request-id`, "map<string, i64>", "Counts", "common.PageReq", ""},
	}
	for _, c := range cases {
		ms := thrift.Parse("service S {\n" + c.line + "\n}\n").Methods()
		if len(ms) != 1 {
			t.Fatalf("no match: %s -> %+v", c.line, ms)
		}
		m := ms[0]
		route := ""
		if len(m.Routes) > 0 {
			route = m.Routes[0].Path
		}
		if m.Returns != c.ret || m.Name != c.name || m.Request != c.req || route != c.route {
			t.Errorf("%s: got ret=%q name=%q req=%q route=%q", c.line, m.Returns, m.Name, m.Request, route)
		}
	}
}

// 返回 common.Empty 的写方法以前漏查 request_id，现在要报。
func TestCheckIDLSeesEmptyReturns(t *testing.T) {
	dir := t.TempDir()
	p := dir + "/auth.thrift"
	uidWrite(t, p, `namespace go auth
struct LogoutReq { 1: string token }
service AuthService {
    // 退出登录
    common.Empty Logout(1: LogoutReq req) (api.post="/v1/auth/logout")
}
`)
	_, moneyName := moneyPattern(nil)
	tf, err := readIDLFile(p, "")
	if err != nil {
		t.Fatal(err)
	}
	fs := checkIDL(tf, true, moneyName)
	found := false
	for _, f := range fs {
		if f.Rule == "request-id" && f.Line == 5 {
			found = true
		}
	}
	if !found {
		t.Fatalf("Logout returning common.Empty without request_id must be reported: %+v", fs)
	}
}

// Write verbs paired with read-like nouns (SetStatus, UpdateSiteConfig,
// SendVerifyCode, CheckIn, ...) are writes and must carry request_id.
func TestRequestIDWriteVerbsWithReadNouns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	p := filepath.Join(dir, "ser-x.thrift")
	uidWrite(t, p, `namespace go x
struct Req { 1: i64 id }
struct Resp {}
service S {
    // 改状态
    Resp SetStatus(1: Req req)
    // 批量改状态
    Resp BatchSetStatus(1: Req req)
    // 改站点配置
    Resp UpdateSiteConfig(1: Req req)
    // 发验证码
    Resp SendVerifyCode(1: Req req)
    // 重置
    Resp ResetVerify(1: Req req)
    // 取消导出
    Resp CancelExport(1: Req req)
    // 删历史
    Resp DeleteHistory(1: Req req)
    // 吊销令牌
    Resp RevokeToken(1: Req req)
    // 签到
    Resp CheckIn(1: Req req)
    // 建版本
    Resp CreateAppVersion(1: Req req)
    // 对照：改名
    Resp Rename(1: Req req)
    // 对照：真正的读方法不报
    Resp GetUploadURL(1: Req req)
    Resp ListRefunds(1: Req req)
    Resp EgressCheck(1: Req req)
}
`)
	_, mn := moneyPattern(nil)
	tf, err := readIDLFile(p, "")
	if err != nil {
		t.Fatal(err)
	}
	fs := checkIDL(tf, false, mn)
	var reported []string
	for _, f := range fs {
		if f.Rule == "request-id" {
			reported = append(reported, strings.Fields(f.Message)[2])
		}
	}
	if len(reported) != 11 {
		t.Fatalf("want 11 write methods reported, got %d: %v\n%+v", len(reported), reported, fs)
	}
}

// A trailing comment on `service S {` (such as `// devkit:lint-ignore upload-method`)
// must not blind callers-coverage, anonymous-coverage, rpc-uid-from-ctx or verify-perms.
func TestServiceLineTrailingComment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, serviceLine := range []string{"service S {", "service S { // devkit:lint-ignore upload-method"} {
		root := t.TempDir()
		idlDir := filepath.Join(root, "idl")
		idl := filepath.Join(idlDir, "svc", "svc.thrift")
		uidWrite(t, idl, "namespace go svc\nstruct Req { 1: string request_id }\nstruct Resp {}\n"+serviceLine+"\n    // 新方法\n    // @anonymous\n    Resp NewMethod(1: Req req)\n}\n")
		uidWrite(t, filepath.Join(root, "conf", "dev.yaml"), "callers:\n  default: deny\n  rules:\n    - methods: [Ping]\n      allow: [svc]\n")
		uidWrite(t, filepath.Join(root, ".devkit", "manifest.json"), `{"schema":1,"components":{"kitex-service":{"version":"1.0.0","vars":{"Service":"svc"}}}}`)
		fs, err := Run(Options{Root: root, IDLDir: idlDir})
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, f := range fs {
			seen[f.Rule] = true
		}
		if !seen["callers-coverage"] || !seen["anonymous-coverage"] {
			t.Errorf("%q: expected callers-coverage and anonymous-coverage, got %v", serviceLine, fs)
		}
	}
}

func TestIDLServiceRuleReportsMissingAndEmptyService(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	idlDir := t.TempDir()
	_, fs := serviceIDL(idlDir, "ser-missing", false)
	if len(fs) != 1 || fs[0].Rule != idlServiceRule || fs[0].File != "idl/ser-missing/ser-missing.thrift" {
		t.Fatalf("missing service IDL: %+v", fs)
	}
	uidWrite(t, filepath.Join(idlDir, "ser-empty", "ser-empty.thrift"), "namespace go ser_empty\nservice SerEmptyService {\n}\n")
	_, fs = serviceIDL(idlDir, "ser-empty", false)
	if len(fs) != 1 || fs[0].Rule != idlServiceRule || fs[0].File != "idl/ser-empty/ser-empty.thrift" || fs[0].Line != 2 {
		t.Fatalf("empty service IDL: %+v", fs)
	}
}
