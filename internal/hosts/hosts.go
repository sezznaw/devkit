// Package hosts keeps the GitLab servers a developer saved a token for (devkit
// auth) and the projects pulled from them (devkit pull), in
// ~/.devkit/hosts.yaml (mode 600). The token is also written to ~/.netrc,
// which git (clone, push) and go (private modules) read, so one token
// serves all three.
package hosts

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/devkit-infra/devkit/internal/config"
)

const File = "hosts.yaml"

type Host struct {
	Token    string `yaml:"token"`
	Username string `yaml:"username,omitempty"`
}

type Project struct {
	Host  string `yaml:"host"`  // https://gitlab.example.com
	Group string `yaml:"group"` // sportsbook
	Dir   string `yaml:"dir"`   // where it was pulled last
}

type Store struct {
	Hosts    map[string]Host    `yaml:"hosts"`    // keyed by https://host
	Projects map[string]Project `yaml:"projects"` // keyed by project name
}

func path() (string, error) {
	dir, err := config.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, File), nil
}

func Load() (*Store, error) {
	s := &Store{Hosts: map[string]Host{}, Projects: map[string]Project{}}
	p, err := path()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if s.Hosts == nil {
		s.Hosts = map[string]Host{}
	}
	if s.Projects == nil {
		s.Projects = map[string]Project{}
	}
	return s, nil
}

func (s *Store) Save() error {
	p, err := path()
	if err != nil {
		return err
	}
	b, err := yaml.Marshal(s)
	if err != nil {
		return err
	}
	return writeAtomic0600(p, b)
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// Normalize turns "gitlab.example.com", "https://gitlab.example.com/" or
// "https://gitlab.example.com/sportsbook" into "https://gitlab.example.com".
// Plain http:// is rejected except for loopback test servers so tokens never
// travel in cleartext.
func Normalize(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("not a GitLab address: %q", raw)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return "", fmt.Errorf("refusing insecure http GitLab address %q: use https:// so credentials are not sent in plain text", raw)
		}
	default:
		return "", fmt.Errorf("unsupported scheme %q in GitLab address %q: use https://", u.Scheme, raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

// Hostname is the bare host name (without port) of a normalized address.
func Hostname(host string) string {
	if u, err := url.Parse(host); err == nil && u.Hostname() != "" {
		return u.Hostname()
	}
	if h, _, err := net.SplitHostPort(host); err == nil && h != "" {
		return h
	}
	return host
}

// WriteNetrc puts (or replaces) the entire machine stanza for hostname in
// ~/.netrc (mode 0600, atomic rename), preserving comments, default, macdef
// and other single- or multi-line machine entries. The login name GitLab
// expects for a personal access token is "oauth2".
func WriteNetrc(hostname, token string) (string, error) {
	hostname = Hostname(strings.TrimSpace(hostname))
	token = strings.TrimSpace(token)
	if hostname == "" || strings.ContainsAny(hostname, " \t\r\n") {
		return "", fmt.Errorf("invalid netrc hostname %q", hostname)
	}
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", fmt.Errorf("invalid netrc token")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	p := filepath.Join(home, ".netrc")
	existing, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	out := rewriteNetrc(string(existing), hostname, token)
	return p, writeAtomic0600(p, []byte(out))
}

func rewriteNetrc(content, targetHost, token string) string {
	rawLines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	// Drop a single trailing empty element produced by Split on a newline-terminated file.
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}

	// First pass: collect non-comment tokens outside macdef bodies so we know
	// the argument of every `machine <host>` even when `<host>` sits on the next line.
	type tokPos struct {
		line int
		idx  int
		val  string
	}
	var all []tokPos
	inMacdef := false
	expectMacdefName := false
	for li, line := range rawLines {
		if inMacdef {
			if line == "" {
				inMacdef = false
			}
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(line)
		for fi, f := range fields {
			all = append(all, tokPos{line: li, idx: fi, val: f})
			if expectMacdefName {
				expectMacdefName = false
				inMacdef = true
				break
			}
			if f == "macdef" {
				expectMacdefName = true
			}
		}
	}

	// Mark each token with whether it belongs to a stanza for targetHost.
	dropTok := make([]bool, len(all))
	dropping := false
	expectArg := ""
	for i := 0; i < len(all); i++ {
		w := all[i].val
		if expectArg != "" {
			if expectArg == "machine" {
				dropping = Hostname(w) == targetHost || w == targetHost
			}
			expectArg = ""
			dropTok[i] = dropping
			continue
		}
		switch w {
		case "machine":
			// Peek next token to decide whether this machine stanza is targetHost.
			if i+1 < len(all) {
				next := all[i+1].val
				dropping = Hostname(next) == targetHost || next == targetHost
			} else {
				dropping = false
			}
			expectArg = "machine"
			dropTok[i] = dropping
		case "default":
			dropping = false
			dropTok[i] = false
		case "macdef":
			dropping = false
			expectArg = "macdef"
			dropTok[i] = false
		case "login", "password", "passwd", "account":
			expectArg = w
			dropTok[i] = dropping
		default:
			dropTok[i] = dropping
		}
	}

	byLine := map[int][]int{}
	for ti, tp := range all {
		byLine[tp.line] = append(byLine[tp.line], ti)
	}

	var kept []string
	inMacdef = false
	expectMacdefName = false
	suppressComments := false
	for li, line := range rawLines {
		if inMacdef {
			kept = append(kept, line)
			if line == "" {
				inMacdef = false
			}
			continue
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			if !suppressComments {
				kept = append(kept, line)
			}
			continue
		}
		tidxs := byLine[li]
		for _, ti := range tidxs {
			if expectMacdefName {
				expectMacdefName = false
				inMacdef = true
				break
			}
			if all[ti].val == "macdef" {
				expectMacdefName = true
			}
		}
		allDropped := len(tidxs) > 0
		noneDropped := true
		for _, ti := range tidxs {
			if dropTok[ti] {
				noneDropped = false
			} else {
				allDropped = false
			}
		}
		switch {
		case noneDropped:
			kept = append(kept, line)
			suppressComments = len(tidxs) > 0 && dropTok[tidxs[len(tidxs)-1]]
		case allDropped:
			suppressComments = true
		default:
			// Mixed single line with multiple machine entries: keep surviving tokens.
			var rem []string
			for _, ti := range tidxs {
				if !dropTok[ti] {
					rem = append(rem, all[ti].val)
				}
			}
			if len(rem) > 0 {
				kept = append(kept, strings.Join(rem, " "))
			}
			suppressComments = dropTok[tidxs[len(tidxs)-1]]
		}
	}

	kept = append(kept, fmt.Sprintf("machine %s login oauth2 password %s", targetHost, token))
	return strings.Join(kept, "\n") + "\n"
}

func writeAtomic0600(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
