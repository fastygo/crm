package crm

import (
	"context"
	"encoding/json"
	"errors"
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
		"stage.transition": m.handleStageTransition,
		"stale.scan":       m.handleStaleScan,
		"timeline.list":    m.handleTimelineList,
	}
}

func (m *Module) ActionCapabilities() map[string]domain.Capability {
	return map[string]domain.Capability{
		"intake.bind":      domain.CapSchemaWrite,
		"intake.promote":   domain.CapRecordsWrite,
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

func (m *Module) handleIntakeBind(ctx context.Context, req ports.ActionRequest) (any, error) {
	var in struct {
		BindingName   string `json:"bindingName"`
		Collection    string `json:"collection"`
		HoneypotField string `json:"honeypotField"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil || strings.TrimSpace(in.BindingName) == "" {
		return nil, fmt.Errorf("%w: bindingName is required", domain.ErrValidation)
	}
	col := strings.TrimSpace(in.Collection)
	if col == "" {
		col = m.profile.Intake.SourceCollection
	}
	if col == "" {
		return nil, fmt.Errorf("%w: collection is required when intake.sourceCollection is unset", domain.ErrValidation)
	}
	b := domain.MutationBinding{
		Name:          in.BindingName,
		Collection:    col,
		HoneypotField: in.HoneypotField,
	}
	if err := m.svc.RegisterMutationBinding(ctx, req.Principal, req.DatasetID, b); err != nil {
		return nil, err
	}
	return b, nil
}

func (m *Module) handleIntakePromote(ctx context.Context, req ports.ActionRequest) (any, error) {
	if strings.TrimSpace(m.profile.Intake.SourceCollection) == "" {
		return nil, fmt.Errorf("%w: intake.sourceCollection is not configured in workflow profile", domain.ErrValidation)
	}
	var in struct {
		IntakeID string         `json:"intakeId"`
		SourceID string         `json:"sourceId"`
		Pipeline string         `json:"pipeline"`
		Extra    map[string]any `json:"extra"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return nil, fmt.Errorf("%w: invalid intake.promote payload", domain.ErrValidation)
	}
	sourceID := strings.TrimSpace(in.IntakeID)
	if sourceID == "" {
		sourceID = strings.TrimSpace(in.SourceID)
	}
	if sourceID == "" {
		return nil, fmt.Errorf("%w: intakeId is required", domain.ErrValidation)
	}

	pl, plName, err := m.resolvePipeline(in.Pipeline)
	if err != nil {
		return nil, err
	}

	if err := m.checkCallerFields(ctx, req, m.profile.Intake.TargetCollection, in.Extra); err != nil {
		return nil, err
	}

	var resp map[string]any
	err = m.svc.WithinTx(ctx, func(txCtx context.Context) error {
		sourceRec, err := m.svc.GetRecord(txCtx, req.Principal, req.DatasetID, m.profile.Intake.SourceCollection, sourceID)
		if err != nil {
			return err
		}

		// Idempotent promotion: if already promoted, return existing target record.
		if refField := m.profile.Intake.PromotedRefField; refField != "" {
			if existingID := strings.TrimSpace(fmt.Sprint(sourceRec.Data[refField])); existingID != "" && existingID != "<nil>" {
				target, err := m.svc.GetRecord(txCtx, req.Principal, req.DatasetID, m.profile.Intake.TargetCollection, existingID)
				if err == nil {
					resp = map[string]any{"record": target, "idempotent": true}
					return nil
				}
				if !errors.Is(err, domain.ErrNotFound) {
					return err
				}
			}
		}

		targetID := promotedID(m.profile.Intake.SourceCollection, sourceRec.ID)
		if target, err := m.svc.GetRecord(txCtx, req.Principal, req.DatasetID, m.profile.Intake.TargetCollection, targetID); err == nil {
			resp = map[string]any{"record": target, "idempotent": true}
			return nil
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}

		// Optional deduplication into secondary collection (e.g. contacts).
		var dedupeID string
		if dc := strings.TrimSpace(m.profile.Intake.DedupeCollection); dc != "" {
			dedupeID, err = m.upsertDedupeRecord(txCtx, req.Principal, req.DatasetID, sourceRec.Data)
			if err != nil {
				return err
			}
		}

		nowStr := time.Now().UTC().Format(time.RFC3339Nano)
		targetData := map[string]any{}
		for dstField, srcField := range m.profile.Intake.FieldMap {
			if v, ok := sourceRec.Data[srcField]; ok && v != nil {
				targetData[dstField] = v
			}
		}
		for k, v := range in.Extra {
			targetData[k] = v
		}
		if m.profile.Stage.PipelineField != "" {
			targetData[m.profile.Stage.PipelineField] = plName
		}
		targetData[m.profile.Stage.StageField] = pl.InitialStage
		if m.profile.Stage.StatusField != "" {
			targetData[m.profile.Stage.StatusField] = m.profile.Stage.OpenStatus
		}
		if m.profile.Stage.ActivityField != "" {
			targetData[m.profile.Stage.ActivityField] = nowStr
		}
		if dedupeID != "" && m.profile.Intake.TargetDedupeRefField != "" {
			targetData[m.profile.Intake.TargetDedupeRefField] = dedupeID
		}

		targetRec, err := m.svc.CreateRecord(txCtx, req.Principal, req.DatasetID, m.profile.Intake.TargetCollection, targetID, targetData)
		if err != nil {
			return err
		}

		// Mark source record as promoted atomically within the same transaction.
		if m.profile.Intake.SourceStatusField != "" || m.profile.Intake.PromotedRefField != "" {
			updatedSource := cloneMap(sourceRec.Data)
			if m.profile.Intake.SourceStatusField != "" {
				updatedSource[m.profile.Intake.SourceStatusField] = m.profile.Intake.PromotedStatusValue
			}
			if m.profile.Intake.PromotedRefField != "" {
				updatedSource[m.profile.Intake.PromotedRefField] = targetRec.ID
			}
			if _, err := m.svc.PatchRecord(txCtx, req.Principal, req.DatasetID, m.profile.Intake.SourceCollection, sourceRec.ID, updatedSource, sourceRec.Version); err != nil {
				return err
			}
		}

		if err := m.appendAudit(txCtx, req.Principal, req.DatasetID, targetRec.ID, "intake.promoted", fmt.Sprintf("from %s:%s", m.profile.Intake.SourceCollection, sourceRec.ID)); err != nil {
			return err
		}
		if err := m.enqueueEvent(txCtx, req.DatasetID, "crm.intake.promoted", map[string]any{
			"sourceId":   sourceRec.ID,
			"recordId":   targetRec.ID,
			"collection": m.profile.Intake.TargetCollection,
			"dedupeId":   dedupeID,
		}); err != nil {
			return err
		}

		resp = map[string]any{
			"record":     targetRec,
			"idempotent": false,
		}
		if dedupeID != "" {
			resp["dedupeId"] = dedupeID
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (m *Module) upsertDedupeRecord(ctx context.Context, p domain.Principal, datasetID string, srcData map[string]any) (string, error) {
	dc := m.profile.Intake.DedupeCollection
	// Build mapped dedupe fields from source record.
	candidate := map[string]any{}
	for dstField, srcField := range m.profile.Intake.DedupeFieldMap {
		if v, ok := srcData[srcField]; ok && v != nil && strings.TrimSpace(fmt.Sprint(v)) != "" {
			candidate[dstField] = v
		}
	}
	for _, matchField := range m.profile.Intake.DedupeMatchFields {
		raw, ok := domain.IndexValue(candidate[matchField])
		want := domain.NormalizeValue(domain.NormalizeLower, raw)
		if !ok || want == "" {
			continue
		}
		existing, err := m.find(ctx, p, datasetID, dc, dedupeIndex(matchField), raw)
		if err != nil {
			return "", err
		}
		for _, rec := range existing {
			if have, ok := domain.IndexValue(rec.Data[matchField]); ok && domain.NormalizeValue(domain.NormalizeLower, have) == want {
				return rec.ID, nil
			}
		}
	}
	if fb := m.profile.Intake.DedupeFallbackField; m.profile.Intake.DedupeFallbackName != "" {
		if cur, ok := candidate[fb]; !ok || strings.TrimSpace(fmt.Sprint(cur)) == "" {
			candidate[fb] = m.profile.Intake.DedupeFallbackName
		}
	}
	created, err := m.svc.CreateRecord(ctx, p, datasetID, dc, "", candidate)
	if err != nil {
		return "", err
	}
	return created.ID, nil
}

func (m *Module) handleStageTransition(ctx context.Context, req ports.ActionRequest) (any, error) {
	var in struct {
		RecordID string         `json:"recordId"`
		DealID   string         `json:"dealId"` // backward-compatible alias
		ToStage  string         `json:"toStage"`
		Version  int64          `json:"version"`
		Patch    map[string]any `json:"patch"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return nil, fmt.Errorf("%w: invalid stage.transition payload", domain.ErrValidation)
	}
	recID := strings.TrimSpace(in.RecordID)
	if recID == "" {
		recID = strings.TrimSpace(in.DealID)
	}
	if recID == "" || strings.TrimSpace(in.ToStage) == "" {
		return nil, fmt.Errorf("%w: recordId and toStage are required", domain.ErrValidation)
	}

	if err := m.checkCallerFields(ctx, req, m.profile.Stage.Collection, in.Patch); err != nil {
		return nil, err
	}
	if pf := m.profile.Stage.PipelineField; pf != "" {
		if _, ok := in.Patch[pf]; ok {
			return nil, fmt.Errorf("%w: pipeline cannot be changed by a stage transition", domain.ErrValidation)
		}
	}

	var updated domain.Record
	err := m.svc.WithinTx(ctx, func(txCtx context.Context) error {
		rec, err := m.svc.GetRecord(txCtx, req.Principal, req.DatasetID, m.profile.Stage.Collection, recID)
		if err != nil {
			return err
		}
		plName := ""
		if m.profile.Stage.PipelineField != "" {
			plName = strings.TrimSpace(fmt.Sprint(rec.Data[m.profile.Stage.PipelineField]))
			if plName == "<nil>" {
				plName = ""
			}
		}
		pl, _, err := m.resolvePipeline(plName)
		if err != nil {
			return err
		}

		data := cloneMap(rec.Data)
		for k, v := range in.Patch {
			data[k] = v
		}
		fromStage := fmt.Sprint(rec.Data[m.profile.Stage.StageField])
		if err := pl.ValidateTransition(fromStage, in.ToStage, data); err != nil {
			return err
		}

		data[m.profile.Stage.StageField] = in.ToStage
		if m.profile.Stage.StatusField != "" {
			if terminalStatus, isTerminal := pl.TerminalStages[in.ToStage]; isTerminal {
				data[m.profile.Stage.StatusField] = terminalStatus
			} else {
				data[m.profile.Stage.StatusField] = m.profile.Stage.OpenStatus
			}
		}
		if m.profile.Stage.ActivityField != "" {
			data[m.profile.Stage.ActivityField] = time.Now().UTC().Format(time.RFC3339Nano)
		}

		expected := in.Version
		if expected == 0 {
			expected = rec.Version
		}
		upd, err := m.svc.PatchRecord(txCtx, req.Principal, req.DatasetID, m.profile.Stage.Collection, rec.ID, data, expected)
		if err != nil {
			return err
		}

		if err := m.appendAudit(txCtx, req.Principal, req.DatasetID, upd.ID, "stage.transition", fmt.Sprintf("%s -> %s", fromStage, in.ToStage)); err != nil {
			return err
		}
		for _, rule := range pl.RulesForStage(in.ToStage) {
			if err := m.enqueueEvent(txCtx, req.DatasetID, rule.JobTopic, map[string]any{
				"recordId":   upd.ID,
				"collection": m.profile.Stage.Collection,
				"fromStage":  fromStage,
				"toStage":    in.ToStage,
				"version":    upd.Version,
			}); err != nil {
				return err
			}
		}
		updated = upd
		return nil
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

func (m *Module) handleStaleScan(ctx context.Context, req ports.ActionRequest) (any, error) {
	var in struct {
		OlderThanDays int `json:"olderThanDays"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil || in.OlderThanDays <= 0 {
		return nil, fmt.Errorf("%w: olderThanDays must be > 0", domain.ErrValidation)
	}
	cutoff := time.Now().UTC().Add(-time.Duration(in.OlderThanDays) * 24 * time.Hour)

	var stale []domain.Record
	err := m.eachStageRecord(ctx, req, func(r domain.Record) {
		if m.profile.Stage.StatusField != "" {
			if m.profile.isClosedStatus(fmt.Sprint(r.Data[m.profile.Stage.StatusField])) {
				return
			}
		}
		lastAt := r.UpdatedAt
		if m.profile.Stage.ActivityField != "" {
			if raw, ok := r.Data[m.profile.Stage.ActivityField]; ok && raw != nil {
				if parsed, err := time.Parse(time.RFC3339Nano, fmt.Sprint(raw)); err == nil {
					lastAt = parsed
				}
			}
		}
		if lastAt.Before(cutoff) {
			stale = append(stale, r)
		}
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"collection":    m.profile.Stage.Collection,
		"olderThanDays": in.OlderThanDays,
		"staleCount":    len(stale),
		"records":       stale,
	}, nil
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
