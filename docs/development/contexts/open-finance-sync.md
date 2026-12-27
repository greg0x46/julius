# Open Banking sync

> Living reference — what exists and works today. Keep it updated when the
> feature changes. No dedicated feature spec (the Pluggy integration is the
> project's historical base). This context is not a domain engine — it is an
> ingestion provider for the Ledger engine; see "Not engines" in
> `docs/development/architecture.md`.

## What it is

A background worker polls Pluggy periodically for new transactions and account
data, recording each execution as an auditable "sync run" (history, metrics,
failures) — not a black-box import.

Several connections may exist (one `data_sources` row per Pluggy item, i.e. one
per bank). All use the same client ID/secret — they are items of the same Pluggy
application — and each sync run belongs to exactly one connection.

The browser language selector translates some sync history and status labels;
coverage remains incomplete. See the [frontend reference](../frontend.md).

## Backend

- `internal/datasources` — connection registry: list/create/rename and
  activate/deactivate `data_sources`. There is no deletion: deactivating
  preserves accounts, transactions and history and only removes the connection
  from future syncs.
- `internal/pluggy` — Pluggy API adapter (`Adapter`, `Config`, auth/retry), maps
  raw payloads to `SourceSnapshot`/accounts/investments/bills. No routes of its
  own. Ids and cursors are
  escaped in request URLs; every wait (retry, rate limit) and raw-import write
  is tied to the run's context, so cancelling the run stops it promptly; response
  bodies are capped at 32 MiB. Network errors (including a body cut off
  midway), 429 and 5xx are retried up to three attempts, on `/auth` too.
- `internal/flash` — Flash (benefits card) driver, next to Pluggy. It implements
  the same `syncsvc.Provider` over the private API of Flash's web app, which has
  no public documentation and may change without notice.
  - Session: the owner signs in on Flash's site and pastes the session; Julius
    never sees the password and never handles the login captcha. The refresh
    token is stored encrypted (`flash.session`), exchanged for short-lived tokens
    on each run, and replaced when Flash rotates it. A refused session fails the
    run with `item_invalid_credentials`. Token responses are never written to
    `raw_imports`.
  - Accounts: one BRL checking account per benefit (`benefitIds`) of each
    visible employment. Flash gives no benefit name, so they start as
    "Benefício N" and the owner renames them in the connection's sheet. The
    benefits found are kept encrypted in `flash.accounts`. By default those
    with money left, or moved within 60 days of the newest movement, are
    imported; the owner can select others.
    An imported account cannot be deselected.
  - Balances: the API has none for benefits, so they are computed from the whole
    statement (before the start date too): credits minus settled and held
    payments. A payment that used several benefits becomes one movement in each,
    assuming that Flash drains them in the listed order. This rule was inferred,
    not documented. Every external id is `<id>:<benefit>`. A balance is unknown
    (null) when any movement of the employment was rejected, a division is
    unsure, or it was ever negative, which means that history is missing.
  - Divisions: made once, when a payment is first seen, and kept in the
    `flash.divisions` setting. Recomputing them would rewrite settled movements
    after a later cancellation. A division is unsure when it does not fit the
    rule, a hold cancelled or reverted within the 30 days before it could have
    changed it (unless an earlier sync already saw that hold cancelled), or the amount changed before settling. Declined payments never
    matter. An unknown balance also makes unknown those of the benefits it
    shared a payment with. While an item cannot be read, new payments with
    several benefits wait for a later sync and are listed as failures
    (`payment_not_divided`). A settled payment that changes benefit or, if
    divided, amount is rejected.
  - Limits of the divisions, which go undetected: a cancellation after more than
    30 days; and, between two syncs, a payment with several benefits together
    with a deposit that was still pending, a hold that vanished or a hold that
    settled for less.
  - Resyncs: an item that could not be read marks every benefit of the
    employment as `Partial`, so nothing missing is taken as gone. A deposit is
    imported once settled. The statement is read again (up to three times) when
    its pages do not add up to one unchanged statement.
  - Movements: every page of `person.getStatement`. Amounts are cents without a
    sign, so the direction comes from the type. An unknown type or status is
    rejected and shown as a failure. Cancelled movements are kept out of totals
    by their status. Movements before the optional
    start date are skipped, except those already imported, which keep getting
    updates.
  - Not reconciled with accounts imported from Flash CSV files: the start date
    avoids repeated movements, but both balances count.
- `internal/syncsvc` — `Service.Execute` orchestrates a sync run against a
  `Provider` (the Pluggy or Flash adapter): processes accounts, investments, bills,
  records raw imports and failures/rejections. Each entry uses a database
  transaction covering the upsert, hash, categories, automation hook, audit
  events and counters. If any step fails, the whole record is rolled back and
  the rejection is recorded separately; the other records on the page continue.
  A new sync with the same payload retries the insert/update, since the failure
  did not commit the new hash. Completed records with an equal hash stay
  `unchanged`, without re-applying categories or automation.
- `internal/worker` — claims only runs of providers whose credentials are
  configured, and builds the driver from the connection's provider. Background polling loop (`ClaimNextRun`, `ProcessClaim`,
  `Run`). The item queried comes from the run's `source_id`, not from global
  configuration. Runs one run at a time per instance, so N connections sync
  serially.
  - Atomic claim: a single `UPDATE ... WHERE worker_id IS NULL ... RETURNING`
    sets `worker_id`/`heartbeat_at`; with several instances on the same
    Postgres, exactly one wins each run.
  - Lease: the owner updates `heartbeat_at` every 15 s; if the heartbeat no
    longer finds the run as its own, execution is cancelled
    (`sync_run_claim_lost`).
  - Owner-only writes: raw imports and each persistence transaction verify run
    ownership in the same transaction that writes the data. `finalize`,
    `failGeneral` and `FailRun` also require the owner; otherwise they return
    `syncsvc.ErrClaimLost`. A run already terminal is a no-op (no double
    completion).
  - Recovery: at start and every ~45 s, independently of another sync's
    execution, claimed runs with no heartbeat for 90 s become `failed` with
    `general_error_code = 'interrupted'`, via compare-and-set (a single failure
    recorded even with concurrent recoveries). There is no automatic retry; the
    daily schedule or "Sincronizar agora" creates a new run. Unclaimed runs
    survive a restart and run later, but one unclaimed for 15 min (e.g. no
    Pluggy credentials configured) becomes `failed` with
    `general_error_code = 'worker_unavailable'` (`syncsvc.FailUnclaimedRuns`,
    same compare-and-set), so it no longer blocks the connection's next sync.
    Missing credentials are logged once per distinct reason, not every poll. With one instance, a run interrupted by a
    crash is only recovered when the lease expires (up to ~90 s after restart),
    and until then the connection shows as syncing.
  - Limits: SQLite serves a single process (one connection; sharing the file
    across processes is unsupported). Multiple instances require Postgres.

## Identity and preservation of user decisions

- A synced entry's identity is `(source_id, external_id)` (unique in SQLite and
  Postgres). The same external account/transaction in two connections yields two
  independent rows.
- A new sync of the same record compares `normalized_hash`: equal is `unchanged`
  (nothing is written besides the normalization event); different is `updated`
  and rewrites only the provider's fields. PENDING → POSTED and provider
  corrections keep the same `id`, as long as the provider reports the same
  `external_id` (see "Pending transactions the provider withdraws").
- Provider fields (overwritten on update): description, amounts, status,
  `occurred_at`, merchant, source category, provider ids and dates,
  `current_raw_import_id` and `normalized_hash`.
- User data (never written by a provider update): manual category and its
  events, manual inclusion decision, `payable_transaction_links`,
  `scenario_realizations` (settlement, allocation and reconciliation) and
  `financial_accounts.manual_closing_day`. Entries have no user note field, so
  there is no note to preserve.
- Derived decisions (automatic, learned, card-payment) are written only on
  insert; a correction does not recompute them. Automation runs again on
  `updated`, so a rule may start to apply, but it never overrides a manual
  decision.
- If the same connection returns an `external_id` already stored under another
  account, the record is rejected (`unsafe_account_association`) and the
  existing row, its hash and the user's decisions stay intact; the other records
  on the page continue.
- Investment movements get the same protection: an `external_id` already stored
  under another investment is rejected (`unsafe_investment_association`),
  without changing the existing movement; the other movements continue.
- Matches between Pluggy, manual entry and file are never merged.
- Coverage: `internal/syncsvc/ingestion_test.go`, `transaction_retry_test.go`
  and `vanished_test.go` run on SQLite and, with `JULIUS_TEST_POSTGRES_DSN`, on Postgres
  (`internal/db/dbtest`).

## Pending transactions the provider withdraws

A pending entry that settles usually keeps its `external_id`. When the provider
cannot tell the posted movement is the same one (its date, description or
amount changed) it withdraws the pending entry and reports a posted one under a
new id, with nothing linking them. Without a reconciliation both rows would
count, and what the user attached (manual category, reconciliation, payable
link) would stay on a row that no longer exists.

After an account's transactions are read to the last page with no rejected
record, `Service.reconcileVanishedPending` (`internal/syncsvc/vanished.go`)
compares the ids the provider reported with the stored synced rows of that
account and connection:

- Only `PENDING` rows dated inside the window the provider answered for (from the
  day of its oldest reported entry) and absent from the listing are dropped. A
  `POSTED` row that is missing is kept and only logged: it may come back, and
  balances and history lean on it.
- A dropped row gets `deleted_at` (the same soft-delete as a manual entry, so
  every read already ignores it). Its `external_id` stays reserved: if the
  provider reports it again, the next sync clears `deleted_at` and records an
  `updated` outcome.
- Successor: when exactly one `POSTED` row first seen later has the same
  direction, currency and amount and a day within three days, and no other
  dropped row could claim it, it replaces the dropped one. An ambiguous or
  missing match means no successor.
- `TransactionRemovedHook` (`ledger.OnSyncedRemoved`) runs in the same database
  transaction as the soft-delete. With a successor it moves the manual
  category and manual inclusion (unless the successor has its own manual one)
  and repoints the transfer pairing, payable link, `scenario_realizations`
  (reconciliation, settlement, allocation) and investment reconciliation. An
  ignored successor receives no links. Existing successor links win, and transfer
  participants remain mutually exclusive with investment reconciliations. What
  is left, which is everything without a successor, is detached like for an
  ignored entry (`ledger.OnIgnored`, `UnlinkTransferForTransaction`).
- Guards: nothing runs without the hook, on an empty listing, when any record of
  the listing was rejected by the provider adapter or local ingestion (including
  a failed automation hook), or when more than 50 rows of one account would go
  in one sync.
- Not covered: no `sync_runs` counter or audit event for removals (the log
  line `transactions_removed` is the only trace); a pair whose amount changed
  has no successor, so its user decisions stay on the deleted row; and a row the
  provider reports again is restored without the links that were moved or
  detached when it was dropped. A category deactivated since the decision leaves
  that decision on the deleted row too.

## Closed bills

After an account's bills are stored, and only if its transactions and bills were
all read and stored and the withdrawn pending ones removed,
`Service.checkLatestBill` (`internal/syncsvc/billcheck.go`) compares the newest
bill's total with the synced purchases assigned to it, linked or estimated. A
difference is recorded as a `bills` failure with code `bill_total_mismatch`; a
purchase with no amount in the account currency makes the check impossible and
is recorded as `bill_total_unverifiable`. Either is recorded again only after
the bill or one of its purchases changes or is removed. The check moves nothing:
the bill of each purchase is derived on read (see "Bill of a card purchase" in
[Transactions](transactions.md)), so repeating a sync cannot move or duplicate
anything. A bill with no linked purchase yet is not reported, and neither are
older bills, whose purchases may predate the history the provider gives.

## HTTP routes

`GET/POST /api/data-sources`, `GET/PATCH /api/data-sources/{id}`.

`POST/GET /api/sync-runs`, `GET /api/sync-runs/{id}`. POST accepts an optional
`source_id`: without it, it queues one run per active connection (skipping those
already syncing) and responds 202 with the list of what started; it responds 409
only when nothing could start.

## Frontend

- `/configuracoes/conexoes` — connections of every provider (add, edit,
  activate/deactivate, sync a single one) and the run list/history, with a
  sync-all action; the list polls while a run is in progress. Provider credentials are part of the connection's sheet:
  the Pluggy ones, shared by all its connections, are asked for when none are
  saved. `#flash`, where the Flash bookmark lands, opens the Flash connection.
- `/configuracoes/conexoes/sync-runs/:id` — run detail, polling while it is in progress.

## Notes

- The item is created in the Pluggy dashboard and pasted here — the adapter has
  no support for the Pluggy Connect connect token / widget.
- The account balance reported by Pluggy is the reference for cash on hand, but
  not for income/expense totals or card debt — it ignores transaction
  inclusion/exclusion rules. See Transactions and "Ledger, reporting and cash" in
  `docs/development/architecture.md`.


## MCP operations

`list_sync_runs` and `get_sync_run` expose bounded sync history, counters and
canonical safe failure messages with `mcp:access`; file imports stay excluded.
`request_sync` requires `mcp:access mcp:write mcp:operations`, validates the optional
connection UUID and checks worker credential readiness before calling the same
HTTP enqueue operation. It returns a receipt with 202 and durable queued run IDs,
never synchronous completion. Active-connection filtering, per-source database
uniqueness, partial enqueue outcomes, worker claims/leases and scheduling stay
unchanged. Repeated keys return the original receipt within the process/token
retention period; a new intentional request needs a new key. MCP exposes neither
provider item IDs nor credentials. Setup, retry limits and validation:
[MCP operational tools](../mcp-tools.md#operational-tools).
