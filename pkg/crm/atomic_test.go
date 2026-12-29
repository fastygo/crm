package crm_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/fastygo/crm/pkg/crm"
	"github.com/fastygo/crm/pkg/presets/sales"
	"github.com/fastygo/server/pkg/domain"
	"github.com/fastygo/server/pkg/ports"
	"github.com/fastygo/server/pkg/service"
	"github.com/fastygo/server/pkg/store/memory"
)

func TestBusinessActionsRequireTransactions(t *testing.T) {
	ctx := context.Background()
	p := domain.OfflinePrincipal{}
	base := memory.NewStore()
	hidden := struct{ ports.Store }{base}
	svc := service.NewCoreService(hidden, hidden, hidden, hidden, hidden)
	mod, err := crm.NewModule(svc, sales.Profile())
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.RegisterModule(mod); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateDataset(ctx, p, domain.Dataset{ID: "crm", Name: "CRM", EntityModel: sales.EntityModel()}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, p, "crm", "intake", "in_1", map[string]any{"sourceDatasetId": "site_a", "subject": "S", "contactName": "Alice", "email": "a@example.com", "status": "new"}); err != nil {
		t.Fatal(err)
	}
	for action, body := range map[string]string{
		"crm.intake.promote":   `{"intakeId":"in_1"}`,
		"crm.stage.transition": `{"recordId":"d1","toStage":"qualified"}`,
	} {
		if _, err := svc.ExecuteAction(ctx, p, "crm", action, json.RawMessage(body)); !errors.Is(err, domain.ErrTransactionRequired) {
			t.Fatalf("%s: %v", action, err)
		}
	}
	deals, _ := svc.ListRecords(ctx, p, "crm", "deals")
	if len(deals) != 0 || base.Len() != 0 {
		t.Fatalf("partial write: %d deals", len(deals))
	}
}
