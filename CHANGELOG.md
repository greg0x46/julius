# Changelog

Notable changes per release. A section is added by `scripts/update-changelog.sh`
only when a release is prepared, and the release job publishes that same text as
the GitHub release notes. Newest release first.

## v0.27.1 — 2027-01-01

### Fixes

- **analysis:** Give every category in the chart its own color

## v0.27.0 — 2027-01-01

### Breaking changes

- **mcp:** Approve once when connecting and apply writes directly
  BREAKING CHANGE: MCP connections authorized for writing are revoked by the

## v0.26.1 — 2027-01-01

### Fixes

- **goals:** Keep the planned contribution's explanation behind an info icon

## v0.26.0 — 2026-12-28

### Features

- **analysis:** Compare every category with the previous period

## v0.25.0 — 2026-12-28

### Features

- **goals:** Project the active goal's monthly contribution as a planned cost

### Fixes

- **investments:** Stop counting purchases the provider never sent as yield
- **goals:** Leave dividends out of the average contribution
- **goals:** Queue concurrent goal activations instead of deadlocking on Postgres

## v0.24.10 — 2026-12-28

### Fixes

- **investments:** Move the performance chart notes behind an icon

## v0.24.9 — 2026-12-28

### Fixes

- **deps:** Bump github.com/jackc/pgx/v5 from 5.13.0 to 5.14.0 in the go-minor-patch group ([#264](https://github.com/greg0x46/julius/pull/264))

## v0.24.8 — 2026-12-28

### Fixes

- **investments:** Show the performance chart when a price is missing ([#268](https://github.com/greg0x46/julius/pull/268))

## v0.24.7 — 2026-12-27

### Fixes

- **categories:** Categorize installments beside card entries without a description
- **pluggy:** Retry a response cut off midway instead of rejecting it
- **pluggy:** Read every page of an item's investments
- **pluggy:** Retry transient authentication failures
- **investments:** Keep a closed foreign position closed without a rate
- **investments:** Date a synced position on the provider's day
- **investments:** Date a reconciled provider movement on its own day
- **investments:** Count the cash of a linked manual bank account
- **investments:** Drop market prices when the quoted instrument changes
- **timeline:** Date manual cash on the local day, not the UTC day
- **timeline:** Keep unrealized past events out of the past balance
- **timeline:** Anchor windows that do not contain today
- **investments:** Stop loading the unused investment summary
- **home:** Move to the new day after the machine sleeps
- **transactions:** Resume the list when a category or inclusion write fails
- **sync:** Refresh the sync history while a run is in progress
- **reports:** Do not sign foreign-currency totals that display as zero
- **frontend:** Focus the intended field when a drawer or popover opens
- **frontend:** Read 1.500 as 1500 in manual account amounts
- **frontend:** Accept transfer amounts typed without a leading zero
- **frontend:** Name archived accounts and inactive categories in edit forms
- **frontend:** Retry only the allocation after a payable link was created
- **frontend:** Report a payment plan that failed to load
- **frontend:** Follow the interface language in chart and scenario dates
- **mcp:** Keep parallel write approval pages independent

### Performance

- **transactions:** Load the zone once and bills only for paid_at reports
- **imports:** Load a file's ignored rows once per classification
- **httpapi:** Let browsers cache the hashed frontend assets
- **imports:** Use indexes for the per-row statement lookups
- **ui:** Shrink the logo and the loading animation

## v0.24.6 — 2026-12-25

### Fixes

- **transactions:** Move card purchases to their real bill once it closes

## v0.24.5 — 2026-12-24

### Fixes

- **mcp:** Offer read and write access on the consent page ([#263](https://github.com/greg0x46/julius/pull/263))

## v0.24.4 — 2026-12-22

### Fixes

- **analysis:** Match transaction totals and separate planned amounts

## v0.24.3 — 2026-12-22

### Fixes

- **goals:** Measure pace against the average monthly contribution
- **investments:** Explain and bridge gaps in the performance chart

## v0.24.2 — 2026-12-22

### Fixes

- **ui:** Align account deletion controls and confirmation with the account summary

## v0.24.1 — 2026-12-22

### Fixes

- **ui:** Make period navigation and button states easier to see

## v0.24.0 — 2026-12-22

### Features

- Delete manual and file accounts

### Fixes

- Serialize account deletion with links and edits

## v0.23.0 — 2026-12-22

### Features

- **ui:** Redesign daily finance and investment dashboards ([#259](https://github.com/greg0x46/julius/pull/259))

## v0.22.0 — 2026-12-22

### Features

- Sync Flash benefits next to Pluggy ([#258](https://github.com/greg0x46/julius/pull/258))

## v0.21.2 — 2026-12-22

### Fixes

- **deps:** Bump modernc.org/sqlite
- **deps:** Bump react-router-dom

## v0.21.1 — 2026-12-22

### Fixes

- **deps:** Bump react-router-dom to 7.18.6 and react-query to 5.108.1
- **deps:** Bump Go dependencies

## v0.21.0 — 2026-12-22

### Features

- **investments:** Record manual movements for provider holdings ([#242](https://github.com/greg0x46/julius/pull/242))

## v0.20.4 — 2026-11-09

### Fixes

- **deps:** Bump pgx to 5.12.0 and sqlite to 1.61.1 ([#237](https://github.com/greg0x46/julius/pull/237))
- **deps:** Bump @tanstack/react-query to 5.106.1 ([#238](https://github.com/greg0x46/julius/pull/238))
- **deps:** Bump Go to 1.26.12 (standard library security fixes)
- **networth:** Assign evening movements to the right day of the wealth history

## v0.20.3 — 2026-11-07

### Fixes

- **ui:** Stop toast loop and size toasts on mobile ([#235](https://github.com/greg0x46/julius/pull/235))

## v0.20.2 — 2026-11-06

### Fixes

- **sync:** Drop pending transactions the provider withdraws ([#233](https://github.com/greg0x46/julius/pull/233))

## v0.20.1 — 2026-11-03

### Fixes

- **deps:** Bump the npm-production-minor-patch group in /frontend with 2 updates ([#230](https://github.com/greg0x46/julius/pull/230))

## v0.20.0 — 2026-11-02

### Features

- **recurrences:** Detect recurring transactions from history ([#223](https://github.com/greg0x46/julius/pull/223))
- **recurrences:** Generate and validate reconciliation rule suggestions ([#224](https://github.com/greg0x46/julius/pull/224))
- **recurrences:** Review and create suggested recurring commitments ([#225](https://github.com/greg0x46/julius/pull/225))
- **settings:** Move language selector to general settings ([#226](https://github.com/greg0x46/julius/pull/226))

### Fixes

- **ui:** Keep the password show/hide label on one line ([#227](https://github.com/greg0x46/julius/pull/227))
- **recurrences:** Make the discovery review obvious and date card recurrences on the bill ([#228](https://github.com/greg0x46/julius/pull/228))

## v0.19.0 — 2026-11-01

### Features

- **frontend:** Translate the interface to English with a language selector ([#218](https://github.com/greg0x46/julius/pull/218))

## v0.18.0 — 2026-10-31

### Features

- **settings:** Add configurable timezone and harden auth, input limits and headers ([#216](https://github.com/greg0x46/julius/pull/216))

## v0.17.3 — 2026-10-30

### Fixes

- **mcp:** Omit empty $defs from write tool input schemas ([#213](https://github.com/greg0x46/julius/pull/213))

## v0.17.2 — 2026-10-29

### Fixes

- **mcp:** Send the public origin on the OAuth consent form

## v0.17.1 — 2026-10-29

### Fixes

- **mcp:** Accept refresh_token in OAuth client registration ([#208](https://github.com/greg0x46/julius/pull/208))

## v0.17.0 — 2026-10-29

### Features

- **settings:** Manage MCP authorizations, scopes and revocation ([#178](https://github.com/greg0x46/julius/pull/178))
- **mcp:** Expose core financial read tools ([#179](https://github.com/greg0x46/julius/pull/179))
- **mcp:** Manage manual accounts, transfers and payables ([#186](https://github.com/greg0x46/julius/pull/186))
- **observability:** Add structured HTTP access logs and security events ([#200](https://github.com/greg0x46/julius/pull/200))

### Fixes

- **home:** Do not count future inflows as spendable in the daily allowance ([#189](https://github.com/greg0x46/julius/pull/189))

## v0.16.0 — 2026-10-28

### Features

- **mcp:** Manage goals, scenarios and recurring commitments ([#184](https://github.com/greg0x46/julius/pull/184))
- **mcp:** Manage investment positions and operations ([#185](https://github.com/greg0x46/julius/pull/185))
- **mcp:** Expose guarded sync and operational tools ([#187](https://github.com/greg0x46/julius/pull/187))

## v0.15.0 — 2026-10-28

### Features

- **mcp:** Add optional, provider-agnostic MCP server ([#175](https://github.com/greg0x46/julius/pull/175))
- **home:** Add an allowance hero, forecast warnings and context cards ([#176](https://github.com/greg0x46/julius/pull/176))
- **mcp:** Add standard OAuth authorization for MCP clients ([#177](https://github.com/greg0x46/julius/pull/177))
- **mcp:** Expose goals, investments, net worth and projection reads ([#180](https://github.com/greg0x46/julius/pull/180))
- **mcp:** Support safe transaction and categorization writes ([#182](https://github.com/greg0x46/julius/pull/182))

### Fixes

- **frontend:** Fix stale data, overlays, period navigator and layout issues ([#174](https://github.com/greg0x46/julius/pull/174))

## v0.14.1 — 2026-10-27

### Fixes

- **deps:** Bump decimal to 1.6.0 and sqlite to 1.61.0 ([#159](https://github.com/greg0x46/julius/pull/159))

## v0.14.0 — 2026-10-25

### Features

- **frontend:** Add generated design tokens and a semantic dark theme ([#156](https://github.com/greg0x46/julius/pull/156))

## v0.13.1 — 2026-10-24

### Performance

- **frontend:** Replace UI libraries with local components ([#153](https://github.com/greg0x46/julius/pull/153))

## v0.13.0 — 2026-10-24

### Breaking changes

- **networth:** Derive wealth as cash plus investments on every read ([#150](https://github.com/greg0x46/julius/pull/150))

### Features

- **demo:** Open public demo mode with seeded synthetic data ([#152](https://github.com/greg0x46/julius/pull/152))

### Fixes

- **deps:** Bump Go to 1.26.10 (GO-2026-6809) ([#151](https://github.com/greg0x46/julius/pull/151))
- **deps:** Bump github.com/pressly/goose/v3 ([#143](https://github.com/greg0x46/julius/pull/143))
- **deps:** Bump the npm-production-minor-patch group ([#145](https://github.com/greg0x46/julius/pull/145))
- **deps:** Bump @tanstack/react-query ([#154](https://github.com/greg0x46/julius/pull/154))

## v0.12.0 — 2026-10-19

### Features

- **goals:** Project dated goals and redesign the goals cards

### Fixes

- Correct monetary precision, projections and reconciliation
- Reject excessive installment generation before allocation
- **categories:** Keep manual sibling installments when a rule applies
- **timeline:** Keep active scenarios in a simulation
- **investments:** Drop the typed valuation when a holding is sold out
- **httpapi:** Make PUT /api/settings/pluggy idempotent and trim the Item ID
- **transactions:** Treat paid_at bill due date as a calendar day and clamp the next-month estimate
- **scenarios:** Create a plan and backfill its settlements atomically
- **sync:** Drop recurrence and investment links when a sync update makes a rule ignore a transaction
- **payables:** Drop standalone event allocations when a transaction is ignored
- **httpapi:** Cap JSON request bodies at 1 MiB
- **httpapi:** Reject huge page and page_size in transaction queries
- **investments:** Never share a catalog asset across currencies for synced quotes
- **httpapi:** Fail sync-run and investment-transaction reads on row errors
- **payables:** Map only unique violations to link conflicts and refuse soft-deleted transactions
- **frontend:** Label net worth chart days in UTC
- **httpapi:** Match the realization unique violation by constraint, not error text
- **investments:** List synced positions without writing and create assets race-safely
- **sync:** Fail unclaimed runs with worker_unavailable and log credential errors once
- **frontend:** Keep the app mounted when a background session refetch fails
- **pluggy:** Escape item, account and cursor values in request URLs
- **automation:** Validate amount and day_of_month condition values on write
- **recurrences:** Drop overrides of dates a schedule update removes
- **sync:** Tie provider waits and raw-import writes to the run context and cap response bodies
- **exchange:** Cool down a failing provider per pair, not per day and request
- **marketdata:** Truncate the response body in HTTP status errors
- **goals:** Value only investments so unrelated foreign cash cannot fail goals
- **investments:** Treat a provider investment without currency as reais in reconciliations
- **reporting:** Report an invalid currency as unsupported, not as a provider failure
- **frontend:** Use MoneyInput for manual transfer amounts
- **scenarios:** Compare installment status and deviation by magnitude
- **scenarios:** Validate transactions linked to standalone events
- **frontend:** Clamp pagination to the last page when the list is shorter
- **scenarios:** Keep the plan cadence when readjusting by term
- **frontend:** Reuse the created commitment when an automation save is retried
- **frontend:** Compute payable settled percent with exact decimals
- **frontend:** Use the loaded payable's kind on the detail page
- **frontend:** Restrict integer fields to whole numbers
- **frontend:** Invalidate commitments, reconciliation and projection views after related writes
- **frontend:** Require a non-zero expected amount in reconcile automations
- **investments:** Don't compare an empty asset id on Postgres when creating an asset

### Performance

- **networth:** Skip loading the ledger when backfill has no gap

## v0.11.0 — 2026-10-18

### Features

- **goals:** Replace investment objetivos with metric-based goals
- **investments:** Period-based portfolio view
- **investments:** Group positions by class or custody, drop manual/synced split
- **exchange:** Add Frankfurter v2 coverage and conversion diagnostics ([#128](https://github.com/greg0x46/julius/pull/128))

### Fixes

- **goals:** Roll back writes when progress cannot be computed
- **goals:** Require exact target progress before marking goals reached

## v0.10.0 — 2026-10-18

### Features

- **settings:** Make financial reference currency configurable ([#120](https://github.com/greg0x46/julius/pull/120))
- **networth:** Value multi-currency cash, debt, and investments consistently ([#81](https://github.com/greg0x46/julius/pull/81))

### Fixes

- **investments:** Use backend exact acquisition cost for yields
- **investments:** Round exact acquisition costs before displaying returns
- **api:** Align contract fixtures and yield math with exact decimals and valuation fields
- **deps:** Bump the go-minor-patch group with 3 updates ([#125](https://github.com/greg0x46/julius/pull/125))

## v0.9.0 — 2026-10-17

### Features

- **investments:** Expose gross monthly capital movements over HTTP
- **investments:** Pick or create the catalog asset inside the position form
- **investments:** Automatically seed the starter asset catalog ([#118](https://github.com/greg0x46/julius/pull/118))
- **transfers:** Link cross-currency account movements and explicit FX fees ([#119](https://github.com/greg0x46/julius/pull/119))
- **investments:** Report realized gain on sales in the monthly movements
- **investments:** Refuse manual holdings in a currency other than reais

### Fixes

- **money:** Keep cash balances separated by currency
- **money:** Restrict BRL cash walks and validate ISO 4217 codes
- **money:** Exclude foreign-currency accounts from BRL cash walks
- **investments:** Exclude reconciliation pivots from monthly flows
- **investments:** Preserve position draft across account refreshes
- **investments:** Match backend asset identity when detecting duplicates
- **money:** Preserve decimal precision at application boundaries ([#113](https://github.com/greg0x46/julius/pull/113))
- **investments:** Read monthly movements through the typed-column decoders
- **statement-imports:** Deduplicate files and show balance conflicts ([#122](https://github.com/greg0x46/julius/pull/122))

### Performance

- **frontend:** Profile and reduce expensive frontend test overhead ([#121](https://github.com/greg0x46/julius/pull/121))

## v0.8.0 — 2026-10-13

### Features

- **settings:** Manage automatic quotations from the UI ([#77](https://github.com/greg0x46/julius/pull/77))
- **reporting:** Consolidate multi-currency cash flows in reference currency ([#80](https://github.com/greg0x46/julius/pull/80))
- **ui:** Show build version in the bottom-right footer ([#117](https://github.com/greg0x46/julius/pull/117))

### Fixes

- **deps:** Bump the go-minor-patch group with 3 updates

## v0.7.0 — 2026-10-12

### Breaking changes

- **db:** Replace legacy migrations with typed baselines and a schema guard ([#106](https://github.com/greg0x46/julius/pull/106))

### Features

- **quotes:** Persist and dynamically apply refresh settings ([#58](https://github.com/greg0x46/julius/pull/58))
- **automation:** Apply a category from the same reconcile automation ([#93](https://github.com/greg0x46/julius/pull/93))
- **db:** Add one-shot legacy data migration tool ([#108](https://github.com/greg0x46/julius/pull/108))

### Fixes

- **db:** Automatically convert legacy Postgres at startup ([#112](https://github.com/greg0x46/julius/pull/112))

## v0.6.0 — 2026-10-12

### Features

- **investments:** Allow manual holdings in synchronized accounts ([#51](https://github.com/greg0x46/julius/pull/51))

## v0.5.0 — 2026-10-12

### Features

- **accounts:** Create and manage native-currency manual bank accounts ([#90](https://github.com/greg0x46/julius/pull/90))

### Fixes

- **recurrences:** Don't require the commitment's category for automatic reconciliation ([#92](https://github.com/greg0x46/julius/pull/92))

## v0.4.0 — 2026-10-12

### Features

- **exchange:** Persist and resolve current and historical FX rates ([#79](https://github.com/greg0x46/julius/pull/79))

## Earlier releases

This changelog starts after [v0.3.0](https://github.com/greg0x46/julius/releases/tag/v0.3.0).
Earlier releases are documented only in their
[GitHub release notes](https://github.com/greg0x46/julius/releases).
