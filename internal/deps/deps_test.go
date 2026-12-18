package deps

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoVersionParsing(t *testing.T) {
	m := goVersionRe.FindStringSubmatch("go version go1.27.1 darwin/arm64")
	if m == nil || m[1] != "1" || m[2] != "27" || m[3] != "1" {
		t.Fatalf("parse failed: %v", m)
	}
	// A release candidate has no patch number; the minor is still read.
	m = goVersionRe.FindStringSubmatch("go version go1.28rc1 linux/amd64")
	if m == nil || m[2] != "28" || m[3] != "" {
		t.Fatalf("release candidate: %v", m)
	}
}

// The newest patch release of the installed minor version is what counts: a
// newer minor is the team's decision (GoVersion in the templates), not a fix.
func TestNewestPatch(t *testing.T) {
	supported := []string{"1.27.5", "1.26.12"}
	for _, c := range []struct {
		installed, newest string
		unsupported       bool
	}{
		{"1.26.8", "1.26.12", false},
		{"1.26.12", "", false},
		{"1.26", "1.26.12", false}, // go1.26 is 1.26.0
		{"1.27.5", "", false},
		{"1.27.1", "1.27.5", false},
		{"1.25.9", "", true},  // older than everything go.dev maintains
		{"1.28.0", "", false}, // newer than the list: nothing to say
	} {
		got := newestPatch(c.installed, supported)
		if got.Newest != c.newest || got.Unsupported != c.unsupported {
			t.Errorf("newestPatch(%s) = newest %q unsupported %v, want %q %v", c.installed, got.Newest, got.Unsupported, c.newest, c.unsupported)
		}
	}
	if got := newestPatch("1.26.8", nil); got.Newest != "" || got.Unsupported {
		t.Errorf("without a list nothing can be said: %+v", got)
	}
}

// CheckGoPatch reads go.dev's list; unstable entries (release candidates) are
// not something to tell a developer to move to.
func TestCheckGoPatchAsksGoDev(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"version":"go1.99rc1","stable":false},{"version":"go1.98.7","stable":true},{"version":"go1.97.9","stable":true}]`))
	}))
	defer srv.Close()
	old := goDownloadsURL
	goDownloadsURL = srv.URL
	defer func() { goDownloadsURL = old }()

	got, err := CheckGoPatch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Installed == "" {
		t.Skip("no released Go on PATH")
	}
	if len(got.Supported) != 2 || got.Supported[0] != "1.98.7" {
		t.Fatalf("supported = %v, the release candidate must not be in it", got.Supported)
	}
	// Whatever Go runs this test is older than 1.97, the oldest the fake server maintains.
	if !got.Unsupported || got.Newest != "" {
		t.Fatalf("%+v: want unsupported, no newer patch", got)
	}

	// go.dev out of reach is an error for the caller to mention, not a finding.
	srv.Close()
	if got, err := CheckGoPatch(context.Background()); err == nil || got.Newest != "" || got.Unsupported {
		t.Fatalf("unreachable: %+v, %v", got, err)
	}
}

func TestPrependPathIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", "/usr/bin")
	prependPath(dir)
	prependPath(dir)
	if got := os.Getenv("PATH"); got != dir+string(os.PathListSeparator)+"/usr/bin" {
		t.Fatalf("PATH = %q", got)
	}
	prependPath(filepath.Join(dir, "missing"))
	if strings.Contains(os.Getenv("PATH"), "missing") {
		t.Fatal("non-existent dirs must not be added")
	}
}

func TestCheckReportsGit(t *testing.T) {
	st := Check(context.Background(), Want{})
	if st[0].Name != "git" || (st[0].Missing && st[0].Hint == "") {
		t.Fatalf("git status: %+v", st[0])
	}
}

func TestSameVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"v0.16.3", "v0.16.3", true}, {"0.4.5", "v0.4.5", true}, {" v0.4.5\n", "0.4.5", true}, {"v0.16.2", "v0.16.3", false}, {"", "v1", false}} {
		if got := SameVersion(c.a, c.b); got != c.want {
			t.Errorf("SameVersion(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestEnvLineGuardsAgainstDuplicates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	got := envLine(filepath.Join(home, ".local", "bin"))
	want := `case ":$PATH:" in *":$HOME/.local/bin:"*) ;; *) export PATH="$HOME/.local/bin:$PATH" ;; esac` + "\n"
	if got != want {
		t.Fatalf("envLine = %q, want %q", got, want)
	}
	if got := envLine("/opt/tools/bin"); !strings.Contains(got, `export PATH="/opt/tools/bin:$PATH"`) {
		t.Fatalf("envLine outside HOME = %q", got)
	}
}

func TestWriteEnvFileListsDevkitGo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GOBIN", filepath.Join(home, "go", "bin"))
	if err := os.MkdirAll(filepath.Join(home, ".devkit", "go", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeEnvFile(context.Background()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, ".devkit", "env"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`"$HOME/.devkit/go/bin:$PATH"`, `"$HOME/go/bin:$PATH"`} {
		if !strings.Contains(s, want) {
			t.Errorf("env file lacks %s:\n%s", want, s)
		}
	}
	if strings.Count(s, "export PATH=") != 2 {
		t.Errorf("env file should name exactly the two tool dirs:\n%s", s)
	}
}

func TestEnsureProfileAppendsOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", "")
	t.Setenv("SHELL", "/bin/zsh")
	for i := 0; i < 2; i++ {
		profile, added, err := ensureProfile()
		if err != nil {
			t.Fatal(err)
		}
		if profile != filepath.Join(home, ".zshrc") {
			t.Fatalf("profile = %q", profile)
		}
		if added != (i == 0) {
			t.Fatalf("run %d: added = %v", i, added)
		}
	}
	b, _ := os.ReadFile(filepath.Join(home, ".zshrc"))
	if strings.Count(string(b), `. "$HOME/.devkit/env"`) != 1 {
		t.Fatalf(".zshrc:\n%s", b)
	}
	// A line the user wrote by hand (the old README's `source ...`) counts too.
	t.Setenv("SHELL", "/bin/bash")
	bashrc := filepath.Join(home, ".bash_profile") // darwin; see profilePath
	if profilePath() != bashrc && profilePath() != filepath.Join(home, ".bashrc") {
		t.Fatalf("bash profile = %q", profilePath())
	}
	if err := os.WriteFile(profilePath(), []byte("source \"$HOME/.devkit/env\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, added, _ := ensureProfile(); added {
		t.Fatal("must not append when the profile already sources the env file")
	}
	// Unknown shell: no file is touched, the hint stays manual.
	t.Setenv("SHELL", "/usr/local/bin/fish")
	if p, added, _ := ensureProfile(); p != "" || added {
		t.Fatalf("fish: profile %q added %v", p, added)
	}
	if hint := PathHint([]Status{{Installed: true}}); !strings.Contains(hint, "echo") {
		t.Fatalf("hint for unknown shell should stay manual: %q", hint)
	}
	t.Setenv("SHELL", "/bin/zsh")
	if hint := PathHint([]Status{{Installed: true}}); !strings.Contains(hint, "~/.zshrc") || strings.Contains(hint, "echo") {
		t.Fatalf("hint when the profile is done: %q", hint)
	}
	if PathHint([]Status{{Installed: false}}) != "" {
		t.Fatal("no hint when nothing was installed")
	}
}
