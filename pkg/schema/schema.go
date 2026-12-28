package schema

import (
	"encoding/json"

	"github.com/fastygo/server/pkg/entity"
)

const (
	CollectionIntake     = "intake"
	CollectionContacts   = "contacts"
	CollectionDeals      = "deals"
	CollectionActivities = "activities"
	CollectionTasks      = "tasks"
	CollectionAuditLog   = "audit_log"
)

// DefaultEntityModel returns the canonical Entity v3 schema for fastygo/crm with explicit PII markers.
func DefaultEntityModel() json.RawMessage {
	return json.RawMessage(`{
  "$schema": "urn:smarty-cab:entity:3",
  "version": 3,
  "name": "fastygo-crm",
  "collections": [
    {
      "name": "intake",
      "fields": [
        {"name": "sourceDatasetId", "type": "string", "required": true},
        {"name": "subject", "type": "string", "required": true},
        {"name": "contactName", "type": "string"},
        {"name": "email", "type": "email", "pii": true},
        {"name": "phone", "type": "string", "pii": true},
        {"name": "message", "type": "string"},
        {"name": "status", "type": "string", "required": true},
        {"name": "promotedDealId", "type": "string"}
      ]
    },
    {
      "name": "contacts",
      "fields": [
        {"name": "name", "type": "string", "required": true},
        {"name": "email", "type": "email", "pii": true},
        {"name": "phone", "type": "string", "pii": true},
        {"name": "company", "type": "string"}
      ]
    },
    {
      "name": "deals",
      "fields": [
        {"name": "title", "type": "string", "required": true},
        {"name": "pipeline", "type": "string", "required": true},
        {"name": "stage", "type": "string", "required": true},
        {"name": "amount", "type": "number"},
        {"name": "currency", "type": "string"},
        {"name": "contactId", "type": "string"},
        {"name": "sourceDatasetId", "type": "string"},
        {"name": "status", "type": "string", "required": true},
        {"name": "lastActivityAt", "type": "string", "required": true}
      ]
    },
    {
      "name": "activities",
      "fields": [
        {"name": "dealId", "type": "string", "required": true},
        {"name": "contactId", "type": "string"},
        {"name": "kind", "type": "string", "required": true},
        {"name": "body", "type": "string", "required": true},
        {"name": "occurredAt", "type": "string", "required": true}
      ]
    },
    {
      "name": "tasks",
      "fields": [
        {"name": "dealId", "type": "string", "required": true},
        {"name": "title", "type": "string", "required": true},
        {"name": "dueAt", "type": "string"},
        {"name": "done", "type": "boolean"}
      ]
    },
    {
      "name": "audit_log",
      "fields": [
        {"name": "entityId", "type": "string", "required": true},
        {"name": "action", "type": "string", "required": true},
        {"name": "actor", "type": "string", "required": true},
        {"name": "details", "type": "string"},
        {"name": "recordedAt", "type": "string", "required": true}
      ]
    }
  ]
}`)
}

// ParseAndValidate validates the default CRM schema through fastygo/server's Entity v3 Gate.
func ParseAndValidate() (entity.Model, string, error) {
	return entity.NewGate().ParseAndValidate(DefaultEntityModel())
}
