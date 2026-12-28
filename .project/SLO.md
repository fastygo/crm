# SLO: fastygo/crm

Service Level Objectives, measurable SLIs, and verification gates for `fastygo/crm`.

## 1. Latency Objectives (In-Process / Single-Node SQLite)

| Operation | SLI | Target (p95) | Target (p99) |
| --- | --- | --- | --- |
| Public `MutationBinding` intake submission | Validation + persist time | <= 25 ms | <= 60 ms |
| Pipeline board query (<= 200 active records) | Service execution time | <= 25 ms | <= 60 ms |
| Stage transition + timeline append + rule enqueue | Synchronous commit time | <= 20 ms | <= 50 ms |
| Stale-record scan (10,000 records) | Batch query time | <= 100 ms | <= 250 ms |
| Multi-site pull sync delta (500 records) | Validate + merge commit | <= 200 ms | <= 500 ms |

## 2. Reliability, Idempotency & Sync Integrity Objectives

- **Zero Lost Intake Submissions:** 100% of schema-valid `MutationBinding` requests commit durably before returning `201`/`200`; duplicate `idempotencyKey` deliveries create 0 duplicates.
- **Zero Silent Sync Overwrites:** 100% of conflicting `version` updates during pull/push sync surface explicit conflict records rather than silently overwriting data.
- **Schema Fingerprint Guard:** 100% of sync attempts with mismatched Entity v3 `3:<sha256>` fingerprints fail closed before modifying local or remote state.
- **Non-Blocking Automations:** 0 external adapter failures (Telegram/email/webhook timeout) cause synchronous stage-transition commits to fail or roll back.
- **Timeline Completeness:** 100% of stage transitions and intake conversions atomically append an immutable timeline event in the same transaction.

## 3. Privacy & Security Objectives

- **PII Protection on MCP:** 100% of PII-marked CRM fields/collections require explicit `crm.pii.read` capability and are blocked under default agent scopes.
- **Dataset Isolation:** 0 cross-site record leaks between distinct `dataset_id` tenants.
- **Brand & Schema Agnosticism:** 0 hardcoded brand names or non-blueprint collection routes in core packages.

## 4. TDD & Push-Gate Quality Objectives

Every commit to `main` MUST pass `scripts/push-gate.sh`:
1. `go test -race ./...` — 100% green, including pipeline transitions, intake idempotency, sync conflict detection, stale scanner, and PII guard tests.
2. `go vet ./...` — 0 warnings.
3. Reference CRM Entity v3 blueprints validate cleanly against `smarty-cab/entity` v3 — 100% pass.
4. Coverage target: >= 85% line coverage on domain services, value objects, and sync engine.
5. English-only check: 0 non-English source code, comments, or docs.
