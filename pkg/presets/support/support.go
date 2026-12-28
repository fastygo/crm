package support

import (
	"encoding/json"

	"github.com/fastygo/crm/pkg/crm"
)

const (
	CollectionIntake   = "intake"
	CollectionTickets  = "tickets"
	CollectionComments = "comments"
	CollectionAuditLog = "audit_log"
)

// EntityModel returns an optional support ticket desk Entity v3 schema without a contacts table.
func EntityModel() json.RawMessage {
	return json.RawMessage(`{
  "$schema": "urn:smarty-cab:entity:3",
  "version": 3,
  "name": "fastygo-crm-support",
  "collections": [
    {
      "name": "intake",
      "fields": [
        {"name": "subject", "type": "string", "required": true},
        {"name": "requesterEmail", "type": "email", "pii": true},
        {"name": "body", "type": "string"},
        {"name": "status", "type": "string", "required": true},
        {"name": "ticketId", "type": "string"}
      ]
    },
    {
      "name": "tickets",
      "fields": [
        {"name": "subject", "type": "string", "required": true},
        {"name": "requesterEmail", "type": "email", "pii": true},
        {"name": "state", "type": "string", "required": true},
        {"name": "status", "type": "string", "required": true},
        {"name": "assignee", "type": "string"},
        {"name": "updatedAt", "type": "string", "required": true}
      ]
    },
    {
      "name": "comments",
      "fields": [
        {"name": "ticketId", "type": "string", "required": true},
        {"name": "text", "type": "string", "required": true},
        {"name": "createdAt", "type": "string", "required": true}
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

// DefaultPipeline returns a standard support ticket workflow.
func DefaultPipeline() crm.Pipeline {
	return crm.Pipeline{
		Name:         "support",
		InitialStage: "new",
		TerminalStages: map[string]string{
			"resolved": "closed",
			"closed":   "closed",
		},
		AllowedTransitions: map[string]map[string]bool{
			"new":         {"triaged": true, "closed": true},
			"triaged":     {"in_progress": true, "closed": true},
			"in_progress": {"resolved": true, "triaged": true},
			"resolved":    {"closed": true, "in_progress": true},
			"closed":      {"triaged": true},
		},
		RequiredFieldsOnStage: map[string][]string{
			"in_progress": {"assignee"},
		},
		Rules: []crm.StageRule{
			{OnEnterStage: "resolved", JobTopic: "support.rule.notify_requester"},
		},
	}
}

// Profile wires pkg/crm onto the support ticket desk schema (DedupeCollection intentionally empty).
func Profile() crm.WorkflowProfile {
	return crm.WorkflowProfile{
		Name: "support",
		Intake: crm.IntakeMapping{
			SourceCollection:    CollectionIntake,
			SourceStatusField:   "status",
			PromotedStatusValue: "ticketed",
			PromotedRefField:    "ticketId",
			TargetCollection:    CollectionTickets,
			FieldMap: map[string]string{
				"subject":        "subject",
				"requesterEmail": "requesterEmail",
			},
		},
		Stage: crm.StageMapping{
			Collection:     CollectionTickets,
			StageField:     "state",
			StatusField:    "status",
			OpenStatus:     "open",
			ClosedStatuses: []string{"closed"},
			ActivityField:  "updatedAt",
		},
		TimelineSources: []crm.TimelineSource{
			{Collection: CollectionComments, Kind: "comment", RefField: "ticketId", TimeField: "createdAt", SummaryField: "text"},
			{Collection: CollectionAuditLog, Kind: "audit", RefField: "entityId", TimeField: "recordedAt", SummaryField: "action", DetailField: "details"},
		},
		Audit: crm.AuditMapping{
			Collection: CollectionAuditLog,
		},
		Pipelines: []crm.Pipeline{DefaultPipeline()},
	}
}
