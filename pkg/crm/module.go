package crm

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

var _ ports.Module = (*Module)(nil)

// TimelineEntry is a unified chronological item aggregated across configured TimelineSources.
type TimelineEntry struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Summary   string `json:"summary"`
}

// Module implements fastygo/server's ports.Module for schema-agnostic CRM/workflow automation.
type Module struct {
	svc             *service.CoreService
	profile         WorkflowProfile
	pipelines       map[string]Pipeline
	defaultPipeline string
	privacy         privacyState
}

// NewModule constructs a schema-agnostic CRM workflow module driven entirely by WorkflowProfile.
func NewModule(svc *service.CoreService, profile WorkflowProfile, extraPipelines ...Pipeline) (*Module, error) {
	p := profile.normalized()
	if err := p.Validate(); err != nil {
		return nil, err
	}
	pm := make(map[string]Pipeline)
	defaultName := ""
	for _, pl := range append(append([]Pipeline{}, p.Pipelines...), extraPipelines...) {
		name := strings.TrimSpace(pl.Name)
		if name == "" {
			continue
		}
		if defaultName == "" {
			defaultName = name
		}
		pm[name] = pl
	}
	if _, hasDefault := pm["default"]; hasDefault {
		defaultName = "default"
	}
	return &Module{
		svc:             svc,
		profile:         p,
		pipelines:       pm,
		defaultPipeline: defaultName,
	}, nil
}

func (m *Module) Name() string             { return "crm" }
func (m *Module) Profile() WorkflowProfile { return m.profile }

func (m *Module) Actions() map[string]ports.ActionHandler {
	return map[string]ports.ActionHandler{
		"intake.bind":      m.handleIntakeBind,
		"intake.promote":   m.handleIntakePromote,
		"intake.scrub":     m.handleIntakeScrub,
		"stage.transition": m.handleStageTransition,
		"stale.scan":       m.handleStaleScan,
		"timeline.list":    m.handleTimelineList,
	}
}

func (m *Module) ActionCapabilities() map[string]domain.Capability {
	return map[string]domain.Capability{
		"intake.bind":      domain.CapSchemaWrite,
		"intake.promote":   domain.CapRecordsWrite,
		"intake.scrub":     domain.CapSchemaWrite,
		"stage.transition": domain.CapRecordsWrite,
		"stale.scan":       domain.CapRecordsRead,
		"timeline.list":    domain.CapRecordsRead,
	}
}

func (m *Module) MCPTools() []ports.MCPToolSpec {
	return []ports.MCPToolSpec{
		{Name: "crm.intake.promote", Description: "Promote an intake record into the configured workflow collection", RequiredCap: domain.CapRecordsWrite, Action: "crm.intake.promote"},
		{Name: "crm.stage.transition", Description: "Move a workflow record to a validated pipeline stage and trigger stage rules", RequiredCap: domain.CapRecordsWrite, Action: "crm.stage.transition"},
		{Name: "crm.stale.scan", Description: "Find open workflow records inactive beyond a threshold in days", RequiredCap: domain.CapRecordsRead, Action: "crm.stale.scan"},
		{Name: "crm.timeline.list", Description: "List unified chronological entries for a workflow record", RequiredCap: domain.CapRecordsRead, Action: "crm.timeline.list"},
	}
}

func (m *Module) handleTimelineList(ctx context.Context, req ports.ActionRequest) (any, error) {
	var in struct {
		RecordID string `json:"recordId"`
		DealID   string `json:"dealId"` // backward-compatible alias
	}
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return nil, fmt.Errorf("%w: invalid timeline.list payload", domain.ErrValidation)
	}
	recID := strings.TrimSpace(in.RecordID)
	if recID == "" {
		recID = strings.TrimSpace(in.DealID)
	}
	if recID == "" {
		return nil, fmt.Errorf("%w: recordId is required", domain.ErrValidation)
	}
	// The workflow record must be visible to the caller. With store-level tenancy a record of
	// another tenant is ErrNotFound, so the timeline answers like a missing record.
	if _, err := m.svc.GetRecord(ctx, req.Principal, req.DatasetID, m.profile.Stage.Collection, recID); err != nil {
		return nil, err
	}

	var entries []TimelineEntry
	for i, src := range m.profile.TimelineSources {
		if strings.TrimSpace(src.Collection) == "" {
			continue
		}
		recs, err := m.find(ctx, req.Principal, req.DatasetID, src.Collection, timelineIndex(i), recID)
		if hidden(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, r := range recs {
			if fmt.Sprint(r.Data[src.RefField]) != recID {
				continue
			}
			ts := r.CreatedAt.UTC().Format(time.RFC3339Nano)
			if src.TimeField != "" {
				if raw, ok := r.Data[src.TimeField]; ok && raw != nil && strings.TrimSpace(fmt.Sprint(raw)) != "" {
					ts = fmt.Sprint(raw)
				}
			}
			summary := fmt.Sprint(r.Data[src.SummaryField])
			if src.DetailField != "" {
				if det, ok := r.Data[src.DetailField]; ok && det != nil && strings.TrimSpace(fmt.Sprint(det)) != "" {
					summary = fmt.Sprintf("%s (%s)", summary, det)
				}
			}
			kind := src.Kind
			if kind == "" {
				kind = src.Collection
			}
			entries = append(entries, TimelineEntry{
				Kind:      kind,
				ID:        r.ID,
				Timestamp: ts,
				Summary:   summary,
			})
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Timestamp != entries[j].Timestamp {
			return entries[i].Timestamp > entries[j].Timestamp
		}
		return entries[i].ID < entries[j].ID
	})
	return map[string]any{"recordId": recID, "entries": entries}, nil
}

func (m *Module) resolvePipeline(name string) (Pipeline, string, error) {
	if strings.TrimSpace(name) == "" {
		name = m.defaultPipeline
	}
	pl, ok := m.pipelines[name]
	if !ok {
		return Pipeline{}, "", fmt.Errorf("%w: unknown pipeline %q", domain.ErrValidation, name)
	}
	return pl, name, nil
}

func (m *Module) appendAudit(ctx context.Context, p domain.Principal, datasetID, entityID, action, details string) error {
	if strings.TrimSpace(m.profile.Audit.Collection) == "" {
		return nil
	}
	_, err := m.svc.CreateRecord(ctx, p, datasetID, m.profile.Audit.Collection, "", map[string]any{
		m.profile.Audit.EntityField: entityID,
		m.profile.Audit.ActionField: action,
		m.profile.Audit.ActorField:  p.ID(),
		m.profile.Audit.DetailField: details,
		m.profile.Audit.TimeField:   time.Now().UTC().Format(time.RFC3339Nano),
	})
	return err
}

func (m *Module) enqueueEvent(ctx context.Context, datasetID, topic string, payload map[string]any) error {
	if m.svc.Jobs() == nil {
		return nil
	}
	version := payload["version"]
	if version == nil {
		version = 1
	}
	key := fmt.Sprintf("%s:%v:%v", topic, payload["recordId"], version)
	return m.svc.PublishEvent(ctx, datasetID, topic, key, payload)
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
