package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadFileIgnoresEnvOverridesOnSave(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DEVKIT_GITHUB_TOKEN", "ghp_transient_ci_secret")

	cfg, err := LoadFile()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GitHubToken != "" {
		t.Fatalf("LoadFile picked up DEVKIT_GITHUB_TOKEN: %q", cfg.GitHubToken)
	}
	if err := cfg.Set("module_prefix", "acme.com/shop"); err != nil {
		t.Fatal(err)
	}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}

	p, err := Path()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "ghp_transient_ci_secret") || strings.Contains(string(raw), "github_token") {
		t.Fatalf("transient DEVKIT_GITHUB_TOKEN leaked into config.yaml:\n%s", raw)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions on %s, got %o", filepath.Base(p), st.Mode().Perm())
	}

	// Effective Load() still applies DEVKIT_GITHUB_TOKEN in memory.
	eff, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if eff.GitHubToken != "ghp_transient_ci_secret" || eff.ModulePrefix != "acme.com/shop" {
		t.Fatalf("unexpected effective config: %+v", eff)
	}
}
