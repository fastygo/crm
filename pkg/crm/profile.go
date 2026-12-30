package crm

import (
	"fmt"
	"strings"
	"time"

	"github.com/fastygo/server/pkg/domain"
)

// IntakeMapping maps an intake/inbox collection onto a workflow target collection,
// with optional deduplication into a secondary collection (e.g. contacts).
type IntakeMapping struct {
	SourceCollection     string
	SourceStatusField    string
	PromotedStatusValue  string
	PromotedRefField     string
	TargetCollection     string
	DedupeCollection     string            // optional: empty skips deduplication
	DedupeMatchFields    []string          // fields used to match existing dedupe records
	DedupeFieldMap       map[string]string // dedupe field -> source field
	DedupeFallbackName   string            // optional fallback value for DedupeFallbackField if empty
	DedupeFallbackField  string            // defaults to "name"
	TargetDedupeRefField string            // optional: field on target holding dedupe record ID
	FieldMap             map[string]string // target field -> source field
	Retention            time.Duration     // un-promoted intake retention; 0 = CRM_INTAKE_RETENTION or 30 days, negative disables
}

// StageMapping maps stage transitions and stale scans onto any Entity v3 collection.
type StageMapping struct {
	Collection     string
	PipelineField  string // optional: empty uses the default pipeline
	StageField     string
	StatusField    string
	OpenStatus     string
	ClosedStatuses []string
	ActivityField  string
}

// TimelineSource describes one collection contributing entries to crm.timeline.list.
type TimelineSource struct {
	Collection   string
	Kind         string
	RefField     string
	TimeField    string // optional: empty falls back to record.CreatedAt
	SummaryField string
	DetailField  string // optional: appended in parentheses when non-empty
}

// AuditMapping configures optional append-only audit log writes.
type AuditMapping struct {
	Collection  string // optional: empty disables automatic audit logging
	EntityField string
	ActionField string
	ActorField  string
	DetailField string
	TimeField   string
}

// WorkflowProfile decouples pkg/crm from any hardcoded Entity v3 schema.
type WorkflowProfile struct {
	Name            string
	Intake          IntakeMapping
	Stage           StageMapping
	TimelineSources []TimelineSource
	Audit           AuditMapping
	Pipelines       []Pipeline
}

// Validate checks minimal required mapping fields fail-closed.
func (p WorkflowProfile) Validate() error {
	if strings.TrimSpace(p.Stage.Collection) == "" {
		return fmt.Errorf("%w: workflow profile requires stage.collection", domain.ErrValidation)
	}
	if strings.TrimSpace(p.Stage.StageField) == "" {
		return fmt.Errorf("%w: workflow profile requires stage.stageField", domain.ErrValidation)
	}
	return nil
}

func (p WorkflowProfile) normalized() WorkflowProfile {
	if strings.TrimSpace(p.Stage.OpenStatus) == "" {
		p.Stage.OpenStatus = "open"
	}
	if strings.TrimSpace(p.Intake.PromotedStatusValue) == "" {
		p.Intake.PromotedStatusValue = "promoted"
	}
	if strings.TrimSpace(p.Intake.TargetCollection) == "" {
		p.Intake.TargetCollection = p.Stage.Collection
	}
	if p.Intake.DedupeFallbackName != "" && p.Intake.DedupeFallbackField == "" {
		p.Intake.DedupeFallbackField = "name"
	}
	if p.Audit.Collection != "" {
		if p.Audit.EntityField == "" {
			p.Audit.EntityField = "entityId"
		}
		if p.Audit.ActionField == "" {
			p.Audit.ActionField = "action"
		}
		if p.Audit.ActorField == "" {
			p.Audit.ActorField = "actor"
		}
		if p.Audit.DetailField == "" {
			p.Audit.DetailField = "details"
		}
		if p.Audit.TimeField == "" {
			p.Audit.TimeField = "recordedAt"
		}
	}
	return p
}

func (p WorkflowProfile) isClosedStatus(status string) bool {
	for _, s := range p.Stage.ClosedStatuses {
		if strings.EqualFold(strings.TrimSpace(s), strings.TrimSpace(status)) {
			return true
		}
	}
	return false
}
