package registry

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeal(t *testing.T) {
	key := filepath.Join(t.TempDir(), "registry.key")
	if _, err := Keygen(key); err != nil {
		t.Fatal(err)
	}
	plain, _ := os.ReadFile(key)
	priv, err := LoadPrivateKey(key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if sealed, err := Sealed(key); err != nil || sealed {
		t.Fatalf("keygen writes a key without a passphrase: %v %v", sealed, err)
	}

	if err := Seal(key, priv, []byte("short")); err == nil {
		t.Fatal("a short passphrase is refused")
	}
	if now, _ := os.ReadFile(key); !bytes.Equal(now, plain) {
		t.Fatal("a refused passphrase leaves the key alone")
	}

	pass := []byte("correct horse battery")
	if err := Seal(key, priv, pass); err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(key)
	seed := strings.TrimSpace(strings.TrimPrefix(string(plain), keyPrefix))
	if strings.Contains(string(text), seed) || !strings.HasPrefix(string(text), sealedPrefix) {
		t.Fatal("the seed is still in the file")
	}
	if st, _ := os.Stat(key); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(key), ".registry.key-*")); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
	if sealed, err := Sealed(key); err != nil || !sealed {
		t.Fatalf("sealed: %v %v", sealed, err)
	}
	if back, err := LoadPrivateKey(key, pass); err != nil || !bytes.Equal(back, priv) {
		t.Fatalf("the passphrase opens the same key: %v", err)
	}
	for _, wrong := range []string{"", "correct horse batterz"} {
		if _, err := LoadPrivateKey(key, []byte(wrong)); !errors.Is(err, ErrPassphrase) {
			t.Errorf("passphrase %q: %v", wrong, err)
		}
	}

	// The same key and passphrase never give the same file.
	if err := Seal(key, priv, pass); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.ReadFile(key); bytes.Equal(again, text) {
		t.Fatal("salt and nonce must be new every time")
	}
}

func TestLoadPrivateKeyDamaged(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"not a key": "hello\n", "bad base64": keyPrefix + "!!\n", "short seed": keyPrefix + "AAAA\n",
		"sealed, no parts": sealedPrefix + "\n", "sealed, short": sealedPrefix + "AAAAAAAAAAAAAAAAAAAAAA==:AAAA\n",
	} {
		path := filepath.Join(dir, "k")
		write(t, path, text)
		if _, err := LoadPrivateKey(path, []byte("whatever it is")); err == nil || errors.Is(err, ErrPassphrase) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
