package crm

import (
	"errors"
	"fmt"
	"strings"

	"github.com/fastygo/server/pkg/domain"
)

var (
	ErrInvalidStageTransition = errors.New("invalid pipeline stage transition")
	ErrMissingStageField      = errors.New("missing required field for target stage")
)

// StageRule declares an asynchronous job emitted when a workflow record enters a target stage.
type StageRule struct {
	OnEnterStage string
	JobTopic     string
}

// Pipeline defines data-driven stages, transitions, required fields, and stage-entry rules.
type Pipeline struct {
	Name                  string
	InitialStage          string
	TerminalStages        map[string]string // stage -> terminal status (e.g. "won", "closed", "resolved")
	AllowedTransitions    map[string]map[string]bool
	RequiredFieldsOnStage map[string][]string
	Rules                 []StageRule
}

// ValidateTransition enforces pipeline stage graph and required record fields fail-closed.
func (p Pipeline) ValidateTransition(from, to string, data map[string]any) error {
	next, ok := p.AllowedTransitions[from]
	if !ok || !next[to] {
		return fmt.Errorf("%w: %w (%s -> %s)", domain.ErrValidation, ErrInvalidStageTransition, from, to)
	}
	for _, field := range p.RequiredFieldsOnStage[to] {
		val, exists := data[field]
		if !exists || val == nil || strings.TrimSpace(fmt.Sprint(val)) == "" {
			return fmt.Errorf("%w: %w (%q required for stage %q)", domain.ErrValidation, ErrMissingStageField, field, to)
		}
	}
	return nil
}

// RulesForStage returns all declarative rules triggered when entering stage.
func (p Pipeline) RulesForStage(stage string) []StageRule {
	var out []StageRule
	for _, r := range p.Rules {
		if r.OnEnterStage == stage {
			out = append(out, r)
		}
	}
	return out
}
