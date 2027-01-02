# ADR-0003: Schema-Agnostic WorkflowProfile and Optional Domain Presets

- Status: Accepted
- Date: 2026-12-28
- Scope: `pkg/crm`, `pkg/presets/{sales,support,inbox}`

## Context

Hardcoding sales-specific collection names (`intake`, `contacts`, `deals`, `activities`, `tasks`, `audit_log`) and field names (`dealId`, `contactId`, `promotedDealId`) inside `pkg/crm` couples the domain engine to a single sales model typical of a sales CRM and breaks ADR-0001 for support ticket desks, agency project trackers, or lightweight webmaster inboxes.

## Decision

1. **`pkg/crm` is 100% schema-agnostic.** Every collection and field reference comes from a caller-supplied `WorkflowProfile`:
   - `StageMapping` configures the workflow target collection (`deals`, `tickets`, `projects`, `requests`), stage field, status field, open/closed statuses, optional pipeline field, and activity timestamp field.
   - `IntakeMapping` configures source collection, target collection, optional `DedupeCollection` + match/field maps (omitting `DedupeCollection` cleanly skips contact/entity deduplication), and `FieldMap` for promoting source fields onto target records.
   - `TimelineSources` is an ordered list of `{Collection, Kind, RefField, TimeField, SummaryField, DetailField}` descriptors; `crm.timeline.list` aggregates strictly across the configured sources.
   - `AuditMapping` configures optional append-only audit logging; omitting `Audit.Collection` cleanly disables audit writes.
2. **Concrete business schemas live in optional preset packages** under `pkg/presets/`:
   - `pkg/presets/sales`: classic sales model (`intake`, `contacts`, `deals`, `activities`, `tasks`, `audit_log`).
   - `pkg/presets/support`: ticket desk (`intake`, `tickets`, `comments`, `audit_log`, no separate `contacts` table).
   - `pkg/presets/inbox`: lightweight webmaster inbox (`messages`, `requests`, no `contacts`, no `audit_log`).
3. **Custom `Entity v3` schemas require zero code changes in `pkg/crm`**: pass any valid `Entity v3` model to `fastygo/server` and supply the matching `WorkflowProfile`.

## Consequences

- One `pkg/crm` engine powers sales pipelines, support desks, agency projects, and webmaster inboxes without forking.
- Presets remain strictly opt-in; importing `pkg/crm` does not pull in any sales schema.
