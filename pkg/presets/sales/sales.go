package sales

import (
	"encoding/json"

	"github.com/fastygo/crm/pkg/crm"
)

const (
	CollectionIntake     = "intake"
	CollectionContacts   = "contacts"
	CollectionDeals      = "deals"
	CollectionActivities = "activities"
	CollectionTasks      = "tasks"
	CollectionAuditLog   = "audit_log"
)

// EntityModel returns an optional Entity v3 schema for a typical sales CRM with explicit PII markers.
func EntityModel() json.RawMessage {
	return json.RawMessage(`{
  "$schema": "urn:smarty-cab:entity:3",
  "version": 3,
  "name": "fastygo-crm-sales",
  "collections": [
    {
      "name": "intake",
      "fields": [
        {"name": "sourceDatasetId", "type": "string", "required": true},
        {"name": "subject", "type": "string", "required": true},
        {"name": "contactName", "type": "string", "pii": true},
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
        {"name": "name", "type": "string", "required": true, "pii": true},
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

// DefaultPipeline returns the standard sales pipeline with required amount on proposal/won.
func DefaultPipeline() crm.Pipeline {
	return crm.Pipeline{
		Name:         "default",
		InitialStage: "new",
		TerminalStages: map[string]string{
			"won":  "won",
			"lost": "lost",
		},
		AllowedTransitions: map[string]map[string]bool{
			"new":       {"qualified": true, "lost": true},
			"qualified": {"proposal": true, "lost": true},
			"proposal":  {"won": true, "lost": true, "qualified": true},
			"lost":      {"new": true},
		},
		RequiredFieldsOnStage: map[string][]string{
			"proposal": {"amount"},
			"won":      {"amount"},
		},
		Rules: []crm.StageRule{
			{OnEnterStage: "proposal", JobTopic: "crm.rule.proposal_followup"},
			{OnEnterStage: "won", JobTopic: "crm.rule.deal_won_notify"},
		},
	}
}

// Profile returns the WorkflowProfile wiring pkg/crm to the sales EntityModel.
func Profile() crm.WorkflowProfile {
	return crm.WorkflowProfile{
		Name: "sales",
		Intake: crm.IntakeMapping{
			SourceCollection:     CollectionIntake,
			SourceStatusField:    "status",
			PromotedStatusValue:  "promoted",
			PromotedRefField:     "promotedDealId",
			TargetCollection:     CollectionDeals,
			DedupeCollection:     CollectionContacts,
			DedupeMatchFields:    []string{"email", "phone"},
			DedupeFallbackName:   "Unknown Contact",
			TargetDedupeRefField: "contactId",
			DedupeFieldMap: map[string]string{
				"name":  "contactName",
				"email": "email",
				"phone": "phone",
			},
			FieldMap: map[string]string{
				"title":           "subject",
				"sourceDatasetId": "sourceDatasetId",
			},
		},
		Stage: crm.StageMapping{
			Collection:     CollectionDeals,
			PipelineField:  "pipeline",
			StageField:     "stage",
			StatusField:    "status",
			OpenStatus:     "open",
			ClosedStatuses: []string{"won", "lost"},
			ActivityField:  "lastActivityAt",
		},
		TimelineSources: []crm.TimelineSource{
			{Collection: CollectionActivities, Kind: "activity", RefField: "dealId", TimeField: "occurredAt", SummaryField: "body"},
			{Collection: CollectionTasks, Kind: "task", RefField: "dealId", SummaryField: "title"},
			{Collection: CollectionAuditLog, Kind: "audit", RefField: "entityId", TimeField: "recordedAt", SummaryField: "action", DetailField: "details"},
		},
		Audit: crm.AuditMapping{
			Collection:  CollectionAuditLog,
			EntityField: "entityId",
			ActionField: "action",
			ActorField:  "actor",
			DetailField: "details",
			TimeField:   "recordedAt",
		},
		Pipelines: []crm.Pipeline{DefaultPipeline()},
	}
}
