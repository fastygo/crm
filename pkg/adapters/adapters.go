package adapters

import "context"

// OutboundMessage is a vendor-agnostic payload delivered via ChannelAdapter.
type OutboundMessage struct {
	Recipient string
	Subject   string
	Body      string
}

// ChannelAdapter sends outbound notifications (e.g. instant messaging, SMTP, email API) without vendor lock-in.
type ChannelAdapter interface {
	Name() string
	Send(ctx context.Context, msg OutboundMessage) error
}

// DocumentRenderer renders a deal or contact context into a binary document (e.g. DOCX, PDF).
type DocumentRenderer interface {
	Name() string
	Render(ctx context.Context, templateName string, data map[string]any) ([]byte, error)
}

// ExternalCrmAdapter optionally mirrors records to an external CRM API (e.g. a self-hosted CRM or a hosted CRM service).
type ExternalCrmAdapter interface {
	Name() string
	PushRecord(ctx context.Context, collection string, payload map[string]any) (externalID string, err error)
}
