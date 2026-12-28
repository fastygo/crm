package crm_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fastygo/crm/pkg/crm"
	"github.com/fastygo/crm/pkg/schema"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func TestCRMModuleIntakePromoteStagesStaleTimelineAndMCPPIIBoundary(t *testing.T) {
	ctx := context.Background()
	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	defer st.Close()

	svc := service.NewCoreService(st, st, st, st, st)
	if err := svc.RegisterModule(crm.NewModule(svc)); err != nil {
		t.Fatalf("RegisterModule: %v", err)
	}

	admin := domain.OfflinePrincipal{}
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{
		ID:          "crm_hub",
		Name:        "CRM Hub",
		EntityModel: schema.DefaultEntityModel(),
	}); err != nil {
		t.Fatalf("CreateDataset: %v", err)
	}

	// Bind website intake endpoint.
	if _, err := svc.ExecuteAction(ctx, admin, "crm_hub", "crm.intake.bind", json.RawMessage(`{"bindingName":"site_leads","honeypotField":"hp"}`)); err != nil {
		t.Fatalf("crm.intake.bind: %v", err)
	}

	// Cross-dataset site intake submission (idempotent).
	siteCaller := domain.NewTokenPrincipal("site-storeee", domain.CapMutationIntake)
	intakeRec, dup, err := svc.SubmitIntake(ctx, siteCaller, "crm_hub", "site_leads", domain.IntakeEnvelope{
		SourceDatasetID: "site_storeee",
		IdempotencyKey:  "lead-001",
		Payload: map[string]any{
			"sourceDatasetId": "site_storeee",
			"subject":         "Enterprise License",
			"contactName":     "Alice Smith",
			"email":           "alice@acme.test",
			"phone":           "+15550001111",
			"status":          "new",
		},
	})
	if err != nil || dup {
		t.Fatalf("SubmitIntake: dup=%v err=%v", dup, err)
	}

	// Promote intake -> creates contact + deal + audit + crm.deal.created job.
	promRaw, err := svc.ExecuteAction(ctx, admin, "crm_hub", "crm.intake.promote", json.RawMessage(`{"intakeId":"`+intakeRec.ID+`"}`))
	if err != nil {
		t.Fatalf("crm.intake.promote: %v", err)
	}
	deal := promRaw.(map[string]any)["deal"].(domain.Record)
	if deal.Data["stage"] != "new" || deal.Data["status"] != "open" {
		t.Fatalf("unexpected promoted deal: %+v", deal)
	}

	// Idempotent re-promotion returns existing deal.
	promAgain, err := svc.ExecuteAction(ctx, admin, "crm_hub", "crm.intake.promote", json.RawMessage(`{"intakeId":"`+intakeRec.ID+`"}`))
	if err != nil || !promAgain.(map[string]any)["alreadyPromoted"].(bool) {
		t.Fatalf("expected alreadyPromoted=true, got %+v err=%v", promAgain, err)
	}

	// Drain crm.deal.created job.
	j, ok, err := st.Dequeue(ctx)
	if err != nil || !ok || j.Topic != "crm.deal.created" {
		t.Fatalf("expected crm.deal.created job, got %+v ok=%v err=%v", j, ok, err)
	}

	// Invalid transition new -> won fails closed.
	if _, err := svc.ExecuteAction(ctx, admin, "crm_hub", "crm.stage.transition", json.RawMessage(`{"dealId":"`+deal.ID+`","toStage":"won"}`)); !errors.Is(err, crm.ErrInvalidStageTransition) {
		t.Fatalf("expected ErrInvalidStageTransition, got %v", err)
	}

	// Valid transition new -> qualified.
	if _, err := svc.ExecuteAction(ctx, admin, "crm_hub", "crm.stage.transition", json.RawMessage(`{"dealId":"`+deal.ID+`","toStage":"qualified"}`)); err != nil {
		t.Fatalf("transition to qualified: %v", err)
	}

	// Transition qualified -> proposal without amount fails closed.
	if _, err := svc.ExecuteAction(ctx, admin, "crm_hub", "crm.stage.transition", json.RawMessage(`{"dealId":"`+deal.ID+`","toStage":"proposal"}`)); !errors.Is(err, crm.ErrMissingStageField) {
		t.Fatalf("expected ErrMissingStageField for proposal without amount, got %v", err)
	}

	// Transition qualified -> proposal with amount succeeds and triggers stage rule job.
	if _, err := svc.ExecuteAction(ctx, admin, "crm_hub", "crm.stage.transition", json.RawMessage(`{"dealId":"`+deal.ID+`","toStage":"proposal","patch":{"amount":4500,"currency":"USD"}}`)); err != nil {
		t.Fatalf("transition to proposal: %v", err)
	}

	// Verify stage rule job was enqueued.
	foundRule := false
	for {
		job, ok, _ := st.Dequeue(ctx)
		if !ok {
			break
		}
		if job.Topic == "crm.rule.proposal_followup" {
			foundRule = true
		}
	}
	if !foundRule {
		t.Fatalf("expected crm.rule.proposal_followup job from stage rule")
	}

	// Backdate lastActivityAt to verify stale scan.
	oldTime := time.Now().UTC().Add(-10 * 24 * time.Hour).Format(time.RFC3339Nano)
	curDeal, _ := svc.GetRecord(ctx, admin, "crm_hub", schema.CollectionDeals, deal.ID)
	if _, err := svc.PatchRecord(ctx, admin, "crm_hub", schema.CollectionDeals, deal.ID, map[string]any{"lastActivityAt": oldTime}, curDeal.Version); err != nil {
		t.Fatalf("backdate deal: %v", err)
	}
	staleRes, err := svc.ExecuteAction(ctx, admin, "crm_hub", "crm.stale.scan", json.RawMessage(`{"staleDays":7,"emitEvents":true}`))
	if err != nil || staleRes.(map[string]any)["count"].(int) != 1 {
		t.Fatalf("expected 1 stale deal, got %+v err=%v", staleRes, err)
	}

	// Timeline includes audit entries.
	tlRes, err := svc.ExecuteAction(ctx, admin, "crm_hub", "crm.timeline.list", json.RawMessage(`{"dealId":"`+deal.ID+`"}`))
	if err != nil || len(tlRes.(map[string]any)["entries"].([]crm.TimelineEntry)) < 3 {
		t.Fatalf("expected >= 3 timeline entries, got %+v err=%v", tlRes, err)
	}

	// Default MCP agent MUST NOT see contact email/phone PII.
	mcpHandler := mcp.NewHandler(svc, nil)
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records.list","arguments":{"datasetId":"crm_hub","collection":"contacts"}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	mcpHandler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 MCP response, got %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "alice@acme.test") || strings.Contains(rec.Body.String(), "+15550001111") {
		t.Fatalf("PII leaked in CRM MCP response: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Alice Smith") {
		t.Fatalf("expected non-PII contact name in MCP response: %s", rec.Body.String())
	}
}
