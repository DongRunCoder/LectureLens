package skills

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

//go:embed builtins/*.md
var builtinFS embed.FS

var (
	ErrInvalidSkill      = errors.New("invalid skill")
	ErrSkillNotFound     = errors.New("skill not found")
	ErrBuiltinProtect    = errors.New("builtin skill cannot be changed")
	ErrSkillFileConflict = errors.New("multiple files declare the same skill")
	reSkillID            = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)
)

type Skill struct {
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Domain           string   `json:"domain"`
	Version          string   `json:"version"`
	Description      string   `json:"description"`
	AllowedTools     []string `json:"allowed_tools"`
	VerifierRequired bool     `json:"verifier_required"`
	SocraticStyle    string   `json:"socratic_style"`
	Instructions     string   `json:"instructions"`
	Builtin          bool     `json:"builtin"`
	SourcePath       string   `json:"source_path,omitempty"`
}

type Registry struct {
	mu        sync.RWMutex
	customDir string
	builtins  map[string]Skill
	custom    map[string]Skill
	conflicts map[string]bool
	evolution *sql.DB
}

func NewRegistry(dataDir string) (*Registry, error) {
	r := &Registry{
		builtins: make(map[string]Skill),
		custom:   make(map[string]Skill),
	}
	if strings.TrimSpace(dataDir) != "" {
		r.customDir = filepath.Join(dataDir, "skills")
	}
	if err := r.loadBuiltins(); err != nil {
		return nil, err
	}
	if r.customDir != "" {
		_ = r.ReloadCustom()
	}
	return r, nil
}

func (r *Registry) loadBuiltins() error {
	entries, err := builtinFS.ReadDir("builtins")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		raw, err := builtinFS.ReadFile("builtins/" + entry.Name())
		if err != nil {
			return err
		}
		sk, err := ParseSkillMarkdown(string(raw))
		if err != nil {
			return fmt.Errorf("parse builtin %s: %w", entry.Name(), err)
		}
		sk.Builtin = true
		r.builtins[sk.ID] = sk
	}
	return nil
}

func (r *Registry) ReloadCustom() error {
	if r.customDir == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entries, err := os.ReadDir(r.customDir)
	if err != nil {
		if os.IsNotExist(err) {
			clear(r.custom)
			clear(r.conflicts)
			return nil
		}
		return err
	}
	loaded := make(map[string]Skill)
	conflicts := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !strings.HasSuffix(entry.Name(), ".md") {
			continue
		}
		fullPath := filepath.Join(r.customDir, entry.Name())
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		sk, err := ParseSkillMarkdown(string(raw))
		if err != nil {
			continue
		}
		if _, builtin := r.builtins[sk.ID]; builtin {
			continue
		}
		if _, duplicate := loaded[sk.ID]; duplicate {
			conflicts[sk.ID] = true
			if !strings.EqualFold(entry.Name(), sk.ID+".md") {
				continue
			}
		}
		sk.Builtin = false
		sk.SourcePath = fullPath
		loaded[sk.ID] = sk
	}
	r.custom = loaded
	r.conflicts = conflicts
	return nil
}

func (r *Registry) List() []Skill {
	r.mu.RLock()
	defer r.mu.RUnlock()
	merged := make(map[string]Skill, len(r.builtins)+len(r.custom))
	for k, v := range r.builtins {
		merged[k] = v
	}
	for k, v := range r.custom {
		merged[k] = v
	}
	out := make([]Skill, 0, len(merged))
	for _, v := range merged {
		out = append(out, r.effectiveSkill(v))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Builtin != out[j].Builtin {
			return out[i].Builtin
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (r *Registry) Get(id string) (Skill, bool) {
	key := strings.TrimSpace(id)
	if key == "" {
		key = "general-academic"
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if sk, ok := r.baseSkill(key); ok {
		return r.effectiveSkill(sk), true
	}
	return Skill{}, false
}

func (r *Registry) baseSkill(id string) (Skill, bool) {
	if sk, ok := r.builtins[id]; ok {
		return sk, true
	}
	sk, ok := r.custom[id]
	return sk, ok
}

// BindEvolution lets the registry resolve an approved revision from the same commit
// that publishes its cycle. Custom Markdown remains the editable base.
func (r *Registry) BindEvolution(database *sql.DB) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.evolution = database
}

func (r *Registry) effectiveSkill(base Skill) Skill {
	if r.evolution == nil {
		return base
	}
	var payload string
	err := r.evolution.QueryRowContext(context.Background(), `
		SELECT rule.payload_json FROM rsi_skill_heads h
		JOIN rsi_learned_rules rule ON rule.id = h.rule_id AND rule.active = 1
		WHERE h.skill_id = ? AND h.base_skill_json = ?`, base.ID, base.Snapshot()).Scan(&payload)
	var promoted Skill
	if err == nil && json.Unmarshal([]byte(payload), &promoted) == nil && promoted.ID == base.ID {
		return promoted
	}
	return base
}

// Snapshot ignores the host-specific source path so a backup can be restored elsewhere.
func (sk Skill) Snapshot() string {
	sk.SourcePath = ""
	data, _ := json.Marshal(sk)
	return string(data)
}

func (sk Skill) Revision() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(sk.Snapshot())))
}

// WithBase prevents concurrent edits through this registry while a revision is checked or committed.
func (r *Registry) WithBase(id string, fn func(Skill) error) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	base, ok := r.baseSkill(id)
	if !ok {
		return ErrSkillNotFound
	}
	return fn(base)
}

func (r *Registry) Resolve(id string) Skill {
	if sk, ok := r.Get(id); ok {
		return sk
	}
	if sk, ok := r.Get("general-academic"); ok {
		return sk
	}
	return Skill{ID: "general-academic", Name: "General Academic", AllowedTools: []string{"hybrid_search"}}
}

// WithResolvedSkill keeps the selected definition stable across a binding operation.
// The callback receives whether the requested Skill existed.
func (r *Registry) WithResolvedSkill(id string, fn func(Skill, bool) error) error {
	id = strings.TrimSpace(id)
	if id == "" {
		id = "general-academic"
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if sk, ok := r.baseSkill(id); ok {
		return fn(r.effectiveSkill(sk), true)
	}
	return fn(r.effectiveSkill(r.builtins["general-academic"]), false)
}

func (r *Registry) IsToolAllowed(skillID, toolName string) bool {
	return r.Resolve(skillID).IsToolAllowed(toolName)
}

func (sk Skill) IsToolAllowed(toolName string) bool {
	for _, t := range sk.AllowedTools {
		if strings.EqualFold(strings.TrimSpace(t), strings.TrimSpace(toolName)) {
			return true
		}
	}
	return false
}

func (r *Registry) BuildPromptSection(skillID string) string {
	return r.Resolve(skillID).PromptSection()
}

func (sk Skill) PromptSection() string {
	var b strings.Builder
	fmt.Fprintf(&b, "[Active Discipline Skill: %s (%s, v%s)]\n", sk.Name, sk.ID, sk.Version)
	if sk.Description != "" {
		fmt.Fprintf(&b, "Discipline summary: %s\n", sk.Description)
	}
	if sk.VerifierRequired {
		b.WriteString("Verification Policy: Symbolic/numerical verification via Python sandbox is REQUIRED for mathematical, algorithmic, or quantitative claims.\n")
	}
	if sk.SocraticStyle != "" {
		fmt.Fprintf(&b, "Socratic Scaffolding Style: %s\n", sk.SocraticStyle)
	}
	b.WriteString(strings.TrimSpace(sk.Instructions))
	return b.String()
}

func (r *Registry) SaveCustom(sk Skill) (Skill, error) {
	sk.ID = strings.TrimSpace(strings.ToLower(sk.ID))
	if !reSkillID.MatchString(sk.ID) {
		return Skill{}, fmt.Errorf("%w: skill id must match ^[a-z0-9][a-z0-9-]{1,48}$", ErrInvalidSkill)
	}
	sk.Name = strings.TrimSpace(sk.Name)
	sk.Instructions = strings.TrimSpace(strings.ReplaceAll(sk.Instructions, "\r\n", "\n"))
	if sk.Name == "" || sk.Instructions == "" {
		return Skill{}, fmt.Errorf("%w: name and instructions are required", ErrInvalidSkill)
	}
	if sk.Domain == "" {
		sk.Domain = "custom"
	}
	if sk.Version == "" {
		sk.Version = "1.0"
	}
	if len(sk.AllowedTools) == 0 {
		sk.AllowedTools = []string{"hybrid_search", "trace_prerequisites", "check_mastery"}
	}
	if sk.SocraticStyle == "" {
		sk.SocraticStyle = "guided_concepts"
	}
	sk.Builtin = false
	sk.SourcePath = ""

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, builtin := r.builtins[sk.ID]; builtin {
		return Skill{}, ErrBuiltinProtect
	}
	if r.conflicts[sk.ID] {
		return Skill{}, ErrSkillFileConflict
	}
	md := FormatSkillMarkdown(sk)
	if r.customDir != "" {
		if err := os.MkdirAll(r.customDir, 0o750); err != nil {
			return Skill{}, err
		}
		target := filepath.Join(r.customDir, sk.ID+".md")
		if old := r.custom[sk.ID]; old.SourcePath != "" {
			target = old.SourcePath
		}
		if err := writeSkillMarkdown(target, md); err != nil {
			return Skill{}, err
		}
		sk.SourcePath = target
	}
	r.custom[sk.ID] = sk
	return sk, nil
}

func writeSkillMarkdown(target, markdown string) error {
	staged, err := os.CreateTemp(filepath.Dir(target), ".skill-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(staged.Name())
	_, writeErr := staged.WriteString(markdown)
	if writeErr == nil {
		writeErr = staged.Sync()
	}
	if err := errors.Join(writeErr, staged.Close()); err != nil {
		return err
	}
	return os.Rename(staged.Name(), target)
}

func (r *Registry) DeleteCustom(id string) error {
	return r.DeleteCustomIf(id, nil)
}

// DeleteCustomIf checks references while excluding concurrent binding changes.
func (r *Registry) DeleteCustomIf(id string, check func(string) error) error {
	key := strings.TrimSpace(strings.ToLower(id))
	if !reSkillID.MatchString(key) {
		return ErrInvalidSkill
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, isBuiltin := r.builtins[key]; isBuiltin {
		return ErrBuiltinProtect
	}
	sk, ok := r.custom[key]
	if !ok {
		return ErrSkillNotFound
	}
	if r.conflicts[key] {
		return ErrSkillFileConflict
	}
	if check != nil {
		if err := check(key); err != nil {
			return err
		}
	}
	if sk.SourcePath != "" {
		if err := os.Remove(sk.SourcePath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	delete(r.custom, key)
	return nil
}

func ParseSkillMarkdown(raw string) (Skill, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return Skill{}, fmt.Errorf("%w: missing YAML frontmatter", ErrInvalidSkill)
	}
	rest := normalized[4:]
	endIdx := strings.Index(rest, "\n---\n")
	if endIdx < 0 {
		return Skill{}, fmt.Errorf("%w: unterminated YAML frontmatter", ErrInvalidSkill)
	}
	header := rest[:endIdx]
	body := strings.TrimSpace(rest[endIdx+5:])

	sk := Skill{Version: "1.0", Domain: "general", SocraticStyle: "guided_concepts"}
	for _, line := range strings.Split(header, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) != 2 {
			continue
		}
		k := strings.TrimSpace(strings.ToLower(parts[0]))
		rawValue := strings.TrimSpace(parts[1])
		v, err := strconv.Unquote(rawValue)
		if err != nil {
			v = strings.Trim(rawValue, `"'`)
		}
		switch k {
		case "id":
			sk.ID = strings.ToLower(v)
		case "name":
			sk.Name = v
		case "domain":
			sk.Domain = v
		case "version":
			sk.Version = v
		case "description":
			sk.Description = v
		case "verifier_required":
			sk.VerifierRequired = strings.EqualFold(v, "true")
		case "socratic_style":
			sk.SocraticStyle = v
		case "allowed_tools":
			if json.Unmarshal([]byte(rawValue), &sk.AllowedTools) == nil {
				continue
			}
			v = strings.Trim(v, "[]")
			for _, item := range strings.Split(v, ",") {
				if t := strings.Trim(strings.TrimSpace(item), `"'`); t != "" {
					sk.AllowedTools = append(sk.AllowedTools, t)
				}
			}
		}
	}
	sk.Instructions = body
	if !reSkillID.MatchString(sk.ID) || sk.Name == "" || sk.Instructions == "" {
		return Skill{}, fmt.Errorf("%w: missing required id/name/instructions", ErrInvalidSkill)
	}
	if len(sk.AllowedTools) == 0 {
		sk.AllowedTools = []string{"hybrid_search"}
	}
	return sk, nil
}

func FormatSkillMarkdown(sk Skill) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %q\n", sk.ID)
	fmt.Fprintf(&b, "name: %q\n", sk.Name)
	fmt.Fprintf(&b, "domain: %q\n", sk.Domain)
	fmt.Fprintf(&b, "version: %q\n", sk.Version)
	fmt.Fprintf(&b, "description: %q\n", sk.Description)
	tools, _ := json.Marshal(sk.AllowedTools)
	fmt.Fprintf(&b, "allowed_tools: %s\n", tools)
	fmt.Fprintf(&b, "verifier_required: %t\n", sk.VerifierRequired)
	fmt.Fprintf(&b, "socratic_style: %q\n", sk.SocraticStyle)
	b.WriteString("---\n")
	b.WriteString(strings.TrimSpace(sk.Instructions))
	b.WriteString("\n")
	return b.String()
}
