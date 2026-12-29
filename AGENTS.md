# AGENTS.md - fastygo/crm

## Purpose
`fastygo/crm` is the schema-agnostic CRM and workflow domain pack (`ports.Module`) for `fastygo/server`. It contains zero UI and zero hardcoded domain collections; every workflow is driven by `WorkflowProfile` and optional presets (`pkg/presets/{sales,support,inbox}`).

## Repository Rules
- English-only for code, docs, tests, and commits (enforced by `scripts/push-gate.sh`).
- Push directly to `main` (no feature branches, no pull requests).
- Always run `bash scripts/push-gate.sh` before pushing.
- Never hardcode domain collections or UI concerns inside `pkg/crm`.

## Architecture
- `pkg/crm`: `Module` implementing `ports.Module`, `WorkflowProfile`, `Pipeline`, atomic `intake.promote`, atomic `stage.transition`, `stale.scan`, and `timeline.list`.
  - `module.go` wiring and timeline, `intake.go` intake binding and promotion, `transitions.go` stage transitions and stale scans.
- `pkg/presets/{sales,support,inbox}`: optional Entity v3 schemas and profiles.
- `pkg/adapters`: narrow ports for external messaging, mail, docs, and CRM integrations.
- Read `.project/ADR-*.md` and `.project/SLO.md` for full contracts.

## Shared Documentation
- [Architecture map](https://github.com/fastygo/server/blob/main/docs/architecture.md)
- [Capability matrix](https://github.com/fastygo/server/blob/main/docs/capabilities.md)
- Hosts start with `mount.MountModules`, then `mount.CheckMounts`, then `CoreService.RequireMounts`, and stop on any error. See the host startup, sync mode, migration, and storage wrapper notes in [server AGENTS.md](https://github.com/fastygo/server/blob/main/AGENTS.md).
- CI runs `scripts/push-gate.sh` and needs the `FASTYGO_CI_TOKEN` secret to fetch `fastygo/server`.
- Multi-step actions must run in `CoreService.Atomic`.
