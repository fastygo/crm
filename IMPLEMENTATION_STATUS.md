# Implementation Status - fastygo/crm

## Implemented
- Schema-agnostic `WorkflowProfile` and `Pipeline` engine (`pkg/crm`) with optional `sales`, `support`, and `inbox` presets.
- Atomic `intake.promote` wrapped in `CoreService.WithinTx`: deduplication, target creation, source update, audit log entry, and transactional outbox job commit or roll back together (no duplicate deals on retry).
- Atomic `stage.transition` wrapped in `CoreService.WithinTx` with fail-loud audit and outbox job enqueuing.
- `stale.scan` and `timeline.list` actions and MCP tools.

## Planned / Not Yet Implemented
- Dataset-scoped profile registry to run multiple distinct CRM profiles simultaneously under one `CoreService`.
- Indexed timeline/stale queries (currently scans dataset collections).
- Background worker implementations for enqueued stage-rule jobs.
