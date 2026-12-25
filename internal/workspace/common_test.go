package workspace

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// commonRepo builds a source repository with tags v0.1.0 and v0.2.0 and an
// unreleased commit on main after them.
func commonRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := filepath.Join(t.TempDir(), "src")
	os.MkdirAll(dir, 0o755)
	run := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(s string) { os.WriteFile(filepath.Join(dir, "lib.go"), []byte("package lib // "+s+"\n"), 0o644) }
	run("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/common\n"), 0o644)
	for _, v := range []string{"v0.1.0", "v0.2.0"} {
		write(v)
		run("add", "-A")
		run("commit", "-q", "-m", v)
		run("tag", v)
	}
	write("unreleased work on main")
	run("add", "-A")
	run("commit", "-q", "-m", "wip")
	return dir
}

func TestSyncCommonFollowsTheTeamVersionNotMain(t *testing.T) {
	src := commonRepo(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), CommonDir)
	quiet := func(string, ...any) {}

	st, err := SyncCommon(ctx, dir, src, "v0.1.0", "", "", quiet)
	if err != nil || !st.InLine() {
		t.Fatalf("fresh clone: %+v, %v", st, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "lib.go")); !strings.Contains(string(b), "v0.1.0") {
		t.Fatalf("content must be the release, not main: %s", b)
	}
	// The team moves on.
	st, err = SyncCommon(ctx, dir, src, "v0.2.0", "", "", quiet)
	if err != nil || st.Version != "v0.2.0" || !st.InLine() {
		t.Fatalf("after the team version changed: %+v, %v", st, err)
	}
	// Someone edits kit-common/: the work is kept and reported.
	os.WriteFile(filepath.Join(dir, "lib.go"), []byte("package lib // my local hack\n"), 0o644)
	st, err = SyncCommon(ctx, dir, src, "v0.1.0", "", "", quiet)
	if err != nil || !st.Dirty || st.InLine() {
		t.Fatalf("a dirty checkout must be reported, not failed: %+v, %v", st, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "lib.go")); !strings.Contains(string(b), "my local hack") {
		t.Fatal("local changes must never be discarded")
	}
	if _, err := SyncCommon(ctx, filepath.Join(t.TempDir(), "c2"), src, "v9.9.9", "", "", quiet); err == nil {
		t.Error("a version that does not exist must be an error")
	}
}

func TestSyncGoWork(t *testing.T) {
	project := t.TempDir()
	mod := func(name string) string {
		d := filepath.Join(project, name)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "go.mod"), []byte("module x/"+name+"\n"), 0o644)
		return d
	}
	user, game := mod("user"), mod("game")
	os.MkdirAll(filepath.Join(project, "idl"), 0o755) // not a module, never listed

	if changed, err := SyncGoWork(project, "1.26.0", []string{user, game}); err != nil || !changed {
		t.Fatalf("first write: %v %v", changed, err)
	}
	got, _ := os.ReadFile(filepath.Join(project, "go.work"))
	if strings.Contains(string(got), "\t./kit-common") || !strings.Contains(string(got), "\t./game\n\t./user\n") || !strings.Contains(string(got), "go 1.26.0") {
		t.Fatalf("without a checkout of the shared library only the services are listed, sorted:\n%s", got)
	}
	mod("kit-common")
	if changed, _ := SyncGoWork(project, "1.26.0", []string{user, game}); !changed {
		t.Fatal("kit-common appeared: the file must be rewritten")
	}
	got, _ = os.ReadFile(filepath.Join(project, "go.work"))
	if !strings.Contains(string(got), "\t./game\n\t./kit-common\n\t./user\n") {
		t.Fatalf("kit-common must be listed:\n%s", got)
	}
	if changed, _ := SyncGoWork(project, "1.26.0", []string{user, game}); changed {
		t.Error("nothing changed: the file must not be rewritten")
	}
	os.WriteFile(filepath.Join(project, "go.work"), []byte("go 1.26.0\nuse ./mine\n"), 0o644)
	if _, err := SyncGoWork(project, "1.26.0", []string{user}); err == nil {
		t.Error("a hand-written go.work must not be overwritten")
	}
}

// The checkout of the shared library used to be common/. A project has a
// common of its own, so the checkout moves to kit-common/, with what is in it.
func TestMigrateCommonDir(t *testing.T) {
	src := commonRepo(t)
	ctx := context.Background()
	quiet := func(string, ...any) {}
	const url = "https://github.com/devkit-infra/devkit-common.git"
	setOrigin := func(dir, to string) {
		if out, err := exec.Command("git", "-C", dir, "remote", "set-url", "origin", to).CombinedOutput(); err != nil {
			t.Fatalf("set-url: %v\n%s", err, out)
		}
	}

	// What an earlier devkit left behind, with work in progress in it.
	project := t.TempDir()
	old := filepath.Join(project, "common")
	if _, err := SyncCommon(ctx, old, src, "v0.1.0", "", "", quiet); err != nil {
		t.Fatal(err)
	}
	// Both the current devkit-infra slug and the legacy personal sezznaw slug
	// in common/ are recognised as the shared library checkout.
	setOrigin(old, "git@github.com:devkit-infra/devkit-common")
	if !IsLegacyCommon(ctx, project, url) {
		t.Fatal("a clone of devkit-infra/devkit-common in common/ must be recognised")
	}
	setOrigin(old, "git@github.com:Sezznaw/devkit-common")
	os.WriteFile(filepath.Join(old, "lib.go"), []byte("package lib // my change\n"), 0o644)
	if !IsLegacyCommon(ctx, project, url) {
		t.Fatal("a clone of the shared library in common/ must be recognised, whatever form its address has")
	}
	moved, err := MigrateCommonDir(ctx, project, url)
	if err != nil || !moved {
		t.Fatalf("moved = %v, %v", moved, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("common/ must be free afterwards")
	}
	if b, _ := os.ReadFile(filepath.Join(project, CommonDir, "lib.go")); !strings.Contains(string(b), "my change") {
		t.Errorf("local changes must move along: %s", b)
	}
	if moved, _ := MigrateCommonDir(ctx, project, url); moved {
		t.Error("nothing to do the second time")
	}

	// The project's own common/ appears next to kit-common/: never touched.
	os.MkdirAll(old, 0o755)
	os.WriteFile(filepath.Join(old, "mine.go"), []byte("package common\n"), 0o644)
	if moved, _ := MigrateCommonDir(ctx, project, url); moved {
		t.Error("the project's own common/ must stay")
	}

	// A common/ that is a repository of the project, not the shared library.
	other := t.TempDir()
	mine := filepath.Join(other, "common")
	if _, err := SyncCommon(ctx, mine, src, "v0.1.0", "", "", quiet); err != nil {
		t.Fatal(err)
	}
	setOrigin(mine, "https://gitlab.company.com/game/common.git")
	if moved, err := MigrateCommonDir(ctx, other, url); moved || err != nil {
		t.Errorf("another repository in common/ must stay: %v %v", moved, err)
	}
	if _, err := os.Stat(filepath.Join(mine, "lib.go")); err != nil {
		t.Error("the project's repository was touched")
	}
}

// The project's own common/ is a Go module of the project: it belongs in
// go.work like the services, so that the IDE opens it and builds use it.
func TestGoWorkListsTheProjectsOwnCommon(t *testing.T) {
	project := t.TempDir()
	mod := func(name, module string) string {
		d := filepath.Join(project, name)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "go.mod"), []byte("// shared code\nmodule "+module+"\n\ngo 1.26.0\n"), 0o644)
		return d
	}
	read := func() string {
		b, _ := os.ReadFile(filepath.Join(project, "go.work"))
		return string(b)
	}
	user := mod("user", "game/user")
	mod(CommonDir, "github.com/devkit-infra/devkit-common")

	// A common/ without go.mod is a directory of files, not a module.
	os.MkdirAll(filepath.Join(project, "common"), 0o755)
	if _, err := SyncGoWork(project, "1.26.0", []string{user}); err != nil {
		t.Fatal(err)
	}
	if got := read(); strings.Contains(got, "\t./common\n") {
		t.Fatalf("not a module, must not be listed:\n%s", got)
	}

	mod("common", "gitlab.company.com/game/common")
	if changed, err := SyncGoWork(project, "1.26.0", []string{user}); err != nil || !changed {
		t.Fatalf("the project's common became a module: %v %v", changed, err)
	}
	if got := read(); !strings.Contains(got, "\t./common\n\t./kit-common\n\t./user\n") {
		t.Fatalf("common, kit-common and the service, sorted:\n%s", got)
	}

	// A copy of the shared library left in common/ next to kit-common/: the
	// same module twice would stop every go command.
	mod("common", "github.com/devkit-infra/devkit-common")
	if _, err := SyncGoWork(project, "1.26.0", []string{user}); err != nil {
		t.Fatal(err)
	}
	if got := read(); strings.Contains(got, "\t./common\n") || !strings.Contains(got, "\t./kit-common\n") {
		t.Fatalf("one module must not be listed twice:\n%s", got)
	}
}

func TestSyncCommonIgnoresUntrackedFilesAndPreservesDetachedCommits(t *testing.T) {
	src := commonRepo(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), CommonDir)
	quiet := func(string, ...any) {}

	st, err := SyncCommon(ctx, dir, src, "v0.1.0", "", "", quiet)
	if err != nil || !st.InLine() {
		t.Fatalf("initial checkout: %+v, %v", st, err)
	}

	// 1. An untracked .DS_Store must not mark kit-common/ dirty or block upgrading to v0.2.0.
	os.WriteFile(filepath.Join(dir, ".DS_Store"), []byte("finderjunk"), 0o644)
	if st = CommonStatus(ctx, dir, "v0.1.0"); st.Dirty || !st.InLine() {
		t.Fatalf("untracked .DS_Store should not mark checkout dirty: %+v", st)
	}
	st, err = SyncCommon(ctx, dir, src, "v0.2.0", "", "", quiet)
	if err != nil || st.Version != "v0.2.0" || !st.InLine() {
		t.Fatalf("untracked .DS_Store blocked upgrade: %+v, %v", st, err)
	}

	// 2. A local commit made on detached HEAD must NOT be orphaned into reflog by checkout.
	os.WriteFile(filepath.Join(dir, "lib.go"), []byte("package lib // committed on detached HEAD\n"), 0o644)
	for _, args := range [][]string{{"add", "lib.go"}, {"commit", "-q", "-m", "detached fix"}} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		if out, cerr := cmd.CombinedOutput(); cerr != nil {
			t.Fatalf("git %v: %v\n%s", args, cerr, out)
		}
	}
	st, err = SyncCommon(ctx, dir, src, "v0.1.0", "", "", quiet)
	if err != nil {
		t.Fatalf("SyncCommon returned unexpected error: %v", err)
	}
	if !st.Unpushed || st.InLine() {
		t.Fatalf("expected Unpushed=true and InLine=false, got %+v", st)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "lib.go")); !strings.Contains(string(b), "committed on detached HEAD") {
		t.Fatalf("detached HEAD commit was discarded by checkout: %s", b)
	}
}

func TestSyncGoWorkDeduplicatesCopiesAndQuotesSpaces(t *testing.T) {
	project := t.TempDir()
	mod := func(dirName, modPath string) string {
		d := filepath.Join(project, dirName)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "go.mod"), []byte("module "+modPath+"\n\ngo 1.26.0\n"), 0o644)
		os.WriteFile(filepath.Join(d, "p.go"), []byte("package p\n"), 0o644)
		return d
	}
	copyFirst := mod("a-ser-member-copy", "shop/ser-member")
	canonical := mod("ser-member", "shop/ser-member")
	spaced := mod("ser-order 2", "shop/ser-order")

	changed, err := SyncGoWork(project, "1.26.0", []string{copyFirst, canonical, spaced})
	if err != nil || !changed {
		t.Fatalf("SyncGoWork = %v, %v", changed, err)
	}
	gotBytes, _ := os.ReadFile(filepath.Join(project, "go.work"))
	got := string(gotBytes)
	if strings.Contains(got, "a-ser-member-copy") || !strings.Contains(got, "\t./ser-member\n") {
		t.Fatalf("expected canonical ./ser-member and deduplicated copy:\n%s", got)
	}
	if !strings.Contains(got, "\t\"./ser-order 2\"\n") {
		t.Fatalf("expected quoted path with spaces:\n%s", got)
	}
	if _, err := exec.LookPath("go"); err == nil {
		cmd := exec.Command("go", "list", "-m")
		cmd.Dir = project
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go toolchain rejected generated go.work: %v\n%s\ngo.work:\n%s", err, out, got)
		}
	}
}
