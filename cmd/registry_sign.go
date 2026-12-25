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

	"github.com/devkit-infra/devkit/internal/registry"
	"github.com/devkit-infra/devkit/internal/ui"
	"github.com/devkit-infra/devkit/internal/workspace"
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

// signRegistries is devkit registry sign. Every file is read once into memory:
// the diff displayed to the owner is generated directly from those bytes (against
// the previously signed git blob verified by sha256, bypassing any .git/config
// clean filters), and SignSnapshot signs those exact bytes.
func signRegistries(a *asker, stdout io.Writer, dir, keyPath string, team ed25519.PublicKey) error {
	files, snapshot, err := registry.ReadSnapshot(dir)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("%s has no %s: nothing to sign", dir, registry.RulesFile)
	}
	if err := workspace.CheckProjectRulesBytes(filepath.Join(dir, registry.RulesFile), snapshot[registry.RulesFile]); err != nil {
		return fmt.Errorf("refusing to sign %s with invalid or unknown keys: %w", registry.RulesFile, err)
	}
	if registry.VerifySnapshot(dir, files, snapshot, team) == nil {
		fmt.Fprintf(stdout, "%s: signed and unchanged, nothing to do\n", strings.Join(files, ", "))
		return nil
	}
	if !a.terminal {
		return errNeedsPerson("devkit registry sign")
	}
	shown, err := registry.ManifestFromBytes(files, snapshot)
	if err != nil {
		return err
	}
	showChangesSnapshot(a.out, dir, files, snapshot, registry.LastSigned(dir, team))
	priv, sealed, err := a.openKey(keyPath)
	if err != nil {
		return err
	}
	if !sealed { // a passphrase is an answer already
		if a.line(`Type "sign" to sign this: `) != "sign" {
			return errors.New("not signed")
		}
	}
	nowFiles, nowSnap, err := registry.ReadSnapshot(dir)
	if err != nil {
		return errors.New("not signed: a registry changed while you were reading; run the command again")
	}
	if now, err := registry.ManifestFromBytes(nowFiles, nowSnap); err != nil || now != shown {
		return errors.New("not signed: a registry changed while you were reading; run the command again")
	}
	if files, err = registry.SignSnapshot(dir, files, snapshot, priv); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "signed %s -> %s\n", strings.Join(files, ", "), filepath.Join(dir, registry.SigFile))
	if !sealed {
		fmt.Fprintln(a.out, ui.Stderr.Attention("the signing key has no passphrase")+": every program you run, an AI agent among them, can read it and sign. Set one: devkit registry passwd")
	}
	return nil
}

// showChangesSnapshot prints what the registries grant now that they did not
// when they were last signed. The previously signed baseline is looked up in
// git's object store by sha256 (`git show`, which does not run working-tree
// clean filters), and the unified diff is computed in memory against snapshot.
func showChangesSnapshot(w io.Writer, dir string, files []string, snapshot map[string][]byte, last map[string]string) {
	if len(last) == 0 {
		fmt.Fprintf(w, "There is no valid signature yet. Read %s in full before you sign.\n\n", strings.Join(files, " and "))
		return
	}
	for _, f := range files {
		now, ok := snapshot[f]
		if !ok || hexSum(now) == last[f] {
			continue
		}
		if last[f] == "" {
			fmt.Fprintf(w, "%s is new among the registries. Read it in full before you sign.\n\n", f)
			continue
		}
		oldBytes, ok := signedBlob(dir, f, last[f])
		if !ok {
			fmt.Fprintf(w, "%s changed, and git does not have the text that was signed. Read it in full before you sign.\n\n", f)
			continue
		}
		diff := unifiedDiff(f, oldBytes, now)
		if diff == "" {
			fmt.Fprintf(w, "%s changed, and the text differs only in line endings. Read it in full before you sign.\n\n", f)
			continue
		}
		fmt.Fprintf(w, "%s since it was last signed:\n%s\n", f, paintDiff(diff))
	}
	for f := range last {
		if !slices.Contains(files, f) {
			fmt.Fprintf(w, "%s is no longer among the registries.\n\n", f)
		}
	}
}

// signedBlob returns the raw committed bytes of file whose sha256 equals sum.
func signedBlob(dir, file, sum string) ([]byte, bool) {
	out, err := exec.Command("git", "-C", dir, "log", "--all", "--format=%H", "--", file).Output()
	if err != nil {
		return nil, false
	}
	for _, c := range strings.Fields(string(out)) {
		text, err := exec.Command("git", "-C", dir, "show", c+":./"+file).Output()
		if err == nil && hexSum(text) == sum {
			return text, true
		}
	}
	return nil, false
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	text string
}

func splitDiffLines(b []byte) []string {
	if len(b) == 0 {
		return nil
	}
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

// unifiedDiff produces a standard 3-line-context unified diff in memory without
// invoking external tools or git clean/smudge filters.
func unifiedDiff(file string, oldBytes, newBytes []byte) string {
	a := splitDiffLines(oldBytes)
	b := splitDiffLines(newBytes)
	m, n := len(a), len(b)

	var ops []diffOp
	if m*n > 4_000_000 {
		for _, l := range a {
			ops = append(ops, diffOp{'-', l})
		}
		for _, l := range b {
			ops = append(ops, diffOp{'+', l})
		}
	} else {
		stride := n + 1
		dp := make([]int, (m+1)*stride)
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if a[i] == b[j] {
					dp[i*stride+j] = dp[(i+1)*stride+j+1] + 1
				} else {
					down := dp[(i+1)*stride+j]
					right := dp[i*stride+j+1]
					if down >= right {
						dp[i*stride+j] = down
					} else {
						dp[i*stride+j] = right
					}
				}
			}
		}
		i, j := 0, 0
		for i < m && j < n {
			if a[i] == b[j] {
				ops = append(ops, diffOp{' ', a[i]})
				i++
				j++
			} else if dp[(i+1)*stride+j] >= dp[i*stride+j+1] {
				ops = append(ops, diffOp{'-', a[i]})
				i++
			} else {
				ops = append(ops, diffOp{'+', b[j]})
				j++
			}
		}
		for ; i < m; i++ {
			ops = append(ops, diffOp{'-', a[i]})
		}
		for ; j < n; j++ {
			ops = append(ops, diffOp{'+', b[j]})
		}
	}

	const ctxLines = 3
	type hunkRange struct{ lo, hi int }
	var hunks []hunkRange
	for idx, op := range ops {
		if op.kind == ' ' {
			continue
		}
		lo := max(0, idx-ctxLines)
		hi := min(len(ops), idx+ctxLines+1)
		if len(hunks) > 0 && lo <= hunks[len(hunks)-1].hi {
			hunks[len(hunks)-1].hi = hi
		} else {
			hunks = append(hunks, hunkRange{lo, hi})
		}
	}
	if len(hunks) == 0 {
		return ""
	}

	// Precompute 1-based line numbers before each op index.
	oldLine := make([]int, len(ops)+1)
	newLine := make([]int, len(ops)+1)
	oldLine[0], newLine[0] = 1, 1
	for idx, op := range ops {
		oldLine[idx+1] = oldLine[idx]
		newLine[idx+1] = newLine[idx]
		if op.kind != '+' {
			oldLine[idx+1]++
		}
		if op.kind != '-' {
			newLine[idx+1]++
		}
	}

	var out strings.Builder
	fmt.Fprintf(&out, "--- a/%s\n+++ b/%s\n", file, file)
	for _, h := range hunks {
		oCount, nCount := 0, 0
		for _, op := range ops[h.lo:h.hi] {
			if op.kind != '+' {
				oCount++
			}
			if op.kind != '-' {
				nCount++
			}
		}
		oStart := oldLine[h.lo]
		if oCount == 0 {
			oStart--
		}
		nStart := newLine[h.lo]
		if nCount == 0 {
			nStart--
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", oStart, oCount, nStart, nCount)
		for _, op := range ops[h.lo:h.hi] {
			out.WriteByte(op.kind)
			out.WriteString(op.text)
			out.WriteByte('\n')
		}
	}
	return out.String()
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
