# Implementation Status - fastygo/crm

## Implemented
- Schema-agnostic `WorkflowProfile` and `Pipeline` engine (`pkg/crm`) with optional `sales`, `support`, and `inbox` presets.
- Atomic `intake.promote` wrapped in `CoreService.Atomic`: deduplication, target creation, source update, audit log entry, and transactional outbox job commit or roll back together (no duplicate deals on retry).
- Atomic `stage.transition` wrapped in `CoreService.Atomic` with fail-loud audit and outbox job enqueuing.
- `stale.scan` and `timeline.list` actions and MCP tools.
- Schema compatibility checks, write guards for stages and audit, unique deduplication indexes, and indexed timelines when mounted with `CoreService.MountModule`.
- GitHub Actions workflow that runs the push gate on every push to `main`.
- Multi-step actions fail closed with `ErrTransactionRequired` when the store has no transaction support.

## Planned / Not Yet Implemented
- Dataset-scoped profile registry to run multiple distinct CRM profiles simultaneously under one `CoreService`.
- Background worker implementations for enqueued stage-rule jobs.
- Repository secret `FASTYGO_CI_TOKEN` so CI can fetch the private `fastygo/server` module.
