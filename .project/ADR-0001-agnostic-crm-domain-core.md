# ADR-0001: Agnostic CRM Domain Core & Multi-Topology Support

- **Status:** Accepted
- **Date:** 2026-12-28
- **Repository:** `fastygo/crm`

## Context

CRM deployments vary widely: a solo site owner pulling leads from multiple websites into an offline SQLite database, a sales team running multi-stage pipelines typical of a sales CRM on a shared PostgreSQL server, or a webmaster managing contacts, projects, invoices, and support tickets across several cabinets. Hardcoding a single `Lead` struct or `/api/v1/leads` route breaks this flexibility.

## Decision

`fastygo/crm` is a **pure Go, UI-agnostic, schema-driven CRM domain module** built on top of `fastygo/server` and `fastygo/entity` (Entity v3).

### 1. Supported CRM Topologies (Zero Core Forking)

- **Solo Offline-First:** embedded with `fastygo/server` on local SQLite (`OfflinePrincipal`, zero login), pulling new records from remote site datasets via `Snapshot` sync.
- **Single-Site Embedded CRM:** mounted directly inside a site's starter binary to handle forms, orders, and customer records locally.
- **Central Multi-Site CRM Hub:** one online `fastygo/server` + `fastygo/crm` instance ingesting inquiries from multiple sites/cabinets (isolated by `Dataset`) and serving thin desktop/web/mobile clients.
- **Sales-Team Pipeline Mode:** shared PostgreSQL database with role-based `Capability` scopes, pipelines, stage rules, and activity timelines.

### 2. Zero Hardcoded Domain Collections

- CRM entities (intake/inbox items, contacts, organizations, deals, projects, tasks, notes, payments, or custom entities) are declared as composable **Entity v3** blueprint packs, never hardcoded as fixed SQL tables or dedicated HTTP routes.
- Reference blueprints (e.g. `minimal-inbox`, `sales-pipeline`, `agency-projects`) are shipped as optional declarative data packs that users or agents can compose or extend.

### 3. Engineering Principles (DRY, KISS, SOLID, TDD, OOP)

- **DRY:** Storage, schema gating, REST, `/mcp`, auth, `JobQueue`, and snapshot mechanics live exclusively in `fastygo/server`. `fastygo/crm` registers onto `fastygo/server` via `ports.Module` (exposing non-CRUD actions `crm.intake.promote`, `crm.stage.transition`, `crm.stale.scan` and corresponding MCP tools).
- **KISS:** Small orthogonal domain engines (Intake, Pipeline, Timeline, Rules, Sync) instead of a monolithic CRM god-package.
- **SOLID:** Outbound integrations (messaging, email, document generation, external CRM sync) sit behind narrow `ports` interfaces (Open/Closed, Dependency Inversion).
- **OOP in Go:** Validated domain value objects (`PipelineID`, `StageKey`, `TransitionRule`, `IntakePayload`, `SyncCursor`) with explicit invariants.
- **TDD:** Every stage transition, rule trigger, intake deduplication, PII capability guard, and sync merge case is specified via automated tests first.

### 4. Language & Repository Hygiene

- English-only codebase, comments, commits, and docs. Direct commits to `main` (no branches, no PRs).

## Consequences

- Future thin clients (such as a refactored `fastyrusty/crm` desktop client or a Svelte web UI) connect to one uniform API/MCP contract regardless of whether the CRM runs offline or online.
