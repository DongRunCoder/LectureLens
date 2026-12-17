package skills

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

//go:embed builtins/*.md
var builtinFS embed.FS

var (
	ErrInvalidSkill   = errors.New("invalid skill")
	ErrSkillNotFound  = errors.New("skill not found")
	ErrBuiltinProtect = errors.New("builtin skill cannot be deleted")
	reSkillID         = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,48}$`)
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
	entries, err := os.ReadDir(r.customDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	loaded := make(map[string]Skill)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") {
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
		sk.Builtin = false
		sk.SourcePath = fullPath
		loaded[sk.ID] = sk
	}
	r.mu.Lock()
	r.custom = loaded
	r.mu.Unlock()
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
		out = append(out, v)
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
	if sk, ok := r.custom[key]; ok {
		return sk, true
	}
	if sk, ok := r.builtins[key]; ok {
		return sk, true
	}
	return Skill{}, false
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

func (r *Registry) IsToolAllowed(skillID, toolName string) bool {
	sk := r.Resolve(skillID)
	for _, t := range sk.AllowedTools {
		if strings.EqualFold(strings.TrimSpace(t), strings.TrimSpace(toolName)) {
			return true
		}
	}
	return false
}

func (r *Registry) BuildPromptSection(skillID string) string {
	sk := r.Resolve(skillID)
	var b strings.Builder
	fmt.Fprintf(&b, "[Active Discipline Skill: %s (%s, v%s)]\n", sk.Name, sk.ID, sk.Version)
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
	sk.Instructions = strings.TrimSpace(sk.Instructions)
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

	md := FormatSkillMarkdown(sk)
	if r.customDir != "" {
		if err := os.MkdirAll(r.customDir, 0o750); err != nil {
			return Skill{}, err
		}
		target := filepath.Join(r.customDir, sk.ID+".md")
		if err := os.WriteFile(target, []byte(md), 0o640); err != nil {
			return Skill{}, err
		}
		sk.SourcePath = target
	}
	r.mu.Lock()
	r.custom[sk.ID] = sk
	r.mu.Unlock()
	return sk, nil
}

func (r *Registry) DeleteCustom(id string) error {
	key := strings.TrimSpace(strings.ToLower(id))
	if !reSkillID.MatchString(key) {
		return ErrInvalidSkill
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.custom[key]; !ok {
		if _, isBuiltin := r.builtins[key]; isBuiltin {
			return ErrBuiltinProtect
		}
		return ErrSkillNotFound
	}
	delete(r.custom, key)
	if r.customDir != "" {
		_ = os.Remove(filepath.Join(r.customDir, key+".md"))
	}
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
		v := strings.Trim(strings.TrimSpace(parts[1]), `"'`)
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
	fmt.Fprintf(&b, "id: %s\n", sk.ID)
	fmt.Fprintf(&b, "name: %s\n", sk.Name)
	fmt.Fprintf(&b, "domain: %s\n", sk.Domain)
	fmt.Fprintf(&b, "version: \"%s\"\n", sk.Version)
	fmt.Fprintf(&b, "description: %s\n", strings.ReplaceAll(sk.Description, "\n", " "))
	fmt.Fprintf(&b, "allowed_tools: %s\n", strings.Join(sk.AllowedTools, ", "))
	fmt.Fprintf(&b, "verifier_required: %t\n", sk.VerifierRequired)
	fmt.Fprintf(&b, "socratic_style: %s\n", sk.SocraticStyle)
	b.WriteString("---\n")
	b.WriteString(strings.TrimSpace(sk.Instructions))
	b.WriteString("\n")
	return b.String()
}
