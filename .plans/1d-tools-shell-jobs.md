# Batch 1D Plan: Built-in tools, persistent bash, supervised jobs

## Shared package contracts (fixed files owned by main agent)
- `sdk/session`: `JobOutput`, `JobControl`, `Session.Jobs()`, `HistoryItem.Source/ModelVisible`; `Runtime.ResolveUnknown`.
- `internal/history/jobtypes.go`: `ProcessInfo`, `JobRecord`, `EvidenceRecord`, `WriteIntentRecord`.
- `internal/shell/types.go`: interfaces `PersistentShell`, `ForegroundRun`, `OneShot`, options & result structs.
- `internal/jobs/types.go`: `State`, `Summary`, `Output`, `Record`, `Hooks`, `Config`, `StartSpec`, `AdoptSpec`, `Service`, sentinels.

## Parallel implementation slices (disjoint ownership)
1. FileTools: new `builtin_*.go` files only in `internal/tools` implementing `tools.BuiltinRegistrations(BuiltinConfig) []tool.Registration` for `read`, `write`, `edit`, `glob`, `grep`.
2. ShellJobs: `internal/shell/**` and `internal/jobs/**` excluding fixed `types.go`; helper-supervised processes with closed startup gate, clean env, FIFO per-command pipes, fd3 END frames, 25ms window, timeout handoff, terminal Sync hooks, output cursors & dedup.
3. HistoryCore2: `internal/history/**` excluding fixed `jobtypes.go`; codec roundtrip for `kind=job` and extended `note` fields, advancing `job_result` model projection as user text, cut/path rules.

## Main integration
- `internal/gate`: Runtime-shared context-cancellable atomic reservation gate (3x3 unknown/known read/write/exec + canonical path R/W locks + FIFO fairness).
- `internal/coding`: concurrent tool slot execution after Sync'd assistant declaration; approval -> resource gate -> concurrency slots; per-tool limit; single immutable toolResult + late_evidence notes; write_intent evidence; bash registration & K51 per-command starting/running/terminal records with Manifest ProcessClaims; reopen JobUnknown scan; Jobs() JobControl; Runtime.ResolveUnknown; Run waiting state & job_result note delivery + PendingJobs consumption; image AttachmentReader scoping; Options.Providers borrowed bindings.
- Update sdk assembly (built-in tools in non-OfflineDemo, AllowedTools, custom Tools conflict Source errors) and docs/README with verified evidence.
