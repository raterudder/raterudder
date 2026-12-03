---
name: electric-utility-tariffs
description: >-
  Discovers, reconciles, calculates, and implements electric utility tariff
  schedules and new utility providers in pkg/utility using official provider
  sources, tariff-fetch MCP, and Playwright MCP, with persistent audit metadata
  and continuity tests. Use when adding a new electric utility or rate plan,
  auditing existing rates, or updating tariff schedules in pkg/utility.
---

# Electric Utility Tariffs: Discovery, Calculation & Reconciliation

Use this runbook whenever creating a new electric utility provider/rate plan or
auditing and updating existing tariffs in `pkg/utility/`.

---

## 1. Authoritative Official Sources & Discovery Ladder

Verify all base rates, riders, TOU windows, holiday calendars, and export
credits **exclusively against official sources** (utility tariff books, PUC/PSC
dockets, ISO/RTO feeds, official provider APIs, or government comparison portals
such as AER Energy Made Easy, Victorian Energy Compare, and PUCT Power to
Choose). Never rely on third-party tariff aggregators or blogs.

Use this escalation ladder:

1. **Recorded URLs & Existing Metadata First**:
   - When updating an existing utility, start from the URLs, docket numbers, and schedule/sheet IDs in the file's `Tariff Audit Metadata` header and `pkg/utility/TARIFF_AUDIT.md`.
2. **Official Structured APIs (Preferred when available)**:
   - **Australia (AER / VEC Consumer Data Right)**:
     - List endpoint: `https://cdr.energymadeeasy.gov.au/<retailer>/cds-au/v1/energy/plans?type=MARKET&effective=CURRENT&fuelType=ELECTRICITY&page-size=500` with header `x-v: 1`.
     - Detail endpoint: `https://cdr.energymadeeasy.gov.au/<retailer>/cds-au/v1/energy/plans/<planId>` with header `x-v: 3`.
     - **GST rule**: CDR `unitPrice` for electricity usage is **ex-GST** — multiply by `1.10` for GST-inclusive AUD `$/kWh`. Residential solar feed-in tariffs (FiTs) are GST-exempt (use as-is).
3. **`tariff-fetch` MCP (`fetch_source`)**:
   - Use for direct HTTPS tariff pages, PDFs, public SharePoint folders, CSVs, and Excel workbooks.
4. **`playwright` MCP (Fallback for WAF-blocked or restricted plans)**:
   - Use when `fetch_source` hits bot protection (`403`) or when restricted plans (e.g., EV or battery plans not published in generic CDR feeds) require address/postcode lookup on the retailer website.
   - Inspect `browser_network_requests` / `browser_network_request` for official retailer pricing BFF JSON responses, and use `browser_evaluate` to query across representative postcodes/distributors in a single pass. Close the browser (`browser_close`) when done.

---

## 2. Reconciliation & Materiality Rules

- **Materiality threshold**: Ignore individual riders, surcharges, tax adjustments, and rate discrepancies that are **< 1%** of the applicable rate or **significantly less than $0.01/kWh** (e.g., `< $0.0025/kWh`), unless multiple unmodeled riders combine to a material discrepancy (`>= 1%` or `>= $0.01/kWh`). Do not split effective-date windows or churn tests over immaterial deltas.
- **Skip near-identical variants**: Do not add separate CCA or sub-variants whose volumetric rates track an already-supported bundled utility within ~1% with identical TOU windows.
- **Skip long-closed legacy plans**: Ignore rate plans closed to new applicants for more than 10 years; note the omission in `Modeling Notes`.
- **Preserve historical determinism**: Never overwrite past effective periods needed by `GetConfirmedPrices`, `TestPlanHistory`, or `TestControllerHistory`. End-date superseded periods at their transition timestamp and append new periods starting on the official effective date.

---

## 3. Rate Calculation & Modeling (`pkg/utility`)

Keep all tariff logic within `pkg/utility/` (and `pkg/utility/*_test.go`) using
existing `pkg/types` schemas (`UtilityProviderInfo`, `UtilityRateInfo`,
`UtilityFeesPeriod`, `touSimplifiedPeriod`). Do not modify `pkg/controller`.

- **Forward year horizon**: Include at least the current year and full next calendar year (`[]int{2026, 2027}`, adding `2028` once within 6 months of year-end) so 90-day forward tariff continuity stays at `100%`. Check `holidays.go` bounds (`goodFriday` covers `2025..2035`) and pass both `year` and `year+1` to New Year's Day weekend-shift helpers.
- **Explicit units**: Always include explicit units in variable, constant, and field names (`DollarsPerKWH`, never bare `Rate` or `Price`).
- **Volumetric-only modeling**:
  - Exclude fixed daily/monthly customer or supply charges (`$/day`, `$/month`).
  - When a tariff tiers volumetric charges by cumulative monthly/daily kWh and no `rateClass` option is modeled, apply the Tier 1 rate and document it in `Modeling Notes`.
  - When a solar FiT has a stepped daily-volume upper tier (e.g., first 8 kWh/day) and daily export volume is not tracked, model the uncapped lower-tier export credit and document it in `Modeling Notes`.
- **Net metering & export flags**:
  - Distinguish 1:1 net metering (`GridAdditional: false` vs. `true` non-creditable delivery/NBC charges), separate export credits (`SeparateGenerationCredit: true`), battery-specific exports (`SeparateBatteryGenerationCredit: true`), and dual-metered `BuyAllSellAll: true`.
  - **Constructing `SeparateGenerationCredit: true` periods**: Build `types.UtilityFeesPeriod` structs directly (with `Start`, `End`, `LocationPtr`, `Hours`, `SeparateGenerationCredit: true`) instead of passing `SeparateGenerationCredit: true` into `touSimplifiedPeriod` with `Other*` fields, which emits base periods that overlap import periods and fail `TestRatesCoverAllTime`.
  - **Weekday/weekend filters**: Use `DaysOfTheWeek` (or `Weekday: true` / `Weekend: true`) on `touSimplifiedHoursAndDays`.

---

## 4. Registration, Audit Metadata & Verification

1. **Per-file `Tariff Audit Metadata` comment header** at the top of `pkg/utility/<utility>.go` (or above each inline provider block in `pkg/utility/tou.go`):
   ```go
   // Tariff Audit Metadata
   // - Provider(s): <provider_id> (<Utility Display Name>)
   // - Official Sources:
   //   - <Direct URL to official rate schedule / tariff book / PUC docket / CDR API>
   //   - <Exact Schedule / Sheet / Rider / Docket / Plan IDs>
   // - Effective Window: <YYYY-MM-DD> through <YYYY-MM-DD or "until superseded">
   // - Revision Cadence: <Monthly | Quarterly | Semi-Annual | Annual (...)>
   // - Next Audit Due: <YYYY-MM-DD> (<specific upcoming filing/rider to check next>)
   // - Last Verified: <YYYY-MM-DD>
   // - Modeling Notes: <Tier 1 volumetric assumption, GST/tax treatment, excluded fixed fees, omitted <1% riders, net-metering/export rules>
   ```
2. **Register & index**:
   - Register new TOU providers in `pkg/utility/tou.go` (`touUtilityInfo()`).
   - Add or update the provider row in `pkg/utility/TARIFF_AUDIT.md` (enforced by `TestListUtilities/TariffAuditRegistryCoversAllUtilities`).
   - For new providers, add a summary blurb in `web/src/pages/SupportedUtilitiesPage.tsx`.
3. **Unit tests (`pkg/utility/<utility>_test.go`)**:
   - Add explicit `t.Run` subtests inside `Test<FunctionName>` using `u.priceForTime(ts)` on `*genericTOU` to verify exact `DollarsPerKWH` and `GenerationCreditDollarsPerKWH` across seasons, peak/off-peak/free windows, weekday/weekend/holiday rules, and effective-date transitions.
4. **Verification commands**:
   - `go fmt ./pkg/utility/...`
   - `GOMAXPROCS=1 go test ./pkg/utility -run "^(TestListUtilities|TestRatesCoverAllTime|Test<Utility>.*)$"`
   - If `web/src/pages/SupportedUtilitiesPage.tsx` changed: `cd web && npx vitest run src/pages/SupportedUtilitiesPage.test.tsx`
