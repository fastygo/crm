# ADR-0004: Mounted Profiles, Guards, and Deduplication

- **Status:** Accepted
- **Date:** 2026-12-29
- **Repository:** `fastygo/crm`

## Context

Deduplication scanned collections, and generic CRUD could change stages or rewrite the audit log.

## Decision

- Promoted records get an ID derived from their source, so one source can produce only one target.
- `Module.Bind` validates the `WorkflowProfile` against the dataset schema.
- Once mounted with `CoreService.MountModule`, each deduplication match field has a unique normalized index, and timeline sources are indexed by their reference field.
- Stage, status, pipeline, the promotion reference, and the audit log change only through CRM actions.
- Outbox events carry an idempotency key derived from topic, record, and version.
- `DedupeFallbackField` replaces the fixed `name` field.

## Consequences

- Hosts must mount the module on each CRM dataset to get guards and unique indexes.
- Existing duplicate contacts must be merged before mounting.
