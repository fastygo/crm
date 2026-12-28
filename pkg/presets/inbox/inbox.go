package inbox

import (
	"encoding/json"

	"github.com/fastygo/crm/pkg/crm"
)

const (
	CollectionMessages = "messages"
	CollectionRequests = "requests"
)

// EntityModel returns a lightweight webmaster inbox Entity v3 schema (2 collections, zero contacts/audit).
func EntityModel() json.RawMessage {
	return json.RawMessage(`{
  "$schema": "urn:smarty-cab:entity:3",
  "version": 3,
  "name": "fastygo-crm-inbox",
  "collections": [
    {
      "name": "messages",
      "fields": [
        {"name": "site", "type": "string", "required": true},
        {"name": "subject", "type": "string", "required": true},
        {"name": "senderEmail", "type": "email", "pii": true},
        {"name": "status", "type": "string", "required": true},
        {"name": "requestId", "type": "string"}
      ]
    },
    {
      "name": "requests",
      "fields": [
        {"name": "site", "type": "string", "required": true},
        {"name": "subject", "type": "string", "required": true},
        {"name": "stage", "type": "string", "required": true},
        {"name": "status", "type": "string", "required": true},
        {"name": "touchedAt", "type": "string", "required": true}
      ]
    }
  ]
}`)
}

// DefaultPipeline returns a simple inbox triage workflow.
func DefaultPipeline() crm.Pipeline {
	return crm.Pipeline{
		Name:         "inbox",
		InitialStage: "unread",
		TerminalStages: map[string]string{
			"done":    "done",
			"spam":    "done",
		},
		AllowedTransitions: map[string]map[string]bool{
			"unread":  {"replied": true, "done": true, "spam": true},
			"replied": {"done": true, "unread": true},
			"done":    {"unread": true},
		},
	}
}

// Profile wires pkg/crm onto the minimal 2-collection webmaster inbox.
func Profile() crm.WorkflowProfile {
	return crm.WorkflowProfile{
		Name: "inbox",
		Intake: crm.IntakeMapping{
			SourceCollection:    CollectionMessages,
			SourceStatusField:   "status",
			PromotedStatusValue: "accepted",
			PromotedRefField:    "requestId",
			TargetCollection:    CollectionRequests,
			FieldMap: map[string]string{
				"site":    "site",
				"subject": "subject",
			},
		},
		Stage: crm.StageMapping{
			Collection:     CollectionRequests,
			StageField:     "stage",
			StatusField:    "status",
			OpenStatus:     "open",
			ClosedStatuses: []string{"done"},
			ActivityField:  "touchedAt",
		},
		Pipelines: []crm.Pipeline{DefaultPipeline()},
	}
}
