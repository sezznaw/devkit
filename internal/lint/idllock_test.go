package lint

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) string {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func TestIDLLock(t *testing.T) {
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	run(t, base, "init", "--bare", "-q", remote)
	idl := filepath.Join(base, "idl")
	run(t, base, "clone", "-q", remote, idl)
	os.MkdirAll(filepath.Join(idl, "svc"), 0o755)
	os.WriteFile(filepath.Join(idl, "svc", "svc.thrift"), []byte("namespace go a\n"), 0o644)
	run(t, idl, "add", "-A")
	run(t, idl, "commit", "-q", "-m", "one")
	run(t, idl, "push", "-q", "-u", "origin", "HEAD:main")
	pushed := run(t, idl, "rev-parse", "HEAD")
	svc := filepath.Join(base, "svc")
	os.MkdirAll(svc, 0o755)

	if fs := checkIDLLock(svc, idl, "svc"); len(fs) != 1 || !strings.Contains(fs[0].Message, "missing") {
		t.Fatalf("no lock: %v", fs)
	}
	os.WriteFile(filepath.Join(svc, IDLLockFile), []byte(pushed+"\n"), 0o644)
	if fs := checkIDLLock(svc, idl, "svc"); len(fs) != 0 {
		t.Fatalf("pushed and matching: %v", fs)
	}
	// A commit elsewhere in the IDL (docs, another service) does not stale this service.
	os.WriteFile(filepath.Join(idl, "README.md"), []byte("x\n"), 0o644)
	run(t, idl, "add", "-A")
	run(t, idl, "commit", "-q", "-m", "docs")
	run(t, idl, "push", "-q", "origin", "HEAD:main")
	if fs := checkIDLLock(svc, idl, "svc"); len(fs) != 0 {
		t.Fatalf("unrelated commit must not stale the lock: %v", fs)
	}
	// A new, unpushed commit to this service's IDL: the lock lags and the commit is not on the server.
	os.WriteFile(filepath.Join(idl, "svc", "svc.thrift"), []byte("namespace go a\nstruct X {}\n"), 0o644)
	run(t, idl, "commit", "-q", "-am", "two")
	fs := checkIDLLock(svc, idl, "svc")
	if len(fs) != 1 || !strings.Contains(fs[0].Message, "run make gen") {
		t.Fatalf("lock lags: %v", fs)
	}
	os.WriteFile(filepath.Join(svc, IDLLockFile), []byte(run(t, idl, "rev-parse", "HEAD")+"\n"), 0o644)
	fs = checkIDLLock(svc, idl, "svc")
	if len(fs) != 1 || !strings.Contains(fs[0].Message, "not on the server") {
		t.Fatalf("unpushed: %v", fs)
	}
	run(t, idl, "push", "-q", "origin", "HEAD:main")
	if fs := checkIDLLock(svc, idl, "svc"); len(fs) != 0 {
		t.Fatalf("after push: %v", fs)
	}
}

func TestIDLLockCoversSharedRulesAndIgnoresUnrelatedWork(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	base := t.TempDir()
	remote := filepath.Join(base, "remote.git")
	run(t, base, "init", "--bare", "-q", remote)
	idl := filepath.Join(base, "idl")
	run(t, base, "clone", "-q", remote, idl)
	uidWrite(t, filepath.Join(idl, "svc", "svc.thrift"), "namespace go a\n")
	uidWrite(t, filepath.Join(idl, "other", "other.thrift"), "namespace go b\n")
	uidWrite(t, filepath.Join(idl, "common", "common.thrift"), "namespace go common\n")
	uidWrite(t, filepath.Join(idl, "errors", "common.thrift"), "// ok\nconst i32 ErrX = 1001\n")
	uidWrite(t, filepath.Join(idl, "devkit.yaml"), "lint:\n  redis_keys: redis-keys.txt\n")
	uidWrite(t, filepath.Join(idl, "redis-keys.txt"), "wallet: ser-wallet svc\n")
	run(t, idl, "add", "-A")
	run(t, idl, "commit", "-q", "-m", "one")
	run(t, idl, "push", "-q", "-u", "origin", "HEAD:main")
	locked := run(t, idl, "rev-parse", "HEAD")
	svc := filepath.Join(base, "svc")
	uidWrite(t, filepath.Join(svc, IDLLockFile), locked+"\n")

	// Registries and devkit.yaml change in the IDL: old idl.lock must be flagged as stale.
	uidWrite(t, filepath.Join(idl, "redis-keys.txt"), "wallet: ser-wallet\n")
	uidWrite(t, filepath.Join(idl, "devkit.yaml"), "lint:\n  redis_keys: redis-keys.txt\n  vendor_service: ser-vendor\n")
	run(t, idl, "commit", "-q", "-am", "registry: revoke svc grant")
	run(t, idl, "push", "-q", "origin", "HEAD:main")
	if fs := checkIDLLock(svc, idl, "svc"); len(fs) != 1 || !strings.Contains(fs[0].Message, "run make gen") {
		t.Fatalf("expected stale idl.lock finding after registry/rules change, got %v", fs)
	}

	// Refresh lock to HEAD.
	uidWrite(t, filepath.Join(svc, IDLLockFile), run(t, idl, "rev-parse", "HEAD")+"\n")
	if fs := checkIDLLock(svc, idl, "svc"); len(fs) != 0 {
		t.Fatalf("expected clean after lock refresh, got %v", fs)
	}

	// Changes to common/ or errors/ also stale idl.lock.
	uidWrite(t, filepath.Join(idl, "common", "common.thrift"), "namespace go common\nstruct Money {}\n")
	run(t, idl, "commit", "-q", "-am", "common update")
	run(t, idl, "push", "-q", "origin", "HEAD:main")
	if fs := checkIDLLock(svc, idl, "svc"); len(fs) != 1 {
		t.Fatalf("expected stale idl.lock after common/ change, got %v", fs)
	}
	uidWrite(t, filepath.Join(svc, IDLLockFile), run(t, idl, "rev-parse", "HEAD")+"\n")

	// Untracked .DS_Store and uncommitted edits to another service's IDL do not block svc.
	uidWrite(t, filepath.Join(idl, ".DS_Store"), "x")
	uidWrite(t, filepath.Join(idl, "svc", ".DS_Store"), "x")
	uidWrite(t, filepath.Join(idl, "other", "other.thrift"), "namespace go b\nstruct WIP {}\n")
	uidWrite(t, filepath.Join(idl, "other", "draft.thrift"), "namespace go b\n")
	if fs := checkIDLLock(svc, idl, "svc"); len(fs) != 0 {
		t.Fatalf("untracked .DS_Store or another service's WIP must not fail svc: %v", fs)
	}

	// A tracked uncommitted edit affecting svc or shared rules still fails idl-lock.
	uidWrite(t, filepath.Join(idl, "devkit.yaml"), "lint:\n  redis_keys: redis-keys.txt\n")
	if fs := checkIDLLock(svc, idl, "svc"); len(fs) != 1 || !strings.Contains(fs[0].Message, "uncommitted") {
		t.Fatalf("tracked edit to devkit.yaml must fail idl-lock: %v", fs)
	}
}
