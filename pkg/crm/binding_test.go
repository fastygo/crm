package crm_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/fastygo/crm/pkg/crm"
	"github.com/fastygo/crm/pkg/presets/inbox"
	"github.com/fastygo/crm/pkg/presets/sales"
	"github.com/fastygo/crm/pkg/presets/support"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/entity"
)

func TestPresetsMount(t *testing.T) {
	for _, c := range []struct {
		model   json.RawMessage
		profile crm.WorkflowProfile
	}{{sales.EntityModel(), sales.Profile()}, {support.EntityModel(), support.Profile()}, {inbox.EntityModel(), inbox.Profile()}} {
		svc, _, admin := setupCore(t, c.model, c.profile)
		if err := svc.MountModule(context.Background(), admin, "ds_test", "crm"); err != nil {
			t.Fatalf("%s: %v", c.profile.Name, err)
		}
	}
}

func TestMountedCRMDeduplicatesAndGuards(t *testing.T) {
	svc, _, admin := setupCore(t, sales.EntityModel(), sales.Profile())
	ctx := context.Background()
	if err := svc.MountModule(ctx, admin, "ds_test", "crm"); err != nil {
		t.Fatal(err)
	}
	agent := domain.DefaultAgentPrincipal("agent")
	intake := func(id, email string) {
		if _, err := svc.CreateRecord(ctx, admin, "ds_test", "intake", id, map[string]any{"sourceDatasetId": "s", "subject": "S", "email": email, "status": "new"}); err != nil {
			t.Fatal(err)
		}
	}
	promote := func(p domain.Principal, body string) (map[string]any, error) {
		out, err := svc.ExecuteAction(ctx, p, "ds_test", "crm.intake.promote", json.RawMessage(body))
		if err != nil {
			return nil, err
		}
		return out.(map[string]any), nil
	}
	intake("i1", "a@b.c")
	intake("i2", " A@B.C ")
	first, err := promote(agent, `{"intakeId":"i1"}`)
	if err != nil {
		t.Fatal(err)
	}
	second, err := promote(agent, `{"intakeId":"i2"}`)
	if err != nil || second["dedupeId"] != first["dedupeId"] {
		t.Fatalf("dedupe: %+v %v", second, err)
	}
	if _, err := svc.CreateRecord(ctx, admin, "ds_test", "contacts", "", map[string]any{"name": "dup", "email": "A@b.c"}); !errors.Is(err, domain.ErrDuplicate) {
		t.Fatalf("unique contact: %v", err)
	}
	again, err := promote(admin, `{"intakeId":"i1"}`)
	if err != nil || again["idempotent"] != true {
		t.Fatalf("repeat: %+v %v", again, err)
	}
	deal := first["record"].(domain.Record)
	if _, err := svc.PatchRecord(ctx, admin, "ds_test", "deals", deal.ID, map[string]any{"stage": "won"}, deal.Version); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("stage patch: %v", err)
	}
	if _, err := svc.CreateRecord(ctx, admin, "ds_test", "audit_log", "", map[string]any{}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("audit write: %v", err)
	}
	if _, err := svc.CreateRecord(ctx, admin, "ds_test", "intake", "", map[string]any{"sourceDatasetId": "s", "subject": "S", "status": "new", "promotedDealId": "x"}); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("ref write: %v", err)
	}
	manual, err := svc.CreateRecord(ctx, admin, "ds_test", "deals", "", map[string]any{"title": "M", "lastActivityAt": "2020-01-01T00:00:00Z"})
	if err != nil || manual.Data["stage"] != "new" || manual.Data["pipeline"] != "default" || manual.Data["status"] != "open" {
		t.Fatalf("defaults: %+v %v", manual, err)
	}
	if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+deal.ID+`","toStage":"qualified","patch":{"pipeline":"x"}}`)); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("pipeline patch: %v", err)
	}
	if _, err := svc.ExecuteAction(ctx, agent, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+deal.ID+`","toStage":"qualified"}`)); err != nil {
		t.Fatal(err)
	}
	tl, err := svc.ExecuteAction(ctx, agent, "ds_test", "crm.timeline.list", json.RawMessage(`{"recordId":"`+deal.ID+`"}`))
	if err != nil || len(tl.(map[string]any)["entries"].([]crm.TimelineEntry)) != 2 {
		t.Fatalf("timeline: %+v %v", tl, err)
	}
	scan, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stale.scan", json.RawMessage(`{"olderThanDays":1}`))
	if err != nil || scan.(map[string]any)["staleCount"] != 1 {
		t.Fatalf("scan: %+v %v", scan, err)
	}
	job, ok, _ := svc.Jobs().Dequeue(ctx)
	if !ok || !strings.HasPrefix(job.IdempotencyKey, "crm.intake.promoted:prm_") {
		t.Fatalf("event: %+v", job)
	}
}

func TestPromotionWithoutRefFieldIsIdempotent(t *testing.T) {
	profile := support.Profile()
	profile.Intake.PromotedRefField = ""
	svc, _, admin := setupCore(t, support.EntityModel(), profile)
	ctx := context.Background()
	if _, err := svc.CreateRecord(ctx, admin, "ds_test", "intake", "i", map[string]any{"subject": "S", "status": "new"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.intake.promote", json.RawMessage(`{"intakeId":"i"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if rows, _ := svc.ListRecords(ctx, admin, "ds_test", "tickets"); len(rows) != 1 {
		t.Fatalf("tickets: %d", len(rows))
	}
	agent := domain.DefaultAgentPrincipal("agent")
	if _, err := svc.ExecuteAction(ctx, agent, "ds_test", "crm.intake.promote", json.RawMessage(`{"intakeId":"i","extra":{"requesterEmail":"x@y.z"}}`)); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("pii extra: %v", err)
	}
	rows, _ := svc.ListRecords(ctx, admin, "ds_test", "tickets")
	if _, err := svc.ExecuteAction(ctx, agent, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+rows[0].ID+`","toStage":"triaged","patch":{"requesterEmail":"x@y.z"}}`)); !errors.Is(err, domain.ErrForbidden) {
		t.Fatalf("pii patch: %v", err)
	}
}

func TestWorkflowCompatibilityErrors(t *testing.T) {
	profile := sales.Profile()
	profile.Stage.StageField = "phase"
	profile.Intake.DedupeMatchFields = append(profile.Intake.DedupeMatchFields, "company")
	mod, _ := crm.NewModule(nil, profile)
	model, _, _ := entity.NewGate().ParseAndValidate(sales.EntityModel())
	_, err := mod.Bind(model)
	if err == nil || !strings.Contains(err.Error(), "phase") || !strings.Contains(err.Error(), "not mapped") {
		t.Fatalf("got %v", err)
	}
}
