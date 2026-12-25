package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// AIRulesSource is the one file with the project's development flow for AI
// tools, kept in the IDL repository (every developer has that checkout).
const AIRulesSource = "idl/AGENTS.md"

// aiPointer is the text of every pointer file: it only sends the tool to
// the source. Content lives in one place; these files never carry rules.
const aiPointer = `先完整阅读 idl/AGENTS.md，再开始任何任务。它是本项目唯一的开发流程说明，所有 AI 工具共用。
.agents/skills/ 下每个目录是一种任务的分步做法（SKILL.md，devkit ai 装的）；做那种任务前先读它（装了 skill 的工具会自动加载）。
Read idl/AGENTS.md in full before starting any task. It is the project's only development guide, shared by every AI tool.
Each directory under .agents/skills/ holds the steps of one kind of task (SKILL.md, installed by devkit ai); read it before doing that task (tools with skill support load it themselves).
`

// legacyPointer is the text devkit wrote before skills existed; a file with
// it still counts as devkit's (so devkit ai --clean removes it).
const legacyPointer = `先完整阅读 idl/AGENTS.md，再开始任何任务。它是本项目唯一的开发流程说明，所有 AI 工具共用。
Read idl/AGENTS.md in full before starting any task. It is the project's only development guide, shared by every AI tool.
`

// AIPointerFiles are the files the mainstream AI coding tools read
// automatically from the project directory, each pointing at AIRulesSource.
// Written by devkit (ngs / nas / update) and safe to overwrite: they are
// pointers, not content. A tool missing here reads the source when told to.
var AIPointerFiles = []AIPointer{
	{"agents", "AGENTS.md", "Codex, Cursor, GitHub Copilot, Gemini CLI, Zed, Amp, Jules, OpenCode, Warp (any tool that reads AGENTS.md)", aiPointer, nil},
	{"claude", "CLAUDE.md", "Claude Code", "@AGENTS.md\n", []string{"agents"}},
	{"gemini", "GEMINI.md", "Gemini CLI", aiPointer, nil},
	{"qwen", "QWEN.md", "Qwen Code", aiPointer, nil},
	{"iflow", "IFLOW.md", "iFlow CLI", aiPointer, nil},
	{"warp", "WARP.md", "Warp", aiPointer, nil},
	{"copilot", ".github/copilot-instructions.md", "GitHub Copilot (VS Code, JetBrains)", aiPointer, nil},
	{"cursor", ".cursor/rules/project.mdc", "Cursor", "---\ndescription: 项目开发流程 / project development flow\nalwaysApply: true\n---\n" + aiPointer, nil},
	{"windsurf", ".windsurf/rules/project.md", "Windsurf", "---\ntrigger: always_on\n---\n" + aiPointer, nil},
	{"junie", ".junie/guidelines.md", "JetBrains Junie", aiPointer, nil},
	{"kiro", ".kiro/steering/project.md", "Kiro", "---\ninclusion: always\n---\n" + aiPointer, nil},
	{"trae", ".trae/rules/project_rules.md", "Trae", aiPointer, nil},
	{"cline", ".clinerules/project.md", "Cline", aiPointer, nil},
	{"roo", ".roo/rules/project.md", "Roo Code", aiPointer, nil},
	{"augment", ".augment/rules/project.md", "Augment", "---\ntype: always\n---\n" + aiPointer, nil},
	{"continue", ".continue/rules/project.md", "Continue", "---\nalwaysApply: true\n---\n" + aiPointer, nil},
	{"lingma", ".lingma/rules/project.md", "通义灵码 Lingma", aiPointer, nil},
	{"aider", ".aider.conf.yml", "Aider", "# devkit: Aider reads these files into every chat\nread:\n  - idl/AGENTS.md\n", nil},
}

// AIPointer is one tool's pointer file. Needs lists other keys the file
// depends on (CLAUDE.md imports AGENTS.md).
type AIPointer struct {
	Key     string
	Path    string
	Tools   string
	Content string
	Needs   []string
}

// FindAIPointer looks a tool up by key.
func FindAIPointer(key string) (AIPointer, bool) {
	for _, f := range AIPointerFiles {
		if f.Key == key {
			return f, true
		}
	}
	return AIPointer{}, false
}

// SelectAIPointers resolves keys (plus what they need) in list order;
// "all" means every tool.
func SelectAIPointers(keys []string) ([]AIPointer, error) {
	want := map[string]bool{}
	for _, k := range keys {
		if k == "all" {
			for _, f := range AIPointerFiles {
				want[f.Key] = true
			}
			continue
		}
		f, ok := FindAIPointer(k)
		if !ok {
			return nil, fmt.Errorf("unknown AI tool %q; devkit ai lists the known ones", k)
		}
		want[k] = true
		for _, n := range f.Needs {
			want[n] = true
		}
	}
	var out []AIPointer
	for _, f := range AIPointerFiles {
		if want[f.Key] {
			out = append(out, f)
		}
	}
	return out, nil
}

// WriteAIPointers writes the given pointer files in dir and returns the paths
// written. A file that already holds devkit's content is left untouched; an
// existing file with user-authored content, a symlink, or an IDL repository
// target is refused unless force is true (symlinks and IDL repos are always refused).
func WriteAIPointers(dir string, files []AIPointer) ([]string, error) {
	return WriteAIPointersForce(dir, files, false)
}

// WriteAIPointersForce is WriteAIPointers with an explicit force option for
// replacing existing user-authored regular pointer files.
func WriteAIPointersForce(dir string, files []AIPointer, force bool) ([]string, error) {
	if abs, err := filepath.Abs(dir); err == nil && isIDLRepo(abs) {
		return nil, fmt.Errorf("%s is the IDL repository (where the guide itself lives), not a project directory", dir)
	}
	// Pre-validate every target before touching disk so a refusal leaves dir unchanged.
	for _, f := range files {
		if err := checkNoSymlinkChain(dir, f.Path); err != nil {
			return nil, err
		}
		p := filepath.Join(dir, filepath.FromSlash(f.Path))
		st, err := os.Lstat(p)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("%s is a symlink; refusing to overwrite its target", f.Path)
		}
		if !st.Mode().IsRegular() {
			return nil, fmt.Errorf("%s exists and is not a regular file", f.Path)
		}
		if !force {
			cur, rerr := os.ReadFile(p)
			if rerr != nil {
				return nil, rerr
			}
			if !isDevkitPointer(string(cur), f) {
				return nil, fmt.Errorf("%s already exists with your own content; move its rules into %s or pass --force to replace it", f.Path, AIRulesSource)
			}
		}
	}

	var written []string
	for _, f := range files {
		p := filepath.Join(dir, filepath.FromSlash(f.Path))
		if cur, err := os.ReadFile(p); err == nil && string(cur) == f.Content {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return written, err
		}
		if err := os.WriteFile(p, []byte(f.Content), 0o644); err != nil {
			return written, err
		}
		written = append(written, f.Path)
	}
	return written, nil
}

// checkNoSymlinkChain rejects symlinks on any path component of rel under dir.
func checkNoSymlinkChain(dir, rel string) error {
	clean := filepath.Clean(filepath.FromSlash(rel))
	parts := strings.Split(clean, string(filepath.Separator))
	cur := dir
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			shown := filepath.ToSlash(filepath.Join(parts[:i+1]...))
			return fmt.Errorf("%s is a symlink; refusing to write through it", shown)
		}
	}
	return nil
}

// AIToolList is the tools covered, for messages and docs.
func AIToolList() string {
	seen := map[string]bool{}
	var out []string
	for _, f := range AIPointerFiles {
		for _, t := range strings.Split(f.Tools, ", ") {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return strings.Join(out, ", ")
}

// PresentAIPointers says which tools' files exist in dir, and whether each
// is devkit's (same content) or the person's own.
func PresentAIPointers(dir string) map[string]string {
	out := map[string]string{}
	for _, f := range AIPointerFiles {
		cur, err := os.ReadFile(filepath.Join(dir, f.Path))
		if err != nil {
			continue
		}
		if isDevkitPointer(string(cur), f) {
			out[f.Key] = "devkit"
		} else {
			out[f.Key] = "yours"
		}
	}
	return out
}

// CleanAIPointers removes the pointer files devkit wrote (content unchanged;
// a file the person edited is kept) and the directories left empty.
func CleanAIPointers(dir string) ([]string, error) {
	var removed []string
	for _, f := range AIPointerFiles {
		p := filepath.Join(dir, f.Path)
		cur, err := os.ReadFile(p)
		if err != nil || !isDevkitPointer(string(cur), f) {
			continue
		}
		if err := os.Remove(p); err != nil {
			return removed, err
		}
		removed = append(removed, f.Path)
		for d := filepath.Dir(p); d != dir; d = filepath.Dir(d) {
			if os.Remove(d) != nil { // not empty, or gone
				break
			}
		}
	}
	return removed, nil
}

// isDevkitPointer says whether a file's content is one devkit wrote for f,
// now or in an earlier version.
func isDevkitPointer(cur string, f AIPointer) bool {
	if cur == f.Content {
		return true
	}
	return strings.Contains(f.Content, aiPointer) && cur == strings.Replace(f.Content, aiPointer, legacyPointer, 1)
}
