// Package report gathers the facts of a piece of work across the
// repositories of a project: which repositories and files changed, what the
// IDL gained, whether lint and tests pass, whether the post-deploy check was
// touched. The facts come from git and the build, never from memory, so the
// hand-over a developer (or their AI tool) writes starts from the truth.
package report

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/devkit-infra/devkit/internal/manifest"
	"github.com/devkit-infra/devkit/internal/workspace"
)

// DefaultCheckTimeout bounds a single `make lint` or `make test` execution.
const DefaultCheckTimeout = 5 * time.Minute

// Options select the range and how much to run.
type Options struct {
	// Context cancels collection and running checks (e.g. on Ctrl-C); nil uses Background.
	Context context.Context
	// Since is a duration (24h, 3d), a date (2026-10-11) or a git ref. A
	// duration or date selects the current user's commits in that window
	// (AllAuthors lifts the author filter); a ref means ref..HEAD.
	Since string
	// AllAuthors includes other people's commits in a time window.
	AllAuthors bool
	// Run executes make lint and make test in every changed service.
	Run bool
	// CheckTimeout bounds each `make lint` or `make test` invocation (default 5m).
	CheckTimeout time.Duration
	// Fetch runs git fetch first so "pushed" is judged against the server.
	Fetch bool
	// Log receives progress lines (stderr); nil discards them.
	Log func(format string, args ...any)
}

// Report is the result; Markdown renders it for people, the JSON tags for tools.
type Report struct {
	Project  string      `json:"project"`
	Date     string      `json:"date"`
	Author   string      `json:"author"`
	Since    string      `json:"since"`
	Repos    []*Repo     `json:"repos"`
	IDL      *IDLChanges `json:"idl,omitempty"`
	Checks   []Check     `json:"checks"`
	Warnings []string    `json:"warnings"`
}

// Repo is one changed repository.
type Repo struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"` // idl, infra, rpc, gateway, frontend, lib, framework, other
	Branch string `json:"branch"`
	// Base is the commit the file list is relative to.
	Base    string   `json:"base"`
	Commits []Commit `json:"commits"`
	Files   []File   `json:"files"`
	// Framework lists changed files that devkit owns (from the manifest):
	// a colleague should not have touched them.
	Framework []string `json:"framework"`
	// Upgraded says .devkit/manifest.json changed too, i.e. this was a
	// devkit update, and Framework changes are expected.
	Upgraded      bool   `json:"upgraded,omitempty"`
	VerifyChanged bool   `json:"verify_changed,omitempty"`
	Uncommitted   int    `json:"uncommitted"`
	Unpushed      int    `json:"unpushed"`
	WebURL        string `json:"web_url,omitempty"`
	path          string
	commitHashes  []string // full hashes of selected commits, oldest -> newest
}

// Commit is one commit in the range.
type Commit struct {
	Hash    string `json:"hash"`
	Subject string `json:"subject"`
	Pushed  bool   `json:"pushed"`
}

// File is one changed path. Status is git's letter (A M D R).
type File struct {
	Status      string `json:"status"`
	Path        string `json:"path"`
	Uncommitted bool   `json:"uncommitted,omitempty"`
	// Untracked: git does not know the file yet (new, never added).
	Untracked bool `json:"untracked,omitempty"`
}

// Check is the outcome of one command in one repository.
type Check struct {
	Repo   string `json:"repo"`
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
	Took   string `json:"took,omitempty"`
}

// Collect builds the report for the project directory dir.
func Collect(dir string, opt Options) (*Report, error) {
	ctx := opt.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if opt.Log == nil {
		opt.Log = func(string, ...any) {}
	}
	if opt.Since == "" {
		opt.Since = "24h"
	}
	checkTimeout := opt.CheckTimeout
	if checkTimeout <= 0 {
		checkTimeout = DefaultCheckTimeout
	}
	sinceIsRef := !reDuration.MatchString(opt.Since) && !reDate.MatchString(opt.Since)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	r := &Report{
		Project:  filepath.Base(dir),
		Date:     time.Now().Format("2006-01-02 15:04"),
		Since:    opt.Since,
		Repos:    make([]*Repo, 0),
		Checks:   make([]Check, 0),
		Warnings: make([]string, 0),
	}
	webBase := ""
	if cfg, err := workspace.LoadConfig(dir); err == nil {
		if host, path := workspace.ParseRepo(cfg.IdlRepo, ""); host != "" && path != "" {
			webBase = "https://" + host + "/" + strings.TrimSuffix(path, "/idl")
		}
	}
	var repos []*Repo
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if !isRepo(p) {
			continue
		}
		repos = append(repos, &Repo{
			Name:      e.Name(),
			Kind:      kindOf(p),
			Commits:   make([]Commit, 0),
			Files:     make([]File, 0),
			Framework: make([]string, 0),
			path:      p,
		})
	}
	if len(repos) == 0 {
		return nil, fmt.Errorf("no git repositories under %s", dir)
	}
	if r.Author == "" {
		if out, err := gitCtx(ctx, repos[0].path, "config", "user.email"); err == nil {
			r.Author = out
		}
	}
	if opt.Fetch {
		opt.Log("fetching %d repositories", len(repos))
		var wg sync.WaitGroup
		for _, rp := range repos {
			wg.Add(1)
			go func(rp *Repo) {
				defer wg.Done()
				if _, err := gitCtx(ctx, rp.path, "fetch", "-q", "origin"); err != nil && ctx.Err() == nil {
					opt.Log("%s: fetch failed (offline?), judging pushed state from the last fetch", rp.Name)
				}
			}(rp)
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	changed := make([]*Repo, 0)
	refKnown := false
	for _, rp := range repos {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := inspect(ctx, rp, r.Author, opt); err != nil {
			if !errors.Is(err, errNoSuchRef) {
				r.Warnings = append(r.Warnings, fmt.Sprintf("%s: %v", rp.Name, err))
			}
			continue
		}
		refKnown = true
		if len(rp.Commits) == 0 && len(rp.Files) == 0 {
			continue
		}
		if webBase != "" {
			rp.WebURL = webBase + "/" + rp.Name
		}
		changed = append(changed, rp)
		if rp.Kind == "framework" {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s/ 是框架检出，有本地改动或提交；lint 规则 common-checkout 会报，`git -C %s checkout .` 复原", rp.Name, rp.Name))
		}
		if len(rp.Framework) > 0 && !rp.Upgraded {
			r.Warnings = append(r.Warnings, fmt.Sprintf("%s 改了框架文件 %s：这些由 devkit update 覆盖，不归你改（见 idl/AGENTS.md「哪些文件不归你改」）", rp.Name, strings.Join(rp.Framework, ", ")))
		}
	}
	r.Repos = changed
	if sinceIsRef && !refKnown {
		return nil, fmt.Errorf("--since %q is neither a duration (30m, 24h, 3d, 1w), a date (2026-10-11) nor a commit/tag/branch any repository here knows", opt.Since)
	}
	for _, rp := range changed {
		if rp.Kind == "idl" {
			idlCh, warn := idlChanges(ctx, rp)
			r.IDL = idlCh
			if warn != "" {
				r.Warnings = append(r.Warnings, warn)
			}
			for _, f := range r.IDL.Flags {
				if f.Name == "@public" {
					r.Warnings = append(r.Warnings, fmt.Sprintf("idl/%s 新增 @public（免登录接口）：要人确认过（见 idl/AGENTS.md「必须停下来问人的事」）", f.File))
				}
			}
			if n := len(r.IDL.Removed); n > 6 {
				r.Warnings = append(r.Warnings, fmt.Sprintf("idl 删掉了 %d 个方法 / 结构体 / 错误码（清单在「接口与错误码」一节）：删接口、删字段要先问人（见 idl/AGENTS.md「必须停下来问人的事」）", n))
			} else {
				for _, d := range r.IDL.Removed {
					r.Warnings = append(r.Warnings, fmt.Sprintf("idl/%s 删掉了 %s %s：删接口、删字段要先问人", d.File, d.Kind, d.Name))
				}
			}
		}
	}
	if opt.Run {
		for _, rp := range changed {
			if rp.Kind != "rpc" && rp.Kind != "gateway" && rp.Kind != "lib" {
				continue
			}
			for _, name := range []string{"lint", "test"} {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				opt.Log("%s: make %s", rp.Name, name)
				chk := runMake(ctx, checkTimeout, rp, name)
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				r.Checks = append(r.Checks, chk)
			}
		}
	}
	return r, nil
}

// kindOf classifies a repository by what is in it.
func kindOf(p string) string {
	switch filepath.Base(p) {
	case "idl":
		return "idl"
	case "infra":
		return "infra"
	case "lib":
		return "lib"
	case "kit-common":
		return "framework"
	}
	if m, err := manifest.Load(p); err == nil {
		for name := range m.Components {
			switch {
			case strings.Contains(name, "hertz"):
				return "gateway"
			case strings.Contains(name, "kitex"):
				return "rpc"
			}
		}
	}
	if _, err := os.Stat(filepath.Join(p, "package.json")); err == nil {
		return "frontend"
	}
	return "other"
}

// errNoSuchRef: --since named a ref this repository does not have.
var errNoSuchRef = errors.New("no such ref")

var reDuration = regexp.MustCompile(`^(\d+)([mhdw])$`)
var reDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}`)

// inspect fills one repository's commits and files for the range.
func inspect(ctx context.Context, rp *Repo, author string, opt Options) error {
	if out, err := gitCtx(ctx, rp.path, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		rp.Branch = out
	}
	var logArgs []string
	base := ""
	switch {
	case reDuration.MatchString(opt.Since):
		m := reDuration.FindStringSubmatch(opt.Since)
		n, _ := strconv.Atoi(m[1])
		unit := map[string]string{"m": "minutes", "h": "hours", "d": "days", "w": "weeks"}[m[2]]
		logArgs = []string{"--since=" + fmt.Sprintf("%d %s ago", n, unit)}
	case reDate.MatchString(opt.Since):
		logArgs = []string{"--since=" + opt.Since}
	default:
		ref, err := gitCtx(ctx, rp.path, "rev-parse", "--verify", "--quiet", opt.Since+"^{commit}")
		if err != nil {
			return errNoSuchRef
		}
		base = ref
		logArgs = []string{base + "..HEAD"}
	}
	if base == "" && !opt.AllAuthors && author != "" {
		logArgs = append(logArgs, "--no-merges", "--author="+author)
	}
	var lines []string
	if rp.Kind == "framework" {
		base = "HEAD"
	} else {
		var err error
		lines, err = gitLinesCtx(ctx, rp.path, append([]string{"log", "--format=%H%x00%h%x00%s"}, logArgs...)...)
		if err != nil {
			return fmt.Errorf("git log: %v", err)
		}
	}
	remoteBranch := ""
	if rp.Branch != "" && rp.Branch != "HEAD" {
		if _, err := gitCtx(ctx, rp.path, "rev-parse", "--verify", "--quiet", "origin/"+rp.Branch); err == nil {
			remoteBranch = "origin/" + rp.Branch
		}
	}
	oldest := ""
	var hashes []string
	for _, l := range lines {
		parts := strings.SplitN(l, "\x00", 3)
		if len(parts) != 3 {
			continue
		}
		c := Commit{Hash: parts[1], Subject: cleanSubject(parts[2])}
		if remoteBranch != "" {
			_, err := gitCtx(ctx, rp.path, "merge-base", "--is-ancestor", parts[0], remoteBranch)
			c.Pushed = err == nil
		}
		if !c.Pushed {
			rp.Unpushed++
		}
		rp.Commits = append(rp.Commits, c)
		hashes = append(hashes, parts[0])
		oldest = parts[0]
	}
	slices.Reverse(hashes) // oldest -> newest
	rp.commitHashes = hashes

	if base == "" {
		if oldest != "" {
			if p, err := gitCtx(ctx, rp.path, "rev-parse", "--verify", "--quiet", oldest+"^"); err == nil {
				base = p
			} else {
				base = emptyTree
			}
		} else {
			base = "HEAD"
		}
	}
	rp.Base = base

	// 1. Collect uncommitted and untracked files via NUL-delimited `git status -z`.
	uncommitted := map[string]string{} // path -> status letter
	untracked := map[string]bool{}
	if toks, err := gitNulls(ctx, rp.path, "status", "-z", "--porcelain", "--untracked-files=all"); err == nil {
		for i := 0; i < len(toks); i++ {
			entry := toks[i]
			if len(entry) < 4 {
				continue
			}
			xy, p := entry[:2], entry[3:]
			if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
				if i+1 < len(toks) {
					i++ // skip original path in porcelain -z
				}
			}
			if xy == "??" {
				uncommitted[p] = "A"
				untracked[p] = true
				continue
			}
			letter := strings.TrimSpace(xy)
			if letter == "" {
				letter = "M"
			}
			uncommitted[p] = letter[:1]
		}
	}
	rp.Uncommitted = len(uncommitted)

	// 2. Build file list strictly from the selected commits (oldest -> newest)
	// plus uncommitted working-tree changes, never from coworkers' commits.
	fileStatus := map[string]string{}
	applyNameStatus := func(toks []string) {
		for i := 0; i < len(toks); {
			st := toks[i]
			i++
			if st == "" || i >= len(toks) {
				break
			}
			code := st[:1]
			if code == "R" || code == "C" {
				if i+1 >= len(toks) {
					break
				}
				oldP, newP := toks[i], toks[i+1]
				i += 2
				if code == "R" {
					if prev, ok := fileStatus[oldP]; ok {
						delete(fileStatus, oldP)
						if prev == "A" {
							fileStatus[newP] = "A"
							continue
						}
					}
				}
				fileStatus[newP] = code
				continue
			}
			p := toks[i]
			i++
			prev, exists := fileStatus[p]
			switch {
			case exists && prev == "A" && code == "M":
				fileStatus[p] = "A"
			case exists && prev == "A" && code == "D":
				delete(fileStatus, p)
			default:
				fileStatus[p] = code
			}
		}
	}

	for _, sha := range rp.commitHashes {
		if toks, err := gitNulls(ctx, rp.path, "diff-tree", "--root", "--no-commit-id", "-r", "--name-status", "-M", "-z", "--no-ext-diff", "--no-textconv", sha); err == nil {
			applyNameStatus(toks)
		}
	}
	if toks, err := gitNulls(ctx, rp.path, "diff", "--name-status", "-M", "-z", "--no-ext-diff", "--no-textconv", "HEAD"); err == nil && len(toks) > 0 {
		applyNameStatus(toks)
	} else {
		// Unborn HEAD or status-only changes.
		for p, st := range uncommitted {
			if !untracked[p] {
				if _, ok := fileStatus[p]; !ok {
					fileStatus[p] = st
				}
			}
		}
	}
	for p := range untracked {
		fileStatus[p] = "A"
	}

	for p, st := range fileStatus {
		_, isUncomm := uncommitted[p]
		rp.Files = append(rp.Files, File{
			Status:      st,
			Path:        p,
			Uncommitted: isUncomm,
			Untracked:   untracked[p],
		})
	}
	sort.Slice(rp.Files, func(i, j int) bool { return rp.Files[i].Path < rp.Files[j].Path })

	// Ownership: files the manifest lists are devkit's.
	if m, err := manifest.Load(rp.path); err == nil {
		owned := map[string]bool{}
		for _, c := range m.Components {
			for rel := range c.Files {
				owned[rel] = true
			}
		}
		for _, f := range rp.Files {
			switch {
			case f.Path == ".devkit/manifest.json":
				rp.Upgraded = true
			case f.Path == "app/verify.go":
				rp.VerifyChanged = true
			case owned[f.Path] && f.Path != "idl.lock":
				rp.Framework = append(rp.Framework, f.Path)
			}
		}
	}
	return nil
}

// idlChanges parses the thrift diff of the IDL repository strictly across the
// selected commits plus uncommitted/untracked working-tree edits.
func idlChanges(ctx context.Context, rp *Repo) (*IDLChanges, string) {
	var parts []string
	for _, sha := range rp.commitHashes {
		if d, err := gitOutCtx(ctx, rp.path, "diff-tree", "--root", "-p", "--no-commit-id", "--no-ext-diff", "--no-textconv", "-U0", sha, "--", "*.thrift"); err == nil && strings.TrimSpace(d) != "" {
			parts = append(parts, d)
		}
	}
	if d, err := gitOutCtx(ctx, rp.path, "diff", "--no-ext-diff", "--no-textconv", "-U0", "HEAD", "--", "*.thrift"); err == nil && strings.TrimSpace(d) != "" {
		parts = append(parts, d)
	}
	for _, f := range rp.Files {
		if f.Untracked && strings.HasSuffix(f.Path, ".thrift") {
			if b, err := os.ReadFile(filepath.Join(rp.path, f.Path)); err == nil {
				var sb strings.Builder
				sb.WriteString("+++ b/" + filepath.ToSlash(f.Path) + "\n")
				for _, l := range strings.Split(string(b), "\n") {
					sb.WriteString("+" + l + "\n")
				}
				parts = append(parts, sb.String())
			}
		}
	}
	diff := strings.Join(parts, "\n")
	ch, parsedFiles := parseThriftDiffCount(diff, func(file, method string) string {
		return serviceOfMethod(filepath.Join(rp.path, file), method)
	})
	var warn string
	if strings.TrimSpace(diff) != "" && parsedFiles == 0 {
		warn = "idl 的 .thrift diff 非空但未能解析出任何文件头，请检查 git diff 输出"
	}
	return ch, warn
}

// runMake runs `make <target>` in the repository with a bounded timeout and
// process-group termination, keeping the tail of the output when it fails.
func runMake(parent context.Context, timeout time.Duration, rp *Repo, target string) Check {
	start := time.Now()
	mctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(mctx, "make", target)
	cmd.Dir = rp.path
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			return cmd.Process.Kill()
		}
		return nil
	}
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	c := Check{Repo: rp.Name, Name: "make " + target, OK: err == nil, Took: time.Since(start).Round(time.Second).String()}
	out := strings.TrimSpace(buf.String())
	if err != nil {
		lines := strings.Split(out, "\n")
		if len(lines) > 20 {
			lines = lines[len(lines)-20:]
		}
		detail := strings.Join(lines, "\n")
		if errors.Is(mctx.Err(), context.DeadlineExceeded) && parent.Err() == nil {
			if detail != "" {
				detail = fmt.Sprintf("timed out after %s\n%s", timeout, detail)
			} else {
				detail = fmt.Sprintf("timed out after %s", timeout)
			}
		}
		c.Detail = detail
	} else if target == "test" {
		n := 0
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "ok ") {
				n++
			}
		}
		if n > 0 {
			c.Detail = fmt.Sprintf("%d 个包通过", n)
		}
	}
	return c
}

// cleanSubject repairs a commit subject so it cannot break the Markdown or
// the terminal: invalid UTF-8 and control characters (what is left when a
// shell ate one byte of a wide character) become U+FFFD.
func cleanSubject(s string) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	return strings.Map(func(r rune) rune {
		if r != '\t' && unicode.IsControl(r) {
			return '\uFFFD'
		}
		return r
	}, s)
}
