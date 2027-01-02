package config

import (
	"slices"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/characters"
)

// Stage gives the name of the list that has a status: proposed, agreed, implemented or verified. Empty: none has it.
func (s *StatusNames) Stage(status string) string {
	folded := characters.Fold(status)
	for _, stage := range stages {
		if slices.ContainsFunc(*stage.of(s), func(name string) bool { return characters.Fold(name) == folded }) {
			return stage.name
		}
	}
	return ""
}

// Lines tell a model what each stage is called.
func (s *StatusNames) Lines() []string {
	lines := make([]string, 0, len(stages))
	for _, stage := range stages {
		names := strings.Join(*stage.of(s), ", ")
		if names == "" {
			names = "this project has no such status"
		}
		lines = append(lines, stage.name+": "+names)
	}
	return lines
}
