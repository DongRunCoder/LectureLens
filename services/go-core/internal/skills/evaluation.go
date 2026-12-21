package skills

import "slices"

// PinSkill creates an isolated registry for an evaluation of the supplied effective Skill.
func PinSkill(skill Skill) (*Registry, error) {
	registry, err := NewRegistry("")
	if err != nil {
		return nil, err
	}
	skill.SourcePath = ""
	skill.AllowedTools = slices.Clone(skill.AllowedTools)
	registry.builtins[skill.ID] = skill
	return registry, nil
}
