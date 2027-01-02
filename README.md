# fastygo/crm

Schema-agnostic headless CRM and workflow domain module (`ports.Module`) built on top of `fastygo/server`.

## Architecture

- **`pkg/crm`**: 100% schema-agnostic workflow engine driven by `WorkflowProfile` (`intake.bind`, idempotent `intake.promote` with optional deduplication, data-driven `stage.transition` + `StageRule` jobs, `stale.scan`, and configurable multi-collection `timeline.list`).
- **`pkg/presets/sales`**: optional sales preset for a typical sales CRM (`intake`, `contacts`, `deals`, `activities`, `tasks`, `audit_log`) with explicit `pii: true` markers.
- **`pkg/presets/support`**: optional support ticket desk preset (`intake`, `tickets`, `comments`, `audit_log`, no `contacts` table).
- **`pkg/presets/inbox`**: optional lightweight 2-collection webmaster inbox preset (`messages`, `requests`).
- **`pkg/adapters`**: narrow external boundary ports (`ChannelAdapter`, `DocumentRenderer`, `ExternalCrmAdapter`).

## Verification

```bash
bash scripts/push-gate.sh
```

## Intake privacy

After a successful intake.promote, personal data is removed from the intake record. The fields removed are the PII fields of the source, target and deduplication collections, fields mapped to them, and known contact keys. Un-promoted intake is scrubbed after 30 days by default. Configure this with IntakeMapping.Retention, Module.SetIntakeRetention or CRM_INTAKE_RETENTION (720h, 30d, or 0 to disable); the host runs ScrubExpiredIntake or the intake.scrub action periodically. Wrap the SQL store with WrapPrivacyStore and attach it with Module.AttachStore to scrub outbox and idempotency copies as well. Module.ScrubErasedContact removes an erased contact's data from related intake and its copies.

CRM_INTAKE_RETENTION is the single environment setting for intake retention. When set, it overrides programmatic retention defaults. Hosts call Module.ValidateIntakeRetention at startup to reject invalid values; Adminity passes the environment through unchanged.
