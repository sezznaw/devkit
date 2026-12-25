package deps

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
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

type noopReporter struct{}

func (noopReporter) Log(string, ...any)                                {}
func (noopReporter) Writer() io.Writer                                 { return io.Discard }
func (noopReporter) Progress(r io.Reader, _ int64, _ string) io.Reader { return r }

func buildFakeGoTarGz(t *testing.T, script string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	binName := "go/bin/go"
	if runtime.GOOS == "windows" {
		binName = "go/bin/go.exe"
	}
	hdr := &tar.Header{
		Name: binName,
		Mode: 0o755,
		Size: int64(len(script)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(script)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestInstallGoVerifiesSHA256AndStagesAtomically(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake go binary requires unix")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	origPath := os.Getenv("PATH")
	t.Cleanup(func() { os.Setenv("PATH", origPath) })

	goodTar, goodSHA := buildFakeGoTarGz(t, "#!/bin/sh\necho 'go version go1.26.12 "+runtime.GOOS+"/"+runtime.GOARCH+"'\n")
	brokenTar, brokenSHA := buildFakeGoTarGz(t, "#!/bin/sh\nexit 1\n")
	filename := fmt.Sprintf("go1.26.12.%s-%s.tar.gz", runtime.GOOS, runtime.GOARCH)

	var serveSHA string
	var serveTar []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/dl/":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `[{"version":"go1.26.12","stable":true,"files":[{"filename":%q,"os":%q,"arch":%q,"kind":"archive","size":%d,"sha256":%q}]}]`,
				filename, runtime.GOOS, runtime.GOARCH, len(serveTar), serveSHA)
		case "/dl/" + filename:
			_, _ = w.Write(serveTar)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldList, oldBase := goDownloadsURL, goDownloadBaseURL
	goDownloadsURL = srv.URL + "/dl/?mode=json"
	goDownloadBaseURL = srv.URL + "/dl/"
	defer func() {
		goDownloadsURL = oldList
		goDownloadBaseURL = oldBase
	}()

	// 1. Mismatched SHA-256 must fail without creating ~/.devkit/go.
	serveTar = goodTar
	serveSHA = strings.Repeat("0", 64)
	if err := installGo(context.Background(), noopReporter{}); err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".devkit", "go")); err == nil {
		t.Fatal("~/.devkit/go should not exist after checksum mismatch")
	}

	// 2. Broken `go version` binary inside valid archive must fail before ~/.devkit/go is put in place.
	serveTar = brokenTar
	serveSHA = brokenSHA
	if err := installGo(context.Background(), noopReporter{}); err == nil {
		t.Fatal("expected broken extracted Go binary to be rejected")
	}
	if _, err := os.Stat(filepath.Join(home, ".devkit", "go")); err == nil {
		t.Fatal("~/.devkit/go should not exist after failed verification")
	}

	// 3. Valid archive and matching SHA-256 installs cleanly into ~/.devkit/go.
	serveTar = goodTar
	serveSHA = goodSHA
	if err := installGo(context.Background(), noopReporter{}); err != nil {
		t.Fatalf("installGo failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".devkit", "go", "bin", "go")); err != nil {
		t.Fatalf("installed go binary missing: %v", err)
	}
}
