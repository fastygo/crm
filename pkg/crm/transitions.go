package crm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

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
	err := m.svc.Atomic(ctx, func(txCtx context.Context) error {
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
		upd, err := m.svc.PatchRecord(txCtx, req.Principal, req.DatasetID, m.profile.Stage.Collection, rec.ID, dropTenantField(txCtx, req.DatasetID, m.profile.Stage.Collection, data), expected)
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
