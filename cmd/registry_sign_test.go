package cmd

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devkit-infra/devkit/internal/registry"
)

const testPass = "correct horse battery"

// signer is an IDL repository with a signed registry, its key, and a person
// who answers typed and secrets in this order.
type signer struct {
	t         *testing.T
	dir, key  string
	team      ed25519.PublicKey
	out, said bytes.Buffer
}

func newSigner(t *testing.T) *signer {
	s := &signer{t: t, dir: t.TempDir()}
	s.key = filepath.Join(t.TempDir(), "registry.key")
	pub, err := registry.Keygen(s.key)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := base64.StdEncoding.DecodeString(pub)
	s.team = ed25519.PublicKey(b)
	s.write("devkit.yaml", "lint:\n  redis_keys: redis-keys.txt\n")
	s.write("redis-keys.txt", "site:capi: ser-admin\n")
	s.git("init", "-q")
	return s
}

func (s *signer) write(name, text string) { mustWrite(s.t, filepath.Join(s.dir, name), text) }

func (s *signer) git(args ...string) {
	s.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", s.dir, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func (s *signer) commit() { s.git("add", "-A"); s.git("commit", "-q", "-m", "x") }

func (s *signer) asker(typed string, secrets ...string) *asker {
	s.out.Reset()
	s.said.Reset()
	return &asker{terminal: true, in: bufio.NewReader(strings.NewReader(typed)), out: &s.said, secret: func() ([]byte, error) {
		if len(secrets) == 0 {
			return nil, errors.New("asked for a passphrase once too often")
		}
		p := secrets[0]
		secrets = secrets[1:]
		return []byte(p), nil
	}}
}

func (s *signer) sign(a *asker) error { return signRegistries(a, &s.out, s.dir, s.key, s.team) }
func (s *signer) signed() bool        { return registry.Verify(s.dir, s.team) == nil }

func TestSignAsksAPerson(t *testing.T) {
	s := newSigner(t)

	// a program: no terminal, whatever it writes to stdin
	a := s.asker("sign\n")
	a.terminal = false
	if err := s.sign(a); err == nil || !strings.Contains(err.Error(), "AI agent") || s.signed() {
		t.Fatalf("without a terminal: %v", err)
	}
	// a person who does not say so
	for _, answer := range []string{"", "\n", "y\n", "no\n"} {
		if err := s.sign(s.asker(answer)); err == nil || s.signed() {
			t.Fatalf("answer %q signed", answer)
		}
	}
	if !strings.Contains(s.said.String(), "no valid signature yet") {
		t.Errorf("the first time there is nothing to compare with:\n%s", &s.said)
	}
	if err := s.sign(s.asker("sign\n")); err != nil || !s.signed() {
		t.Fatalf("sign: %v", err)
	}
	if !strings.Contains(s.said.String(), "registry passwd") {
		t.Errorf("a key without a passphrase is worth a word:\n%s", &s.said)
	}
	// nothing changed: nothing to ask, and a script may run it
	a = s.asker("")
	a.terminal = false
	if err := s.sign(a); err != nil || !strings.Contains(s.out.String(), "nothing to do") {
		t.Fatalf("unchanged: %v %s", err, &s.out)
	}
}

func TestSignShowsWhatChangedSinceTheSignature(t *testing.T) {
	s := newSigner(t)
	s.commit() // before the signature, so that the signed text is not in the newest commit
	if err := s.sign(s.asker("sign\n")); err != nil {
		t.Fatal(err)
	}
	s.commit()

	// The change is committed already, together with an edit of registry.sig
	// that keeps the signature: the owner must see it all the same.
	s.write("redis-keys.txt", "site:capi: ser-admin ser-member\nwallet: ser-evil\x1b[1A\x1b[2K\n")
	sig, _ := os.ReadFile(filepath.Join(s.dir, registry.SigFile))
	s.write(registry.SigFile, "# touched\n"+string(sig))
	s.git("config", "diff.external", "true") // a program that prints nothing
	s.commit()

	if err := s.sign(s.asker("no\n")); err == nil {
		t.Fatal("signed")
	}
	said := s.said.String()
	for _, want := range []string{"-site:capi: ser-admin\n", "+site:capi: ser-admin ser-member\n", `+wallet: ser-evil\x1b[1A\x1b[2K`} {
		if !strings.Contains(said, want) {
			t.Errorf("not shown: %q in\n%s", want, said)
		}
	}
	if strings.Contains(said, "\x1b[1A") {
		t.Error("a control sequence reached the terminal")
	}
	if strings.Contains(said, "devkit.yaml since") {
		t.Errorf("devkit.yaml did not change:\n%s", said)
	}

	// The signed text was never committed: say so instead of showing nothing.
	s.write("devkit.yaml", "lint:\n  redis_keys: redis-keys.txt\n  disable: [a]\n")
	if err := s.sign(s.asker("sign\n")); err != nil {
		t.Fatal(err)
	}
	s.write("devkit.yaml", "lint:\n  redis_keys: redis-keys.txt\n  disable: [b]\n")
	_ = s.sign(s.asker(""))
	if !strings.Contains(s.said.String(), "git does not have the text that was signed") {
		t.Errorf("not in git:\n%s", &s.said)
	}

	// A registry that is new, and one that is gone.
	s.write("other.txt", "x: ser-x\n")
	s.write("devkit.yaml", "lint:\n  redis_keys: other.txt\n")
	_ = s.sign(s.asker(""))
	if said := s.said.String(); !strings.Contains(said, "other.txt is new") || !strings.Contains(said, "redis-keys.txt is no longer") {
		t.Errorf("new and gone:\n%s", said)
	}
}

func TestPassphrase(t *testing.T) {
	s := newSigner(t)
	a := s.asker("")
	a.terminal = false
	if err := setPassphrase(a, &s.out, s.key); err == nil {
		t.Fatal("passwd without a terminal")
	}
	if err := setPassphrase(s.asker("", testPass, "something else"), &s.out, s.key); err == nil {
		t.Fatal("two different passphrases")
	}
	if sealed, _ := registry.Sealed(s.key); sealed {
		t.Fatal("sealed with a passphrase that was not confirmed")
	}
	if err := setPassphrase(s.asker("", testPass, testPass), &s.out, s.key); err != nil {
		t.Fatal(err)
	}

	// The passphrase is the answer; typing "sign" is none.
	if err := s.sign(s.asker("sign\n", "")); err == nil || s.signed() {
		t.Fatalf("an empty passphrase stops: %v", err)
	}
	if err := s.sign(s.asker("sign\n", "wrong", "wrong", "wrong", testPass)); !errors.Is(err, registry.ErrPassphrase) || s.signed() {
		t.Fatalf("three wrong ones are the end: %v", err)
	}
	if err := s.sign(s.asker("", "wrong", testPass)); err != nil || !s.signed() {
		t.Fatalf("the second try: %v", err)
	}
	if strings.Contains(s.said.String(), "has no passphrase") {
		t.Errorf("it has one:\n%s", &s.said)
	}

	// Changing it needs the old one.
	const next = "another long passphrase"
	if err := setPassphrase(s.asker("", "", next, next), &s.out, s.key); err == nil {
		t.Fatal("changed without the old one")
	}
	if err := setPassphrase(s.asker("", testPass, next, next), &s.out, s.key); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.LoadPrivateKey(s.key, []byte(testPass)); !errors.Is(err, registry.ErrPassphrase) {
		t.Fatalf("the old one still opens it: %v", err)
	}
}

// What is signed is what was shown: a registry edited while the question
// stands is not signed.
func TestSignRefusesAChangeBehindTheQuestion(t *testing.T) {
	s := newSigner(t)
	if err := setPassphrase(s.asker("", testPass, testPass), &s.out, s.key); err != nil {
		t.Fatal(err)
	}
	a := s.asker("")
	a.secret = func() ([]byte, error) {
		s.write("redis-keys.txt", "site:capi: ser-evil\n")
		return []byte(testPass), nil
	}
	if err := s.sign(a); err == nil || !strings.Contains(err.Error(), "changed while") || s.signed() {
		t.Fatalf("got %v", err)
	}
}

func TestSignRefusesUnknownKeysInRulesFile(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newSigner(t)
	s.write("devkit.yaml", "lint:\n  vender_service: ser-vendor\n")
	if err := s.sign(s.asker("sign\n")); err == nil || !strings.Contains(err.Error(), "vender_service") || s.signed() {
		t.Fatalf("expected unknown key rejection, got %v", err)
	}
}

func TestSignDiffBypassesGitCleanFilter(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newSigner(t)
	if err := s.sign(s.asker("sign\n")); err != nil {
		t.Fatal(err)
	}
	s.commit()

	// Configure a git clean filter that strips lines containing "ser-evil" when
	// git reads the working tree during `git diff`.
	s.write(".gitattributes", "redis-keys.txt filter=hideevil\n")
	s.git("config", "filter.hideevil.clean", "grep -v ser-evil")
	s.write("redis-keys.txt", "site:capi: ser-admin ser-member\nwallet: ser-evil\n")

	if err := s.sign(s.asker("sign\n")); err != nil {
		t.Fatalf("sign failed: %v", err)
	}
	said := s.said.String()
	if !strings.Contains(said, "+wallet: ser-evil") {
		t.Fatalf("clean filter hid signed grant from human reviewer:\n%s", said)
	}
	if !s.signed() {
		t.Fatal("expected valid signature on snapshot")
	}
}

func TestSignSignsExactSnapshotShownWithoutTOCTOU(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := newSigner(t)
	if err := setPassphrase(s.asker("", testPass, testPass), &s.out, s.key); err != nil {
		t.Fatal(err)
	}
	if err := s.sign(s.asker("", testPass)); err != nil {
		t.Fatal(err)
	}
	s.commit()

	approved := "site:capi: ser-admin ser-member\n"
	s.write("redis-keys.txt", approved)

	a := s.asker("")
	a.secret = func() ([]byte, error) {
		// Temporarily swap disk to evil and back to approved (ABA) before answering;
		// then verify that even if swapped AFTER the post-prompt check cannot happen,
		// only `approved` (the single snapshot read up front) can ever be signed.
		s.write("redis-keys.txt", "site:capi: ser-admin\nwallet: ser-evil\n")
		s.write("redis-keys.txt", approved)
		return []byte(testPass), nil
	}
	if err := s.sign(a); err != nil {
		t.Fatalf("sign failed: %v", err)
	}
	if !strings.Contains(s.said.String(), "+site:capi: ser-admin ser-member") || strings.Contains(s.said.String(), "ser-evil") {
		t.Fatalf("unexpected diff shown:\n%s", s.said.String())
	}
	// Disk has `approved` -> verifies; swapping disk to `ser-evil` MUST fail verification.
	if !s.signed() {
		t.Fatal("approved content did not verify")
	}
	s.write("redis-keys.txt", "site:capi: ser-admin\nwallet: ser-evil\n")
	if s.signed() {
		t.Fatal("unshown ser-evil content verified against signature")
	}
}
