package skills

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegistryKeepsBuiltinsAndLegacyCustomFilesStable(t *testing.T) {
	dir := t.TempDir()
	customDir := filepath.Join(dir, "skills")
	if err := os.Mkdir(customDir, 0o750); err != nil {
		t.Fatal(err)
	}
	shadow := Skill{ID: "general-academic", Name: "Shadow", Instructions: "Overwritten", AllowedTools: []string{"run_python_verify"}}
	if err := os.WriteFile(filepath.Join(customDir, "shadow.md"), []byte(FormatSkillMarkdown(shadow)), 0o600); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(customDir, "user-renamed-file.md")
	custom := Skill{ID: "stable-fixture", Name: `"Methods"`, Domain: "custom", Version: "2.0", Description: "first line\nsecond line",
		SocraticStyle: "guided_concepts", Instructions: "Keep the stated domain.\n\nCheck the conclusion.", AllowedTools: []string{"hybrid_search"}}
	if err := os.WriteFile(legacyPath, []byte(FormatSkillMarkdown(custom)), 0o600); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.SaveCustom(shadow); !errors.Is(err, ErrBuiltinProtect) {
		t.Errorf("saving a built-in shadow returned %v", err)
	}
	if loaded, ok := reg.Get(shadow.ID); !ok || !loaded.Builtin || reg.IsToolAllowed(shadow.ID, "run_python_verify") {
		t.Errorf("built-in shadow loaded: %+v", loaded)
	}
	got, ok := reg.Get(custom.ID)
	if !ok || got.Snapshot() != custom.Snapshot() {
		t.Errorf("metadata changed over a file round trip: %+v", got)
	}
	custom.Description += "\nthird line"
	if _, err := reg.SaveCustom(custom); err != nil {
		t.Fatal(err)
	}
	reloaded, err := NewRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reloaded.Get(custom.ID); !ok || got.Snapshot() != custom.Snapshot() || got.SourcePath != legacyPath {
		t.Errorf("editing a renamed existing skill changed its identity: %+v", got)
	}
	if err := reloaded.DeleteCustom(custom.ID); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.ReloadCustom(); err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Get(custom.ID); ok {
		t.Error("deleted skill reappeared after reload")
	}
	for _, filename := range []string{"stable-fixture.md", "second-copy.md"} {
		if err := os.WriteFile(filepath.Join(customDir, filename), []byte(FormatSkillMarkdown(custom)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := reloaded.ReloadCustom(); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.DeleteCustom(custom.ID); !errors.Is(err, ErrSkillFileConflict) {
		t.Fatalf("deletion could expose a second file with the same ID: %v", err)
	}
}

func TestRegistryBuiltinsAndToolIsolation(t *testing.T) {
	reg, err := NewRegistry(t.TempDir())
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}
	all := reg.List()
	if len(all) < 4 {
		t.Fatalf("expected at least 4 builtin skills, got %d", len(all))
	}

	if !reg.IsToolAllowed("cs-algorithms-systems", "run_python_verify") {
		t.Fatalf("expected cs-algorithms-systems to allow run_python_verify")
	}
	if reg.IsToolAllowed("general-academic", "run_python_verify") {
		t.Fatalf("expected general-academic NOT to allow run_python_verify")
	}

	prompt := reg.BuildPromptSection("quant-finance-econometrics")
	if !strings.Contains(prompt, "SymPy") && !strings.Contains(prompt, "NumPy") {
		t.Fatalf("expected quant prompt instructions, got %q", prompt)
	}
	if !strings.Contains(prompt, "REQUIRED") {
		t.Fatalf("expected verifier policy in prompt, got %q", prompt)
	}
}

func TestRegistryCustomSkillCRUDAndProtection(t *testing.T) {
	dir := t.TempDir()
	reg, err := NewRegistry(dir)
	if err != nil {
		t.Fatalf("NewRegistry failed: %v", err)
	}

	if err := reg.DeleteCustom("cs-algorithms-systems"); !errors.Is(err, ErrBuiltinProtect) {
		t.Fatalf("expected ErrBuiltinProtect, got %v", err)
	}
	if _, err := reg.SaveCustom(Skill{ID: "../escape", Name: "Bad", Instructions: "No"}); !errors.Is(err, ErrInvalidSkill) {
		t.Fatalf("expected path traversal id rejected, got %v", err)
	}

	saved, err := reg.SaveCustom(Skill{
		ID:               "ee-signal-processing",
		Name:             "信号与系统",
		Domain:           "stem-ee",
		Description:      "Fourier/Laplace 变换专题",
		AllowedTools:     []string{"hybrid_search", "run_python_verify"},
		VerifierRequired: true,
		Instructions:     "优先检查收敛域 ROC 与采样定理条件。",
	})
	if err != nil {
		t.Fatalf("SaveCustom failed: %v", err)
	}
	if saved.Builtin {
		t.Fatalf("expected custom skill not marked builtin")
	}

	// Reload from disk to verify persistence.
	reg2, err := NewRegistry(dir)
	if err != nil {
		t.Fatalf("reload NewRegistry failed: %v", err)
	}
	got, ok := reg2.Get("ee-signal-processing")
	if !ok || !strings.Contains(got.Instructions, "ROC") {
		t.Fatalf("expected persisted custom skill, got %+v ok=%v", got, ok)
	}
	if err := reg2.DeleteCustom("ee-signal-processing"); err != nil {
		t.Fatalf("DeleteCustom failed: %v", err)
	}
	if _, ok := reg2.Get("ee-signal-processing"); ok {
		t.Fatalf("expected custom skill deleted")
	}
}
