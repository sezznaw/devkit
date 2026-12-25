// Package manifest tracks which components are installed in a project.
//
// The manifest lives at <project>/.devkit/manifest.json and records, for every
// component, the installed version, the variables it was rendered with, and a
// hash of every file it wrote. The hashes let `devkit update` tell whether the
// user modified a file since installation.
package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	DirName  = ".devkit"
	FileName = "manifest.json"
	Schema   = 1
)

type Manifest struct {
	Schema     int                   `json:"schema"`
	Components map[string]*Installed `json:"components"`

	path string
}

type Installed struct {
	Version     string    `json:"version"`
	InstalledAt time.Time `json:"installedAt"`
	// Vars are the values the files were last rendered with.
	Vars map[string]string `json:"vars,omitempty"`
	Deps []string          `json:"deps,omitempty"`
	// Files maps project-relative path (slash separated) to "sha256:<hex>".
	Files map[string]string `json:"files"`
	// PendingHook is the kind of the hooks ("post_update") that did not run to
	// their end after the files of Version were written. It is saved with the
	// new version and cleared when they succeed: they are what moves go.mod to
	// the team's versions, so a service whose hook failed is not up to date,
	// whatever Version says. The kind and not the commands: this file is
	// committed, and what runs comes from the template.
	PendingHook string `json:"pendingHook,omitempty"`
}

// ValidRelPath reports whether rel is a clean, slash-separated path strictly
// inside a service root (no leading `/`, no `..`, no backslashes).
func ValidRelPath(rel string) bool {
	if rel == "" || rel == "." || strings.Contains(rel, `\`) || strings.HasPrefix(rel, "/") {
		return false
	}
	if path.Clean(rel) != rel {
		return false
	}
	return filepath.IsLocal(filepath.FromSlash(rel))
}

// WriteAtomic writes content to dst via a sibling temp file, explicit chmod
// (unaffected by umask) and atomic rename.
func WriteAtomic(dst string, content []byte, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".devkit-write-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func(err error) error {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(content); err != nil {
		return cleanup(err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, mode.Perm()); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// FilePath returns the manifest location for a project root.
func FilePath(root string) string {
	return filepath.Join(root, DirName, FileName)
}

// Exists reports whether root has a manifest.
func Exists(root string) bool {
	_, err := os.Stat(FilePath(root))
	return err == nil
}

// New creates an empty manifest for root (not yet written).
func New(root string) *Manifest {
	return &Manifest{Schema: Schema, Components: map[string]*Installed{}, path: FilePath(root)}
}

// Load reads the manifest of root. A missing manifest is an error; use Exists/New.
func Load(root string) (*Manifest, error) {
	p := FilePath(root)
	data, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s is not a service created by devkit (no %s); create one with `devkit ngs <service>`", root, filepath.Join(DirName, FileName))
		}
		return nil, err
	}
	m := &Manifest{path: p}
	if err := json.Unmarshal(data, m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", p, err)
	}
	if m.Schema > Schema {
		return nil, fmt.Errorf("%s uses schema %d, this devkit only understands up to %d; please upgrade devkit", p, m.Schema, Schema)
	}
	if m.Components == nil {
		m.Components = map[string]*Installed{}
	}
	if err := m.validate(p); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manifest) validate(where string) error {
	for name, c := range m.Components {
		if c == nil {
			return fmt.Errorf("parse %s: component %q entry is null", where, name)
		}
		if c.Files == nil {
			c.Files = map[string]string{}
		}
		for rel := range c.Files {
			if !ValidRelPath(rel) {
				return fmt.Errorf("parse %s: component %q has path %q outside service root", where, name, rel)
			}
		}
	}
	return nil
}

// Save writes the manifest atomically with stable key ordering.
func (m *Manifest) Save() error {
	if err := m.validate(m.path); err != nil {
		return err
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return WriteAtomic(m.path, append(data, '\n'), 0o644)
}

// Names returns installed component names, sorted.
func (m *Manifest) Names() []string {
	names := make([]string, 0, len(m.Components))
	for n := range m.Components {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Owner returns which installed component wrote the given project-relative path, if any.
func (m *Manifest) Owner(rel string) (string, bool) {
	for name, c := range m.Components {
		if c != nil {
			if _, ok := c.Files[rel]; ok {
				return name, true
			}
		}
	}
	return "", false
}

// HashBytes computes the "sha256:<hex>" digest of in-memory content.
func HashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// Dependents returns installed components that list name as a dependency.
func (m *Manifest) Dependents(name string) []string {
	var out []string
	for other, c := range m.Components {
		if c == nil {
			continue
		}
		for _, d := range c.Deps {
			if d == name {
				out = append(out, other)
			}
		}
	}
	sort.Strings(out)
	return out
}

// HashFile computes the "sha256:<hex>" digest of a file.
func HashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

// FileState describes how an installed file compares to the manifest.
type FileState int

const (
	Unchanged FileState = iota
	Modified
	Missing
)

func (s FileState) String() string {
	switch s {
	case Modified:
		return "modified"
	case Missing:
		return "missing"
	default:
		return "unchanged"
	}
}

// CheckFiles compares every recorded file of a component with what is on disk.
func (m *Manifest) CheckFiles(root, name string) (map[string]FileState, error) {
	c, ok := m.Components[name]
	if !ok || c == nil {
		return nil, fmt.Errorf("component %q is not installed", name)
	}
	states := map[string]FileState{}
	for rel, want := range c.Files {
		if !ValidRelPath(rel) {
			return nil, fmt.Errorf("component %q tracks invalid path %q outside service root", name, rel)
		}
		got, err := HashFile(filepath.Join(root, filepath.FromSlash(rel)))
		switch {
		case errors.Is(err, os.ErrNotExist):
			states[rel] = Missing
		case err != nil:
			return nil, err
		case got != want:
			states[rel] = Modified
		default:
			states[rel] = Unchanged
		}
	}
	return states, nil
}
