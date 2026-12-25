package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAIPointersSelectWriteClean(t *testing.T) {
	dir := t.TempDir()
	sel, err := SelectAIPointers([]string{"claude"})
	if err != nil || len(sel) != 2 { // CLAUDE.md needs AGENTS.md
		t.Fatalf("claude selects CLAUDE.md + AGENTS.md: %v %v", sel, err)
	}
	written, err := WriteAIPointers(dir, sel)
	if err != nil || len(written) != 2 {
		t.Fatalf("%v %v", written, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md")); string(b) != "@AGENTS.md\n" {
		t.Errorf("CLAUDE.md: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md")); !strings.Contains(string(b), "idl/AGENTS.md") {
		t.Errorf("AGENTS.md points at the source")
	}
	if _, err := os.Stat(filepath.Join(dir, ".cursor")); err == nil {
		t.Error("only the asked tools are written")
	}
	if _, err := SelectAIPointers([]string{"nope"}); err == nil {
		t.Error("unknown tool is an error")
	}
	all, _ := SelectAIPointers([]string{"all"})
	if len(all) != len(AIPointerFiles) {
		t.Errorf("all = %d", len(all))
	}
	WriteAIPointers(dir, all)
	os.WriteFile(filepath.Join(dir, "GEMINI.md"), []byte("my own notes\n"), 0o644)
	present := PresentAIPointers(dir)
	if present["cursor"] != "devkit" || present["gemini"] != "yours" {
		t.Errorf("present: %v", present)
	}
	removed, err := CleanAIPointers(dir)
	if err != nil || len(removed) != len(AIPointerFiles)-1 {
		t.Fatalf("clean removes devkit's files only: %d %v", len(removed), err)
	}
	if _, err := os.Stat(filepath.Join(dir, "GEMINI.md")); err != nil {
		t.Error("the edited file is kept")
	}
	if _, err := os.Stat(filepath.Join(dir, ".cursor")); err == nil {
		t.Error("empty directories are removed")
	}
	if !strings.Contains(AIToolList(), "Cursor") {
		t.Error("tool list")
	}
}

func TestWriteAIPointersProtectsUserFilesSymlinksAndIDLRepo(t *testing.T) {
	dir := t.TempDir()
	// 1. Existing user-authored CLAUDE.md is refused unless force=true.
	userClaude := filepath.Join(dir, "CLAUDE.md")
	os.WriteFile(userClaude, []byte("# My personal project notes\n"), 0o644)
	sel, err := SelectAIPointers([]string{"claude"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteAIPointers(dir, sel); err == nil {
		t.Fatal("expected refusal when CLAUDE.md has user-authored content")
	}
	if b, _ := os.ReadFile(userClaude); string(b) != "# My personal project notes\n" {
		t.Fatalf("user CLAUDE.md overwritten: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "AGENTS.md")); err == nil {
		t.Fatal("AGENTS.md should not have been partially written when pre-validation refused CLAUDE.md")
	}
	if written, err := WriteAIPointersForce(dir, sel, true); err != nil || len(written) != 2 {
		t.Fatalf("force write failed: written=%v err=%v", written, err)
	}

	// 2. Symlink AGENTS.md -> idl/AGENTS.md is refused even with force=true so the guide itself is never clobbered.
	idlAgents := filepath.Join(dir, "idl", "AGENTS.md")
	os.MkdirAll(filepath.Dir(idlAgents), 0o755)
	os.WriteFile(idlAgents, []byte("# Team Development Guide\n"), 0o644)
	os.Remove(filepath.Join(dir, "AGENTS.md"))
	if err := os.Symlink(idlAgents, filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteAIPointersForce(dir, sel, true); err == nil {
		t.Fatal("expected refusal on symlinked AGENTS.md")
	}
	if b, _ := os.ReadFile(idlAgents); string(b) != "# Team Development Guide\n" {
		t.Fatalf("guide target clobbered through symlink: %q", b)
	}

	// 3. Writing directly into an IDL repository is refused.
	idlRepo := t.TempDir()
	os.WriteFile(filepath.Join(idlRepo, ConfigFile), []byte("lint:\n  vendor_service: ser-vendor\n"), 0o644)
	if _, err := WriteAIPointersForce(idlRepo, sel, true); err == nil {
		t.Fatal("expected refusal when target directory is an IDL repository")
	}
}
