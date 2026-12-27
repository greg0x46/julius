# Transactions

> Living reference — what exists and works today. Keep it updated when the
> feature changes. Engine behind it: the Ledger engine ("Ledger, reporting and cash" in
> `docs/development/architecture.md`).

## What it is

A searchable/filterable list of real transactions, with manual inclusion/exclusion
(e.g. ignoring a chargeback or duplicate) and categorization. It also exposes
accounts, cards and investments — adjacent data served by the same presentation
handlers.

Besides Pluggy-synced transactions, an entry can be created by hand
(`origin='manual'`) in an account that already exists — same entity, same
categorization/inclusion/automation rules, just another way in. Editing applies
only to manual entries. Deleting applies to manual and file-imported ones
(`transactions.Deletable`); an entry from an automatic connection never changes
here, because its next sync would bring it back.
Synced account balances still come only from the provider. Manual bank accounts derive their native balance from opening balance, posted movements
and explicit adjustments (see Notes).

Categorizing as a transfer between own accounts (`kind='transfer'`) also takes
the entry out of totals, with its own reason (`transfer_category`) and without
marking it ignored — see the note on reporting exclusions in
`docs/development/architecture.md` (Ledger, reporting and cash).

The browser language selector supports Portuguese and English for some of this
area. Translation coverage remains incomplete; see the [frontend reference](../frontend.md).

## Backend

- `internal/transactions` — `QueryRequest`/`Filters`/`Item`/`Page`/`Group`,
  inclusion/category mutation, and `manual.go`
  (`CreateManual`/`UpdateManual`/`DeleteManual`) for the manual entry path.
- `internal/money` — the rules that decide what counts toward totals:
  `Classify`, `SelectEffectiveMoney`, `Considered`/`Ignored`, and the `transfer`
  `CategoryKind`. Origin-agnostic — Pluggy and manual entries populate the same
  table, and the engine does not presume which. `Eligibility` takes the kind of
  the assigned category; callers computing *balance* instead of flow pass `""`
  so the transfer rule does not leak (`networth/series.go`,
  `transactions/cardtotal.go`).
- `financial_transactions.origin` (`synced`/`manual`) distinguishes the two
  paths; sync-specific columns (`source_id`, `external_id`,
  `current_raw_import_id`, `normalized_hash`) are `NULL` on a manual row — there
  is no fake `data_sources`/`raw_import` behind it. `deleted_at` is the
  soft-delete of a manual or file entry: `transaction_category_events`/
  `transaction_inclusion_events` are append-only with `ON DELETE RESTRICT` to
  `financial_transactions`, so an already categorized or ignored row
  cannot be truly deleted — `DeleteManual` sets `deleted_at` instead (sync does
  the same to a pending synced row the provider withdrew, see the Open Finance
  sync reference), and
  `viewSelect` (the base of every SELECT in this package, including `GetItem`)
  filters on `deleted_at IS NULL`. Manual entries on synced accounts never
  enter the wealth series' balance reconstruction; posted movements on manual accounts do — see Notes.
- Credit card (`cardflow.go`/`cardtotal.go`, moved from `internal/payables`):
  `CardDueDates.EntryDate` (the date a card purchase becomes a cash outflow —
  the bill's due date, not `occurred_at`; see "Bill of a card purchase"),
  `ProjectedEntryDate` (the estimate behind it), `CreditAccountIDs`,
  `CardTransactionSignals` and `CreditCardTransactionTotal(At)` (how much is
  owed in the open cycle, computed from eligible entries, never from
  `financial_accounts.balance`).
- `balance.go` — `CashOnHandByCurrency`: money in non-credit accounts
  (provider-reported synced balances plus derived manual balances), one total
  per currency in `money.Balances`; `CashOnHandIn` returns a single currency's
  total and is what wealth reads (`CashOnHandValued`, in BRL). A cash account with a balance and a
  missing or non-ISO-4217 `currency_code` is an explicit error naming the
  account (`money.ErrMissingCurrency`/`ErrInvalidCurrency`), never BRL.
  Timeline uses the same native `AccountBalance` ownership before applying
  reporting conversion. See the balance note in
  `docs/development/architecture.md` (Ledger, reporting and cash) for
  why an ignored transaction stays inside the balance.

Database reads (including accounts, cards and investment presentation) use
`internal/db/types` scan adapters for dates, timestamps, IDs, booleans and
decimals. The shared boundary is documented in [architecture](../architecture.md#persistence-and-delivery-boundaries);
ledger rules and persisted formats are unchanged. Account cycle and bill dates use
calendar-date adapters, including SQLite date-only text and legacy timestamps.

## Reporting conversion

Monthly period boundaries use `dates.DaysInMonth`, the same calendar rule as
recurring schedules and card-cycle clamping. `money.PeriodFor` still chooses
the reporting calendar date in the request's timezone.

`internal/reporting` consolidates eligible effective account-currency money to
BRL using `internal/exchange` historical rates for the reporting calendar date.
Queries, groups and category reports return conversion coverage and native
per-currency totals alongside consolidated totals. Missing rates expose
incomplete/unavailable states with no deceptively complete subtotal. Transfers
and existing inclusion/status rules retain their precedence; original and
effective transaction money remain available.

Transaction summaries and Home period/category cards show BRL reporting values,
with expandable native currency totals for mixed periods. BRL-only periods retain
the existing controls. Shared `Money` and decimal-string formatting accept an
explicit ISO currency code. Transaction rows/details use effective currency
with the same flow sign/tone across BRL/USD/EUR.

### FX provider and cache

The default adapter uses [Frankfurter v2](https://frankfurter.dev/),
`/v2/rate/{base}/{quote}?date=YYYY-MM-DD`, with the default blended feed
from official sources, not an ECB-only feed. The numeric JSON `rate` is parsed
as exact decimal text; `date` is the blend observation day and is retained as
`EffectiveOn`. Constituent observations can have different dates. Weekends and
holidays may return an earlier date or the requested date when a contributing
source publishes then; Julius does not impose an ECB/business-day calendar.
Future observations, invalid dates and nonpositive rates are rejected. Direct
multiplication stays exact and inverse conversion retains the existing
12-place division policy. Requested days use `dates.Day`; freshness uses UTC.

Currency coverage comes from `/v2/currencies?scope=all`, including historical
currencies. Observation bounds are informative; they do not guarantee any
particular BRL pair or date. Known currencies before their observation start,
and pair lookups returning 404, are historical-unavailable. Absence from a
fresh coverage list is unsupported. Failed/invalid provider responses are
provider failures; absent currencies in stale/unavailable lists remain
unverified rather than being declared unsupported.

Coverage is cached in memory on the shared default provider for 24 hours,
with a one-minute failure cooldown and stale-list fallback. A restart clears
only this list cache; if coverage cannot be loaded, BRL remains available and
other currencies have unverified support. The form also reuses coverage for
24 hours and offers retry. Its searchable selector lists provider currencies
accepted by the account API's ISO validation (excluding non-ISO provider codes
such as CMD), without filtering the provider's raw conversion coverage,
and preserves an existing account's selection. “Usar outra moeda” explicitly
allows an ISO currency outside coverage, with a warning before saving; native
balances and transactions remain usable. Known unsupported currencies explain
that synchronization cannot add provider coverage. Historical range text warns
that dates/pairs may be unavailable even inside the bounds.

The persisted `exchange_rates` cache is unchanged. Fresh v1 `frankfurter` rows
continue to work, including inverse conversion, with their original attribution;
new or refreshed rows use `frankfurter-v2-blended`. Reports can therefore mix v1
ECB and v2 blended observations. No cache reset, account migration or native
amount rewrite occurs. Existing one-hour TTL, one-minute rate cooldown (a
provider failure cools down the whole pair, shared by every request; a missing
history cools down only its day), historical final-row reuse and seven-day maximum lag remain. Failed lookups
may reuse stored observations effective on/before the requested day, disclosed
as stale; unsupported currencies without a stored rate are never converted.

Reporting summaries add deduplicated `issues` identifying currency, date and
account where available, with reasons `unsupported`, `historical_unavailable`
and `provider_failure`. Missing conversions still suppress consolidated totals;
native totals remain available. Shared feedback and Timeline Problem details
distinguish those reasons. Stale totals keep their existing disclosure.

Implementation validation checked the public v2 ARS/BRL pair for 2024-05-18,
which returned that observation date, and an unavailable 1950-01-01 date (404).
The expanded response showed contributing observations on different days.
A provider-filtered USD/BRL holiday lookup (BCB, 2024-12-25) returned 2024-12-24;
BCB-only coverage is too narrow for this feature, so the adapter uses the blend.
Automated tests use synthetic fixtures, not live requests or owner data.

## Status, periods and settlement

`money.Eligibility` accepts `PENDING` and `POSTED` identically. Valid Pluggy/
Nubank purchases in an open card bill can be pending and already count as
expenses. Missing/other statuses are excluded; so are ignored, unclassified,
missing-money and zero entries. A transfer category excludes income/expense
only after those checks. Status alone never implies inclusion or settlement.

| Consumer | Current treatment |
| --- | --- |
| `transactions.Query`, `SpendingByCategory`, `CategoryBreakdown` | Eligible pending and posted purchases contribute once per stored row; category spending is BRL-only. Explicit status filters can narrow the report. |
| Report period (`effectiveDate`) | Default `occurred_at`: each installment uses its own provider date. `paid_at`: cards use `EntryDate` (next row), so a purchase counts in the same month here and in the Timeline. A card with no known bill uses `occurred_at + 1 month` clamped to the month end (Jan 31 gives Feb 28). Due dates are calendar days anchored in the request timezone. Bank entries keep their transaction date. Grouping and ordering still use `occurred_at`. |
| `CardDueDates.EntryDate` (Timeline, `paid_at` reports) | Card cash is dated on the due date of the purchase's bill; see "Bill of a card purchase". Payment legs use the bill they settle. Planned card occurrences use only its estimate (`ProjectedEntryDate`). |
| `CreditCardTransactionTotal(At)` | Pending/posted entries count only in the current open cycle; ignored entries do not. Category transfer exclusion is bypassed so a payment assigned to that cycle still reduces debt. A purchase dated inside the cycle counts whatever its forecast month. One dated before the closing counts too if the closed bill did not take it, or if the provider already forecasts it on the open bill. An installment follows the one before it whatever its own date: it counts only while its bill is the open one. |
| `CashOnHandByCurrency` / wealth history | Synced bank cash uses provider balances; card balances are not cash. The series uses eligible synced non-credit entries, including pending, with inclusion/category exclusions bypassed. Manual bank balance/history uses posted movements only. |

Installments are existing provider rows, not copies generated by the money
engine. Tests use three synthetic pending installments with distinct provider
dates, known bill associations and one future forecast bill. They verify each
period's transaction and category totals and the projected due dates
(`TestPendingCardInstallmentsCountOnceInTheirPeriods`). If the provider dates
do not distinguish installments and no bill is known, report filtering retains
the fallback above; it does not infer report months from installment numbers.

### Bill of a card purchase

Near the closing, nobody can tell which bill a purchase will land on. The
assignment is therefore an estimate until the bill arrives, and is derived on
every read; nothing about it is stored (`cardflow.go`, `cardreconcile.go`).

- Estimate: the provider's `billForecastDate` month, projected on the card's
  cadence when that bill does not exist yet; without one, the cycle open on the
  purchase day. A month whose bill is missing from the history is projected.
- Evidence: Pluggy sets `billId` on every entry of a closed bill. Entries outside
  it have none and stay `PENDING`. Status alone is not used.
- A bill is reconciled when the purchases linked to it, net of refunds, add up to
  `total_amount` within 0.01. Payments made before the closing are taken into
  account; ignored purchases count, since inclusion does not change the bill.
- A purchase with a `billId` is on that bill, even if it was expected on another.
  A synced purchase without one, made up to 10 days before the closing or after
  it, missed a reconciled bill: it goes to the next one, a single step. An older
  purchase stays where it was estimated, and the difference shows as a mismatch.
- An installment is one bill after the previous installment of the same purchase,
  so moving one moves the ones after it. Plans in the same shop are told apart by
  amount and purchase date; an installment that fits two of them equally well
  uses the estimate. Some issuers move the purchase date a month in each
  installment and others repeat it; the account's other installments tell which
  when a purchase was repeated a month later.
- An installment the provider forecasts before its turn was paid ahead of time
  and follows the forecast; the others keep their month. The forecast is outdated,
  and ignored, if that bill closed without the installment, whether or not it adds
  up, or if a closed bill moved the one before it. A forecast on a known bill older
  than the one the previous installment is linked to is ignored too. Between linked
  installments, one was paid ahead if its bill comes before its turn; an estimate
  before it proves nothing.
- A purchase older than the known bills is shown on the oldest one. It is left out
  of the check, like one linked to a bill that is not known, and later installments
  are not counted from it.
- A bill that does not add up, or with nothing linked yet, moves nothing. The
  sync records the mismatch (see the Open Finance sync reference).
- Manual and file entries never have a `billId`, so they keep the estimate and
  are not part of the check.

Paying a bill is separate from recognizing its purchases. The bank debit and
card credit, categorized as `Pagamento de Fatura de Cartão` (transfer), add no
income/expense; the bank balance changes when the provider reports it, and an
early payment associated with the open bill reduces its calculated debt
(`TestPendingCardPurchaseAndBillSettlementHaveSeparateEffects`).
`TotalsEligibility.MovesCash` is a cash-flow selection signal, not proof of
settlement or an instruction to subtract every card purchase from today's
bank balance.

A resync from `PENDING` to `POSTED` retains the row's identity and user-owned
decisions/links. The same amount still contributes once; a correction replaces
the previous amount, and replay adds no expense
(`TestSyncPendingToPostedKeepsIdentityAndUserDecisions`). If the provider
instead withdraws the pending entry and reports a posted one under a new
`external_id`, sync drops the pending row and moves what the user attached onto
the posted one, so the movement still counts once
(`TestVanishedPendingHandsItsDecisionsToThePostedSuccessor`).

## HTTP routes

- `POST /api/transactions/query`, `GET /api/transactions/spending-by-category`,
  `GET /api/transactions/category-breakdown`,
  `PUT /api/transactions/{id}/inclusion`, `PUT /api/transactions/{id}/category`.
- Spending by category accepts an explicit `scenario_id` and reads its monthly
  events through `projections.List`. Only unrealized outflows contribute, as
  positive expense magnitudes in separate `source=projetado` rows. Debt plans,
  signed standalone entries and recurring schedules follow the same direction
  and realization rules as Timeline; incoming events never increase spending
  (`TestSpendingProjectionUsesCanonicalDirectionAndRealization`).
- In `POST /api/transactions/query`, `filters.classification` accepts `inflow`
  (positive amount), `outflow` (negative amount) and `unclassified`; the UI
  offers only inflows and outflows. Any other value is 400
  (`invalid-classification`). `filters.origin` accepts `manual`, `synced`.
- Manual entry: `POST /api/transactions` (create), `PUT /api/transactions/{id}`
  (edit), `DELETE /api/transactions/{id}` (delete). Editing accepts only
  `origin='manual'` and deleting also accepts file-imported rows (409
  otherwise). The flow lives in
  `ledger.Service` (`internal/ledger`); handlers only parse the request and map
  domain errors to Problem. Creation applies the learned category and runs
  automation (`automation.ApplyToNewTransactionWithQuerier`) as a sync would,
  then applies an explicit `category_id` on top if present — the user's choice
  always beats what automation decided. All in the same database transaction.
  `ledger.ApplyNewTransactionDecisions` is the same sequence, reused by
  statement-import confirmation.
- Clients that need to retry `POST /api/transactions` safely send an
  `Idempotency-Key` header (8 to 128 ASCII characters, no spaces). The same key
  and the same entry return the original ID; the same key with different data
  returns 409. The key is reserved together with the entry in the database
  transaction and belongs to the installation's owner. Without the header the
  legacy behavior remains: each POST creates a new entry.
- Input limits on user-authored money and dates (`internal/httpapi/limits.go`),
  shared by the REST handlers and the MCP write previews: a calendar day is
  between 1900-01-01 and 2100-12-31, and an amount is below 10^13 in absolute
  value with at most 4 decimal places. They cover manual transactions and
  transfers, manual-account opening balances and adjustments, payables,
  recurring commitments, planned transactions and installment generation, and
  goals. Anything outside is a 422 from that endpoint's usual problem type.
  Investment quantities and unit prices and provider-synced rows are not
  limited.
- Accounts/cards: `GET /api/accounts[/{id}][/cards|/bills]`,
  `PUT /api/accounts/{id}/closing-day`.
- Manual bank accounts: `POST /api/accounts`, `PUT /api/accounts/{id}`.
  Body: `name`, `currency_code` (default BRL), `opening_balance` (decimal
  string, default zero), `archived` (default false). PUT replaces these fields
  and only accepts manual accounts (409 for synced). GET list/detail includes
  `origin`, nullable `external_id`, `opening_balance`, `archived_at`, and
  `has_movements`. `GET /api/accounts/currencies` returns provider-derived
  `currencies` (`code`, optional `start_date`/`end_date`), coverage `status`
  (`complete`, `stale`, `unavailable`) and `source`. BRL is always available.
  Account writes retain ISO validation and allow native-only currencies.
- `POST /api/accounts/{id}/adjustments`: signed decimal-string `amount` plus
  `description`. Only active manual accounts accept adjustments; they are
  balance deltas, separate from income/expense transactions. The adjustment
  and account timestamp are written atomically. Its response is the account.
  Currency and opening balance are locked once transactions (even deleted)
  or adjustments exist (409); account writes and transaction creation share
  a row lock to serialize this check. Opening balances compare as exact decimals,
  so equivalent representations such as `100.00` and `100` still allow name
  edits and archive/reactivate via PUT `archived`
  (`TestManualAccountOpeningBalanceUsesDecimalEquality`).
  Archived accounts retain balances/history and reject creation/update of
  transactions targeting them (409), and new adjustments (409).
- Account deletion: `DELETE /api/accounts/{id}` (204) for manual and file
  accounts (`deletable` in the account DTO); 409 `account-not-deletable` for an
  automatic connection. `GET /api/accounts/{id}/deletion` returns what would go:
  counts of transactions, adjustments and undone links, plus `blockers`.
  - `transactions.DeleteAccount` stamps the account and its live transactions
    with the same `deleted_at`, in one database transaction. Rows, imports and
    decision events stay in the database, but every reader filters them out, so
    past days of wealth change too. There is no restore.
  - Links follow the single-entry deletion rules: transfers are undone (the other
    leg stays and follows its own category again), payable links and occurrence
    decisions are removed.
  - Investment reconciliations, an investment account using this balance and
    recurring commitments on the account block the deletion: 409
    `account-deletion-blocked`, whose detail names them. Undo or move them first.
  - Deletion locks the account, then its transactions. Whatever writes a link to
    either takes the same lock first (`transactions.LockTransaction` for a
    transaction) inside its own database transaction, and in that order when it
    needs both. Pinned by `internal/httpapi/account_deletion_race_test.go`.
  - Categories taught on the account keep teaching; see
    [Categories](categories.md).
  - A new reader of `financial_accounts` must filter `deleted_at IS NULL`.
- Investments: `GET /api/investments[/{id}][/transactions]`.

## Frontend

- Statement import opens from `/contas-e-cartoes`. The summary on `/transacoes`
  shows the complete filtered result, inflow and outflow. Pagination retains
  the row count. Search, direction shortcuts, filters and grouping share
  the desktop toolbar. On phones the shortcuts use a separate row.
- Main ledger: filters, grouping, totals, category/inclusion
  edit drawer, "Novo lançamento manual" button and — for a manual entry — a
  "Manual" tag in the list and drawer, with Editar/Excluir actions. A
  file-imported entry has only Excluir.
  `ManualTransactionForm` serves create and edit. Debounced description edits,
  including clearing the search, survive unrelated filter shortcuts; removing
  the description chip discards its pending edit.
- `/contas-e-cartoes` + `/contas-e-cartoes/:id` — native balance rows,
  "Nova conta" drawer (name, currency, opening balance), and manual-only edit,
  signed balance-adjustment, archive/reactivate actions on detail. Manual and
  file accounts show "Excluir conta" (`DeleteAccountAction`) in the balance card.
  The confirmation lists the affected records and names the account. Blocked
  deletions show links to each dependency in the card instead. The detail
  displays opening balance and locks its currency/initial fields after activity.
  Drawers fill compact screens. Manual transaction amount labels follow the
  selected account currency; archived accounts leave the account selector,
  except the one a record being edited already uses.
  Optional converted equivalents are omitted because there is no rate source.
  BRL summaries explicitly exclude foreign accounts.
- `/investimentos` + `/investimentos/:id`.

## Notes

Reconciled investments add `investment_transfer_amount` and `reportable_amount`
to the entry. The contribution/withdrawal portion does not count in
income/expense totals, but the full amount remains a cash movement. The reason
for full exclusion is `investment_transfer`. See
[investments reference](investments.md).

Ingestion: Pluggy, manual entry and statement import are the entry paths today,
all data providers, not part of this engine — see Open Banking sync and
`docs/development/architecture.md` (Ledger, reporting and cash). Standalone manual bank accounts use the same `financial_accounts` table,
with `origin=manual` and NULL source/external/raw/hash identity. Synced and
file-imported accounts keep `origin=synced` and their existing identity
constraints. Manual investment custody accounts remain a separate model.

User decisions live in their own tables, which ingestion never rewrites: manual
category and inclusion (`transaction_category_*`, `transaction_inclusion_*`),
`payable_transaction_links` and `scenario_realizations`. A provider update
(PENDING → POSTED, corrections) keeps the entry's `id`; a pending entry the
provider withdraws is dropped and its user data moves to its successor. Full
policy in
[Open Finance sync reference](open-finance-sync.md).

For a manual bank account, native balance is **opening balance + sum of
signed account-currency amounts of POSTED, undeleted transactions + sum of
explicit adjustment deltas**. Inclusion/category changes do not change this
balance; editing, moving or soft-deleting a transaction recomputes it on read.
There is no persisted second balance (`balance` must be NULL on manual
accounts). Adjustments do not enter income/expense totals. Archived accounts
keep their money in the balance. Creating USD 10 on a USD account stores USD
10 in both transaction amount fields; no FX conversion occurs.

For synced accounts, manual entries still never change provider balances or
historical reconstruction. Credit-card totals remain the deliberate exception:
they sum eligible entries, so manual entries count toward the open bill.
Wealth values the same native balances in BRL (`CashOnHandValued`) at the valuation
day's rate, as Timeline does for its reference-date anchor. Its history reverses posted manual-account movements and
adjustment deltas, using opening balance as its historical baseline; it is derived on every read.

## Database representation

Money uses exact Postgres `NUMERIC` or SQLite decimal text; transaction times
remain instants. Account cycle dates and bill due/closing dates are UTC calendar
days, stored as Postgres `DATE` or SQLite date text. UUID identities use native
Postgres UUIDs. Both dialects start at the same `0001_initial.sql` baseline;
legacy databases are rejected before migrations and require a separate converter.

Transaction queries scan nullable money and instants directly into decimal and
time values through `internal/db/types`, preserving SQL NULL without intermediate
text conversions. Shared test fixtures bind binary payloads and use portable
boolean literals so query coverage runs against both typed baselines.
`TestQueryTypedValuesBothDialects` pins exact large amounts, UTC instants,
decision timestamps and absent values on SQLite and Postgres.

## API contract verification

Wire semantics and calculation ownership are inventoried in
[`api-contracts.md`](../api-contracts.md). Shared synthetic responses are
checked against Go DTOs and the production TypeScript parsers by the existing
backend/frontend CI tests.

## Monetary precision

HTTP amounts retain fractional minor units and large values as decimal strings.
Manual edits preserve their precision; display rounding follows the shared
[monetary policy](../monetary-precision.md).

## Transfers between owner accounts

`transactions/transfers.go` owns lightweight annotations in `transfer_links`
and `transfer_transaction_links` (native migration `0002` in both dialects).
Each relationship contains one source and one destination, plus an optional
separate fee movement. A transaction belongs to at most one relationship in
any role. All financial accounts belong to the installation's single owner;
there is no external-account or multi-owner pairing path.

`ledger.Service.LinkTransfer` pairs existing synced or manual movements without
changing provider rows or category/inclusion decisions. `CreateManualTransfer`
creates both movements, optionally a fee, applies normal learned categories and
automation, and links everything in one database transaction. Any validation or
write failure rolls back all new rows. New pairs require active manual accounts;
existing pairs may use synced accounts. Credit-card accounts are rejected.

Both legs require a known native account-currency amount, a known account
currency, opposite signed DEBIT/CREDIT directions, distinct accounts, considered
inclusion and POSTED/PENDING status. Same-currency principal must have equal
absolute amounts. Unknown/deleted movements, duplicate links, and existing
investment reconciliations are rejected. The reverse order is rejected too:
investment reconciliation cannot reuse any transfer participant, including its
fee. Pairing locks participant bank rows in identifier order before validation
to serialize concurrent investment reconciliation and participant edits,
deletions or inclusion changes. A fee must be a separate included outflow on either participating account; it cannot be an ignored or
transfer-categorized movement. Pairing never infers a fee from market rates.

Source/destination amounts stay in `financial_transactions`, in their account
currencies. Detail reads these current amounts and computes **absolute source
amount / absolute destination amount**, rounded to 16 decimal places: BRL 540
sent and USD 100 received display `1 USD = 5.4 BRL`. This execution rate is not
a market quote and is not stored as a derived value. Provider corrections are
reflected on read; an unavailable principal amount or zero destination amount
makes the rate unavailable. Missing native amounts are returned as JSON null
and displayed as **Valor indisponível**, retaining detail and unlink access.
The annotation remains until explicitly unlinked or removed by ignoring/deleting
a participating movement.

Linked principal receives `linked_transfer` after ordinary eligibility checks,
leaves income/expense/category totals and still satisfies `MovesCash()`.
Native account balance and cash reconstruction retain the original movements.
Fee reporting uses its ordinary transaction exactly once; later user decisions
continue to govern that fee. No second cost entry or inferred spread exists.

Manual edits of a participating movement return 409 until unlinking. Soft
deletion or ignoring any participant removes the whole relationship in the
same transaction; other movements survive and resume their current category
and inclusion decisions. Explicit unlink does the same without deleting any
movement or changing a decision. An existing transfer category therefore
continues to exclude that movement after unlinking. Relinking requires an
explicit new pairing and the same validation.

### HTTP and UI

- `POST /api/transfers`: existing `source_transaction_id`,
  `destination_transaction_id`, optional `fee_transaction_id`; or `source`,
  `destination`, optional `fee` manual-entry bodies (signed decimal-string
  amounts and calendar dates; categories omitted/null). Do not combine modes.
  Returns the transfer detail with 201. Writes use ordinary auth/CSRF protection.
- `GET /api/transactions/{id}/transfer`: detail for any participant, or JSON
  null when it has no relationship. Source/destination include transaction ID,
  account ID/name, nullable signed native amount and currency; `effective_rate`
  includes the source units per destination unit; `fee` is nullable.
- `DELETE /api/transfers/{id}`: unlink, 204; missing link 404. Duplicate or
  investment-linked participants are 409; invalid pairing is 422; database
  failures are 503 without internals.
- `/transacoes`: **Nova transferência** opens a manual-account form with native
  amount inputs, exact decimal-string arithmetic, execution-rate preview and
  optional separate fee in the source currency. The existing transaction panel
  adds **Transferência entre contas** for pairing, reading both native amounts,
  rate and fee, and confirming unlink. Existing relationships remain accessible
  even when a provider correction leaves a movement unclassified. Counterpart
  and fee pickers support search/pagination and native currency labels. Principal inclusion is disabled
  while linked, with an explanation; errors retain selections and offer retries.
  Inclusion changes and retroactive automation refresh transfer details for all
  participants, so ignoring a fee also clears the counterpart relationship in
  open panels. Inactive detail queries become stale for the next visit.

Tests: `TestLinkedTransfersPreserveNativeCashAndReporting`,
`TestSyncedTransferLinkingAndUnlinkDecisions`,
`TestTransferProviderCorrectionsKeepDetailAndUnlinkAvailable`,
`TestTransferValidationAndAtomicManualPairs`,
`TestTransferRejectsInvalidFeesAndKeepsPreviousTransferCategory`,
`TestTransferHTTPCreateReadUnlinkAndValidation`,
`TestTransferMigrationPreservesExistingMovements`; frontend
`TransactionTransferScreen.test.tsx`, `ManualTransferForm.test.tsx`,
`transferRate.test.ts` and `transfers.test.ts`.

## Consolidated report valuation

Transaction-query `reporting.totals` (overall and per group), spending-by-category
and category-breakdown responses convert their existing
BRL aggregates with current `internal/exchange` rates to
`finance.reference_currency` (default BRL), including projected items only
when requested. Responses include the valuation `currency_code` and `fx`
provenance; missing FX is 503 `exchange-unavailable`. The transaction summary
and group headings use these converted totals and their explicit currency, with a warning for stale FX. Ledger query items and
account balances retain their native amounts and currencies. Their original
per-currency totals and the consolidated BRL eligibility exclusions are
unchanged; the reference preference changes valuation/display only. The
consolidated BRL figures already use each entry's reporting-day rate (see
`internal/reporting`); the reference currency then applies one current
BRL→reference rate on top, so a non-BRL reference is a presentation valuation
of that BRL base, not a per-day reconstruction.

## MCP reads

`list_accounts`, `list_card_bills`, `search_transactions` and
`spending_by_category` share the existing REST read handlers through
`httpapi.FinancialReadHandlers`. There is no second eligibility, balance or
reporting implementation. Pending entries, ignored/transfer exclusions,
native amounts, reporting coverage and reference valuation keep the same
semantics. See the [tool inventory](settings-authentication.md#mcp-financial-tool-inventory)
for pagination, date representation, authentication and explicit limits.
Parity tests: `TestMCPFinancialReadsMatchHTTPFixtures`,
`TestMCPReportingRetainsMissingFXAndNativeMoney`, `TestMCPEmptyAndInvalidReads`.

## MCP writes

Manual creation/update/deletion, inclusion decisions and categorization are
available through separately scoped MCP preparation tools. Each requires a
Julius browser approval before writing. The adapter reuses `ledger.Service`,
`ledger.OnIgnored` and existing validation, preserving exact decimals, persistent
creation idempotency, manual-only restrictions and cleanup. Installment category
cascades show all IDs (maximum 100) and revalidate atomically; no arbitrary batch.

Tool inputs, approval contract, limits and synthetic dev validation:
[MCP financial writes](../mcp-tools.md#financial-writes).

MCP also exposes manual account creation/full updates, native balance adjustments,
transfer creation/linking and unlinking. `transactions.WriteManualAccount` and
`AdjustManualAccount` share the existing REST account writes; the caller owns the
transaction. Account updates require explicit name/currency/opening balance/archive
fields; synced accounts cannot be edited or adjusted, and movement history locks
currency/opening balance. Adjustments require active manual accounts and change
native cash without reporting income/expense.

`transactions.ValidateTransfer` shares creation eligibility without writes.
Existing movements can belong to synced or manual accounts; new transfer movements
require active manual banks. `ledger.CreateManualTransferWithQuerier` creates all
legs/fee and applies existing decisions atomically. Native principal stays outside
reporting, fees remain ordinary expenses, and unlink preserves rows and decisions.
`httpapi/mcp_accounts_writes.go` snapshots accounts, movements and links, then
rechecks within the same serializable transaction as application. Tests:
`TestMCPAccountsNativeBalancesAndOwnership`,
`TestMCPTransfersPreserveCashAndReportOnlyFees`,
`TestMCPAccountWritesRejectInvalidLinksAndRollback` (both dialects), and
`TestMCPAccountsApprovalAndMutationShareTransaction`.
