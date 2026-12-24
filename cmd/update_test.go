package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// localRegistry is a registry checkout with one component, "svc", at version,
// and makes devkit use it.
func localRegistry(t *testing.T, version, componentJSON string, files map[string]string) string {
	t.Helper()
	dir := os.Getenv("DEVKIT_REGISTRY_DIR")
	if dir == "" {
		dir = t.TempDir()
		t.Setenv("DEVKIT_REGISTRY_DIR", dir)
	}
	mustWrite(t, filepath.Join(dir, "registry.json"), `{"schema":1,"components":{"svc":{"version":"`+version+`"}}}`)
	mustWrite(t, filepath.Join(dir, "components", "svc", "component.json"), `{"name":"svc","version":"`+version+`"`+componentJSON+`}`)
	for rel, text := range files {
		mustWrite(t, filepath.Join(dir, "components", "svc", "files", rel), text)
	}
	return dir
}

// runUpdate is `devkit update` in dir.
func runUpdate(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	t.Chdir(dir)
	var err error
	out := capture(t, func() {
		updateCmd.SetContext(context.Background())
		err = updateCmd.RunE(updateCmd, args)
	})
	return out, err
}

// An update that fails leaves the framework's files read-only, as it found
// them: the lock used to be put back only at the end of a run that worked.
func TestUpdateLocksAgainWhenItFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("DEVKIT_REGISTRY_DIR", "")
	project := t.TempDir()
	mustWrite(t, filepath.Join(project, "devkit.yaml"), "module_prefix: x\n")
	svc := filepath.Join(project, "ser-a")
	mustWrite(t, filepath.Join(svc, ".devkit", "manifest.json"), `{"schema":1,"components":{"svc":{"version":"0.1.0","files":{}}}}`)
	localRegistry(t, "0.2.0", `,"hooks":{"post_update":["test -f network"]}`, map[string]string{"Makefile": "all:\n"})
	writable := func() bool {
		st, err := os.Stat(filepath.Join(svc, "Makefile"))
		if err != nil {
			t.Fatal(err)
		}
		return st.Mode().Perm()&0o200 != 0
	}

	if _, err := runUpdate(t, svc); err == nil || writable() {
		t.Fatalf("err=%v, Makefile writable=%v", err, writable())
	}
	updateFlags.check = true
	out, err := runUpdate(t, svc)
	updateFlags.check = false
	if err != nil || !strings.Contains(out, "did not finish") || strings.Contains(out, "up to date") {
		t.Errorf("--check must not call it up to date (%v):\n%s", err, out)
	}

	// The project's update runs the hook again and counts the service as updated.
	mustWrite(t, filepath.Join(svc, "network"), "")
	out, err = runUpdate(t, project)
	if err != nil || !strings.Contains(out, "1 updated") || writable() {
		t.Fatalf("err=%v writable=%v\n%s", err, writable(), out)
	}
}
