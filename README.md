# fastygo/crm

Schema-agnostic headless CRM and workflow domain module (`ports.Module`) built on top of `fastygo/server`.

## Architecture

- **`pkg/crm`**: 100% schema-agnostic workflow engine driven by `WorkflowProfile` (`intake.bind`, idempotent `intake.promote` with optional deduplication, data-driven `stage.transition` + `StageRule` jobs, `stale.scan`, and configurable multi-collection `timeline.list`).
- **`pkg/presets/sales`**: optional AmoCRM-style sales preset (`intake`, `contacts`, `deals`, `activities`, `tasks`, `audit_log`) with explicit `pii: true` markers.
- **`pkg/presets/support`**: optional support ticket desk preset (`intake`, `tickets`, `comments`, `audit_log`, no `contacts` table).
- **`pkg/presets/inbox`**: optional lightweight 2-collection webmaster inbox preset (`messages`, `requests`).
- **`pkg/adapters`**: narrow external boundary ports (`ChannelAdapter`, `DocumentRenderer`, `ExternalCrmAdapter`).

## Verification

```bash
bash scripts/push-gate.sh
```
