package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devkit-infra/devkit/internal/hosts"
)

// toolsRoots: one service per template, so a project with RPC services and
// gateways gets both kitex and hz installed.
func TestToolsRootsOnePerTemplate(t *testing.T) {
	dir := t.TempDir()
	mk := func(name, component string) string {
		root := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Join(root, ".devkit"), 0o755); err != nil {
			t.Fatal(err)
		}
		if component != "" {
			if err := os.WriteFile(filepath.Join(root, ".devkit", "manifest.json"), []byte(`{"schema":1,"components":{"`+component+`":{"version":"1.0.0"}}}`), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return root
	}
	roots := toolsRoots([]string{mk("ser-admin", "kitex-service"), mk("ser-api", "hertz-service"), mk("ser-member", "kitex-service"), mk("odd", "")})
	if len(roots) != 3 || filepath.Base(roots[0]) != "ser-admin" || filepath.Base(roots[1]) != "ser-api" || filepath.Base(roots[2]) != "odd" {
		t.Fatalf("roots: %v", roots)
	}
}

func fakeGitLabServer(t *testing.T, projects []map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/projects") {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(projects)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func makeBareRepo(t *testing.T, file string) string {
	t.Helper()
	work := t.TempDir()
	gitRun := func(dir string, args ...string) {
		c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "init.defaultBranch=main"}, args...)...)
		c.Dir = dir
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitRun(work, "init", "-q")
	mustWrite(t, filepath.Join(work, file), file+"\n")
	gitRun(work, "add", "-A")
	gitRun(work, "commit", "-q", "-m", "x")
	bare := filepath.Join(t.TempDir(), "r.git")
	gitRun(work, "clone", "-q", "--bare", work, bare)
	return bare
}

func saveTestHost(t *testing.T, rawURL string) {
	t.Helper()
	norm, err := hosts.Normalize(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	store, err := hosts.Load()
	if err != nil {
		t.Fatal(err)
	}
	store.Hosts[norm] = hosts.Host{Token: "glpat-test"}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
}

func TestPullRejectsDuplicateRepoNamesAcrossSubgroups(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := fakeGitLabServer(t, []map[string]any{
		{"id": 1, "path": "api", "path_with_namespace": "proj/backend/api", "http_url_to_repo": makeBareRepo(t, "backend.txt")},
		{"id": 2, "path": "api", "path_with_namespace": "proj/frontend/api", "http_url_to_repo": makeBareRepo(t, "frontend.txt")},
	})
	saveTestHost(t, srv.URL)
	dir := filepath.Join(t.TempDir(), "proj")
	pullFlags.gitlab, pullFlags.group, pullFlags.dir, pullFlags.noTools = srv.URL, "proj", dir, true
	pullCmd.SetContext(context.Background())
	err := pullCmd.RunE(pullCmd, []string{"proj"})
	if err == nil || !strings.Contains(err.Error(), "proj/backend/api") || !strings.Contains(err.Error(), "proj/frontend/api") {
		t.Fatalf("expected duplicate name error naming both full paths, got: %v", err)
	}
	if _, serr := os.Stat(filepath.Join(dir, "api")); serr == nil {
		t.Fatalf("must reject upfront before cloning into %s/api", dir)
	}
}

func TestPullVerifiesExistingCheckoutOrigin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	unrelated := makeBareRepo(t, "other.txt")
	expected := makeBareRepo(t, "expected.txt")
	srv := fakeGitLabServer(t, []map[string]any{
		{"id": 1, "path": "api", "path_with_namespace": "proj/api", "http_url_to_repo": expected},
	})
	saveTestHost(t, srv.URL)
	dir := filepath.Join(t.TempDir(), "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "clone", "-q", unrelated, filepath.Join(dir, "api")).CombinedOutput(); err != nil {
		t.Fatalf("seed clone: %v\n%s", err, out)
	}
	pullFlags.gitlab, pullFlags.group, pullFlags.dir, pullFlags.noTools = srv.URL, "proj", dir, true
	pullCmd.SetContext(context.Background())
	err := pullCmd.RunE(pullCmd, []string{"proj"})
	if err == nil || !strings.Contains(err.Error(), "origin") {
		t.Fatalf("expected origin mismatch error, got: %v", err)
	}
}

func TestPullContinuesAfterCloneFailureAndSetsUpWorkspace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := fakeGitLabServer(t, []map[string]any{
		{"id": 1, "path": "a-no-access", "path_with_namespace": "proj/a-no-access", "http_url_to_repo": filepath.Join(t.TempDir(), "missing.git")},
		{"id": 2, "path": "b-fine", "path_with_namespace": "proj/b-fine", "http_url_to_repo": makeBareRepo(t, "b.txt")},
	})
	saveTestHost(t, srv.URL)
	dir := filepath.Join(t.TempDir(), "proj")
	pullFlags.gitlab, pullFlags.group, pullFlags.dir, pullFlags.noTools = srv.URL, "proj", dir, true
	pullCmd.SetContext(context.Background())
	err := pullCmd.RunE(pullCmd, []string{"proj"})
	if err == nil || !strings.Contains(err.Error(), "proj/a-no-access") {
		t.Fatalf("expected non-zero error naming failing repo, got: %v", err)
	}
	if _, bErr := os.Stat(filepath.Join(dir, "b-fine", "b.txt")); bErr != nil {
		t.Errorf("b-fine was not cloned after a-no-access failed: %v", bErr)
	}
	if _, cfgErr := os.Stat(filepath.Join(dir, "devkit.yaml")); cfgErr != nil {
		t.Errorf("devkit.yaml was not written: %v", cfgErr)
	}
	store, _ := hosts.Load()
	if _, remembered := store.Projects["proj"]; !remembered {
		t.Error("project was not saved in hosts.yaml")
	}
}

func TestPullReusesSavedDirFromInsideSubdirectory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := fakeGitLabServer(t, []map[string]any{
		{"id": 1, "path": "ser-a", "path_with_namespace": "proj/ser-a", "http_url_to_repo": makeBareRepo(t, "a.txt")},
	})
	saveTestHost(t, srv.URL)
	parent := t.TempDir()
	t.Chdir(parent)
	pullFlags.gitlab, pullFlags.group, pullFlags.dir, pullFlags.noTools = "", "", "", true
	pullCmd.SetContext(context.Background())
	if err := pullCmd.RunE(pullCmd, []string{"proj"}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(filepath.Join(parent, "proj", "ser-a"))
	if err := pullCmd.RunE(pullCmd, []string{"proj"}); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(parent, "proj", "ser-a", "proj")
	if _, err := os.Stat(nested); err == nil {
		t.Fatalf("second pull nested project inside service directory: %s", nested)
	}
}

func TestSameRepoOriginNormalizesHTTPSAndSSH(t *testing.T) {
	if !sameRepoOrigin("git@gitlab.example.com:shop/backend/ser-a.git", "https://gitlab.example.com/shop/backend/ser-a.git") {
		t.Error("SSH and HTTPS URLs of the same GitLab repo must match")
	}
	if sameRepoOrigin("https://gitlab.example.com/shop/backend/api.git", "https://gitlab.example.com/shop/frontend/api.git") {
		t.Error("different subgroup repos must not match")
	}
}
