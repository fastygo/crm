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

### 3. Two Sync Modes: Same-Dataset Mirror vs Cross-Dataset Site Intake

- **Same-Dataset Mirror Sync (`Dataset` + `Snapshot` + `tombstones`):** offline desktop clients replicate a CRM dataset 1:1 with a central CRM hub using strict Entity v3 `FingerprintV3` (`3:<sha256>`) equality, monotonic `revision` cursors, `tombstones` for deletions, and optimistic `version` conflict reporting (never silent overwrites).
- **Cross-Dataset Site Intake (`IntakeEnvelope` / `MutationBinding`):** heterogeneous websites with distinct Entity v3 schemas (`posts`, `orders`, `tickets`) feed into CRM either as isolated per-site datasets or by projecting incoming records into a unified CRM `intake` collection via `IntakeEnvelope` (`sourceDatasetId`, `idempotencyKey`, mapped payload).

### 4. External Adapter Ports (Open/Closed)

- Core CRM defines narrow adapter interfaces without bundling vendor SDKs:
  - `ChannelAdapter` (e.g. messaging bot, email via SMTP or an email API)
  - `DocumentRenderer` (e.g. template-based contract/invoice export)
  - `ExternalCrmAdapter` (e.g. optional external CRM or external API bridge)

### 5. PII & Capability Governance

- Explicit CRM capabilities: `crm.intake.write`, `crm.records.read`, `crm.records.write`, `crm.pipelines.manage`, `crm.pii.read`, `crm.sync.execute`.
- `OfflinePrincipal` enables zero-login local usage; online and `/mcp` modes enforce least-privilege scopes with `crm.pii.read` strictly opt-in.

## Consequences

- The same CRM core serves a solo offline webmaster, an agency managing six websites, or a multi-user sales team simply by composing blueprints, capabilities, and adapters.
