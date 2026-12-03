---
name: debug-site
description: >-
  Runbook and procedures for debugging user-reported site issues, checking Cloud Logging
  (project raterudder), inspecting Firestore settings, and analyzing Decide/Plan battery actions.
---

# Site Debugging Runbook

Use this runbook when the user asks to investigate a specific site issue (e.g., "battery didn't charge overnight", "why did battery export", "check site <siteID>").

## Running the CLI Tools
Always invoke `go run ./cmd/inspectsite ...` and `go run ./cmd/replayplan ...` directly — do **not** compile them with `go build` to a temporary binary and execute that binary. Both `go run ./cmd/inspectsite` and `go run ./cmd/replayplan` are auto-approved to run unsandboxed (with network access to Firestore and utility APIs) without prompting for permission, provided they are invoked directly with that exact command prefix (no leading environment variables, shell wrappers, or chained commands).

## Quick Diagnostic Tool
Run the inspection tool to dump current settings (migrated in-memory to the latest schema), evaluated feature flags, latest learned `SimulationParams`, and recent action history in the site's local timezone:
```bash
go run ./cmd/inspectsite --site=<siteID> --days=3
```
You can also specify explicit date bounds or inspect the latest stored plan:
```bash
go run ./cmd/inspectsite --site=<siteID> --start=2026-10-04 --end=2026-10-07 --show-plan
```

## Replaying & Simulating `controller.Plan`
Use `cmd/replayplan` to inspect the full 24-hour `Plan` horizon recorded at a specific poll, verify how code changes in `pkg/controller/plan.go` affect historical decisions, or test "what-if" setting/feature-flag overrides:

```bash
# Replay all polls on a specific local date and print full horizon schedules at selected times
go run ./cmd/replayplan --site=<siteID> --date=2026-10-19 --detail-at=12:01,13:23

# Compare the recorded Firestore plan schedule vs. the replayed plan schedule
go run ./cmd/replayplan --site=<siteID> --date=2026-10-19 --detail-at=13:22 --show-recorded-plan

# Replay with in-memory setting overrides (e.g., if the user changed settings after an incident)
go run ./cmd/replayplan --site=<siteID> --date=2026-10-19 \
  --min-soc=20 \
  --period-min-soc="On-Peak=20,Off-Peak=50" \
  --export-margin=0 \
  --detail-at=12:01
```

Useful flags:
* `--detail-at=HH:MM,HH:MM` (or `all`): Dump `SimulationParams` and the step-by-step `plan.Periods` table for matching local poll times.
* `--show-recorded-plan`: Print the `action.Plan` stored in Firestore alongside the newly simulated plan.
* `--chain-actions=false`: Feed the historically recorded previous action as `lastAction` instead of chaining the simulated action across polls.
* `--features-env=<env>` / `--feat="flagA=true,flagB=false"`: Load feature flags from a specific `features/{env}` doc or override individual flags in memory.
* Setting override flags: `--min-soc`, `--period-min-soc`, `--export-margin`, `--arbitrage-diff`, `--grid-charge`, `--grid-export-batteries`, `--grid-export-solar`, `--optimization-profile`, `--ev-standby`, `--manage-tou`, `--home-load-strategy`.

## Key Investigation Steps

### 1. Identify Environment & Timezone
* **Timezone**: Look up `SystemStatus.TimeLocation` (e.g., `America/Los_Angeles`, `America/Chicago`). "Overnight" must be evaluated relative to the site's local timezone, not UTC.

### 2. Check Automation Status
* Check if `settings.Pause` is `true`. When paused, the battery remains in self-consumption (`BatteryModeLoad`) and no automated grid charging/export occurs.

### 3. Google Cloud Logging Queries
* **GCP Project**: `raterudder` (Resource container: `projects/raterudder`).
* **Tool**: Use MCP `google-cloud-logging` `list_log_entries`.
* **Helpful Filters**:
  * All logs for site: `"<siteID>" timestamp >= "YYYY-MM-DDTHH:MM:SSZ"`
  * Check for ESS/API errors: `"<siteID>" ("502 Bad Gateway" OR "site update failed" OR "ESS rate limited" OR "login failed")`
  * Check for settings changes: `"<siteID>" "settings updated"`
  * Check for pause events: `"<siteID>" "update: paused"`

### 4. Privacy Guardrail
* Never commit site IDs, customer names, or user emails to git repository files, test fixtures, or commit messages.
