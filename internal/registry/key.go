package registry

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/argon2"
)

// The signing key in its file, one line:
//
//	ed25519-seed:<seed>                         as keygen writes it
//	ed25519-seed-argon2id-v1:<salt>:<sealed>    with a passphrase (devkit registry passwd)
//
// The file is 0600, which keeps other accounts out but not the programs the
// owner runs, an AI agent among them. Only the passphrase does that: a check
// for a terminal can be fooled with a pseudo-terminal, and whoever can read
// the plain key can sign without devkit. v1 stands for the parameters below;
// other parameters get another name.
//
// 私钥文件是 0600，挡得住别的账户，挡不住主人自己运行的程序（AI 代理就是其中之一）。能挡住的只有密码：
// 终端检查可以用伪终端骗过去，读得到明文私钥的程序不用 devkit 也能签。
const (
	keyPrefix    = "ed25519-seed:"
	sealedPrefix = "ed25519-seed-argon2id-v1:"
	saltSize     = 16

	// MinPassphrase is the shortest passphrase Seal takes.
	MinPassphrase = 12
)

// ErrPassphrase is the error for a passphrase that does not open the key.
var ErrPassphrase = errors.New("wrong passphrase")

// sealer is the cipher for a passphrase: argon2id (64 MiB, 3 passes, about a
// tenth of a second) into AES-256-GCM.
func sealer(pass, salt []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(argon2.IDKey(pass, salt, 3, 64*1024, 4, 32))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func readKey(keyPath string) (string, error) {
	data, err := os.ReadFile(keyPath)
	if err != nil {
		return "", fmt.Errorf("read signing key: %w (run `devkit registry keygen` on the machine that grants ownership)", err)
	}
	s := strings.TrimSpace(string(data))
	if !strings.HasPrefix(s, keyPrefix) && !strings.HasPrefix(s, sealedPrefix) {
		return "", fmt.Errorf("%s is not a devkit registry key", keyPath)
	}
	return s, nil
}

// Sealed says whether the key at keyPath needs a passphrase.
func Sealed(keyPath string) (bool, error) {
	s, err := readKey(keyPath)
	return strings.HasPrefix(s, sealedPrefix), err
}

// LoadPrivateKey reads the signing key; pass is ignored for a key without a
// passphrase. A wrong one is ErrPassphrase.
func LoadPrivateKey(keyPath string, pass []byte) (ed25519.PrivateKey, error) {
	s, err := readKey(keyPath)
	if err != nil {
		return nil, err
	}
	bad := fmt.Errorf("%s: bad key", keyPath)
	var seed []byte
	if rest, ok := strings.CutPrefix(s, sealedPrefix); ok {
		saltB64, sealedB64, _ := strings.Cut(rest, ":")
		salt, err1 := base64.StdEncoding.DecodeString(saltB64)
		sealed, err2 := base64.StdEncoding.DecodeString(sealedB64)
		if err1 != nil || err2 != nil || len(salt) != saltSize {
			return nil, bad
		}
		gcm, err := sealer(pass, salt)
		if err != nil {
			return nil, err
		}
		if len(sealed) < gcm.NonceSize() {
			return nil, bad
		}
		n := gcm.NonceSize()
		if seed, err = gcm.Open(nil, sealed[:n], sealed[n:], []byte(sealedPrefix)); err != nil {
			return nil, ErrPassphrase
		}
	} else if seed, err = base64.StdEncoding.DecodeString(strings.TrimPrefix(s, keyPrefix)); err != nil {
		return nil, bad
	}
	if len(seed) != ed25519.SeedSize {
		return nil, bad
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// Seal rewrites the file at keyPath with priv under a passphrase. The new file
// is complete and opens with the passphrase before it takes the old one's
// place: there is no other copy of this key.
func Seal(keyPath string, priv ed25519.PrivateKey, pass []byte) error {
	if len(pass) < MinPassphrase {
		return fmt.Errorf("the passphrase needs at least %d characters", MinPassphrase)
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	gcm, err := sealer(pass, salt)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	sealed := gcm.Seal(nonce, nonce, priv.Seed(), []byte(sealedPrefix))
	line := sealedPrefix + base64.StdEncoding.EncodeToString(salt) + ":" + base64.StdEncoding.EncodeToString(sealed) + "\n"

	tmp, err := os.CreateTemp(filepath.Dir(keyPath), ".registry.key-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // gone already once it was renamed
	_, err = tmp.WriteString(line)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	back, err := LoadPrivateKey(tmp.Name(), pass)
	if err != nil || !bytes.Equal(back, priv) {
		return fmt.Errorf("the new key file does not read back (%v); %s is unchanged", err, keyPath)
	}
	return os.Rename(tmp.Name(), keyPath)
}
