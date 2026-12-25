package lint

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devkit-infra/devkit/internal/manifest"
)

// checkCommonVersion: the common library's version in go.mod is the team's
// (the template decides it; devkit update moves it), and is not redirected by
// a replace directive in go.mod. A `go get -u`, a hand edit or a replace that
// points it at another module/version makes this service build against a
// library the others do not have.
func checkCommonVersion(root string, m *manifest.Manifest) []Finding {
	module, want := "", ""
	for _, c := range m.Components {
		if v := c.Vars["CommonModule"]; v != "" {
			module = v
		}
		if v := c.Vars["CommonVersion"]; v != "" {
			want = v
		}
	}
	if module == "" || want == "" {
		return nil
	}
	var out []Finding
	goModPath := filepath.Join(root, "go.mod")
	have, line := goModRequire(goModPath, module)
	if have != "" && have != want {
		out = append(out, Finding{"go.mod", line, "common-version", "the common library " + module + " is " + have + " here but the team's version is " + want + ": do not go get or edit it by hand, run devkit update (the template moves every service together)"})
	}
	if target, rline := goModReplace(goModPath, module); target != "" {
		out = append(out, Finding{"go.mod", rline, "common-version", "go.mod replaces " + module + " with " + target + ": remove the replace directive so CI and every machine build against the team's " + want + " (go.work already points local builds at kit-common/)"})
	}
	return out
}

// goModRequire returns the version go.mod requires for module and the line
// it is on; "" when the module is not required.
func goModRequire(path, module string) (string, int) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0
	}
	for i, raw := range strings.Split(string(data), "\n") {
		line := stripLineComment(raw)
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "require "))
		if len(fields) >= 2 && fields[0] == module {
			return fields[1], i + 1
		}
	}
	return "", 0
}

// goModReplace returns the replacement target and 1-based line number if go.mod
// has a `replace` directive for module; "" when it is not replaced.
func goModReplace(path, module string) (string, int) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0
	}
	inReplaceBlock := false
	for i, raw := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(stripLineComment(raw))
		if t == "" {
			continue
		}
		if inReplaceBlock && strings.HasPrefix(t, ")") {
			inReplaceBlock = false
			continue
		}
		if strings.HasPrefix(t, "replace") {
			rest := strings.TrimSpace(strings.TrimPrefix(t, "replace"))
			if strings.HasPrefix(rest, "(") {
				inReplaceBlock = true
				rest = strings.TrimSpace(strings.TrimPrefix(rest, "("))
				if rest == "" {
					continue
				}
			}
			t = rest
		} else if !inReplaceBlock {
			continue
		}
		lhs, rhs, ok := strings.Cut(t, "=>")
		if !ok {
			continue
		}
		fields := strings.Fields(lhs)
		if len(fields) >= 1 && fields[0] == module {
			return strings.Join(strings.Fields(rhs), " "), i + 1
		}
	}
	return "", 0
}

// checkCommonCheckout: the project's kit-common/ checkout is what go.work
// makes every local build use; an uncommitted change there makes "works
// on my machine" differ from CI, which builds against go.mod.
func checkCommonCheckout(projectDir string) []Finding {
	if projectDir == "" {
		return nil
	}
	dir := filepath.Join(projectDir, "kit-common")
	if st, err := os.Stat(filepath.Join(dir, ".git")); err != nil || !st.IsDir() {
		return nil
	}
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain", "-uno").Output()
	if err == nil && strings.TrimSpace(string(out)) != "" {
		files := strings.Split(strings.TrimSpace(string(out)), "\n")
		first := strings.TrimSpace(files[0])
		if i := strings.IndexByte(first, ' '); i > 0 {
			first = strings.TrimSpace(first[i:])
		}
		more := ""
		if len(files) > 1 {
			more = " and " + itoa(len(files)-1) + " more"
		}
		return []Finding{{"kit-common/" + first, 0, "common-checkout", "the project's kit-common/ checkout has local changes (" + first + more + "); go.work makes your build use them while CI builds against the released version. Change the framework in its own repository and release it, then devkit update; `git -C kit-common checkout .` discards the edit"}}
	}
	if remotes, rerr := exec.Command("git", "-C", dir, "remote").Output(); rerr == nil && strings.TrimSpace(string(remotes)) != "" {
		tags, terr := exec.Command("git", "-C", dir, "tag", "--contains", "HEAD").Output()
		rbr, berr := exec.Command("git", "-C", dir, "branch", "-r", "--contains", "HEAD").Output()
		if terr == nil && berr == nil && strings.TrimSpace(string(tags)) == "" && strings.TrimSpace(string(rbr)) == "" {
			head, _ := exec.Command("git", "-C", dir, "rev-parse", "--short", "HEAD").Output()
			return []Finding{{"kit-common/go.mod", 0, "common-checkout", "the project's kit-common/ checkout has local commit(s) at " + strings.TrimSpace(string(head)) + " not on any tag or remote branch; go.work makes your build use them while CI builds against the released version. Push and release the framework in its own repository, then run devkit update"}}
		}
	}
	return nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	return s
}
