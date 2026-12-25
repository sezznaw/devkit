package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoASTCatchesAliasesAndMultilineForms(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	cases := []struct {
		what     string
		src      string
		wantRule string
	}{
		{"http.Get", `func f() { _, _ = http.Get(u) }`, "no-direct-middleware"},
		{"http.DefaultClient.Do + NewRequestWithContext", "func f() {\n\treq, _ := http.NewRequestWithContext(ctx, http.MethodPost, u, body)\n\tresp, _ := http.DefaultClient.Do(req)\n\t_ = resp\n}", "no-direct-middleware"},
		{"new(http.Client)", `var c = new(http.Client)`, "no-direct-middleware"},
		{"http.Head", `func f() { _, _ = http.Head(u) }`, "no-direct-middleware"},
		{"aliased net/http", "import h \"net/http\"\nfunc f() { _, _ = h.NewRequest(h.MethodGet, u, nil) }", "no-direct-middleware"},
		{"time.NewTicker", `func f() { t := time.NewTicker(time.Minute); _ = t }`, "no-direct-middleware"},
		{"time.Tick", `func f() { for range time.Tick(time.Minute) { work() } }`, "no-direct-middleware"},
		{"log.Printf", `func f() { log.Printf("x") }`, "use-zlog"},
		{"slog.Info", `func f() { slog.Info("x", "k", v) }`, "use-zlog"},
		{"aliased log/slog", "import stdslog \"log/slog\"\nfunc f() { stdslog.Warn(\"x\") }", "use-zlog"},
		{"klog.Infof / hlog.Infof", "func f() {\n\tklog.Infof(\"x\")\n\thlog.Infof(\"x\")\n}", "use-zlog"},
		{"log.Panicln / log.Default().Println / println", "func f() {\n\tlog.Panicln(\"x\")\n\tlog.Default().Println(\"x\")\n\tprintln(\"x\")\n}", "use-zlog"},
		{"fmt.Fprintln(os.Stdout)", `func f() { fmt.Fprintln(os.Stdout, "x") }`, "use-zlog"},
		{"redis.NewClient", `var r = redis.NewClient(o)`, "no-direct-middleware"},
		{"aliased go-redis: goredis.NewClient", "import goredis \"github.com/redis/go-redis/v9\"\nvar r = goredis.NewClient(o)", "no-direct-middleware"},
		{"redis.NewUniversalClient / NewFailoverClient", "var a = redis.NewUniversalClient(o)\nvar b = redis.NewFailoverClient(o)", "no-direct-middleware"},
		{"NewBizStatusError literal", `var e = kerrors.NewBizStatusError(errcode.X, "订单不存在")`, "error-msg"},
		{"NewBizStatusError fmt.Sprintf", `var e = kerrors.NewBizStatusError(errcode.X, fmt.Sprintf("订单 %d 不存在", id))`, "error-msg"},
		{"NewBizStatusError multiline", "var e = kerrors.NewBizStatusError(\n\terrcode.X,\n\t\"订单不存在\",\n)", "error-msg"},
		{"db.AutoMigrate", `func f() { _ = db.AutoMigrate(&X{}) }`, "schema-in-lib"},
		{"chained multiline AutoMigrate", "func f() {\n\t_ = db.WithContext(ctx).\n\t\tAutoMigrate(&X{})\n}", "schema-in-lib"},
		{"SetNX", `func f() { ok, _ := rdb.SetNX(ctx, k, 1, ttl).Result(); _ = ok }`, "lock"},
		{"SetArgs NX", `func f() { _, _ = rdb.SetArgs(ctx, k, 1, redis.SetArgs{Mode: "NX", TTL: ttl}).Result() }`, "lock"},
	}
	mg, _ := moneyPattern(nil)
	for i, c := range cases {
		name := filepath.Join("app", "f"+itoa(i)+".go")
		uidWrite(t, filepath.Join(dir, name), "package app\n"+c.src+"\n")
		fs, err := checkGoFile(dir, name, goCheck{moneyGo: mg})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(joinRules(fs), c.wantRule) {
			t.Errorf("%s: expected rule %s, got %v", c.what, c.wantRule, fs)
		}
	}

	// Local variables named `log` or `fmt.Fprintf` into a buffer must not trigger false positives.
	clean := filepath.Join("app", "clean.go")
	uidWrite(t, filepath.Join(dir, clean), `package app
import (
	"bytes"
	"fmt"
	"net/http"
)
func f(ctx context.Context, buf *bytes.Buffer) error {
	log := zlog.Ctx(ctx)
	log.Info("ok")
	fmt.Fprintf(buf, "id=%d", 1)
	_ = http.ErrUseLastResponse
	return nil
}
`)
	fs, err := checkGoFile(dir, clean, goCheck{moneyGo: mg})
	if err != nil || len(fs) != 0 {
		t.Errorf("clean Go code flagged: err=%v fs=%v", err, fs)
	}
}

func TestModelOwnerImportAliasesAndDotImport(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	uidWrite(t, filepath.Join(root, "repo", "a.go"), "package repo\nimport model \"p/lib/model/mysql\"\nfunc f() { var m model.Member; _ = m }\n")
	uidWrite(t, filepath.Join(root, "repo", "b.go"), "package repo\nimport libmysql \"p/lib/model/mysql\"\nfunc g() { var m libmysql.Member; _ = m }\n")
	uidWrite(t, filepath.Join(root, "repo", "c.go"), "package repo\nimport . \"p/lib/model/mysql\"\nfunc h(rt *kitexx.Runtime) { _ = rt.AutoMigrate(Member{}) }\n")
	owners := map[string][]string{"ser-member": {"Member"}}
	for _, f := range []string{"repo/a.go", "repo/b.go", "repo/c.go"} {
		fs := checkModelOwner(root, "ser-report", []string{f}, owners, nil)
		if len(fs) != 1 || fs[0].Rule != modelOwnerRule {
			t.Errorf("%s: expected 1 model-owner finding, got %v", f, fs)
		}
	}
}

func TestErrorRangesRejectNonASCIIDashesAndMissingDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, bad := range []string{"2000–2999", "2000~2999", "3000-2000", "abc"} {
		if _, _, ok := parseRangesStrict(bad); ok {
			t.Errorf("parseRangesStrict(%q) unexpectedly accepted invalid range", bad)
		}
	}
	root := t.TempDir()
	idlDir := filepath.Join(root, "idl")
	uidWrite(t, filepath.Join(idlDir, "errors", "member.thrift"), "// 不存在\nconst i32 MemberNotFound = 9999\n")
	uidWrite(t, filepath.Join(root, "handler", "h.go"), "package handler\nvar e = kerrors.NewBizStatusError(4242, msg)\n")
	uidWrite(t, filepath.Join(root, "handler", "h_test.go"), "package handler\n")
	uidWrite(t, filepath.Join(root, ".devkit", "manifest.json"), `{"schema":1,"components":{"kitex-service":{"version":"1.0.0","vars":{"Service":"svc"}}}}`)

	// Non-ASCII en-dash in error_ranges is reported as error-range instead of silently turning range checks off.
	fs, err := Run(Options{Root: root, IDLDir: idlDir, ErrorsDir: "errors", ErrorRanges: map[string]string{"member": "2000–2999"}, Disable: []string{"idl-service", "idl-lock", "idl-deps"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(joinRules(fs), "error-range") {
		t.Errorf("en-dash range did not report error-range: %v", fs)
	}

	// Misspelled errors_dir reports error-code instead of silently skipping everything.
	fs, err = Run(Options{Root: root, IDLDir: idlDir, ErrorsDir: "error", ErrorRanges: map[string]string{"member": "2000-2999"}, Disable: []string{"idl-service", "idl-lock", "idl-deps"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(joinRules(fs), "error-code") < 2 {
		t.Errorf("missing errors_dir must report directory + bare Go code, got: %v", fs)
	}
}

func TestSingleFileResilienceLargeLineAndDanglingSymlink(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	mk := func() string {
		root := t.TempDir()
		uidWrite(t, filepath.Join(root, ".devkit", "manifest.json"), `{"schema":1,"components":{"kitex-service":{"version":"1.0.0","vars":{"Service":"svc"}}}}`)
		uidWrite(t, filepath.Join(root, "handler", "h.go"), "package handler\nfunc f() { fmt.Println(1) }\n")
		uidWrite(t, filepath.Join(root, "handler", "h_test.go"), "package handler\n")
		return root
	}

	// A >1 MiB single line does not abort the run.
	root := mk()
	uidWrite(t, filepath.Join(root, "app", "asset.go"), "package app\nconst blob = \""+strings.Repeat("A", 1100*1024)+"\"\n")
	fs, err := Run(Options{Root: root})
	if err != nil || !strings.Contains(joinRules(fs), "use-zlog") {
		t.Fatalf("large line aborted or missed findings: err=%v fs=%v", err, fs)
	}

	// A dangling symlink (Emacs lock file) is reported with its path as source-file without aborting.
	root = mk()
	if err := os.Symlink("someone@host.1234:1700000000", filepath.Join(root, "handler", ".#h.go")); err != nil {
		t.Fatal(err)
	}
	fs, err = Run(Options{Root: root})
	if err != nil {
		t.Fatalf("dangling symlink aborted Run: %v", err)
	}
	gotRules := joinRules(fs)
	if !strings.Contains(gotRules, "source-file") || !strings.Contains(gotRules, "use-zlog") {
		t.Fatalf("expected both source-file and use-zlog, got %v", fs)
	}
}

func TestLintIgnoreRejectsAllAndUnknownRulesAndSupportsLists(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	uidWrite(t, filepath.Join(dir, "handler", "h.go"), "package handler\nfunc f() {\n\tok, _ := rdb.SetNX(ctx, k, 1, ttl).Result(); fmt.Println(ok); _, _ = http.Get(u) //devkit:lint-ignore all\n\tok2, _ := rdb.SetNX(ctx, k, 1, ttl).Result(); fmt.Println(ok2) // devkit:lint-ignore lock, use-zlog\n\tfmt.Println(ok2); _, _ = rdb.SetNX(ctx, k, 1, ttl).Result() // see devkit:lint-ignore use-zlog devkit:lint-ignore lock\n\t_ = ok //devkit:lint-ignore no-such-rule\n}\n")
	mg, _ := moneyPattern(nil)
	fs, err := checkGoFile(dir, "handler/h.go", goCheck{moneyGo: mg})
	if err != nil {
		t.Fatal(err)
	}
	byLine := map[int][]string{}
	for _, f := range fs {
		byLine[f.Line] = append(byLine[f.Line], f.Rule)
	}
	// Line 3: `all` is reported as lint-ignore and silences nothing (lock, use-zlog, no-direct-middleware all fire).
	if len(byLine[3]) != 4 {
		t.Errorf("line 3 (`all`): want 4 findings, got %v", byLine[3])
	}
	// Lines 4 & 5: comma-separated list and multiple directives silence both lock and use-zlog.
	if len(byLine[4]) != 0 || len(byLine[5]) != 0 {
		t.Errorf("lines 4/5 must be silenced: line4=%v line5=%v", byLine[4], byLine[5])
	}
	// Line 6: unknown rule name is reported.
	if len(byLine[6]) != 1 || byLine[6][0] != lintIgnoreRule {
		t.Errorf("line 6 unknown rule: got %v", byLine[6])
	}
}

func TestRegistrySignedSkipsWhenNoGrantsDeclared(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	idl := t.TempDir()
	uidWrite(t, filepath.Join(idl, "devkit.yaml"), "project:\n  module_prefix: acme\n")
	if fs := checkRegistrySigned(idl); len(fs) != 0 {
		t.Errorf("project-only devkit.yaml must not require signature: %v", fs)
	}
	uidWrite(t, filepath.Join(idl, "devkit.yaml"), "lint:\n  handler_methods: 10\n")
	if fs := checkRegistrySigned(idl); len(fs) != 0 {
		t.Errorf("style-only lint setting must not require signature: %v", fs)
	}
	uidWrite(t, filepath.Join(idl, "devkit.yaml"), "lint:\n  vendor_service: ser-vendor\n")
	fs := checkRegistrySigned(idl)
	if len(fs) != 1 || strings.Contains(fs[0].Message, "turtle") {
		t.Errorf("grant setting must require signature without hardcoded personal name: %v", fs)
	}
}

func TestCommonVersionDetectsReplaceDirective(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	uidWrite(t, filepath.Join(root, ".devkit", "manifest.json"), `{"schema":1,"components":{"kitex-service":{"version":"1.0.0","vars":{"Service":"svc","CommonModule":"github.com/devkit-infra/devkit-common","CommonVersion":"v0.83.1"}}}}`)
	for _, mod := range []string{
		"module x\n\ngo 1.26\n\nrequire github.com/devkit-infra/devkit-common v0.83.1\n\nreplace github.com/devkit-infra/devkit-common => github.com/someone/devkit-common v0.1.0\n",
		"module x\n\ngo 1.26\n\nrequire github.com/devkit-infra/devkit-common v0.83.1\n\nreplace (\n\tgithub.com/devkit-infra/devkit-common v0.83.1 => ../devkit-common\n)\n",
	} {
		uidWrite(t, filepath.Join(root, "go.mod"), mod)
		fs, err := Run(Options{Root: root})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(joinRules(fs), "common-version") {
			t.Errorf("replace directive not caught in:\n%s\nfindings=%v", mod, fs)
		}
	}
}

func TestDevkitYAMLRuleReportsUnknownKeysAndRules(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	proj := t.TempDir()
	root := filepath.Join(proj, "ser-x")
	idlDir := filepath.Join(proj, "idl")
	uidWrite(t, filepath.Join(proj, "devkit.yaml"), "module-prefix: typo\n")
	uidWrite(t, filepath.Join(idlDir, "devkit.yaml"), "lint:\n  vender_service: ser-vendor\n  disable: [not-a-rule]\n")
	uidWrite(t, filepath.Join(idlDir, "ser-x", "ser-x.thrift"), "namespace go x\nstruct R {}\nservice S {\n  // ping\n  R Get(1: R req)\n}\n")
	uidWrite(t, filepath.Join(root, ".devkit", "manifest.json"), `{"schema":1,"components":{"kitex-service":{"version":"1.0.0","vars":{"Service":"ser-x"}}}}`)
	uidWrite(t, filepath.Join(root, "handler", "h_test.go"), "package handler\n")
	rules, _ := checkDevkitYAML(proj, idlDir, []string{"not-a-rule"}), error(nil)
	if len(rules) != 3 {
		t.Fatalf("want 3 devkit-yaml findings (idl unknown key, unknown disable rule, project unknown key), got %d: %v", len(rules), rules)
	}
}
