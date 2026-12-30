package crm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
)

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

func (m *Module) promoteIntake(ctx context.Context, req ports.ActionRequest) (any, error) {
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
	err = m.svc.Atomic(ctx, func(txCtx context.Context) error {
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
			if _, err := m.svc.PatchRecord(txCtx, req.Principal, req.DatasetID, m.profile.Intake.SourceCollection, sourceRec.ID, dropTenantField(txCtx, req.DatasetID, m.profile.Intake.SourceCollection, updatedSource), sourceRec.Version); err != nil {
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
