# ADR-0002: Pipelines, Intake, Multi-Site Sync & Adapter Ports

- **Status:** Accepted
- **Date:** 2026-12-28
- **Repository:** `fastygo/crm`

## Context

Real-world CRM workflows (distilled from operational references such as multi-site lead collection, sales-pipeline automation, and local-first snapshots) require reliable intake, configurable stage progression, activity history, and optional external integrations without bloating the core.

## Decision

### 1. Unassigned Intake ("Inbox") & Declarative `MutationBinding`

- Incoming leads, tickets, or inquiries from websites and cabinets arrive via `fastygo/server`'s `MutationBinding` endpoint into an unassigned `intake` state, carrying `sourceDatasetId`, `idempotencyKey`, and validated Entity v3 payload.
- Intake records can be converted (promoted) atomically into any target pipeline/collection record without losing source provenance.

### 2. Configurable Pipeline, Stage Rules & Stale Detection

- Pipelines and stages are data-driven definitions (ordered stages, terminal win/loss states, allowed transitions).
- **Stage Rules:** declarative hooks evaluated on stage entry (e.g. create follow-up task, emit notification event, enqueue outbound message) executed via an explicit background worker port (`JobQueue` / `Worker`), never blocking synchronous HTTP mutations.
- **Stale Record Detector:** deterministic query service flagging open records exceeding configurable inactivity/value thresholds.
- **Activity Timeline:** append-only event stream per record (creation, field edits, stage changes, notes, external messages) for full auditability.

### 3. Multi-Site Pull/Push Sync (`Dataset` + `Snapshot`)

- Offline desktop clients synchronize with one or more remote site servers or a central CRM hub via versioned `Snapshot` envelopes and monotonic sync cursors.
- Schema compatibility is enforced fail-closed using Entity v3 `FingerprintV3` (`3:<sha256>`).
- Conflict handling uses explicit optimistic `version` checks with deterministic conflict reporting (never silent data loss).

### 4. External Adapter Ports (Open/Closed)

- Core CRM defines narrow adapter interfaces without bundling vendor SDKs:
  - `ChannelAdapter` (e.g. Telegram bot, email/SMTP/Resend)
  - `DocumentRenderer` (e.g. template-based contract/invoice export)
  - `ExternalCrmAdapter` (e.g. optional EspoCRM or external API bridge)

### 5. PII & Capability Governance

- Explicit CRM capabilities: `crm.intake.write`, `crm.records.read`, `crm.records.write`, `crm.pipelines.manage`, `crm.pii.read`, `crm.sync.execute`.
- `OfflinePrincipal` enables zero-login local usage; online and `/mcp` modes enforce least-privilege scopes with `crm.pii.read` strictly opt-in.

## Consequences

- The same CRM core serves a solo offline webmaster, an agency managing six websites, or a multi-user sales team simply by composing blueprints, capabilities, and adapters.
