package crm

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/fastygo/crm/pkg/schema"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
)

var _ ports.Module = (*Module)(nil)

// TimelineEntry is a unified audit/activity/task item returned by crm.timeline.list.
type TimelineEntry struct {
	Kind      string `json:"kind"` // "activity" | "task" | "audit"
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Summary   string `json:"summary"`
}

// Module implements fastygo/server's ports.Module for agnostic CRM workflows.
type Module struct {
	svc       *service.CoreService
	pipelines map[string]Pipeline
}

func NewModule(svc *service.CoreService, pipelines ...Pipeline) *Module {
	pm := map[string]Pipeline{
		"default": DefaultSalesPipeline(),
	}
	for _, p := range pipelines {
		if strings.TrimSpace(p.Name) != "" {
			pm[p.Name] = p
		}
	}
	return &Module{svc: svc, pipelines: pm}
}

func (m *Module) Name() string { return "crm" }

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
		{Name: "crm.intake.promote", Description: "Promote an intake item into a deduplicated contact and pipeline deal", RequiredCap: domain.CapRecordsWrite, Action: "crm.intake.promote"},
		{Name: "crm.stage.transition", Description: "Move a CRM deal to a validated pipeline stage and trigger stage rules", RequiredCap: domain.CapRecordsWrite, Action: "crm.stage.transition"},
		{Name: "crm.stale.scan", Description: "Find open CRM deals inactive beyond a threshold in days", RequiredCap: domain.CapRecordsRead, Action: "crm.stale.scan"},
		{Name: "crm.timeline.list", Description: "List unified activities, tasks, and audit events for a deal", RequiredCap: domain.CapRecordsRead, Action: "crm.timeline.list"},
	}
}

func (m *Module) handleIntakeBind(ctx context.Context, req ports.ActionRequest) (any, error) {
	var in struct {
		BindingName   string `json:"bindingName"`
		HoneypotField string `json:"honeypotField"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil || strings.TrimSpace(in.BindingName) == "" {
		return nil, fmt.Errorf("%w: bindingName is required", domain.ErrValidation)
	}
	b := domain.MutationBinding{
		Name:          in.BindingName,
		Collection:    schema.CollectionIntake,
		HoneypotField: in.HoneypotField,
	}
	if err := m.svc.RegisterMutationBinding(ctx, req.Principal, req.DatasetID, b); err != nil {
		return nil, err
	}
	return b, nil
}

func (m *Module) handleIntakePromote(ctx context.Context, req ports.ActionRequest) (any, error) {
	var in struct {
		IntakeID string `json:"intakeId"`
		Pipeline string `json:"pipeline"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil || strings.TrimSpace(in.IntakeID) == "" {
		return nil, fmt.Errorf("%w: intakeId is required", domain.ErrValidation)
	}
	pipeName := in.Pipeline
	if pipeName == "" {
		pipeName = "default"
	}
	pipe, ok := m.pipelines[pipeName]
	if !ok {
		return nil, fmt.Errorf("%w: unknown pipeline %q", domain.ErrValidation, pipeName)
	}

	intake, err := m.svc.GetRecord(ctx, req.Principal, req.DatasetID, schema.CollectionIntake, in.IntakeID)
	if err != nil {
		return nil, err
	}
	if existingDealID, ok := intake.Data["promotedDealId"].(string); ok && existingDealID != "" {
		deal, err := m.svc.GetRecord(ctx, req.Principal, req.DatasetID, schema.CollectionDeals, existingDealID)
		return map[string]any{"deal": deal, "alreadyPromoted": true}, err
	}

	// Deduplicate contact by email if caller has PII read and email is present.
	contactID := ""
	email, _ := intake.Data["email"].(string)
	phone, _ := intake.Data["phone"].(string)
	contactName, _ := intake.Data["contactName"].(string)
	if strings.TrimSpace(contactName) == "" {
		contactName = fmt.Sprint(intake.Data["subject"])
	}

	if email != "" || phone != "" || contactName != "" {
		contacts, err := m.svc.ListRecords(ctx, req.Principal, req.DatasetID, schema.CollectionContacts)
		if err == nil && email != "" {
			for _, c := range contacts {
				if strings.EqualFold(fmt.Sprint(c.Data["email"]), email) {
					contactID = c.ID
					break
				}
			}
		}
		if contactID == "" {
			cData := map[string]any{"name": contactName}
			if email != "" {
				cData["email"] = email
			}
			if phone != "" {
				cData["phone"] = phone
			}
			c, err := m.svc.CreateRecord(ctx, req.Principal, req.DatasetID, schema.CollectionContacts, "", cData)
			if err != nil {
				return nil, err
			}
			contactID = c.ID
		}
	}

	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	deal, err := m.svc.CreateRecord(ctx, req.Principal, req.DatasetID, schema.CollectionDeals, "", map[string]any{
		"title":           fmt.Sprint(intake.Data["subject"]),
		"pipeline":        pipe.Name,
		"stage":           pipe.InitialStage,
		"contactId":       contactID,
		"sourceDatasetId": fmt.Sprint(intake.Data["sourceDatasetId"]),
		"status":          "open",
		"lastActivityAt":  nowStr,
	})
	if err != nil {
		return nil, err
	}

	if _, err := m.svc.PatchRecord(ctx, req.Principal, req.DatasetID, schema.CollectionIntake, intake.ID, map[string]any{
		"status":         "promoted",
		"promotedDealId": deal.ID,
	}, intake.Version); err != nil {
		return nil, err
	}

	m.appendAudit(ctx, req.Principal, req.DatasetID, deal.ID, "intake.promoted", "from="+intake.ID)
	m.enqueueEvent(ctx, req.DatasetID, "crm.deal.created", map[string]any{
		"dealId":          deal.ID,
		"intakeId":        intake.ID,
		"sourceDatasetId": intake.Data["sourceDatasetId"],
	})
	return map[string]any{"deal": deal, "contactId": contactID, "alreadyPromoted": false}, nil
}

func (m *Module) handleStageTransition(ctx context.Context, req ports.ActionRequest) (any, error) {
	var in struct {
		DealID  string         `json:"dealId"`
		ToStage string         `json:"toStage"`
		Version int64          `json:"version"`
		Patch   map[string]any `json:"patch"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil || in.DealID == "" || in.ToStage == "" {
		return nil, fmt.Errorf("%w: dealId and toStage are required", domain.ErrValidation)
	}
	deal, err := m.svc.GetRecord(ctx, req.Principal, req.DatasetID, schema.CollectionDeals, in.DealID)
	if err != nil {
		return nil, err
	}
	pipeName := fmt.Sprint(deal.Data["pipeline"])
	pipe, ok := m.pipelines[pipeName]
	if !ok {
		pipe = m.pipelines["default"]
	}

	merged := make(map[string]any, len(deal.Data)+len(in.Patch)+2)
	for k, v := range deal.Data {
		merged[k] = v
	}
	for k, v := range in.Patch {
		merged[k] = v
	}
	fromStage := fmt.Sprint(deal.Data["stage"])
	if err := pipe.ValidateTransition(fromStage, in.ToStage, merged); err != nil {
		return nil, err
	}

	patch := make(map[string]any, len(in.Patch)+3)
	for k, v := range in.Patch {
		patch[k] = v
	}
	patch["stage"] = in.ToStage
	patch["lastActivityAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	if termStatus, isTerm := pipe.TerminalStages[in.ToStage]; isTerm {
		patch["status"] = termStatus
	} else {
		patch["status"] = "open"
	}

	ver := in.Version
	if ver == 0 {
		ver = deal.Version
	}
	updated, err := m.svc.PatchRecord(ctx, req.Principal, req.DatasetID, schema.CollectionDeals, deal.ID, patch, ver)
	if err != nil {
		return nil, err
	}

	m.appendAudit(ctx, req.Principal, req.DatasetID, deal.ID, "stage.transition", fromStage+"->"+in.ToStage)
	m.enqueueEvent(ctx, req.DatasetID, "crm.stage.changed", map[string]any{
		"dealId": deal.ID,
		"from":   fromStage,
		"to":     in.ToStage,
	})
	for _, rule := range pipe.RulesForStage(in.ToStage) {
		m.enqueueEvent(ctx, req.DatasetID, rule.JobTopic, map[string]any{
			"dealId": deal.ID,
			"stage":  in.ToStage,
		})
	}
	return updated, nil
}

func (m *Module) handleStaleScan(ctx context.Context, req ports.ActionRequest) (any, error) {
	var in struct {
		StaleDays  int  `json:"staleDays"`
		EmitEvents bool `json:"emitEvents"`
	}
	_ = json.Unmarshal(req.Input, &in)
	if in.StaleDays <= 0 {
		in.StaleDays = 7
	}
	cutoff := time.Now().UTC().Add(-time.Duration(in.StaleDays) * 24 * time.Hour)

	deals, err := m.svc.ListRecords(ctx, req.Principal, req.DatasetID, schema.CollectionDeals)
	if err != nil {
		return nil, err
	}
	stale := make([]domain.Record, 0)
	for _, d := range deals {
		if fmt.Sprint(d.Data["status"]) != "open" {
			continue
		}
		lastStr := fmt.Sprint(d.Data["lastActivityAt"])
		lastTime, err := time.Parse(time.RFC3339Nano, lastStr)
		if err != nil {
			lastTime = d.UpdatedAt
		}
		if lastTime.Before(cutoff) {
			stale = append(stale, d)
			if in.EmitEvents {
				m.enqueueEvent(ctx, req.DatasetID, "crm.deal.stale", map[string]any{
					"dealId":    d.ID,
					"staleDays": in.StaleDays,
				})
			}
		}
	}
	sort.Slice(stale, func(i, j int) bool { return stale[i].ID < stale[j].ID })
	return map[string]any{"staleDays": in.StaleDays, "count": len(stale), "deals": stale}, nil
}

func (m *Module) handleTimelineList(ctx context.Context, req ports.ActionRequest) (any, error) {
	var in struct {
		DealID string `json:"dealId"`
	}
	if err := json.Unmarshal(req.Input, &in); err != nil || strings.TrimSpace(in.DealID) == "" {
		return nil, fmt.Errorf("%w: dealId is required", domain.ErrValidation)
	}
	entries := make([]TimelineEntry, 0)

	if acts, err := m.svc.ListRecords(ctx, req.Principal, req.DatasetID, schema.CollectionActivities); err == nil {
		for _, a := range acts {
			if fmt.Sprint(a.Data["dealId"]) == in.DealID {
				entries = append(entries, TimelineEntry{
					Kind:      "activity",
					ID:        a.ID,
					Timestamp: fmt.Sprint(a.Data["occurredAt"]),
					Summary:   fmt.Sprintf("[%s] %s", a.Data["kind"], a.Data["body"]),
				})
			}
		}
	}
	if tasks, err := m.svc.ListRecords(ctx, req.Principal, req.DatasetID, schema.CollectionTasks); err == nil {
		for _, t := range tasks {
			if fmt.Sprint(t.Data["dealId"]) == in.DealID {
				entries = append(entries, TimelineEntry{
					Kind:      "task",
					ID:        t.ID,
					Timestamp: t.CreatedAt.UTC().Format(time.RFC3339Nano),
					Summary:   fmt.Sprint(t.Data["title"]),
				})
			}
		}
	}
	if audits, err := m.svc.ListRecords(ctx, req.Principal, req.DatasetID, schema.CollectionAuditLog); err == nil {
		for _, au := range audits {
			if fmt.Sprint(au.Data["entityId"]) == in.DealID {
				entries = append(entries, TimelineEntry{
					Kind:      "audit",
					ID:        au.ID,
					Timestamp: fmt.Sprint(au.Data["recordedAt"]),
					Summary:   fmt.Sprintf("%s (%s)", au.Data["action"], au.Data["details"]),
				})
			}
		}
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Timestamp != entries[j].Timestamp {
			return entries[i].Timestamp > entries[j].Timestamp
		}
		return entries[i].ID < entries[j].ID
	})
	return map[string]any{"dealId": in.DealID, "entries": entries}, nil
}

func (m *Module) appendAudit(ctx context.Context, p domain.Principal, datasetID, entityID, action, details string) {
	_, _ = m.svc.CreateRecord(ctx, p, datasetID, schema.CollectionAuditLog, "", map[string]any{
		"entityId":   entityID,
		"action":     action,
		"actor":      p.ID(),
		"details":    details,
		"recordedAt": time.Now().UTC().Format(time.RFC3339Nano),
	})
}

func (m *Module) enqueueEvent(ctx context.Context, datasetID, topic string, payload map[string]any) {
	if m.svc.Jobs() == nil {
		return
	}
	raw, _ := json.Marshal(payload)
	_ = m.svc.Jobs().Enqueue(ctx, domain.Job{
		ID:        fmt.Sprintf("job_%d", time.Now().UnixNano()),
		DatasetID: datasetID,
		Topic:     topic,
		Payload:   raw,
	})
}
