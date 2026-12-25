package report

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func sh(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
	for _, a := range args {
		if strings.HasPrefix(a, "--date=") {
			cmd.Env = append(cmd.Env, "GIT_COMMITTER_DATE="+strings.TrimPrefix(a, "--date="))
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

func TestCollectSeesCommitsUncommittedAndUntracked(t *testing.T) {
	proj := t.TempDir()
	os.WriteFile(filepath.Join(proj, "devkit.yaml"), []byte("idl_repo: https://gitlab.example.com/grp/backend/idl.git\n"), 0o644)
	idl := filepath.Join(proj, "idl")
	os.MkdirAll(filepath.Join(idl, "errors"), 0o755)
	sh(t, idl, "git", "init", "-q", "-b", "main")
	sh(t, idl, "git", "config", "user.email", "t@x")
	sh(t, idl, "git", "config", "user.name", "t")
	os.WriteFile(filepath.Join(idl, "a.thrift"), []byte("service A {\n}\n"), 0o644)
	sh(t, idl, "git", "add", "-A")
	old := time.Now().Add(-48 * time.Hour).Format(time.RFC3339)
	sh(t, idl, "git", "commit", "-qm", "init", "--date="+old)
	// one commit in range, one uncommitted edit, one untracked file
	os.WriteFile(filepath.Join(idl, "a.thrift"), []byte("service A {\n    // ping\n    void Ping()\n}\n"), 0o644)
	sh(t, idl, "git", "commit", "-qam", "feat: Ping")
	os.WriteFile(filepath.Join(idl, "errors", "m.thrift"), []byte("// 不存在\nconst i32 NotFound = 2001\n"), 0o644)
	os.WriteFile(filepath.Join(idl, "a.thrift"), []byte("service A {\n    // ping\n    void Ping()\n    // pong\n    void Pong()\n}\n"), 0o644)

	r, err := Collect(proj, Options{Since: "1h", Fetch: false, Run: false})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Repos) != 1 || r.Repos[0].Name != "idl" || r.Repos[0].Kind != "idl" {
		t.Fatalf("repos: %+v", r.Repos)
	}
	rp := r.Repos[0]
	if len(rp.Commits) != 1 || rp.Commits[0].Subject != "feat: Ping" || rp.Commits[0].Pushed {
		t.Errorf("commits: %+v", rp.Commits)
	}
	var paths []string
	for _, f := range rp.Files {
		paths = append(paths, f.Path+":"+f.Status+":"+map[bool]string{true: "u", false: "c"}[f.Uncommitted])
	}
	got := strings.Join(paths, " ")
	if got != "a.thrift:M:u errors/m.thrift:A:u" {
		t.Errorf("files: %s", got)
	}
	if rp.Uncommitted != 2 || rp.Unpushed != 1 {
		t.Errorf("counts: %+v", rp)
	}
	if r.IDL == nil || len(r.IDL.Methods) != 2 || len(r.IDL.Codes) != 1 || r.IDL.Codes[0].Message != "不存在" {
		t.Errorf("idl: %+v", r.IDL)
	}
	if rp.WebURL != "https://gitlab.example.com/grp/backend/idl" {
		t.Errorf("web url: %s", rp.WebURL)
	}
	md := r.Markdown()
	if !strings.Contains(md, "`errors/m.thrift` 新（未提交）") || !strings.Contains(md, "新错误码 `2001 NotFound`：不存在") {
		t.Errorf("markdown:\n%s", md)
	}
}

func TestCleanSubject(t *testing.T) {
	// "（rpc 8160）" after a shell ate the first byte of the closing paren.
	got := cleanSubject("ser-game \u7684 dev \u90e8\u7f72\uff08rpc \u00bc\u0089")
	if strings.ContainsRune(got, '\u0089') || !strings.HasSuffix(got, "\u00bc\uFFFD") {
		t.Errorf("control character kept: %q", got)
	}
	if got := cleanSubject("plain\tsubject \u6587\u5b57"); got != "plain\tsubject \u6587\u5b57" {
		t.Errorf("clean subject changed: %q", got)
	}
	if got := cleanSubject("bad \xff byte"); !strings.Contains(got, "\uFFFD") || !utf8.ValidString(got) {
		t.Errorf("invalid utf-8 kept: %q", got)
	}
}

func shAs(t *testing.T, dir, name, email string, args ...string) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME="+name,
		"GIT_AUTHOR_EMAIL="+email,
		"GIT_COMMITTER_NAME="+name,
		"GIT_COMMITTER_EMAIL="+email,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
}

func TestCollectExcludesCoworkersCommitsAndIgnoresCustomGitDiffConfig(t *testing.T) {
	proj := t.TempDir()
	idl := filepath.Join(proj, "idl")
	os.MkdirAll(idl, 0o755)
	sh(t, idl, "git", "init", "-q", "-b", "main")
	sh(t, idl, "git", "config", "user.email", "me@example.com")
	sh(t, idl, "git", "config", "user.name", "me")
	// User git config options that previously broke +++ b/ diff parsing.
	sh(t, idl, "git", "config", "diff.noprefix", "true")
	sh(t, idl, "git", "config", "diff.mnemonicPrefix", "true")
	sh(t, idl, "git", "config", "color.ui", "always")
	sh(t, idl, "git", "config", "diff.external", "true")

	os.WriteFile(filepath.Join(idl, "member.thrift"), []byte("service Member {\n    // 旧方法\n    void Legacy()\n}\n"), 0o644)
	sh(t, idl, "git", "add", "-A")
	old := time.Now().Add(-48 * time.Hour).Format(time.RFC3339)
	sh(t, idl, "git", "commit", "-qm", "init", "--date="+old)

	// 1. My first commit adds GetProfile.
	os.WriteFile(filepath.Join(idl, "member.thrift"), []byte("service Member {\n    // 旧方法\n    void Legacy()\n    // 资料\n    void GetProfile()\n}\n"), 0o644)
	shAs(t, idl, "me", "me@example.com", "git", "commit", "-qam", "feat: GetProfile")

	// 2. A coworker commits a new @public endpoint and deletes Legacy in another file/method.
	os.WriteFile(filepath.Join(idl, "coworker.thrift"), []byte("service Coworker {\n    // 公开\n    // @public\n    void PublicThing()\n}\n"), 0o644)
	os.WriteFile(filepath.Join(idl, "member.thrift"), []byte("service Member {\n    // 资料\n    void GetProfile()\n}\n"), 0o644)
	shAs(t, idl, "bob", "bob@example.com", "git", "add", "-A")
	shAs(t, idl, "bob", "bob@example.com", "git", "commit", "-qm", "feat: bob's public & delete")

	// 3. My second commit touches a file with spaces and Chinese characters.
	os.MkdirAll(filepath.Join(idl, "docs"), 0o755)
	spacedFile := filepath.Join(idl, "docs", "接口 说明.md")
	os.WriteFile(spacedFile, []byte("# notes\n"), 0o644)
	shAs(t, idl, "me", "me@example.com", "git", "add", "-A")
	shAs(t, idl, "me", "me@example.com", "git", "commit", "-qm", "docs: add notes")

	r, err := Collect(proj, Options{Since: "24h", Fetch: false, Run: false})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Repos) != 1 {
		t.Fatalf("repos = %+v", r.Repos)
	}
	rp := r.Repos[0]
	if len(rp.Commits) != 2 {
		t.Fatalf("expected 2 commits by me, got %+v", rp.Commits)
	}
	var filePaths []string
	for _, f := range rp.Files {
		filePaths = append(filePaths, f.Path)
	}
	for _, f := range filePaths {
		if f == "coworker.thrift" {
			t.Fatalf("coworker's file attributed to author: %v", filePaths)
		}
	}
	if got := strings.Join(filePaths, "|"); got != "docs/接口 说明.md|member.thrift" {
		t.Fatalf("unexpected file list (spaces/UTF-8 or coworker leak): %q", got)
	}
	if r.IDL == nil || len(r.IDL.Methods) != 1 || r.IDL.Methods[0].Name != "GetProfile" {
		t.Fatalf("expected GetProfile parsed despite custom git diff config, got %+v", r.IDL)
	}
	if len(r.IDL.Flags) != 0 || len(r.IDL.Removed) != 0 || len(r.Warnings) != 0 {
		t.Fatalf("coworker's @public or deletion leaked into author's warnings/IDL: flags=%v removed=%v warnings=%v",
			r.IDL.Flags, r.IDL.Removed, r.Warnings)
	}
}

func TestReportJSONHasNoNullArraysAndRespectsContextCancel(t *testing.T) {
	proj := t.TempDir()
	svc := filepath.Join(proj, "svc")
	os.MkdirAll(svc, 0o755)
	sh(t, svc, "git", "init", "-q", "-b", "main")
	sh(t, svc, "git", "config", "user.email", "t@x")
	sh(t, svc, "git", "config", "user.name", "t")
	os.WriteFile(filepath.Join(svc, "a.go"), []byte("package svc\n"), 0o644)
	sh(t, svc, "git", "add", "-A")
	old := time.Now().Add(-48 * time.Hour).Format(time.RFC3339)
	sh(t, svc, "git", "commit", "-qm", "init", "--date="+old)

	// Empty report (no commits in 1h): JSON must not contain `: null` or `:null`.
	emptyRep, err := Collect(proj, Options{Since: "1h", Fetch: false, Run: false})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(emptyRep)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "null") {
		t.Fatalf("empty report JSON contains null: %s", b)
	}

	// Cancelled context stops Collect promptly.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Collect(proj, Options{Context: ctx, Since: "24h", Run: true}); err == nil {
		t.Fatal("expected cancelled context error")
	}
}
