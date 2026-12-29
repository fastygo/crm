package crm_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/fastygo/crm/pkg/crm"
	"github.com/fastygo/crm/pkg/presets/sales"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/sqlite"
)

type failOnceRecordStore struct {
	ports.Store
	targetCollection string
	failOnUpdate     bool
	failOnCreate     bool
	failed           atomic.Bool
}

func (f *failOnceRecordStore) WithinTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	txer, ok := f.Store.(ports.Transactor)
	if !ok {
		return fn(ctx)
	}
	return txer.WithinTx(ctx, fn)
}

func (f *failOnceRecordStore) UpdateRecord(ctx context.Context, rec domain.Record, expectedVersion int64) (domain.Record, error) {
	if f.failOnUpdate && rec.Collection == f.targetCollection && f.failed.CompareAndSwap(false, true) {
		return domain.Record{}, errors.New("injected source update failure")
	}
	return f.Store.UpdateRecord(ctx, rec, expectedVersion)
}

func (f *failOnceRecordStore) CreateRecord(ctx context.Context, rec domain.Record) (domain.Record, error) {
	if f.failOnCreate && rec.Collection == f.targetCollection && f.failed.CompareAndSwap(false, true) {
		return domain.Record{}, errors.New("injected create failure")
	}
	return f.Store.CreateRecord(ctx, rec)
}

func TestAuditPromoteRetryNoDuplicateDeals(t *testing.T) {
	ctx := context.Background()
	base, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer base.Close()

	st := &failOnceRecordStore{
		Store:            base,
		targetCollection: "intake",
		failOnUpdate:     true,
	}
	svc := service.NewCoreService(st, st, st, st, st)
	mod, err := crm.NewModule(svc, sales.Profile())
	if err != nil {
		t.Fatalf("crm.NewModule: %v", err)
	}
	if err := svc.RegisterModule(mod); err != nil {
		t.Fatalf("RegisterModule: %v", err)
	}
	p := domain.OfflinePrincipal{}
	if _, err := svc.CreateDataset(ctx, p, domain.Dataset{
		ID:          "crm_audit",
		Name:        "CRM Audit",
		EntityModel: sales.EntityModel(),
	}); err != nil {
		t.Fatalf("CreateDataset: %v", err)
	}

	if _, err := svc.CreateRecord(ctx, p, "crm_audit", "intake", "in_1", map[string]any{
		"sourceDatasetId": "site_a",
		"subject":         "Website redesign",
		"contactName":     "Alice",
		"email":           "alice@example.com",
		"status":          "new",
	}); err != nil {
		t.Fatalf("CreateRecord intake: %v", err)
	}

	// First attempt fails on source record update -> must roll back contact, deal, audit, and outbox job.
	if _, err := svc.ExecuteAction(ctx, p, "crm_audit", "crm.intake.promote", json.RawMessage(`{"intakeId":"in_1"}`)); err == nil {
		t.Fatalf("expected injected failure on first promote")
	}
	deals, err := svc.ListRecords(ctx, p, "crm_audit", "deals")
	if err != nil || len(deals) != 0 {
		t.Fatalf("expected 0 deals after rollback, got %d err=%v", len(deals), err)
	}
	contacts, err := svc.ListRecords(ctx, p, "crm_audit", "contacts")
	if err != nil || len(contacts) != 0 {
		t.Fatalf("expected 0 contacts after rollback, got %d err=%v", len(contacts), err)
	}
	if base.Len() != 0 {
		t.Fatalf("expected 0 outbox jobs after rollback, got %d", base.Len())
	}

	// Retry succeeds with exactly one deal, one contact, one audit entry, and one outbox job.
	if _, err := svc.ExecuteAction(ctx, p, "crm_audit", "crm.intake.promote", json.RawMessage(`{"intakeId":"in_1"}`)); err != nil {
		t.Fatalf("retry promote: %v", err)
	}
	deals, err = svc.ListRecords(ctx, p, "crm_audit", "deals")
	if err != nil || len(deals) != 1 {
		t.Fatalf("expected exactly 1 deal after retry, got %d err=%v", len(deals), err)
	}
	contacts, err = svc.ListRecords(ctx, p, "crm_audit", "contacts")
	if err != nil || len(contacts) != 1 {
		t.Fatalf("expected exactly 1 contact after retry, got %d err=%v", len(contacts), err)
	}
	audits, err := svc.ListRecords(ctx, p, "crm_audit", "audit_log")
	if err != nil || len(audits) != 1 {
		t.Fatalf("expected exactly 1 audit entry after retry, got %d err=%v", len(audits), err)
	}
	if base.Len() != 1 {
		t.Fatalf("expected exactly 1 outbox job after retry, got %d", base.Len())
	}
}

func TestAuditStageTransitionRollsBackOnAuditFailure(t *testing.T) {
	ctx := context.Background()
	base, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer base.Close()

	st := &failOnceRecordStore{
		Store:            base,
		targetCollection: "audit_log",
		failOnCreate:     true,
	}
	svc := service.NewCoreService(st, st, st, st, st)
	mod, err := crm.NewModule(svc, sales.Profile())
	if err != nil {
		t.Fatalf("crm.NewModule: %v", err)
	}
	if err := svc.RegisterModule(mod); err != nil {
		t.Fatalf("RegisterModule: %v", err)
	}
	p := domain.OfflinePrincipal{}
	if _, err := svc.CreateDataset(ctx, p, domain.Dataset{
		ID:          "crm_stage",
		Name:        "CRM Stage",
		EntityModel: sales.EntityModel(),
	}); err != nil {
		t.Fatalf("CreateDataset: %v", err)
	}
	if _, err := svc.CreateRecord(ctx, p, "crm_stage", "deals", "d1", map[string]any{
		"title":          "Deal 1",
		"pipeline":       "default",
		"stage":          "new",
		"status":         "open",
		"lastActivityAt": "2026-12-28T00:00:00Z",
	}); err != nil {
		t.Fatalf("CreateRecord deal: %v", err)
	}

	if _, err := svc.ExecuteAction(ctx, p, "crm_stage", "crm.stage.transition", json.RawMessage(`{"recordId":"d1","toStage":"qualified"}`)); err == nil {
		t.Fatalf("expected stage.transition to fail when audit write fails")
	}
	got, err := svc.GetRecord(ctx, p, "crm_stage", "deals", "d1")
	if err != nil {
		t.Fatalf("GetRecord d1: %v", err)
	}
	if got.Data["stage"] != "new" || got.Version != 1 {
		t.Fatalf("expected rolled-back deal stage=new v1, got stage=%v v=%d", got.Data["stage"], got.Version)
	}
	if base.Len() != 0 {
		t.Fatalf("expected 0 outbox jobs after rolled-back transition, got %d", base.Len())
	}
}
