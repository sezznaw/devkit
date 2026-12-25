package manifest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidRelPath(t *testing.T) {
	for _, ok := range []string{"Makefile", "cmd/order/main.go", ".gitlab-ci.yml", "scripts/run.sh"} {
		if !ValidRelPath(ok) {
			t.Errorf("ValidRelPath(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", ".", "..", "../victim.txt", "cmd/../../outside/main.go", "cmd/../other/main.go", "/etc/passwd", "./Makefile", `cmd\order\main.go`} {
		if ValidRelPath(bad) {
			t.Errorf("ValidRelPath(%q) = true, want false", bad)
		}
	}
}

func TestLoadRejectsNullComponentAndEscapingKeys(t *testing.T) {
	root := t.TempDir()
	p := FilePath(root)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(p, []byte(`{"schema":1,"components":{"svc":null}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "null") {
		t.Fatalf("expected error on null component, got %v", err)
	}

	if err := os.WriteFile(p, []byte(`{"schema":1,"components":{"svc":{"version":"1.0.0","files":{"../outside.txt":"sha256:00"}}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(root); err == nil || !strings.Contains(err.Error(), "outside service root") {
		t.Fatalf("expected error on escaping manifest key, got %v", err)
	}
}

func TestSaveWritesAtomicallyEvenOverReadOnlyFile(t *testing.T) {
	root := t.TempDir()
	m := New(root)
	m.Components["svc"] = &Installed{Version: "1.0.0", Files: map[string]string{"Makefile": HashBytes([]byte("all:\n"))}}
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(FilePath(root), 0o444); err != nil {
		t.Fatal(err)
	}
	m.Components["svc"].Version = "1.1.0"
	if err := m.Save(); err != nil {
		t.Fatalf("Save over 0444 manifest failed: %v", err)
	}
	loaded, err := Load(root)
	if err != nil || loaded.Components["svc"].Version != "1.1.0" {
		t.Fatalf("loaded = %+v, err = %v", loaded, err)
	}
}
