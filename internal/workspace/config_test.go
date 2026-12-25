package workspace

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestFindAndLoadConfig(t *testing.T) {
	ws := t.TempDir()
	if Find(ws) != "" {
		t.Fatal("no config expected yet")
	}
	if err := SaveConfig(ws, &Config{ModulePrefix: "x.com/a", IdlRepo: "a/idl", Vars: map[string]string{"NacosAddr": "n:1"}}); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(ws, "svc", "cmd")
	os.MkdirAll(nested, 0o755)
	if got := Find(nested); got != ws {
		t.Fatalf("Find = %q, want %q", got, ws)
	}
	cfg, err := LoadConfig(ws)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModulePrefix != "x.com/a" || cfg.IdlRepo != "a/idl" || cfg.Vars["NacosAddr"] != "n:1" {
		t.Errorf("loaded %+v", cfg)
	}
	empty, err := LoadConfig(t.TempDir())
	if err != nil || empty.ModulePrefix != "" {
		t.Errorf("missing file must give empty config, got %+v %v", empty, err)
	}
}

func TestLoadConfigFallsBackToSharedProjectAndCheckConfig(t *testing.T) {
	proj := t.TempDir()
	if err := os.MkdirAll(filepath.Join(proj, IDLDir), 0o755); err != nil {
		t.Fatal(err)
	}
	shared := "project:\n  module_prefix: acme.com/shop\n  go_private: true\n  takeover_ssh: takeover@10.0.0.5\n  vars:\n    LocalMySQLDB: shop\n    NacosAddr: 127.0.0.1:8848\n"
	if err := os.WriteFile(filepath.Join(proj, IDLDir, RulesFile), []byte(shared), 0o644); err != nil {
		t.Fatal(err)
	}
	// Personal devkit.yaml written before takeover_ssh existed in idl/devkit.yaml:
	personal := "idl_repo: https://gitlab.example.com/shop/idl.git\nvars:\n  NacosAddr: 127.0.0.1:18848\n"
	if err := os.WriteFile(filepath.Join(proj, ConfigFile), []byte(personal), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckConfig(proj); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	cfg, err := LoadConfig(proj)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ModulePrefix != "acme.com/shop" || !cfg.GoPrivate || cfg.TakeoverSSH != "takeover@10.0.0.5" {
		t.Errorf("shared project fallback did not apply: %+v", cfg)
	}
	if cfg.Vars["LocalMySQLDB"] != "shop" || cfg.Vars["NacosAddr"] != "127.0.0.1:18848" {
		t.Errorf("vars merge wrong: %+v", cfg.Vars)
	}

	if err := os.WriteFile(filepath.Join(proj, ConfigFile), []byte("module-prefix: typo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CheckConfig(proj); err == nil {
		t.Error("expected CheckConfig to reject misspelled module-prefix")
	}
}

// The IDL repository keeps the project's rules in a devkit.yaml of its own; the
// project directory is the one around it.
func TestFindSkipsTheIDLRepository(t *testing.T) {
	write := func(path, text string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return filepath.Dir(path)
	}
	project := write(filepath.Join(t.TempDir(), "shop", ConfigFile), "module_prefix: shop\n")
	service := write(filepath.Join(project, "order", "go.mod"), "")
	below := write(filepath.Join(project, IDLDir, "order", "order.thrift"), "")
	idl := filepath.Dir(below)
	alone := write(filepath.Join(t.TempDir(), "shop-idl", ConfigFile), "project:\n  module_prefix: shop\n")
	fresh := write(filepath.Join(t.TempDir(), "new", ConfigFile), "module_prefix: \"\"\nidl_repo: \"\"\n")

	for _, rules := range []string{
		"", // a local idl/ has no devkit.yaml
		"lint:\n  vendor_service: ser-vendor\n",
		"project:\n  module_prefix: shop\n",
		"# nothing switched on yet\n",
		"lint: [broken\n",
	} {
		wantIDL := ""
		if rules != "" {
			write(filepath.Join(idl, RulesFile), rules)
			wantIDL = idl
		}
		for _, c := range []struct{ in, project, idl string }{
			{project, project, ""},
			{service, project, ""},
			{idl, project, wantIDL},
			{below, project, wantIDL},
		} {
			if got := Find(c.in); got != c.project {
				t.Errorf("rules %q: Find(%s) = %q, want %q", rules, c.in, got, c.project)
			}
			if got := FindIDL(c.in); got != c.idl {
				t.Errorf("rules %q: FindIDL(%s) = %q, want %q", rules, c.in, got, c.idl)
			}
		}
	}
	// Checked out on its own there is no project around it; a project that has
	// no idl/ yet is still a project.
	if Find(alone) != "" || FindIDL(alone) != alone {
		t.Errorf("an IDL repository on its own: project %q, idl %q", Find(alone), FindIDL(alone))
	}
	if Find(fresh) != fresh || FindIDL(fresh) != "" {
		t.Errorf("a project without idl/: project %q, idl %q", Find(fresh), FindIDL(fresh))
	}
}

func TestWriteTemplateIsLoadableAndPrefilled(t *testing.T) {
	dir := t.TempDir()
	if err := WriteTemplate(dir, &Config{IdlRepo: "devkit-infra/shop-idl", CommonRepo: "someone/fork"}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("template must be valid YAML: %v", err)
	}
	if cfg.ModulePrefix != "" || cfg.IdlRepo != "devkit-infra/shop-idl" || cfg.GoPrivate {
		t.Errorf("unexpected template values: %+v", cfg)
	}
	// The common library is fixed; the template must not offer it as a setting.
	raw, _ := os.ReadFile(filepath.Join(dir, ConfigFile))
	if strings.Contains(string(raw), "common_repo") || cfg.CommonRepo != "" {
		t.Errorf("template must not mention common_repo:\n%s", raw)
	}
}

// The owner could not read devkit.yaml while the two languages ran into each
// other: an English comment line never touches a Chinese one, and no line
// carries an English sentence followed by Chinese.
func TestTemplateKeepsTheLanguagesApart(t *testing.T) {
	dir := t.TempDir()
	if err := WriteTemplate(dir, &Config{}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, ConfigFile))
	if err != nil {
		t.Fatal(err)
	}
	isCJK := func(r rune) bool {
		return (r >= 0x3000 && r <= 0x303f) || (r >= 0x4e00 && r <= 0x9fff) || (r >= 0xff00 && r <= 0xffef)
	}
	commentedKey := regexp.MustCompile(`^#\s{0,3}[A-Za-z_]+:(\s|$)`)
	words := regexp.MustCompile(`[A-Za-z]{2,}`)
	kind := func(line string) string {
		s := strings.TrimSpace(line)
		switch {
		case !strings.HasPrefix(s, "#"):
			return "none"
		case strings.Trim(s, "#-= ") == "":
			return "blank"
		case strings.IndexFunc(s, isCJK) >= 0:
			return "zh"
		case commentedKey.MatchString(s):
			return "key"
		}
		// An example (a URL, a path, a command) reads the same in both
		// languages; English is a line with a few plain words in it.
		plain := 0
		for _, w := range strings.Fields(strings.TrimLeft(s, "# ")) {
			if !strings.ContainsAny(w, "./:=_$<>{}\"`-") && words.MatchString(w) {
				plain++
			}
		}
		if plain < 3 {
			return "example"
		}
		return "en"
	}
	lines := strings.Split(string(data), "\n")
	for i, l := range lines {
		if i > 0 {
			a, b := kind(lines[i-1]), kind(l)
			if (a == "en" && b == "zh") || (a == "zh" && b == "en") {
				t.Errorf("line %d: the English and the Chinese comment touch:\n%s\n%s", i+1, lines[i-1], l)
			}
		}
		if at := strings.IndexFunc(l, isCJK); at > 0 {
			before := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l[:at]), "# "))
			if len(words.FindAllString(before, -1)) >= 4 && strings.ContainsAny(before[len(before)-1:], ".:;)") {
				t.Errorf("line %d: English and Chinese on one line:\n%s", i+1, l)
			}
		}
	}
}
