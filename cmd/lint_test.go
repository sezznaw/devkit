package cmd

import (
	"path/filepath"
	"strings"
	"testing"
)

// lintIn is `devkit lint` in dir: what it prints and how many findings.
func lintIn(t *testing.T, dir string) (out string, n int, err error) {
	t.Helper()
	t.Chdir(dir)
	out = capture(t, func() { n, err = runLint() })
	return out, n, err
}

// lintProject is a project directory with one RPC service, ser-x, that has
// one finding (rule tests), and an IDL checkout with rules of its own.
func lintProject(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	lintFlags.idl = ""
	project := t.TempDir()
	mustWrite(t, filepath.Join(project, "devkit.yaml"), "module_prefix: acme\n")
	mustWrite(t, filepath.Join(project, "ser-x", ".devkit", "manifest.json"), `{"schema":1,"components":{"kitex-service":{"version":"1.0.0","vars":{"Service":"ser-x"},"files":{}}}}`)
	mustWrite(t, filepath.Join(project, "ser-x", "handler", "handler.go"), "package handler\n")
	mustWrite(t, filepath.Join(project, "idl", "ser-x", "ser-x.thrift"), "service SerXService {\n}\n")
	return project
}

// The IDL repository has a devkit.yaml too: lint started inside it took it for
// the project, found no service there and crashed.
func TestLintInsideTheIDLRepository(t *testing.T) {
	project := lintProject(t)
	mustWrite(t, filepath.Join(project, "idl", "devkit.yaml"), "project:\n  module_prefix: acme\n")
	for _, dir := range []string{project, filepath.Join(project, "idl"), filepath.Join(project, "idl", "ser-x")} {
		out, _, err := lintIn(t, dir)
		if err != nil || !strings.Contains(out, "[tests]") {
			t.Errorf("in %s: err=%v\n%s", dir, err, out)
		}
	}
}

// A project directory without a service is an error that says where to go.
func TestLintWithoutServices(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	project := t.TempDir()
	mustWrite(t, filepath.Join(project, "devkit.yaml"), "module_prefix: acme\n")
	if _, _, err := lintIn(t, project); err == nil || !strings.Contains(err.Error(), "no devkit services found") {
		t.Errorf("err = %v", err)
	}
}

// ngs and ai do not work on an IDL repository as if it were the project.
func TestNoServiceAndNoPointersInTheIDLRepository(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	idl := filepath.Join(t.TempDir(), "shop-idl")
	mustWrite(t, filepath.Join(idl, "devkit.yaml"), "lint:\n  vendor_service: ser-vendor\n")
	mustWrite(t, filepath.Join(idl, "order", "order.thrift"), "")
	for _, dir := range []string{idl, filepath.Join(idl, "order")} {
		t.Chdir(dir)
		if err := runNew(t.Context(), rpcService, "pay"); err == nil || !strings.Contains(err.Error(), "is an IDL repository") {
			t.Errorf("ngs in %s: %v", dir, err)
		}
		if err := aiCmd.RunE(aiCmd, []string{"claude"}); err == nil || !strings.Contains(err.Error(), "is the IDL repository") {
			t.Errorf("ai in %s: %v", dir, err)
		}
	}
}
