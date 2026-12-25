package lint

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/devkit-infra/devkit/internal/registry"
	"github.com/devkit-infra/devkit/internal/workspace"
)

// IDLLockFile is written by `make gen`: the commit of the IDL checkout the
// service's generated code came from. CI builds against exactly that
// commit, so a build is reproducible and a colleague's IDL change does not
// slip into someone else's build. It is committed with the service.
const IDLLockFile = "idl.lock"

// idlScopePaths lists the IDL paths whose commits or tracked edits affect
// service: its own directory, shared common/ and errors/ definitions, and the
// project rules / signed registries (which CI reads at the locked commit).
func idlScopePaths(idlDir, service string) []string {
	seen := map[string]bool{}
	var paths []string
	add := func(p string) {
		p = strings.TrimLeft(filepath.ToSlash(strings.TrimSpace(p)), "/")
		if p == "" || p == "." || seen[p] {
			return
		}
		seen[p] = true
		paths = append(paths, p)
	}
	if service != "" {
		add(service + "/")
	}
	add("common/")
	add("errors/")
	add(workspace.RulesFile)
	add(registry.SigFile)
	if r, err := workspace.LoadProjectRules(idlDir); err == nil {
		if d := strings.Trim(strings.TrimSpace(r.Lint.ErrorsDir), "/"); d != "" {
			add(d + "/")
		}
		add(r.Lint.ErrorsFile)
		add(r.Lint.RedisKeys)
		add(r.Lint.VerifyPerms)
	}
	return paths
}

// checkIDLLock: idl.lock exists, matches the IDL checkout for paths affecting
// this service, has no tracked uncommitted edits in those paths, and the commit
// it names has been pushed (CI clones the IDL from the server; an unpushed
// commit fails there, far from the person who could fix it).
func checkIDLLock(root, idlDir, service string) []Finding {
	if _, err := os.Stat(filepath.Join(idlDir, ".git")); err != nil {
		return nil // not a checkout (CI's shallow clone has one; a plain copy does not)
	}
	lock, err := os.ReadFile(filepath.Join(root, IDLLockFile))
	if err != nil {
		return []Finding{{IDLLockFile, 0, "idl-lock", "missing: run make gen, which records the IDL commit the code was generated from; commit idl.lock with the service"}}
	}
	want := strings.TrimSpace(string(lock))
	head, err := git(idlDir, "rev-parse", "HEAD")
	if err != nil {
		return nil
	}
	paths := idlScopePaths(idlDir, service)
	var out []Finding
	if want != head {
		// Commits touching this service's IDL, shared common/errors, or the
		// project rules and ownership registries require refreshing idl.lock.
		logArgs := append([]string{"log", "--oneline", want + ".." + head, "--"}, paths...)
		changed, err := git(idlDir, logArgs...)
		if err != nil {
			out = append(out, Finding{IDLLockFile, 0, "idl-lock", fmt.Sprintf("names IDL commit %s, which the checkout does not know (checkout at %s): run make gen and commit idl.lock", short(want), short(head))})
		} else if strings.TrimSpace(changed) != "" {
			out = append(out, Finding{IDLLockFile, 0, "idl-lock", fmt.Sprintf("IDL definitions or project rules affecting %s changed after commit %s (checkout at %s): run make gen and commit idl.lock so the service and CI use the current IDL and registries", service, short(want), short(head))})
		}
	}
	statusArgs := append([]string{"status", "--porcelain", "-uno", "--"}, paths...)
	if dirty, _ := git(idlDir, statusArgs...); strings.TrimSpace(dirty) != "" {
		out = append(out, Finding{IDLLockFile, 0, "idl-lock", "the IDL checkout has uncommitted changes affecting this service or shared rules: commit and push the IDL first (the service's CI builds against the IDL on the server)"})
	}
	// CI's shallow clone cannot answer "is it pushed" (it only has the tip);
	// there the fetch of the locked commit already proved it.
	if shallow, _ := git(idlDir, "rev-parse", "--is-shallow-repository"); shallow == "true" {
		return out
	}
	if contains, _ := git(idlDir, "branch", "-r", "--contains", want); strings.TrimSpace(contains) == "" {
		out = append(out, Finding{IDLLockFile, 0, "idl-lock", fmt.Sprintf("IDL commit %s is not on the server yet: push the idl repository before pushing this service, or its CI cannot fetch the IDL", short(want))})
	}
	return out
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	b, err := cmd.Output()
	return strings.TrimSpace(string(b)), err
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}
