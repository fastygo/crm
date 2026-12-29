# .project — fastygo/crm

Architecture Decision Records (ADRs) and Service Level Objectives (SLOs) for `fastygo/crm`: the headless, UI-agnostic, brand-agnostic CRM domain pack built on `fastygo/server` and Entity v3 (`smarty-cab/entity`).

## Index

- [ADR-0001: Agnostic CRM Domain Core & Multi-Topology Support](./ADR-0001-agnostic-crm-domain-core.md)
- [ADR-0002: Pipelines, Intake, Multi-Site Sync & Adapter Ports](./ADR-0002-pipelines-intake-sync-and-adapters.md)
- [ADR-0003: Schema-Agnostic WorkflowProfile and Optional Domain Presets](./ADR-0003-workflow-profile-and-presets.md)
- [ADR-0004: Mounted Profiles, Guards, and Deduplication](./ADR-0004-mount-guards-and-deduplication.md)
- [ADR-0005: Required Transactions](./ADR-0005-required-transactions.md)
- [SLO: Service Level Objectives & Verification Gates](./SLO.md)

## Non-Goals

- No UI, desktop rendering, web templates, CSS, or frontend JavaScript.
- No brand coupling or hardcoded single-workflow assumptions (not locked to one sales methodology or one entity schema).
