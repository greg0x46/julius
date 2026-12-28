# Goals

> Living reference — what exists and works today. Keep it updated when the
> feature changes. Not a domain engine (see "Not engines" in
> `docs/development/architecture.md`).

## What it is

A goal is a target amount (and optional date) over one **global metric**. It
stores only the target, the contribution day and whether it is active; the current value and progress are recomputed on every
read from the engine that owns the figure, never persisted, and a goal never
adds to any total.

Goals replaced the old investment "objetivos" (grouping of positions): there is
no per-position or per-account goal, and positions carry no goal reference.

Goal labels, controls and projections follow the browser language selector.
See the [frontend reference](../frontend.md) for overall translation coverage.

## State vs. ideal

Only the metric `invested_value` is accepted. The schema CHECK already admits
`cash_balance` and `net_worth` (SQLite cannot widen a CHECK without rebuilding
the table), but the domain rejects them until they are implemented. Not
implemented: other metrics and a history/chart of progress.

Goals are a separate package rather than a `payables.Kind`: a payable is paid
down by *flows* linked to real transactions; a goal measures a *stock* owned by
another engine. See `docs/development/architecture.md` (Domain engines).

## Backend

`internal/goals` — CRUD plus the computed read model.

- `invested_value`: `networth.InvestmentValue` (the `InvestmentBalance` line of
  `networth.Compute`, without valuing cash) — the market value
  of every investment, gains and losses included. It is the investments line of
  wealth, so linked custody cash (already bank cash) is not counted twice and
  foreign holdings are valued in BRL with the day's rate; a missing rate on a
  foreign holding makes the read fail instead of omitting it, but unrelated
  foreign cash without a rate does not.
- `progress = current_value / target_amount`; it may exceed 1 once reached.
- Target must be strictly positive; name required. Everything is in BRL and is
  **not** converted to the reference currency.
- A list reads the metric once, so all goals in a response agree.
- Create and update commit only after computing the response progress; a
  valuation failure leaves the stored goal unchanged.

### Active goal

At most one goal is active (unique partial index `uq_goals_one_active`);
`goals.SetActive` turns any other off. New and pre-existing goals are inactive.
Today shows the active goal, and the cash projection includes the contributions
it still takes: `goals.PlannedContributions`, read by `timeline.BuildSeries`.

- **Dates.** One contribution per calendar month whose `contribution_day` is not
  after the target date, the current month included; the day is clamped to the month's
  last (31, the default, is always the last one). The count changes only when the month
  does, so it can differ by one from `months_remaining`. None falls after the target date. While
  this month's is missing after its day, it is due today.
- **This month's amount** is fixed when the month begins: solved from the invested
  value, exchange rates and measured return of the previous month's last day
  (`investments.ValueAtClose`, read from the history and not from today's balances), so prices moving within the month never change it nor reopen a
  month already paid. It is rounded to cents and reduced by the net contributions made
  since the 1st, never below zero nor above what the goal still needs. The day only
  dates the cash; the amount is always solved for end-of-month deposits.
- **Net contributions** (`Portfolio.ValueFlows`): money entering a custody account that
  holds its own cash (manual, not linked to a bank), and purchases minus sales
  elsewhere, in BRL at the rate of their day. Investing cash already in custody is not
  a contribution; dividends, interest, fees and taxes are not withdrawals (a provider
  `AMORTIZATION` is).
- **Done month.** At 95% of its amount the month counts as done.
- **Following months** take `required_monthly_contribution`: whatever today's value and
  return still leave to reach the target, spread evenly. The last month always asks for
  whatever is missing.
- **Operations dated ahead** count only on their day: until then the planned
  contribution stays on the goal's day. The part linked to a bank transaction counts at
  once, since the cash figures already have it.
- **Target day.** The projection is over, but whatever is missing is still due today.
- **Nothing is projected** without an active goal, without a target date still
  to come, or when the goal is reached or appreciation alone is enough.
- **Limitations.** Contributions are read from investment movements: between the
  bank transfer and the purchase reaching Julius, the month is counted as not
  contributed, and between a recorded deposit and its bank transaction the money is in
  neither. A synced holding that appears without its movements counts
  as already held, not as a contribution. A holding without a price at the end of the previous month
  counts by its first one since, less what was put in meanwhile; without any price, by
  its balance, which moves the amount until it is paid. Shares transferred in by a
  provider movement count as a contribution. A valuation dated ahead changes the
  current value at once. Until the month turns, its amount is
  also off for: a fixed income title bought long ago on a bank connected this month
  (counted at its purchase price), a split or reverse split, a purchase sent without
  its quantity, a fixed income redemption (by the taxes provisioned), and a manual
  position whose opening balance is dated this month (counted at cost). The
  month's net counts withdrawals: after taking out more than was put in, a new deposit
  first makes up for it. A recurring commitment for the same deposit is counted on top.

### Projection

A goal with a **future** `target_date` carries a `projection` (null without a
date, or when the date is today or past). It is computed on read, never stored,
and its projected value assumes no new contributions.

- **Monthly return.** The average appreciation or depreciation of the
  investments: `investments.BuildPortfolio` over the trailing 12 months ending
  today (Modified Dietz, so contributions and withdrawals are not counted as
  yield). Dietz averages capital over the whole window, so when the portfolio
  held capital for only part of it the rate is rescaled to the history held
  (from `PortfolioPosition.CapitalSince`). That period return is compounded to a
  monthly rate: `(1 + R)^(30.4375 / days) − 1`. Negative when the portfolio lost
  value. The same rate applies to every goal in a response (measured once).
- **Not enough history.** Under 30 days of capital, no measurable position, or a
  total loss gives `monthly_return: null`; the projection then assumes **zero**
  appreciation (the contribution is the gap split evenly) and the UI says so.
  `return_partial` flags positions left out of the return as unavailable.
- **Horizon.** `months_remaining` counts calendar months from today to the
  target date (`dates.AddMonths`, clamping a start on the 29th-31st to a
  shorter month's last day), a partial last month counting as one; horizons over 1200 months
  yield no projection.
- Operations dated after today are left out of `current_value` here.
- **Projected value** = `current_value × (1 + r)^t`, with `t` the days to the target
  over 30.4375; `projected_progress` is it
  over the target (it may exceed 1).
- **Required contribution** is the end-of-month deposit `C` such that
  `current_value × (1 + r)^t + C × ((1 + r)^k − 1) / r = target` (`gap / k` when
  `r` is zero), with `k` the contributions left (see [Active goal](#active-goal)). The current month's
  deposit is the one fixed when it began, and what is left of it is
  `missing_this_month`; the field is what each of the others takes. Exact decimal, not rounded; the UI rounds on display.
- **Average contribution** (`average_monthly_contribution`): contributions minus
  withdrawals of the positions (`Portfolio.NetContributions`) per month, over up to
  12 months back from today. The months counted include the one of the first
  known capital. Moving money between positions nets out, and a flow counts even
  if no price covers its day. An `initial_balance` is capital already held, not a
  contribution. Dividends, interest, fees and taxes of a synced holding are not withdrawals. Positions sold and no longer listed count too. Zero for a net
  withdrawal, never negative; null under 30 days of capital.
  `average_contribution_partial` flags a holding whose movements are incomplete
  (`HistoryComplete` false) or a flow without an exchange rate.
- **Missing history.** The average starts at the first known data, by the date of
  each movement. Purchases the provider never sent are not inferred, so a holding
  older than its reported movements counts only from the first one reported.
- **Known limitation.** Only position flows count. In a manual account not linked
  to a bank account, a sale left as custody cash lowers the average although
  `invested_value` still includes the cash, and a deposit counts only once it buys.
  Income of a manual account counts as a contribution when it buys more units.
- **Status**: `reached` (current value already at or above the target),
  `on_track` (appreciation alone reaches it, or the average contribution is at
  least the required one, or this month's remainder when nothing is needed after it),
  `behind`. A null average counts as no contributions.
  When appreciation alone is enough, a net withdrawal does not make a goal behind.

The return is the portfolio's historical average and the contribution assumes
it repeats; it is an estimate, not a promise, and the card says so. It measures
investments with a period yield, so it can differ from `invested_value` (which
also covers positions without history).

Table `goals` (migration `0005_goals`, both dialects): `id`, `name`, `metric`,
`target_amount`, `target_date`, `notes`, `created_at`, `updated_at`; `0013_active_goal`
adds `is_active` and `contribution_day`. The `0005_goals`
migration drops `investment_portfolios` and `investment_position_portfolios`;
no data is carried over.

## HTTP

`GET /api/goals`, `POST /api/goals`, `PUT /api/goals/{id}`,
`DELETE /api/goals/{id}`, `PUT /api/goals/{id}/active` (`{is_active}`). An omitted
`contribution_day` (1-31) keeps the stored day, 31 on a new goal. A goal DTO carries `id`, `name`, `metric`,
`target_amount`, `target_date`, `notes`, `is_active`, `contribution_day`, `current_value`, `progress`,
`projection`, `currency_code`, `created_at`, `updated_at` (money as decimal
strings). `projection` is null or `{status, months_remaining, monthly_return,
return_from, return_partial, projected_value, projected_progress,
missing_this_month, required_monthly_contribution, average_monthly_contribution,
average_contribution_partial}`; `monthly_return`,
`return_from` and `average_monthly_contribution` are null without enough history.
Problems: `invalid-goal-input` (400), `goal-not-found` (404),
`exchange-unavailable` / `goals-unavailable` (503).

## Frontend

Page **Metas** at `/metas`: a two-column grid (one on phone) of goal cards,
open goals first and reached ones last, each group by ascending target amount.
A card shows icon, name, metric and "···" menu; progress ring, current value, target and a status tag; target date with
months left, or "Sem data-alvo definida". A dashed "Adicionar nova meta"
tile ends the grid; create/edit/delete and make active/deactivate from the menu. The
active goal has an "Ativa" tag and a short line saying when its contribution is projected, explained behind an info icon. All HTTP goes through `src/api`; the page shows the
backend `current_value`, `progress` and `projection` as-is. A dated goal shows
the monthly contribution needed ("Nenhum" when appreciation alone is enough)
plus the average monthly contribution, the average monthly return and the projected value (and percent of the
target) on the date with no new contributions.
Completion requires `progress >= 1` using exact decimal comparison. The whole
percentage and ring stay at most 99% below that boundary; reached goals fill the
ring while their displayed percentage may exceed 100%.

## MCP reads

`list_goals` paginates `goals.List` using the REST goal formatter. Current
value, progress, target-date projection, required monthly contribution and
partial/missing return history come from the same engines. Goals stay BRL and
exclude hypothetical scenarios; the disclosed assumptions retain zero
appreciation when no monthly return can be measured.

Tool inputs, output bounds and dev validation: [MCP tool reference](../mcp-tools.md).

## MCP writes

`create_goal`, `update_goal` and `delete_goal` require `mcp:write` plus fresh
owner approval in Julius. Creation/editing use the existing goal request
conversion, `goals.Create`/`Update` and REST formatter; updates replace fields.
Positive exact BRL targets and calendar dates are validated before preview.
Progress and target-date projections stay derived from realized investments.
Deleting a goal removes only its target. Stored before-state is rechecked before
application; `contribution_day` is optional, and activating a goal is only possible in
the app; unknown IDs fail safely. Notes are bounded to 4,000 characters.

Synthetic lifecycle, exact amount, derived progress, stale/invalid input and
OAuth/approval tests: `internal/httpapi/mcp_planning_writes_test.go` and
`internal/mcp/planning_writes_test.go` (SQLite and Postgres).
