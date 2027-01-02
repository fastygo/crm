package crm_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/fastygo/crm/pkg/crm"
	"github.com/fastygo/crm/pkg/presets/inbox"
	"github.com/fastygo/crm/pkg/presets/sales"
	"github.com/fastygo/crm/pkg/presets/support"
	"github.com/fastygo/crm/pkg/schema"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/mcp"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/sqlite"
)

func setupCore(t *testing.T, modelRaw json.RawMessage, profile crm.WorkflowProfile) (*service.CoreService, *crm.Module, domain.Principal) {
	t.Helper()
	ctx := context.Background()
	st, err := sqlite.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	if _, _, err := schema.ParseAndValidate(modelRaw); err != nil {
		t.Fatalf("schema.ParseAndValidate: %v", err)
	}
	svc := service.NewCoreService(st, st, st, st, st)
	mod, err := crm.NewModule(svc, profile)
	if err != nil {
		t.Fatalf("crm.NewModule: %v", err)
	}
	if err := svc.RegisterModule(mod); err != nil {
		t.Fatalf("RegisterModule: %v", err)
	}

	admin := domain.NewTokenPrincipal("admin-1", domain.CapSchemaWrite, domain.CapRecordsRead, domain.CapRecordsWrite, domain.CapMutationIntake, domain.CapPIIRead)
	if _, err := svc.CreateDataset(ctx, admin, domain.Dataset{
		ID:          "ds_test",
		Name:        "Test Dataset",
		EntityModel: modelRaw,
	}); err != nil {
		t.Fatalf("CreateDataset: %v", err)
	}
	return svc, mod, admin
}

func TestSalesPresetLifecycleAndPIIBoundary(t *testing.T) {
	svc, mod, admin := setupCore(t, sales.EntityModel(), sales.Profile())
	ctx := context.Background()

	// 1. Bind intake form + submit public intake.
	if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.intake.bind", json.RawMessage(`{"bindingName":"site_lead","honeypotField":"_hp"}`)); err != nil {
		t.Fatalf("crm.intake.bind: %v", err)
	}
	intake1, _, err := svc.SubmitIntake(ctx, admin, "ds_test", "site_lead", domain.IntakeEnvelope{
		SourceDatasetID: "site_eu",
		IdempotencyKey:  "k-1",
		Payload: map[string]any{
			"sourceDatasetId": "site_eu",
			"subject":         "Website Redesign",
			"contactName":     "Alice",
			"email":           "alice@example.com",
			"phone":           "+49111222333",
			"status":          "new",
		},
	})
	if err != nil {
		t.Fatalf("SubmitIntake: %v", err)
	}

	// 2. Promote intake -> deduplicated contact + deal; idempotent repeat.
	res1, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.intake.promote", json.RawMessage(`{"intakeId":"`+intake1.ID+`"}`))
	if err != nil {
		t.Fatalf("crm.intake.promote: %v", err)
	}
	m1 := res1.(map[string]any)
	deal := m1["record"].(domain.Record)
	if m1["idempotent"].(bool) || deal.Data["stage"] != "new" {
		t.Fatalf("unexpected promote result: %+v", m1)
	}
	res2, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.intake.promote", json.RawMessage(`{"intakeId":"`+intake1.ID+`"}`))
	if err != nil || !res2.(map[string]any)["idempotent"].(bool) {
		t.Fatalf("expected idempotent promote, got %+v err=%v", res2, err)
	}

	// 3. Second intake with same email reuses the single contact.
	intake2, _, _ := svc.SubmitIntake(ctx, admin, "ds_test", "site_lead", domain.IntakeEnvelope{
		SourceDatasetID: "site_eu",
		IdempotencyKey:  "k-2",
		Payload: map[string]any{
			"sourceDatasetId": "site_eu",
			"subject":         "Follow-up Quote",
			"contactName":     "Alice Duplicate",
			"email":           "ALICE@example.com",
			"status":          "new",
		},
	})
	if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.intake.promote", json.RawMessage(`{"intakeId":"`+intake2.ID+`"}`)); err != nil {
		t.Fatalf("second promote: %v", err)
	}
	contacts, _ := svc.ListRecords(ctx, admin, "ds_test", sales.CollectionContacts)
	if len(contacts) != 1 {
		t.Fatalf("expected 1 deduplicated contact, got %d", len(contacts))
	}

	// 4. Stage transitions: fail-closed on invalid jump & missing amount, then succeed & trigger StageRule job.
	if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+deal.ID+`","toStage":"won"}`)); !errors.Is(err, crm.ErrInvalidStageTransition) {
		t.Fatalf("expected ErrInvalidStageTransition, got %v", err)
	}
	updated, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+deal.ID+`","toStage":"qualified"}`))
	if err != nil {
		t.Fatalf("to qualified: %v", err)
	}
	deal = updated.(domain.Record)
	if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+deal.ID+`","toStage":"proposal"}`)); !errors.Is(err, crm.ErrMissingStageField) {
		t.Fatalf("expected ErrMissingStageField for missing amount, got %v", err)
	}
	updated, err = svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+deal.ID+`","toStage":"proposal","patch":{"amount":12000}}`))
	if err != nil {
		t.Fatalf("to proposal with amount: %v", err)
	}
	deal = updated.(domain.Record)

	// Verify StageRule job emitted.
	foundRuleJob := false
	for i := 0; i < 10; i++ {
		job, ok, err := svc.Jobs().Dequeue(ctx)
		if err != nil || !ok {
			break
		}
		if job.Topic == "crm.rule.proposal_followup" {
			foundRuleJob = true
			break
		}
	}
	if !foundRuleJob {
		t.Fatalf("expected crm.rule.proposal_followup job")
	}

	// 5. Timeline across activities + tasks + audit_log.
	_, _ = svc.CreateRecord(ctx, admin, "ds_test", sales.CollectionActivities, "", map[string]any{
		"dealId": deal.ID, "kind": "call", "body": "Discovery call", "occurredAt": time.Now().UTC().Format(time.RFC3339Nano),
	})
	_, _ = svc.CreateRecord(ctx, admin, "ds_test", sales.CollectionTasks, "", map[string]any{
		"dealId": deal.ID, "title": "Send proposal PDF",
	})
	tl, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.timeline.list", json.RawMessage(`{"recordId":"`+deal.ID+`"}`))
	if err != nil {
		t.Fatalf("crm.timeline.list: %v", err)
	}
	if len(tl.(map[string]any)["entries"].([]crm.TimelineEntry)) < 4 {
		t.Fatalf("expected >=4 timeline entries, got %+v", tl)
	}

	// 6. Stale scan.
	if _, err := svc.PatchRecord(ctx, admin, "ds_test", sales.CollectionDeals, deal.ID, map[string]any{
		"lastActivityAt": time.Now().UTC().Add(-20 * 24 * time.Hour).Format(time.RFC3339Nano),
	}, deal.Version); err != nil {
		t.Fatalf("backdate lastActivityAt: %v", err)
	}
	scanRes, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stale.scan", json.RawMessage(`{"olderThanDays":14}`))
	if err != nil || scanRes.(map[string]any)["staleCount"].(int) != 1 {
		t.Fatalf("expected 1 stale deal, got %+v err=%v", scanRes, err)
	}

	// 7. MCP PII redaction boundary.
	mcpHandler, err := mcp.NewHandlerWithTools(svc, func(r *http.Request) domain.Principal {
		return domain.NewTokenPrincipal("ai-agent", domain.CapRecordsRead)
	})
	if err != nil {
		t.Fatal(err)
	}
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"records.list","arguments":{"datasetId":"ds_test","collection":"contacts"}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	mcpHandler.ServeHTTP(deadlineRecorder{rec}, req)
	if bytes.Contains(rec.Body.Bytes(), []byte("alice@example.com")) || bytes.Contains(rec.Body.Bytes(), []byte("+49111222333")) {
		t.Fatalf("PII leaked through MCP without CapPIIRead: %s", rec.Body.String())
	}
	if len(mod.MCPTools()) != 4 {
		t.Fatalf("expected 4 MCP tools, got %d", len(mod.MCPTools()))
	}
}

func TestSupportPresetRunsWithoutContactsTable(t *testing.T) {
	svc, _, admin := setupCore(t, support.EntityModel(), support.Profile())
	ctx := context.Background()

	// Create intake item -> promote directly to ticket (DedupeCollection is empty).
	inRec, err := svc.CreateRecord(ctx, admin, "ds_test", support.CollectionIntake, "", map[string]any{
		"subject":        "Cannot login",
		"requesterEmail": "user@site.test",
		"status":         "new",
	})
	if err != nil {
		t.Fatalf("create support intake: %v", err)
	}
	res, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.intake.promote", json.RawMessage(`{"intakeId":"`+inRec.ID+`"}`))
	if err != nil {
		t.Fatalf("support intake.promote: %v", err)
	}
	ticket := res.(map[string]any)["record"].(domain.Record)
	if ticket.Collection != support.CollectionTickets || ticket.Data["state"] != "new" {
		t.Fatalf("unexpected ticket: %+v", ticket)
	}

	// Transition new -> triaged -> in_progress (requires assignee) -> resolved (emits support.rule.notify_requester).
	if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+ticket.ID+`","toStage":"triaged"}`)); err != nil {
		t.Fatalf("to triaged: %v", err)
	}
	if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+ticket.ID+`","toStage":"in_progress"}`)); !errors.Is(err, crm.ErrMissingStageField) {
		t.Fatalf("expected ErrMissingStageField for missing assignee, got %v", err)
	}
	if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+ticket.ID+`","toStage":"in_progress","patch":{"assignee":"agent-7"}}`)); err != nil {
		t.Fatalf("to in_progress: %v", err)
	}
	resolved, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+ticket.ID+`","toStage":"resolved"}`))
	if err != nil || resolved.(domain.Record).Data["status"] != "closed" {
		t.Fatalf("expected closed status on resolved ticket, got %+v err=%v", resolved, err)
	}

	// Comment + audit_log timeline.
	_, _ = svc.CreateRecord(ctx, admin, "ds_test", support.CollectionComments, "", map[string]any{
		"ticketId": ticket.ID, "text": "Reset password link sent", "createdAt": time.Now().UTC().Format(time.RFC3339Nano),
	})
	tl, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.timeline.list", json.RawMessage(`{"recordId":"`+ticket.ID+`"}`))
	if err != nil || len(tl.(map[string]any)["entries"].([]crm.TimelineEntry)) < 4 {
		t.Fatalf("expected >=4 support timeline entries, got %+v err=%v", tl, err)
	}
}

func TestInboxPresetRunsWithoutContactsOrAuditLog(t *testing.T) {
	svc, _, admin := setupCore(t, inbox.EntityModel(), inbox.Profile())
	ctx := context.Background()

	if _, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.intake.bind", json.RawMessage(`{"bindingName":"webmaster_form"}`)); err != nil {
		t.Fatalf("intake.bind: %v", err)
	}
	msg, _, err := svc.SubmitIntake(ctx, admin, "ds_test", "webmaster_form", domain.IntakeEnvelope{
		SourceDatasetID: "yself_eu",
		IdempotencyKey:  "m-1",
		Payload: map[string]any{
			"site":        "yself.eu",
			"subject":     "Domain question",
			"senderEmail": "owner@example.org",
			"status":      "new",
		},
	})
	if err != nil {
		t.Fatalf("submit message: %v", err)
	}
	res, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.intake.promote", json.RawMessage(`{"intakeId":"`+msg.ID+`"}`))
	if err != nil {
		t.Fatalf("inbox promote: %v", err)
	}
	reqRec := res.(map[string]any)["record"].(domain.Record)
	if reqRec.Collection != inbox.CollectionRequests || reqRec.Data["stage"] != "unread" {
		t.Fatalf("unexpected request record: %+v", reqRec)
	}
	doneRec, err := svc.ExecuteAction(ctx, admin, "ds_test", "crm.stage.transition", json.RawMessage(`{"recordId":"`+reqRec.ID+`","toStage":"done"}`))
	if err != nil || doneRec.(domain.Record).Data["status"] != "done" {
		t.Fatalf("expected done status, got %+v err=%v", doneRec, err)
	}
}

func TestNewModuleValidatesProfile(t *testing.T) {
	if _, err := crm.NewModule(nil, crm.WorkflowProfile{}); !errors.Is(err, domain.ErrValidation) {
		t.Fatalf("expected ErrValidation for empty profile, got %v", err)
	}
}

// deadlineRecorder adds read deadline support to an in-memory test response.
type deadlineRecorder struct {
	http.ResponseWriter
}

func (deadlineRecorder) SetReadDeadline(time.Time) error { return nil }

func (w deadlineRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }
