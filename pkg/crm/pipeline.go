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

// StageRule declares an asynchronous job emitted when a deal enters a target stage.
type StageRule struct {
	OnEnterStage string
	JobTopic     string
}

// Pipeline defines data-driven stages, transitions, required fields, and stage-entry rules.
type Pipeline struct {
	Name                  string
	InitialStage          string
	TerminalStages        map[string]string // stage -> deal status ("won" | "lost")
	AllowedTransitions    map[string]map[string]bool
	RequiredFieldsOnStage map[string][]string
	Rules                 []StageRule
}

// DefaultSalesPipeline returns a standard configurable sales pipeline.
func DefaultSalesPipeline() Pipeline {
	return Pipeline{
		Name:         "default",
		InitialStage: "new",
		TerminalStages: map[string]string{
			"won":  "won",
			"lost": "lost",
		},
		AllowedTransitions: map[string]map[string]bool{
			"new":       {"qualified": true, "lost": true},
			"qualified": {"proposal": true, "lost": true},
			"proposal":  {"won": true, "lost": true, "qualified": true},
			"lost":      {"new": true},
		},
		RequiredFieldsOnStage: map[string][]string{
			"proposal": {"amount"},
			"won":      {"amount"},
		},
		Rules: []StageRule{
			{OnEnterStage: "proposal", JobTopic: "crm.rule.proposal_followup"},
			{OnEnterStage: "won", JobTopic: "crm.rule.deal_won_notify"},
		},
	}
}

// ValidateTransition enforces pipeline stage graph and required deal fields fail-closed.
func (p Pipeline) ValidateTransition(from, to string, dealData map[string]any) error {
	next, ok := p.AllowedTransitions[from]
	if !ok || !next[to] {
		return fmt.Errorf("%w: %w (%s -> %s)", domain.ErrValidation, ErrInvalidStageTransition, from, to)
	}
	for _, field := range p.RequiredFieldsOnStage[to] {
		val, exists := dealData[field]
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
