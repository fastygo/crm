package crm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
	"github.com/fastygo/server/pkg/ports"
)

var _ ports.DatasetModule = (*Module)(nil)

var (
	textTypes = []string{"string", "text", "enum"}
	refTypes  = []string{"string", "relation", "ulid"}
	timeTypes = []string{"string", "datetime", "timestamp"}
)

func dedupeIndex(field string) string { return "crm_dedupe_" + shortHash(field) }
func timelineIndex(i int) string      { return fmt.Sprintf("crm_timeline_%d", i) }

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// promotedID derives a stable target ID from its source, so one source maps to one target.
func promotedID(sourceCollection, sourceID string) string {
	sum := sha256.Sum256([]byte(sourceCollection + "\x00" + sourceID))
	return "prm_" + hex.EncodeToString(sum[:16])
}

// Bind validates the profile against a dataset schema and declares guards and indexes.
func (m *Module) Bind(model entity.Model) (ports.ModuleBinding, error) {
	p := m.profile
	st, in, au := p.Stage, p.Intake, p.Audit
	r := model.Require("crm profile " + p.Name)
	r.Collection(st.Collection).
		Field(st.Collection, st.StageField, textTypes...).Field(st.Collection, st.StatusField, textTypes...).
		Field(st.Collection, st.PipelineField, textTypes...).Field(st.Collection, st.ActivityField, timeTypes...)
	r.Check(len(m.pipelines) > 0, "no pipelines configured")

	names := slices.Sorted(maps.Keys(m.pipelines))
	var initial []string
	if pl, ok := m.pipelines[m.defaultPipeline]; ok {
		initial = append(initial, pl.InitialStage)
	}
	for _, name := range names {
		pl := m.pipelines[name]
		r.Check(pl.InitialStage != "", "pipeline %q has no initial stage", name)
		if !slices.Contains(initial, pl.InitialStage) {
			initial = append(initial, pl.InitialStage)
		}
		r.Values(st.Collection, st.PipelineField, name).Values(st.Collection, st.StageField, pl.InitialStage)
		for _, from := range slices.Sorted(maps.Keys(pl.AllowedTransitions)) {
			r.Values(st.Collection, st.StageField, from)
			r.Values(st.Collection, st.StageField, slices.Sorted(maps.Keys(pl.AllowedTransitions[from]))...)
		}
		for _, stage := range slices.Sorted(maps.Keys(pl.TerminalStages)) {
			r.Values(st.Collection, st.StatusField, pl.TerminalStages[stage])
		}
		for _, stage := range slices.Sorted(maps.Keys(pl.RequiredFieldsOnStage)) {
			for _, f := range pl.RequiredFieldsOnStage[stage] {
				r.Field(st.Collection, f)
			}
		}
	}
	r.Values(st.Collection, st.StatusField, st.OpenStatus)

	if in.SourceCollection != "" {
		r.Collection(in.SourceCollection).Collection(in.TargetCollection).
			Field(in.SourceCollection, in.SourceStatusField, textTypes...).
			Values(in.SourceCollection, in.SourceStatusField, in.PromotedStatusValue).
			Field(in.SourceCollection, in.PromotedRefField, refTypes...)
		for _, dst := range slices.Sorted(maps.Keys(in.FieldMap)) {
			r.Field(in.TargetCollection, dst).Field(in.SourceCollection, in.FieldMap[dst])
		}
		if dc := in.DedupeCollection; dc != "" {
			r.Collection(dc).Field(in.TargetCollection, in.TargetDedupeRefField, refTypes...)
			var dw []string
			for _, dst := range slices.Sorted(maps.Keys(in.DedupeFieldMap)) {
				r.Field(dc, dst).Field(in.SourceCollection, in.DedupeFieldMap[dst])
				dw = append(dw, dst)
			}
			for _, f := range in.DedupeMatchFields {
				r.Field(dc, f)
				_, mapped := in.DedupeFieldMap[f]
				r.Check(mapped, "dedupe match field %q is not mapped", f)
			}
			if in.DedupeFallbackName != "" {
				r.Field(dc, in.DedupeFallbackField)
				dw = append(dw, in.DedupeFallbackField)
			}
			r.Writable(dc, dw...)
		}
	}
	for _, src := range p.TimelineSources {
		r.Collection(src.Collection).Field(src.Collection, src.RefField).Field(src.Collection, src.TimeField).
			Field(src.Collection, src.SummaryField).Field(src.Collection, src.DetailField)
	}
	if au.Collection != "" {
		fields := []string{au.EntityField, au.ActionField, au.ActorField, au.DetailField, au.TimeField}
		r.Collection(au.Collection)
		for _, f := range fields {
			r.Field(au.Collection, f)
		}
		r.Writable(au.Collection, fields...)
	}
	if err := r.Err(); err != nil {
		return ports.ModuleBinding{}, err
	}

	stage := map[string]ports.FieldGuard{st.StageField: {Initial: initial}}
	if st.StatusField != "" {
		stage[st.StatusField] = ports.FieldGuard{Initial: []string{st.OpenStatus}}
	}
	if st.PipelineField != "" {
		stage[st.PipelineField] = ports.FieldGuard{Initial: append([]string{m.defaultPipeline}, names...)}
	}
	b := ports.ModuleBinding{Guards: []ports.WriteGuard{{Collection: st.Collection, Fields: stage}}}
	if au.Collection != "" {
		b.Guards = append(b.Guards, ports.WriteGuard{Collection: au.Collection, Managed: true})
	}
	if in.SourceCollection != "" && in.PromotedRefField != "" {
		b.Guards = append(b.Guards, ports.WriteGuard{Collection: in.SourceCollection,
			Fields: map[string]ports.FieldGuard{in.PromotedRefField: {}}})
	}
	if in.SourceCollection != "" && in.DedupeCollection != "" {
		for _, f := range in.DedupeMatchFields {
			b.Indexes = append(b.Indexes, domain.IndexSpec{Name: dedupeIndex(f), Collection: in.DedupeCollection,
				Fields: []string{f}, Normalize: map[string]string{f: domain.NormalizeLower}, Unique: true})
		}
	}
	for i, src := range p.TimelineSources {
		if src.Collection != "" && src.RefField != "" {
			b.Indexes = append(b.Indexes, domain.IndexSpec{Name: timelineIndex(i), Collection: src.Collection, Fields: []string{src.RefField}})
		}
	}
	return b, nil
}

// find uses a mounted index and falls back to the whole collection otherwise.
func (m *Module) find(ctx context.Context, p domain.Principal, datasetID, collection, index string, value any) ([]domain.Record, error) {
	if !m.svc.HasIndex(ctx, datasetID, collection, index) {
		return m.svc.ListRecords(ctx, p, datasetID, collection)
	}
	return m.svc.LookupIndex(ctx, p, datasetID, collection, index, value)
}

// checkCallerFields keeps caller-supplied values from writing PII without pii.read.
func (m *Module) checkCallerFields(ctx context.Context, req ports.ActionRequest, collection string, values map[string]any) error {
	if len(values) == 0 || domain.CanOn(req.Principal, req.DatasetID, domain.CapPIIRead) {
		return nil
	}
	model, err := m.svc.DatasetModel(ctx, req.Principal, req.DatasetID)
	if err != nil {
		return err
	}
	col, _ := model.CollectionByName(collection)
	for k := range values {
		if f, ok := col.FieldByName(k); ok && f.IsPII() {
			return fmt.Errorf("%w: field %q requires %s", domain.ErrForbidden, k, domain.CapPIIRead)
		}
	}
	return nil
}

func hidden(err error) bool { return errors.Is(err, domain.ErrForbidden) }

// eachStageRecord visits workflow records one page at a time.
func (m *Module) eachStageRecord(ctx context.Context, req ports.ActionRequest, visit func(domain.Record)) error {
	q := domain.Query{Limit: domain.MaxPageSize}
	for {
		page, err := m.svc.QueryRecords(ctx, req.Principal, req.DatasetID, m.profile.Stage.Collection, q)
		if err != nil {
			return err
		}
		for _, r := range page.Records {
			visit(r)
		}
		if q.Cursor = page.NextCursor; q.Cursor == "" {
			return nil
		}
	}
}

// dropTenantField removes the tenant field from a patch built from a full record copy.
// fastygo/server rejects any patch that names the tenant field of a tenant-bound principal.
func dropTenantField(ctx context.Context, datasetID, collection string, patch map[string]any) map[string]any {
	if scope, ok := domain.TenantScopeFrom(ctx); ok {
		delete(patch, scope.FieldFor(datasetID, collection))
	}
	return patch
}
