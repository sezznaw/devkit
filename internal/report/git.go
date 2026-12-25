package report

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// gitSafeConfig disables user git diff/quote customizations that would alter
// machine-parsed output.
var gitSafeConfig = []string{
	"-c", "diff.noprefix=false",
	"-c", "diff.mnemonicPrefix=false",
	"-c", "color.ui=never",
	"-c", "core.quotepath=false",
}

func runGitRaw(parent context.Context, dir string, args ...string) ([]byte, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	full := append(append([]string{}, gitSafeConfig...), args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	return cmd.Output()
}

// git runs one git command in dir and returns its trimmed output.
func git(dir string, args ...string) (string, error) {
	return gitCtx(context.Background(), dir, args...)
}

func gitCtx(parent context.Context, dir string, args ...string) (string, error) {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 60*time.Second)
	defer cancel()
	full := append(append([]string{}, gitSafeConfig...), args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// gitOutCtx runs git returning stdout untrimmed (for unified diffs), ignoring user diff configs.
func gitOutCtx(parent context.Context, dir string, args ...string) (string, error) {
	raw, err := runGitRaw(parent, dir, args...)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// gitNulls runs git with -z / NUL-delimited output and returns the fields
// before each NUL byte, preserving spaces and non-ASCII characters in paths.
func gitNulls(parent context.Context, dir string, args ...string) ([]string, error) {
	raw, err := runGitRaw(parent, dir, args...)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	s := strings.TrimSuffix(string(raw), "\x00")
	if s == "" {
		return nil, nil
	}
	return strings.Split(s, "\x00"), nil
}

// gitLines runs git and splits the output into non-empty lines, keeping
// leading spaces.
func gitLines(dir string, args ...string) ([]string, error) {
	return gitLinesCtx(context.Background(), dir, args...)
}

func gitLinesCtx(parent context.Context, dir string, args ...string) ([]string, error) {
	raw, err := runGitRaw(parent, dir, args...)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

// isRepo says whether dir is the top of a git work tree.
func isRepo(dir string) bool {
	st, err := os.Stat(dir + "/.git")
	return err == nil && (st.IsDir() || st.Mode().IsRegular())
}

// emptyTree is git's well-known hash of the empty tree, the base of a
// repository's first commit.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
