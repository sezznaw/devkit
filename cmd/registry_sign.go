package cmd

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/term"

	"github.com/sezznaw/devkit/internal/registry"
	"github.com/sezznaw/devkit/internal/ui"
	"github.com/sezznaw/devkit/internal/workspace"
)

// A signature says that the owner of the registries has seen what they grant.
// So sign shows what changed since the last signature and then asks the person
// at the terminal. Two things keep a program from answering for them: without
// a terminal sign refuses, and a key with a passphrase (devkit registry
// passwd) cannot be used, or read, without it. The first is a fence, the
// second the lock: a program can make itself a terminal.
//
// 签名的意思是：登记表的主人看过这些授权。所以 sign 先显示自上次签名以来改了什么，再问终端前的人。
// 挡住程序代签的有两样：没有终端就拒绝；私钥设了密码（devkit registry passwd）的话，没有密码既用不了也读不出。
// 前一样是栅栏，后一样才是锁：程序可以给自己造一个终端。

// asker talks to the person at the terminal; tests put their own in its place.
type asker struct {
	terminal bool
	in       *bufio.Reader
	out      io.Writer
	secret   func() ([]byte, error)
}

func stdAsker() *asker {
	fd := int(os.Stdin.Fd())
	return &asker{
		terminal: term.IsTerminal(fd),
		in:       bufio.NewReader(os.Stdin),
		out:      os.Stderr,
		secret:   func() ([]byte, error) { return term.ReadPassword(fd) },
	}
}

func (a *asker) line(prompt string) string {
	fmt.Fprint(a.out, prompt)
	s, _ := a.in.ReadString('\n')
	return strings.TrimSpace(s)
}

func (a *asker) password(prompt string) ([]byte, error) {
	fmt.Fprint(a.out, prompt)
	b, err := a.secret()
	fmt.Fprintln(a.out)
	return b, err
}

// errNeedsPerson is the answer to a program, so it says what the program is to
// do instead.
func errNeedsPerson(command string) error {
	return fmt.Errorf("%s needs a person at a terminal: a signature says that the owner has seen what the registries grant. "+
		"An AI agent or a script does not sign; it says in its report that the registries changed and have to be signed. "+
		"The owner runs the command in a terminal window of their own", command)
}

// openKey loads the signing key, asking for its passphrase when it has one,
// three times at most.
func (a *asker) openKey(path string) (priv ed25519.PrivateKey, sealed bool, err error) {
	if sealed, err = registry.Sealed(path); err != nil || !sealed {
		if err == nil {
			priv, err = registry.LoadPrivateKey(path, nil)
		}
		return priv, sealed, err
	}
	for range 3 {
		pass, err := a.password("Passphrase of the signing key (empty: stop): ")
		if err != nil {
			return nil, sealed, err
		}
		if len(pass) == 0 {
			return nil, sealed, errors.New("not signed")
		}
		if priv, err = registry.LoadPrivateKey(path, pass); !errors.Is(err, registry.ErrPassphrase) {
			return priv, sealed, err
		}
		fmt.Fprintln(a.out, registry.ErrPassphrase)
	}
	return nil, sealed, registry.ErrPassphrase
}

// signRegistries is devkit registry sign.
func signRegistries(a *asker, stdout io.Writer, dir, keyPath string, team ed25519.PublicKey) error {
	files, err := registry.Files(dir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("%s has no %s: nothing to sign", dir, registry.RulesFile)
	}
	if err := workspace.CheckProjectRules(dir); err != nil {
		return fmt.Errorf("refusing to sign %s with invalid or unknown keys: %w", registry.RulesFile, err)
	}
	if registry.Verify(dir, team) == nil {
		fmt.Fprintf(stdout, "%s: signed and unchanged, nothing to do\n", strings.Join(files, ", "))
		return nil
	}
	if !a.terminal {
		return errNeedsPerson("devkit registry sign")
	}
	shown, err := registry.Manifest(dir, files)
	if err != nil {
		return err
	}
	showChanges(a.out, dir, files, registry.LastSigned(dir, team))
	priv, sealed, err := a.openKey(keyPath)
	if err != nil {
		return err
	}
	if !sealed { // a passphrase is an answer already
		if a.line(`Type "sign" to sign this: `) != "sign" {
			return errors.New("not signed")
		}
	}
	if now, err := registry.Manifest(dir, files); err != nil || now != shown {
		return errors.New("not signed: a registry changed while you were reading; run the command again")
	}
	if files, err = registry.Sign(dir, priv); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "signed %s -> %s\n", strings.Join(files, ", "), filepath.Join(dir, registry.SigFile))
	if !sealed {
		fmt.Fprintln(a.out, ui.Stderr.Attention("the signing key has no passphrase")+": every program you run, an AI agent among them, can read it and sign. Set one: devkit registry passwd")
	}
	return nil
}

// showChanges prints what the registries grant now that they did not when they
// were last signed. The signed text is looked up in git by the hash in the
// signature, not by the commit that last touched registry.sig: a commit that
// edits both would otherwise show no change at all.
func showChanges(w io.Writer, dir string, files []string, last map[string]string) {
	if len(last) == 0 {
		fmt.Fprintf(w, "There is no valid signature yet. Read %s in full before you sign.\n\n", strings.Join(files, " and "))
		return
	}
	for _, f := range files {
		now, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil || hexSum(now) == last[f] {
			continue
		}
		if last[f] == "" {
			fmt.Fprintf(w, "%s is new among the registries. Read it in full before you sign.\n\n", f)
			continue
		}
		commit := signedCommit(dir, f, last[f])
		if commit == "" {
			fmt.Fprintf(w, "%s changed, and git does not have the text that was signed. Read it in full before you sign.\n\n", f)
			continue
		}
		// no settings of the repository between the owner and the text
		diff, err := exec.Command("git", "-C", dir, "diff", "--no-ext-diff", "--no-textconv", "--text", "--no-color", commit, "--", f).Output()
		if err != nil || len(diff) == 0 {
			fmt.Fprintf(w, "%s changed, and git does not show how (%v). Read it in full before you sign.\n\n", f, err)
			continue
		}
		fmt.Fprintf(w, "%s since it was last signed:\n%s\n", f, paintDiff(string(diff)))
	}
	for f := range last {
		if !slices.Contains(files, f) {
			fmt.Fprintf(w, "%s is no longer among the registries.\n\n", f)
		}
	}
}

// signedCommit is the newest commit in which the file has the signed content,
// "" when there is none.
func signedCommit(dir, file, sum string) string {
	out, err := exec.Command("git", "-C", dir, "log", "--format=%H", "--", file).Output()
	if err != nil {
		return ""
	}
	for _, c := range strings.Fields(string(out)) {
		text, err := exec.Command("git", "-C", dir, "show", c+":./"+file).Output()
		if err == nil && hexSum(text) == sum {
			return c
		}
	}
	return ""
}

func hexSum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// paintDiff colours the lines of a diff and writes what is not printable as
// its escape (\x1b): a control sequence in a registry could otherwise hide a
// line from the person who is about to sign it.
func paintDiff(diff string) string {
	var b strings.Builder
	for _, line := range strings.Split(strings.TrimRight(diff, "\n"), "\n") {
		var l strings.Builder
		for _, r := range line {
			if r == '\t' || unicode.IsPrint(r) {
				l.WriteRune(r)
			} else {
				l.WriteString(strings.Trim(strconv.QuoteRune(r), "'"))
			}
		}
		text := l.String()
		switch {
		case strings.HasPrefix(text, "+"):
			text = ui.Stderr.Green(text)
		case strings.HasPrefix(text, "-"):
			text = ui.Stderr.Red(text)
		}
		b.WriteString(text + "\n")
	}
	return b.String()
}

// setPassphrase is devkit registry passwd.
func setPassphrase(a *asker, stdout io.Writer, keyPath string) error {
	if !a.terminal {
		return errNeedsPerson("devkit registry passwd")
	}
	priv, _, err := a.openKey(keyPath)
	if err != nil {
		return err
	}
	pass, err := a.password(fmt.Sprintf("New passphrase (at least %d characters): ", registry.MinPassphrase))
	if err != nil {
		return err
	}
	again, err := a.password("Again: ")
	if err != nil {
		return err
	}
	if !bytes.Equal(pass, again) {
		return errors.New("the two are not the same; nothing changed")
	}
	if err := registry.Seal(keyPath, priv, pass); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%s now needs the passphrase. Keep it in your password manager, not on this machine in plain text: without it the key is lost, and a new key means a new devkit release. A copy of the old key file (a backup) still works without it\n", keyPath)
	return nil
}
