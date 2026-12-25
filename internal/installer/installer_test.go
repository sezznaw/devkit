package installer

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devkit-infra/devkit/internal/manifest"
	"github.com/devkit-infra/devkit/internal/registry"
)

type fixture struct {
	t        *testing.T
	registry string
	root     string
}

func newFixture(t *testing.T) *fixture {
	f := &fixture{t: t, registry: t.TempDir(), root: t.TempDir()}
	os.WriteFile(filepath.Join(f.root, "go.mod"), []byte("module example.com/app\n"), 0o644)
	if err := manifest.New(f.root).Save(); err != nil {
		t.Fatal(err)
	}
	return f
}

// publish writes a component version into the local registry and bumps the index.
func (f *fixture) publish(name, version string, deps []string, vars []registry.Var, files map[string]string, once ...string) {
	f.t.Helper()
	dir := filepath.Join(f.registry, "components", name)
	os.RemoveAll(dir)
	comp := registry.Component{Name: name, Version: version, Deps: deps, Vars: vars, Once: once}
	data, _ := json.Marshal(comp)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "component.json"), data, 0o644)
	for rel, content := range files {
		p := filepath.Join(dir, "files", filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(content), 0o644)
	}
	idxPath := filepath.Join(f.registry, "registry.json")
	idx := registry.Index{Schema: 1, Components: map[string]registry.IndexEntry{}}
	if b, err := os.ReadFile(idxPath); err == nil {
		json.Unmarshal(b, &idx)
	}
	idx.Components[name] = registry.IndexEntry{Version: version}
	b, _ := json.Marshal(idx)
	os.WriteFile(idxPath, b, 0o644)
}

func (f *fixture) installer(force bool) *Installer {
	m, err := manifest.Load(f.root)
	if err != nil {
		f.t.Fatal(err)
	}
	return &Installer{Root: f.root, Source: registry.NewLocal(f.registry), Manifest: m, Force: force, SkipHooks: true, Log: func(string, ...any) {}}
}

func (f *fixture) read(rel string) string {
	b, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(rel)))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func (f *fixture) write(rel, content string) {
	os.WriteFile(filepath.Join(f.root, filepath.FromSlash(rel)), []byte(content), 0o644)
}

func TestInstallWithDependencyAndVars(t *testing.T) {
	f := newFixture(t)
	f.publish("logger", "0.1.0", nil, nil, map[string]string{"pkg/logger/logger.go.tmpl": "package logger // {{.Module}}\n"})
	f.publish("grpc", "0.1.0", []string{"logger"},
		[]registry.Var{{Name: "Service", Required: true}},
		map[string]string{"cmd/{{.Service}}/main.go.tmpl": "package main // {{.Service | title}}\n"})

	in := f.installer(false)
	err := in.Install(context.Background(), Options{Name: "grpc"})
	if err == nil || !strings.Contains(err.Error(), "requires variables") {
		t.Fatalf("expected missing var error, got %v", err)
	}
	if _, ok := in.Manifest.Components["logger"]; ok {
		t.Fatal("dependency must not be installed when the component's vars are invalid")
	}

	if err := in.Install(context.Background(), Options{Name: "grpc", Vars: map[string]string{"Service": "order"}}); err != nil {
		t.Fatal(err)
	}
	if got := f.read("cmd/order/main.go"); got != "package main // Order\n" {
		t.Errorf("rendered main.go = %q", got)
	}
	if got := f.read("pkg/logger/logger.go"); got != "package logger // example.com/app\n" {
		t.Errorf("rendered logger.go = %q", got)
	}
	m, _ := manifest.Load(f.root)
	if m.Components["grpc"].Vars["Service"] != "order" || m.Components["grpc"].Deps[0] != "logger" {
		t.Errorf("manifest entry wrong: %+v", m.Components["grpc"])
	}
	if err := f.installer(false).Install(context.Background(), Options{Name: "grpc"}); err == nil {
		t.Error("second install must fail without --force")
	}
}

func TestUpdatePreservesLocalEditsAndReconcilesFiles(t *testing.T) {
	f := newFixture(t)
	f.publish("logger", "0.1.0", nil, nil, map[string]string{
		"pkg/logger/logger.go": "v1\n",
		"pkg/logger/old.go":    "old\n",
		"pkg/logger/gone.go":   "gone\n",
	})
	if err := f.installer(false).Install(context.Background(), Options{Name: "logger"}); err != nil {
		t.Fatal(err)
	}
	f.write("pkg/logger/logger.go", "v1 + my edit\n")      // modified, still produced
	f.write("pkg/logger/old.go", "old + my edit\n")        // modified, dropped by 0.2.0
	os.Remove(filepath.Join(f.root, "pkg/logger/gone.go")) // deleted by user, still produced

	f.publish("logger", "0.2.0", nil, nil, map[string]string{
		"pkg/logger/logger.go": "v2\n",
		"pkg/logger/gone.go":   "gone\n",
		"pkg/logger/new.go":    "new\n",
	})
	in := f.installer(false)
	changed, err := in.Update(context.Background(), Options{Name: "logger"})
	if err != nil || !changed {
		t.Fatalf("Update = %v, %v", changed, err)
	}
	if f.read("pkg/logger/logger.go") != "v1 + my edit\n" {
		t.Error("modified file must be preserved")
	}
	if f.read("pkg/logger/logger.go.new") != "v2\n" {
		t.Error(".new copy must contain the incoming version")
	}
	if f.read("pkg/logger/old.go") != "old + my edit\n" {
		t.Error("modified stale file must be kept")
	}
	if f.read("pkg/logger/gone.go") != "gone\n" {
		t.Error("user-deleted file must be restored")
	}
	if f.read("pkg/logger/new.go") != "new\n" {
		t.Error("new file must be written")
	}
	m, _ := manifest.Load(f.root)
	if m.Components["logger"].Version != "0.2.0" {
		t.Errorf("version = %s", m.Components["logger"].Version)
	}
	states, _ := m.CheckFiles(f.root, "logger")
	if states["pkg/logger/logger.go"] != manifest.Modified {
		t.Error("skipped file must still report as modified")
	}
	if _, tracked := m.Components["logger"].Files["pkg/logger/old.go"]; tracked {
		t.Error("stale file must no longer be tracked")
	}

	// Same version again: no-op unless forced.
	if changed, _ := f.installer(false).Update(context.Background(), Options{Name: "logger"}); changed {
		t.Error("expected up to date")
	}
	if _, err := f.installer(true).Update(context.Background(), Options{Name: "logger"}); err != nil {
		t.Fatal(err)
	}
	if f.read("pkg/logger/logger.go") != "v2\n" || f.read("pkg/logger/logger.go.bak") != "v1 + my edit\n" {
		t.Error("--force must overwrite and keep a .bak")
	}
	if f.read("pkg/logger/logger.go.new") != "<missing>" {
		t.Error("stale .new must be removed after force")
	}
}

func TestRemoveRespectsDependentsAndPrunesDirs(t *testing.T) {
	f := newFixture(t)
	f.publish("logger", "0.1.0", nil, nil, map[string]string{"pkg/logger/logger.go": "x\n"})
	f.publish("grpc", "0.1.0", []string{"logger"}, nil, map[string]string{"internal/grpcx/i.go": "y\n"})
	if err := f.installer(false).Install(context.Background(), Options{Name: "grpc"}); err != nil {
		t.Fatal(err)
	}
	if err := f.installer(false).Remove("logger"); err == nil {
		t.Error("remove must refuse while grpc depends on logger")
	}
	if err := f.installer(false).Remove("grpc"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "internal")); !os.IsNotExist(err) {
		t.Error("empty directories must be pruned")
	}
	if err := f.installer(false).Remove("logger"); err != nil {
		t.Fatal(err)
	}
	m, _ := manifest.Load(f.root)
	if len(m.Components) != 0 {
		t.Errorf("manifest not empty: %v", m.Components)
	}
}

func TestOnceFilesAreCreatedButNotManaged(t *testing.T) {
	f := newFixture(t)
	os.Remove(filepath.Join(f.root, "go.mod")) // the fixture seeds one; this test wants the component to create it
	f.publish("svc", "0.1.0", nil, nil, map[string]string{
		"go.mod":        "module a\n",
		"conf/dev.yaml": "v1\n",
		"cmd/main.go":   "v1\n",
	}, "go.mod", "conf/*")
	if err := f.installer(false).Install(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatal(err)
	}
	if f.read("go.mod") != "module a\n" || f.read("conf/dev.yaml") != "v1\n" {
		t.Fatal("once files must be created on first install")
	}
	m, _ := manifest.Load(f.root)
	if _, tracked := m.Components["svc"].Files["go.mod"]; tracked {
		t.Error("once files must not be tracked")
	}
	if len(m.Components["svc"].Files) != 1 {
		t.Errorf("tracked files = %v", m.Components["svc"].Files)
	}

	f.write("go.mod", "module a // tidied\n")
	f.write("conf/dev.yaml", "mine\n")
	f.publish("svc", "0.2.0", nil, nil, map[string]string{
		"go.mod":        "module b\n",
		"conf/dev.yaml": "v2\n",
		"cmd/main.go":   "v2\n",
	}, "go.mod", "conf/*")
	if _, err := f.installer(false).Update(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatal(err)
	}
	if f.read("go.mod") != "module a // tidied\n" || f.read("conf/dev.yaml") != "mine\n" {
		t.Error("once files must never be overwritten on update")
	}
	if f.read("cmd/main.go") != "v2\n" {
		t.Error("tracked file must be updated")
	}
	if f.read("go.mod.new") != "<missing>" {
		t.Error("no .new for once files")
	}
	if err := f.installer(false).Remove("svc"); err != nil {
		t.Fatal(err)
	}
	if f.read("go.mod") != "module a // tidied\n" {
		t.Error("remove must leave once files alone")
	}
	if f.read("cmd/main.go") != "<missing>" {
		t.Error("remove must delete tracked files")
	}
}

// setPostUpdate gives the published version of a component post_update hooks.
func (f *fixture) setPostUpdate(name string, hooks ...string) {
	f.t.Helper()
	p := filepath.Join(f.registry, "components", name, "component.json")
	var comp registry.Component
	b, err := os.ReadFile(p)
	if err == nil {
		err = json.Unmarshal(b, &comp)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	comp.Hooks.PostUpdate = hooks
	comp.Changelog = []registry.ChangeEntry{{Version: comp.Version, Changes: []string{"something"}}}
	b, _ = json.Marshal(comp)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

// The post_update hook is what moves go.mod to the team's versions. When it
// fails (no network, a login that expired), the files are at the new version
// already; the next update has to run it again instead of answering "up to
// date" over a go.mod that stayed behind.
func TestUpdateRunsAHookThatFailedAgain(t *testing.T) {
	f := newFixture(t)
	f.publish("svc", "0.1.0", nil, nil, map[string]string{"Makefile": "v1\n"})
	if err := f.installer(false).Install(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatal(err)
	}
	f.publish("svc", "0.2.0", nil, nil, map[string]string{"Makefile": "v2\n"})
	f.setPostUpdate("svc", `test -f network && echo ran >> hook.log`)
	update := func(skipHooks bool) (*Installer, bool, error) {
		in := f.installer(false)
		in.SkipHooks, in.Output = skipHooks, io.Discard
		changed, err := in.Update(context.Background(), Options{Name: "svc"})
		return in, changed, err
	}
	pending := func() string {
		m, err := manifest.Load(f.root)
		if err != nil {
			t.Fatal(err)
		}
		if v := m.Components["svc"].Version; v != "0.2.0" {
			t.Fatalf("version %s", v)
		}
		return m.Components["svc"].PendingHook
	}

	in, changed, err := update(false)
	if err == nil || changed || !strings.Contains(err.Error(), "run devkit update again") {
		t.Fatalf("the hook fails: changed=%v err=%v", changed, err)
	}
	if pending() != "post_update" || f.read("Makefile") != "v2\n" {
		t.Fatalf("pending %q, Makefile %q", pending(), f.read("Makefile"))
	}
	if len(in.LastNotes) != 1 {
		t.Errorf("the files changed, so what changed belongs to this run: %v", in.LastNotes)
	}
	// Still failing, and skipped on request: the note stays.
	if _, _, err := update(false); err == nil || pending() != "post_update" {
		t.Fatalf("second failure: err=%v pending=%q", err, pending())
	}
	if _, changed, err := update(true); err != nil || changed || pending() != "post_update" {
		t.Fatalf("--skip-hooks: changed=%v err=%v pending=%q", changed, err, pending())
	}
	// The cause is gone.
	f.write("network", "")
	if _, changed, err := update(false); err != nil || !changed || f.read("hook.log") != "ran\n" || pending() != "" {
		t.Fatalf("the third time it works: changed=%v err=%v log=%q pending=%q", changed, err, f.read("hook.log"), pending())
	}
	// And then it is up to date.
	if _, changed, err := update(false); err != nil || changed || f.read("hook.log") != "ran\n" {
		t.Fatalf("up to date: changed=%v err=%v log=%q", changed, err, f.read("hook.log"))
	}
}

// --skip-hooks asked for on an update is a choice, not a failure.
func TestSkippedHooksAreNotPending(t *testing.T) {
	f := newFixture(t)
	f.publish("svc", "0.1.0", nil, nil, map[string]string{"Makefile": "v1\n"})
	if err := f.installer(false).Install(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatal(err)
	}
	f.publish("svc", "0.2.0", nil, nil, map[string]string{"Makefile": "v2\n"})
	f.setPostUpdate("svc", "exit 1")
	if _, err := f.installer(false).Update(context.Background(), Options{Name: "svc"}); err != nil { // the fixture skips hooks
		t.Fatal(err)
	}
	if m, _ := manifest.Load(f.root); m.Components["svc"].PendingHook != "" {
		t.Errorf("pending: %q", m.Components["svc"].PendingHook)
	}
}

func TestUpdateRefusesRenderedPathEscapingRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFixture(t)
	outside := filepath.Join(filepath.Dir(f.root), "outside-"+filepath.Base(f.root))
	t.Cleanup(func() { os.RemoveAll(outside) })
	f.publish("svc", "0.1.0", nil, []registry.Var{{Name: "Service", Required: true}},
		map[string]string{"cmd/{{.Service}}/main.go.tmpl": "package main // {{.Service}}\n"})
	if err := f.installer(false).Install(context.Background(), Options{Name: "svc", Vars: map[string]string{"Service": "order"}}); err != nil {
		t.Fatal(err)
	}
	f.publish("svc", "0.2.0", nil, []registry.Var{{Name: "Service", Required: true}},
		map[string]string{"cmd/{{.Service}}/main.go.tmpl": "package main // {{.Service}} v2\n"})

	evil := "../../outside-" + filepath.Base(f.root)
	if _, err := f.installer(false).Update(context.Background(), Options{Name: "svc", Vars: map[string]string{"Service": evil}}); err == nil {
		t.Fatal("expected path-escape error")
	}
	if _, err := os.Stat(filepath.Join(outside, "main.go")); err == nil {
		t.Fatalf("wrote outside service root: %s", filepath.Join(outside, "main.go"))
	}
	if got := f.read("cmd/order/main.go"); got != "package main // order\n" {
		t.Fatalf("existing file disturbed: %q", got)
	}
}

func TestUpdateRefusesManifestKeyEscapingRoot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFixture(t)
	f.publish("svc", "0.1.0", nil, nil, map[string]string{"Makefile": "v1\n"})
	if err := f.installer(false).Install(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatal(err)
	}
	victim := filepath.Join(filepath.Dir(f.root), "victim-"+filepath.Base(f.root)+".txt")
	if err := os.WriteFile(victim, []byte("somebody else's file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(victim) })

	// Tamper manifest in memory and on disk.
	m, err := manifest.Load(f.root)
	if err != nil {
		t.Fatal(err)
	}
	m.Components["svc"].Files["../"+filepath.Base(victim)] = manifest.HashBytes([]byte("somebody else's file\n"))
	if err := m.Save(); err == nil {
		t.Fatal("expected Save to refuse escaping manifest key")
	}
	f.publish("svc", "0.2.0", nil, nil, map[string]string{"Makefile": "v2\n"})
	in := &Installer{Root: f.root, Source: registry.NewLocal(f.registry), Manifest: m, SkipHooks: true, Log: func(string, ...any) {}}
	if _, err := in.Update(context.Background(), Options{Name: "svc"}); err == nil {
		t.Fatal("expected Update to refuse escaping manifest key")
	}
	if _, serr := os.Stat(victim); serr != nil {
		t.Fatalf("victim outside service root was deleted: %v", serr)
	}
}

func TestNullComponentInManifestReturnsErrorWithoutPanic(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFixture(t)
	f.publish("svc", "0.1.0", nil, nil, map[string]string{"Makefile": "v1\n"})
	if err := os.WriteFile(manifest.FilePath(f.root), []byte(`{"schema":1,"components":{"svc":null}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := manifest.Load(f.root); err == nil {
		t.Fatal("expected manifest.Load to reject null component")
	}
	in := &Installer{Root: f.root, Source: registry.NewLocal(f.registry), Manifest: &manifest.Manifest{Schema: 1, Components: map[string]*manifest.Installed{"svc": nil}}, SkipHooks: true, Log: func(string, ...any) {}}
	if _, err := in.Update(context.Background(), Options{Name: "svc"}); err == nil {
		t.Fatal("expected Update to reject nil component without panic")
	}
}

func TestUpdateAppliesTemplateExecutableMode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFixture(t)
	f.publish("svc", "0.1.0", nil, nil, map[string]string{"scripts/run.sh": "#!/bin/sh\necho 1\n"})
	if err := f.installer(false).Install(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatal(err)
	}
	f.publish("svc", "0.2.0", nil, nil, map[string]string{"scripts/run.sh": "#!/bin/sh\necho 1\n"})
	if err := os.Chmod(filepath.Join(f.registry, "components", "svc", "files", "scripts", "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := f.installer(false).Update(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(f.root, "scripts", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm()&0o100 == 0 {
		t.Fatalf("expected executable mode on updated script, got %v", st.Mode().Perm())
	}
}

func TestHalfAppliedUpdateRecoversWithoutFalseConflict(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	f := newFixture(t)
	f.publish("svc", "0.1.0", nil, nil, map[string]string{"a.txt": "a1\n", "m.txt": "m1\n"})
	if err := f.installer(false).Install(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatal(err)
	}
	// Block m.txt by replacing it with a non-empty directory so the 1st update stops after writing a.txt.
	os.Remove(filepath.Join(f.root, "m.txt"))
	os.MkdirAll(filepath.Join(f.root, "m.txt", "blocker"), 0o755)
	f.publish("svc", "0.2.0", nil, nil, map[string]string{"a.txt": "a2\n", "m.txt": "m2\n"})
	if _, err := f.installer(false).Update(context.Background(), Options{Name: "svc"}); err == nil {
		t.Fatal("expected 1st update to fail on blocked m.txt")
	}

	// Remove the blocker and restore m.txt to v1; retrying must not treat a.txt ("a2\n") as user-modified.
	os.RemoveAll(filepath.Join(f.root, "m.txt"))
	f.write("m.txt", "m1\n")
	in := f.installer(false)
	if _, err := in.Update(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatalf("2nd update failed: %v", err)
	}
	if len(in.LastSkipped) > 0 || f.read("a.txt.new") != "<missing>" {
		t.Fatalf("devkit's own output misclassified as user-modified: skipped=%v", in.LastSkipped)
	}
	if f.read("a.txt") != "a2\n" || f.read("m.txt") != "m2\n" {
		t.Fatalf("unexpected file contents: a=%q m=%q", f.read("a.txt"), f.read("m.txt"))
	}
}

type stubVersionSource struct {
	index string
	dirs  map[string]string
}

func (s stubVersionSource) Index(context.Context) (*registry.Index, error) {
	return &registry.Index{Schema: 1, Components: map[string]registry.IndexEntry{"svc": {Version: s.index}}}, nil
}

func (s stubVersionSource) Fetch(_ context.Context, _, version string) (string, error) {
	return s.dirs[version], nil
}

func TestUpdateRefusesSilentDowngradeFromStaleIndex(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	mk := func(version, content string) string {
		dir := t.TempDir()
		b, _ := json.Marshal(registry.Component{Name: "svc", Version: version})
		os.WriteFile(filepath.Join(dir, "component.json"), b, 0o644)
		os.MkdirAll(filepath.Join(dir, "files"), 0o755)
		os.WriteFile(filepath.Join(dir, "files", "Makefile"), []byte(content), 0o644)
		return dir
	}
	src := stubVersionSource{index: "0.10.0", dirs: map[string]string{"0.9.0": mk("0.9.0", "old\n"), "0.10.0": mk("0.10.0", "new\n")}}
	root := t.TempDir()
	m := manifest.New(root)
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	in := &Installer{Root: root, Source: src, Manifest: m, SkipHooks: true, Log: func(string, ...any) {}}
	if err := in.Install(context.Background(), Options{Name: "svc"}); err != nil {
		t.Fatal(err)
	}
	src.index = "0.9.0"
	in.Source = src
	if out, err := in.Outdated(context.Background()); err != nil || len(out) != 0 {
		t.Errorf("stale index must not report installed newer version as outdated: out=%v err=%v", out, err)
	}
	changed, err := in.Update(context.Background(), Options{Name: "svc"})
	if err == nil || changed {
		t.Fatalf("expected downgrade refusal, got changed=%v err=%v", changed, err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "Makefile"))
	if string(b) != "new\n" || in.Manifest.Components["svc"].Version != "0.10.0" {
		t.Fatalf("service was downgraded: Makefile=%q version=%s", b, in.Manifest.Components["svc"].Version)
	}
	// Explicit --version is still honoured when requested deliberately.
	if changed, err := in.Update(context.Background(), Options{Name: "svc", Version: "0.9.0"}); err != nil || !changed {
		t.Fatalf("explicit --version downgrade failed: changed=%v err=%v", changed, err)
	}
}
