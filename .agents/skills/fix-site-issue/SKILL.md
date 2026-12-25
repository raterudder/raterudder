---
name: fix-site-issue
description: >-
  End-to-end workflow for investigating, planning, implementing, adversarially reviewing,
  and verifying fixes for site issues surfaced by the Daily RateRudder Site Audit. Use when
  the user asks to investigate and fix a site issue from the daily audit, or wants the full
  plan -> review -> approve -> implement -> adversarial-review -> baseline-update -> replay loop.
---

# Daily Site-Issue Fix Workflow

Follow this end-to-end workflow whenever fixing a real-world site issue (such as one surfaced by the Daily RateRudder Site Audit). Use `update_steps` to track progress through these phases.

## 1. Investigate & Diagnose
1. Read and follow the `debug-site` skill (`.agents/skills/debug-site/SKILL.md`) to inspect the site's settings, action history, Cloud Logging entries, and historical `Plan` schedules (`go run ./cmd/inspectsite` and `go run ./cmd/replayplan`).
2. Identify **all interlocking root causes** across the stack (e.g., `pkg/server` sync/enrichment, `pkg/controller` thermal/physics/block planning, `pkg/ess` mode mapping), not just the surface symptom.
3. Summarize the timeline and root causes concisely for the user.

## 2. Draft a Regression-Free Plan & Run Plan Reviewer Subagent
1. Thoroughly inspect the affected source files and tests before proposing changes. Check `AGENTS.md` design principles (reuse existing types, avoid redundant DB round-trips/reads, early exits).
2. Draft a concrete, minimal fix plan covering each root cause and the unit tests to add.
   - **Feature flag assessment**: Consider whether the change should be gated behind a `pkg/feats` flag (`feats.Bool`). Only recommend a feature flag when the change is genuinely risky or has meaningful regression potential (avoid flagging small, localized, or low-risk fixes since flags add rollout overhead). Explicitly state in the plan why a feature flag was or was not chosen.
3. Invoke a `research` subagent (`Role: "Plan Reviewer"`) to critically review the plan for regressions, missed edge cases, and unnecessary complexity.
4. Incorporate valid reviewer feedback into the plan.

## 3. User Approval Gate (Mandatory)
- Present the reviewed plan and any design trade-offs or open questions to the user.
- **Stop and wait for explicit user approval** before editing any code files.

## 4. Implement & Verify Locally
1. Implement the approved changes cleanly across the affected packages.
2. Add targeted `t.Run` subtests inside the existing top-level `Test<FunctionName>` functions in the matching `*_test.go` files (never create separate top-level test functions for feature variants).
3. Run formatting, tests, and build (always with `GOMAXPROCS=1`, never `-v`, never redirecting output to files):
   - `go fmt ./pkg/...`
   - Focused `-race` tests on the touched functions first.
   - Offline `-race -short` tests on touched packages:
     `GOMAXPROCS=1 go test -race -short -timeout=5m -skip '^Test(Plan|Energy)History$' ./pkg/...` (scoped to affected packages)
   - Historical replays when `pkg/controller` is touched:
     `GOMAXPROCS=1 go test -timeout=8m ./pkg/controller -run '^Test(Plan|Energy)History$'`
   - Binary build check:
     `GOMAXPROCS=1 go build -tags timetzdata ./cmd/...`

## 5. Adversarial Code Review (`Gemini Neon (High)`)
1. Invoke a `research` subagent with:
   - `Model: "Gemini Neon (High)"`
   - `Role: "Senior Software Engineer"`
   - Prompt instructing it to run `git diff HEAD` and perform a deep adversarial code review across all changed code (update/sync, planner, pending vs. ongoing state transitions, edge cases, concurrency/aliasing, and regressions), prioritizing findings as Critical / High / Medium / Low.
2. Present the prioritized findings to the user and recommend which ones to fix (at minimum all Critical, High, and substantive Medium findings).

## 6. Fix Findings & Second-Pass Subagent Verification
1. Implement fixes for the agreed findings along with regression unit tests for each.
2. Re-run `go fmt ./pkg/...`, affected `-race` unit tests, `TestPlanHistory`/`TestEnergyHistory`, and `go build -tags timetzdata ./cmd/...`.
3. Message the **same** `Senior Software Engineer` subagent via `send_message` with a summary of each fix and ask it to re-inspect the full `git diff HEAD` to confirm every prior finding is resolved and no new bugs or edge cases were introduced.
4. Repeat until the subagent reports no Critical, High, or Medium blockers remain.

## 7. Update History Baselines to Exact Matches
Whenever `pkg/controller` changes shift any `TestPlanHistory` (or `TestEnergyHistory`) results:
1. Temporarily switch the per-site assertion in `pkg/controller/plan_history_test.go` (`TestPlanHistory`) to an exact `assert.Equal(t, baseNetCost, simAdjustedNetCostRounded, ...)` check (without passing `-v`) and run `GOMAXPROCS=1 go test -timeout=8m ./pkg/controller -run '^TestPlanHistory$'` to list every site whose rounded 3-decimal cost changed.
2. Update `planBaselines` in `pkg/controller/plan_history_test.go` to the exact rounded values (and `energyHistoryBaselines` in `pkg/controller/energy_history_test.go` if energy model code changed).
3. Restore the normal `allowedBuffer := 0.10` / `assert.LessOrEqual` assertion.
4. Re-run `GOMAXPROCS=1 go test -timeout=8m ./pkg/controller -run '^TestPlanHistory$'` and `GOMAXPROCS=1 go test ./pkg/controller -run '^TestFixturePrivacy$'` to confirm everything passes.

## 8. Replay Original Site Incident & Final Report
1. Re-run `go run ./cmd/replayplan --site=<siteID> --date=<YYYY-MM-DD> --detail-at=<HH:MM,...> --chain-actions=false` (invoked directly unsandboxed per `debug-site`) on the original site and date.
2. Verify that the problematic polls now produce the expected behavior and report a concise before/after table to the user.
3. **Privacy guardrail**: Double-check that no site IDs, customer names, or user emails appear in any modified code, test files, or fixtures.
