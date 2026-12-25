package hosts

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeAndHostname(t *testing.T) {
	if got, err := Normalize("gitlab.example.com:8443/group"); err != nil || got != "https://gitlab.example.com:8443" {
		t.Fatalf("Normalize = %q, %v", got, err)
	}
	if h := Hostname("https://gitlab.example.com:8443"); h != "gitlab.example.com" {
		t.Fatalf("Hostname kept port: %q", h)
	}
	if _, err := Normalize("http://gitlab.example.com"); err == nil {
		t.Fatal("expected Normalize to reject non-loopback http://")
	}
	if got, err := Normalize("http://127.0.0.1:18080"); err != nil || got != "http://127.0.0.1:18080" {
		t.Fatalf("loopback http must stay allowed for local tests: %q, %v", got, err)
	}
}

func TestWriteNetrcReplacesMultilineStanzaAndTightensMode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	netrcPath := filepath.Join(home, ".netrc")

	initial := strings.Join([]string{
		"# Personal credentials",
		"machine git.other.example",
		"  login alice",
		"  password keep-other-secret",
		"",
		"machine gitlab.example.com",
		"  login oauth2",
		"  password old-leaked-token",
		"",
		"default login anon password guest",
		"",
		"macdef init",
		"binary",
		"",
	}, "\n")
	if err := os.WriteFile(netrcPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := WriteNetrc("https://gitlab.example.com:8443", "new-fresh-token")
	if err != nil {
		t.Fatal(err)
	}
	if p != netrcPath {
		t.Fatalf("path = %q, want %q", p, netrcPath)
	}
	st, err := os.Stat(netrcPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("expected ~/.netrc permissions tightened to 0600, got %o", st.Mode().Perm())
	}

	gotBytes, err := os.ReadFile(netrcPath)
	if err != nil {
		t.Fatal(err)
	}
	got := string(gotBytes)
	if strings.Contains(got, "old-leaked-token") {
		t.Fatalf("multiline old password remained in .netrc:\n%s", got)
	}
	if strings.Contains(got, ":8443") {
		t.Fatalf("port leaked into machine hostname:\n%s", got)
	}
	for _, want := range []string{
		"machine git.other.example",
		"keep-other-secret",
		"default login anon password guest",
		"macdef init",
		"machine gitlab.example.com login oauth2 password new-fresh-token",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in rewritten .netrc:\n%s", want, got)
		}
	}
}
