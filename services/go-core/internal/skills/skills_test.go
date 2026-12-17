package skills

import (
	"errors"
	"strings"
	"testing"
)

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
