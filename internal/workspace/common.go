package workspace

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// CommonDir is the directory of a project that holds the checkout of the
// shared library. It is not "common": a project has a common of its own, and
// that name is the project's to use.
const CommonDir = "kit-common"

// LibDir is the project's own shared Go module, <project>/lib, when it has one.
const LibDir = "lib"

// legacyCommonDir is where the checkout was until devkit 0.2.1.
const legacyCommonDir = "common"

// legacyCommonRepo is the personal repository slug used before moving to the
// devkit-infra GitHub organisation.
const legacyCommonRepo = "sezznaw/devkit-common"

// MigrateCommonDir renames <project>/common to <project>/kit-common when it is
// the checkout of the shared library that an earlier devkit put there. A
// rename keeps everything in it, local changes included. A common/ that is
// anything else, the project's own code for one, is not touched, and neither
// is anything when kit-common/ already exists.
func MigrateCommonDir(ctx context.Context, project, url string) (moved bool, err error) {
	if !IsLegacyCommon(ctx, project, url) {
		return false, nil
	}
	if err := os.Rename(filepath.Join(project, legacyCommonDir), filepath.Join(project, CommonDir)); err != nil {
		return false, fmt.Errorf("%s/ is the shared library under its old name and could not be renamed to %s/: %v", legacyCommonDir, CommonDir, err)
	}
	return true, nil
}

// IsLegacyCommon reports whether <project>/common is the checkout of the
// shared library (a clone of url) and <project>/kit-common does not exist yet.
func IsLegacyCommon(ctx context.Context, project, url string) bool {
	if _, err := os.Stat(filepath.Join(project, CommonDir)); err == nil {
		return false
	}
	old := filepath.Join(project, legacyCommonDir)
	if _, err := os.Stat(filepath.Join(old, ".git")); err != nil {
		return false
	}
	out, err := git(ctx, old, "", "remote", "get-url", "origin")
	if err != nil {
		return false
	}
	cur := strings.TrimSpace(out)
	return sameRepo(cur, url) || (sameRepo(url, DefaultCommonRepo) && sameRepo(cur, legacyCommonRepo))
}

// sameRepo compares two addresses of a repository by owner and name, so that
// https and ssh forms, a trailing .git and letter case do not matter.
func sameRepo(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToLower(strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(s), "/"), ".git"))
		parts := strings.Split(strings.ReplaceAll(s, ":", "/"), "/")
		if len(parts) < 2 {
			return s
		}
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return a != "" && norm(a) == norm(b)
}

// CommonState describes the project's checkout of the common library.
type CommonState struct {
	Dir      string
	Version  string // what HEAD is: a tag name, or a short commit
	Dirty    bool   // uncommitted tracked changes in the checkout
	Unpushed bool   // HEAD has commits not reachable from any tag or remote branch
	Want     string // the team's version
}

// InLine reports whether the checkout is exactly the team's version.
func (s CommonState) InLine() bool { return !s.Dirty && !s.Unpushed && s.Version == s.Want }

// SyncCommon makes dir (<project>/kit-common) a checkout of the common library at the
// team's version (a tag), cloning or fetching as needed.
//
// Together with go.work this is what lets "go to definition" land in the
// project's own kit-common/ directory while builds stay identical to CI: the
// directory holds exactly the released version the services pin, not whatever
// main happens to be.
//
// A checkout with local tracked changes or unpushed local commits is left
// alone, because devkit never discards someone's work; the caller is told
// through the returned state so it can warn that builds on this machine now
// differ from everyone else's.
func SyncCommon(ctx context.Context, dir, url, version, token, tokenHost string, log func(string, ...any)) (CommonState, error) {
	st := CommonState{Dir: dir, Want: version}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		if out, rerr := git(ctx, dir, "", "remote", "get-url", "origin"); rerr == nil {
			cur := strings.TrimSpace(out)
			if sameRepo(url, DefaultCommonRepo) && sameRepo(cur, legacyCommonRepo) && !sameRepo(cur, url) {
				_, _ = git(ctx, dir, "", "remote", "set-url", "origin", url)
			}
		}
	}
	if err := EnsureRepo(ctx, dir, url, token, tokenHost, func(string, ...any) {}); err != nil {
		return st, err
	}
	if out, err := git(ctx, dir, "", "fetch", "--quiet", "--tags", "origin"); err != nil {
		log("warning: could not fetch %s (%v): %s", dir, err, strings.TrimSpace(out))
	}
	st = CommonStatus(ctx, dir, version)
	switch {
	case st.Dirty || st.Unpushed:
		return st, nil
	case st.Version == version:
		log("%s/ is at %s", CommonDir, version)
		return st, nil
	}
	if out, err := git(ctx, dir, "", "checkout", "--quiet", "--detach", version); err != nil {
		return st, fmt.Errorf("%s/: cannot check out %s: %v: %s", CommonDir, version, err, strings.TrimSpace(out))
	}
	log("%s/ %s -> %s", CommonDir, st.Version, version)
	return CommonStatus(ctx, dir, version), nil
}

// CommonStatus inspects a checkout without changing it. Untracked files such
// as .DS_Store do not count as dirty; unreferenced commits on a detached HEAD
// set Unpushed so checkout will not orphan them into the reflog.
func CommonStatus(ctx context.Context, dir, want string) CommonState {
	st := CommonState{Dir: dir, Want: want}
	if out, err := git(ctx, dir, "", "status", "--porcelain", "-uno"); err == nil && strings.TrimSpace(out) != "" {
		st.Dirty = true
	}
	if out, err := git(ctx, dir, "", "describe", "--tags", "--exact-match", "HEAD"); err == nil {
		st.Version = strings.TrimSpace(out)
	} else if out, err := git(ctx, dir, "", "rev-parse", "--short", "HEAD"); err == nil {
		st.Version = strings.TrimSpace(out)
	}
	if hasUpstream(ctx, dir) {
		tags, terr := git(ctx, dir, "", "tag", "--contains", "HEAD")
		remotes, rerr := git(ctx, dir, "", "branch", "-r", "--contains", "HEAD")
		if terr == nil && rerr == nil && strings.TrimSpace(tags) == "" && strings.TrimSpace(remotes) == "" {
			st.Unpushed = true
		}
	}
	return st
}

// modulePath returns the module path a go.mod declares, "" when there is no
// such file or no module line in it.
func modulePath(goMod string) string {
	data, err := os.ReadFile(goMod)
	if err != nil {
		return ""
	}
	s := string(data)
	for len(s) > 0 {
		s = strings.TrimLeft(s, " \t\r\n")
		if strings.HasPrefix(s, "//") {
			if i := strings.IndexByte(s, '\n'); i >= 0 {
				s = s[i+1:]
				continue
			}
			return ""
		}
		if strings.HasPrefix(s, "/*") {
			if i := strings.Index(s[2:], "*/"); i >= 0 {
				s = s[2+i+2:]
				continue
			}
			return ""
		}
		var line string
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			line, s = s[:i], s[i+1:]
		} else {
			line, s = s, ""
		}
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		line = strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(line, "module"); ok && len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t' || rest[0] == '"' || rest[0] == '`') {
			rest = strings.TrimSpace(rest)
			if len(rest) >= 2 && (rest[0] == '"' || rest[0] == '`') {
				if u, err := strconv.Unquote(rest); err == nil {
					return u
				}
			}
			if fields := strings.Fields(rest); len(fields) > 0 {
				return strings.Trim(fields[0], "\"`")
			}
		}
	}
	return ""
}

const goWorkMarker = "// Managed by devkit: regenerated by `devkit ngs` and `devkit update`."

func formatGoWorkPath(p string) string {
	if p == "" || strings.Contains(p, "//") || strings.Contains(p, "/*") {
		return strconv.Quote(p)
	}
	for _, r := range p {
		if !unicode.IsPrint(r) || unicode.IsSpace(r) || r == '"' || r == '\'' || r == '`' {
			return strconv.Quote(p)
		}
	}
	return p
}

// SyncGoWork writes <project>/go.work so that the Go tools and the IDE resolve
// the common library to ./kit-common instead of the read-only module cache. It
// lists ./kit-common (when present), every service (deduplicating copies or
// worktrees that declare the same module path), and ./common when the project
// keeps shared code of its own there as a Go module.
//
// go.work lives in the project directory, which is not a repository: it is
// per machine and never reaches CI or a Docker build, which keep using the
// versions in each service's go.mod. A go.work written by hand (without the
// marker) is never overwritten.
func SyncGoWork(project, goVersion string, services []string) (changed bool, err error) {
	pathFile := filepath.Join(project, "go.work")
	old, readErr := os.ReadFile(pathFile)
	if readErr == nil && !strings.Contains(string(old), goWorkMarker) {
		return false, fmt.Errorf("%s exists and was not written by devkit; add the services to it yourself (go work use ./<service>)", pathFile)
	}
	seenMod := map[string]bool{}
	var use []string
	addUse := func(rel, goMod string) {
		if _, err := os.Stat(goMod); err != nil {
			return
		}
		mod := modulePath(goMod)
		if mod != "" {
			if seenMod[mod] {
				return
			}
			seenMod[mod] = true
		}
		use = append(use, rel)
	}

	addUse("./"+CommonDir, filepath.Join(project, CommonDir, "go.mod"))
	addUse("./"+LibDir, filepath.Join(project, LibDir, "go.mod"))

	// Prefer canonical service directories (whose directory name matches the
	// last segment of their Go module path) ahead of copies or worktrees such
	// as `ser-member-fix` or `ser-member 2`.
	type svcEntry struct {
		dir       string
		base      string
		mod       string
		canonical bool
	}
	entries := make([]svcEntry, 0, len(services))
	for _, s := range services {
		goMod := filepath.Join(s, "go.mod")
		if _, err := os.Stat(goMod); err != nil {
			continue
		}
		base := filepath.Base(s)
		mod := modulePath(goMod)
		entries = append(entries, svcEntry{
			dir:       s,
			base:      base,
			mod:       mod,
			canonical: mod != "" && path.Base(mod) == base,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].canonical != entries[j].canonical {
			return entries[i].canonical
		}
		return entries[i].base < entries[j].base
	})
	for _, e := range entries {
		if e.mod != "" {
			if seenMod[e.mod] {
				continue
			}
			seenMod[e.mod] = true
		}
		use = append(use, "./"+e.base)
	}

	// The project's own common/. Not when it is a second copy of an already
	// listed module (e.g. a checkout from before the rename next to kit-common/).
	if own := modulePath(filepath.Join(project, legacyCommonDir, "go.mod")); own != "" && !seenMod[own] {
		seenMod[own] = true
		use = append(use, "./"+legacyCommonDir)
	}
	if len(use) == 0 {
		return false, nil
	}
	sort.Strings(use)
	var b strings.Builder
	b.WriteString(goWorkMarker + "\n")
	b.WriteString("//\n// It makes \"go to definition\" open the project's own " + CommonDir + "/ directory, which\n")
	b.WriteString("// devkit keeps at the team's released version, and the project's own lib/\n")
	b.WriteString("// (shared pure functions) when it has one. It exists only on this machine;\n")
	b.WriteString("// CI and Docker builds use the versions in each service's go.mod.\n")
	b.WriteString("// GOWORK=off makes a command ignore it.\n\n")
	b.WriteString("go " + goVersion + "\n\nuse (\n")
	for _, u := range use {
		b.WriteString("\t" + formatGoWorkPath(u) + "\n")
	}
	b.WriteString(")\n")
	if string(old) == b.String() {
		return false, nil
	}
	return true, os.WriteFile(pathFile, []byte(b.String()), 0o644)
}
