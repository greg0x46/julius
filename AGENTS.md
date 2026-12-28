# AGENTS.md

Julius: self-hosted personal finance tracker for a single owner. One Go binary
(`net/http`, no framework) with the React/TypeScript frontend embedded. SQLite
by default, Postgres optional. Bank data comes from Pluggy (Open Finance), the
Flash web session or manual/CSV entries. User-facing docs: [`docs/README.md`](docs/README.md). Formerly named
Contadinho: the GitHub repo and some local paths still say `contadinho`.

Keep comments brief; don’t restate what the code already makes clear.

## Read before changing domain code

1. [`docs/development/README.md`](docs/development/README.md) — doc map and doc conventions.
2. [`docs/development/architecture.md`](docs/development/architecture.md) — domain
   engines and cross-cutting principles (the "why").
3. [`docs/development/financial-invariants.md`](docs/development/financial-invariants.md) —
   money rules, owning module and pinning test. Touching a rule means updating
   its row; a test cited there must keep existing.
4. `docs/development/contexts/<context>.md` — current behavior of the area you
   touch: packages, routes, pages. Source of truth for "is this implemented?".

If a reference disagrees with the code, the code wins: fix the doc in the same
change.

## Layout

```
cmd/julius/                entry point + subcommands (auth, seed, demo)
cmd/migrate-legacy/        one-shot legacy SQLite → SQLite/Postgres converter
internal/
  db/                      connections/pool, goose migrations (sqlite/ and postgres/), dbtest/
  httpapi/                 handlers, routing (server.go), DTOs, Problem errors
  httplog/                 HTTP access log, request ids, security events; one middleware, controlled values only
  money/ dates/            pure rules: classification/eligibility; calendar day
  transactions/ ledger/    ledger queries/mutations; multi-engine flows in one DB tx
  categories/ rules/ automation/   categorization, matching core, rule engine
  payables/ scenarios/ projections/ recurrences/ timeline/   debts, hypotheticals, projection
  goals/                   targets over a global metric; progress recomputed on read
  networth/ investments/ quotes/ marketdata/                 wealth (cash + investments), investments, prices
  pluggy/ flash/ syncsvc/ worker/ datasources/ statementimport/     ingestion
  auth/ settings/          owner account + sessions; encrypted secrets
  demo/                    synthetic data for the public demo (`julius demo seed`, `JULIUS_DEMO`)
  invariants/              cross-engine tests pinning the financial rules
  webui/                   embeds frontend/dist (build tag embedded_frontend)
frontend/src/              api/ hooks/ pages/ components/ presentation/ theme/ test/
docs/development/          architecture, financial rules and API contracts
docs/guides/               user guides
docs/self-hosting/         installation and operations
```

## Commands

```sh
./dev.sh                   # backend :8000 + Vite :5173, hot reload
./build.sh                 # frontend build → embed → ./julius

go build ./... && go vet ./... && go test -p 1 -count=1 ./...
cd frontend && npm run lint && npm run typecheck && npm test -- --run
```

CI (`.github/workflows/ci.yml`) runs exactly these, plus `govulncheck`,
`npm audit`, an embedded-frontend build, Playwright financial journeys and
`scripts/tests/run.sh` (shell tests of the release scripts). Run them before declaring done; run
`scripts/tests/run.sh` whenever you touch `scripts/`, `CHANGELOG.md` or the
workflow.

- `npm test` watches by default; pass `--run` in scripts/agents. Vitest has a
  `dom` and a `node` project: a new `.ts` test that needs the DOM must be added
  to `domTsTests` in `frontend/vite.config.ts` (or be `.tsx`). See
  `frontend/TESTING.md`.
- Postgres tests skip unless `JULIUS_TEST_POSTGRES_DSN` points to a
  **disposable** database (they reset its `public` schema) — hence `-p 1`.
- `npm run test:e2e` builds the app and runs Playwright against disposable SQLite
  databases. Install Chromium first; see `frontend/TESTING.md`. No live provider
  credentials or existing dev instance are needed.
- The server refuses to start without `JULIUS_PUBLIC_URL` and exactly one of
  `JULIUS_MASTER_KEY` / `JULIUS_MASTER_KEY_FILE`, and without an account
  (`go run ./cmd/julius auth init`). See `docs/self-hosting/security.md`.
- In dev, open exactly the `Frontend:` URL `dev.sh` prints
  (`http://127.0.0.1:5173`). Another host gives 403 `invalid-origin` on login
  and every write. Local overrides go in `.env.local` (git-ignored).

## Conventions

**Backend**
- Never persist derived values (payable settled/remaining/status, reconciliation
  state, position value from quotes); recompute on read.
- Plan/annotation tables never hold hard FKs to real transactions; links go
  through explicit link tables.
- Ingestion (sync, import) never rewrites user decisions (manual category and
  inclusion, payable links, scenario realizations). Provider updates keep the
  entry `id`.
- Hypotheticals (scenarios) are opt-in per request (`scenario_id(s)`), never a
  global mode.
- Money is exact decimal (`shopspring/decimal`, strings in JSON); no `float`.
- Calendar days: use `internal/dates` (`Day`, `DaysInMonth`), not local copies.
- Anything that writes several engines' data (new transaction → learned
  category → rules) runs in one DB transaction; pass the `Querier`, don't open
  a nested one. Reuse `internal/ledger`.
- Errors to clients go through `writeProblem` (`internal/httpapi/problem.go`).
  DB failures → 503 without internals; unauthenticated → 401.
- Every request is logged by the one `internal/httplog` middleware; new routes
  appear on their own. A handler that rejects something calls
  `httplog.SetError` (`writeProblem` does it for REST) with literals (never request text, `err.Error()`, bodies,
  queries or secrets); new events need an entry in `httplog.eventLevels`.
- Routes use Go 1.22+ `ServeMux` patterns (`internal/httpapi/server.go`).
  Conflicting literal/wildcard segments **panic at startup**, not at request
  time — run the `internal/httpapi` tests after adding routes.
- HTTP writes require `Origin` = configured origin and header
  `X-Julius-Request: 1`. Responses under `/api` are `no-store`. Retry-safe
  `POST /api/transactions` takes an `Idempotency-Key` header.
- Totals eligibility lives in `money.Eligibility`; its check order is
  load-bearing (see architecture "Ledger, reporting and cash"). Don't reorder it.

**Migrations** (`internal/db/migrations/`): one numbered goose sequence with
a file per dialect. Both start at `0001_initial.sql`; use the same number and
name suffix in SQLite and Postgres. Legacy migrations are preserved in `archive/`
and never run by the application. See that folder's README. SQLite uses a single
connection; Postgres pool is configurable via `JULIUS_DB_*`.

Because a push to `main` is released and then runs on existing databases:
- Migrations are forward-only. Never edit or renumber a migration that is
  already on `main`; add a new one.
- Keep a migration safe to run once on data that already exists (backfill,
  defaults, no destructive change without a deliberate plan), and test it on
  both dialects when it applies to both.
- Don't depend on production data or credentials existing in dev; use
  synthetic data in tests and in validation steps.

**Frontend**: React + TanStack Query, with local HTML/CSS/SVG components in
`src/components/ui/` (no external UI or chart library). All HTTP goes through
`src/api/transport.ts`/`client.ts` (CSRF header, 401 handling); don't call
`fetch` directly. Money is formatted/computed on decimal strings in
`src/presentation/money.ts`. UI copy is Brazilian Portuguese; code, comments
and docs are English. Tests are colocated `*.test.ts(x)`.
- Keep explanatory text off the screen: show a short label or value and, only
  when it needs explaining, put the explanation behind an info icon that opens on
  hover, tap and keyboard (`InvestmentHint` + `InfoCircleOutlined`). Errors and
  warnings that need action stay visible, in one short sentence.

**Tests**: Go `testing`, colocated `_test.go`. Use synthetic data only — never
real statements, balances, or Pluggy payloads.

## Git, releases, docs

**Branches.** `main` is the only long-lived branch. Push directly to it; a
branch and PR against `main` are optional.
- Commit subjects must be Conventional Commits (`feat:`, `fix:`, `perf:`,
  `refactor:`, `docs:`, `!`/`BREAKING CHANGE` for breaking): the changelog and
  the version are built from them. Squash PRs: the subject is the PR title,
  or the commit's own subject if the PR has one commit. Fill in `.github/pull_request_template.md`.
- Run the checks in [Commands](#commands) before pushing: CI on `main` runs
  after the push. If it fails, nothing is released; fix it with another push.
- `git pull --rebase` before pushing: CI and other sessions push to `main` too.
  Never force-push or delete `main`.

**Releases.** Every push to `main` whose Backend (Go) and Frontend (Node) checks
pass runs the release job. If there is something to release, it commits
`docs(changelog): vX.Y.Z`, builds, pushes that commit to `main`, then creates the
tag and the GitHub release on it.
- To ship several changes in one release, push them together.
- If `main` moves while the job runs, that run publishes nothing; the run of the
  newer push releases everything once its checks pass. If a job fails after
  pushing the changelog, re-run it or push again. Don't re-run an old run while
  a newer one is queued: it can cancel the newer one.
- The build provenance names the tested commit, which is the parent of the tag's
  commit when CI wrote the changelog; they differ only in `CHANGELOG.md`.
- A release is *published* when CI creates the tag and the GitHub release; it is
  *deployed* only when the environment that installs it says so.
- `scripts/next-version.sh` is the only place that decides versions: `feat` →
  minor, `fix`/`perf` → patch, `!`/`BREAKING CHANGE` → major (minor on 0.x);
  everything else, and merge commits, release nothing. Preview with
  `scripts/next-version.sh` and `scripts/next-version.sh --notes`. A revert
  cancels the change it reverts when both are in the release; a revert it
  cannot interpret is listed under "Needs review" for a human.
- `CHANGELOG.md` is the single changelog. CI writes it
  (`scripts/release-changelog.sh`, which calls `scripts/update-changelog.sh`);
  don't add sections in feature commits and don't generate a changelog
  elsewhere. The committed section is also the text of the GitHub release. CI
  replaces unreleased sections that do not match `next-version.sh --notes`, so
  edit a section by hand only after its release.
- The release scripts need bash 4+ and GNU `date`; stock macOS has neither.
- `scripts/changelog-section.sh vX.Y.Z` prints one section (what CI uses).

**Dependabot.** PRs target `main` (`.github/dependabot.yml`): Go modules and npm
production dependencies as `fix(deps)` (patch release), workflow actions as
`build(ci)`, npm dev dependencies as `build(deps-dev)` (no release). Squash them
once their checks pass.

**Docs and hygiene.**
- Write documentation in English only. Use direct, short sentences and
  task-oriented headings; give prerequisites, steps and expected results when
  explaining a task.
- Document implemented behavior only in user guides and references. Keep
  proposals in explicitly labeled design specs or backlog documents.
- Keep one source for each topic; link to it instead of duplicating content.
- Keep [`docs/README.md`](docs/README.md) and its links accurate as pages are
  added or moved. Create directories only when they contain useful pages;
  don't add placeholder pages.
- Keep unfinished proposals in `docs/development/proposals/`, explicitly labeled.
- Finishing a feature or behavior change: update the matching
  `docs/development/contexts/<context>.md` in the same change (and README
  "Features" if user-visible). Delete a design spec once it is implemented.
- Never commit: `*.db*`, built binaries in the repo root, `.env.local`,
  `deploy.sh`, keys, real financial data, or host-specific details (domains,
  ports, local paths). `.claude/` is local state.

## Gotchas

- `internal/payables` replaced `internal/debts`/`receivables` (gone).
  Recurring commitments are stored as `Scenario{Kind: recurring}` plus
  `scenario_recurring_schedules`; `internal/recurrences` owns occurrences and
  reconciliation.
- Manual transactions on synced accounts never change provider balances;
  credit-card bills count them. Manual bank accounts derive native balance from
  opening balance + posted undeleted movements + explicit adjustment deltas.
  BRL cash aggregates exclude foreign currencies without rates.
- Manual and file transactions and accounts are soft-deleted (`deleted_at`): any
  new query on `financial_accounts` or `financial_transactions` must filter it.
  Category/inclusion event tables are append-only with `ON DELETE RESTRICT`.
- Flash reports no benefit balance: its driver adds up the whole statement. A null
  balance is unknown, never zero.
- Sync runs are claimed atomically with a heartbeat lease, so several instances
  can share one Postgres; SQLite supports a single process only.
