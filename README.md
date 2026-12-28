# fastygo/crm

Headless, UI-agnostic CRM domain pack (`ports.Module`) built on [`fastygo/server`](https://github.com/fastygo/server) and Entity v3 (`urn:smarty-cab:entity:3`).

Zero UI. Provides canonical CRM collections (`intake`, `contacts`, `deals`, `activities`, `tasks`, `audit_log`) with explicit PII field markers, cross-dataset `IntakeEnvelope` promotion, configurable pipeline stage transitions and stage rules, stale deal detection, unified deal timeline, narrow external adapter ports, and PII-safe MCP tools.

## Architecture & SLOs

See [`.project/README.md`](./.project/README.md).

## Verification

```bash
bash scripts/push-gate.sh
```
