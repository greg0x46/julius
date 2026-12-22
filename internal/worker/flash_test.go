package worker_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/datasources"
	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/flash"
	"github.com/greg0x46/julius/internal/settings"
	"github.com/greg0x46/julius/internal/transactions"
	"github.com/greg0x46/julius/internal/worker"
)

const (
	flashToken   = "synthetic-refresh-token-one"
	flashRenewed = "synthetic-refresh-token-two"
)

// fakeFlash serves synthetic statements in the shape the web app receives.
type fakeFlash struct {
	expired bool
	// moved lists another employment in place of the first.
	moved bool
	reads int
	// onRead runs before each statement page is served, with its count.
	onRead func(reads int)
	pages  [][]string
}

func (f *fakeFlash) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	bearer := r.Header.Get("X-Flash-Auth")
	switch {
	case r.URL.Path == "/auth/":
		body, _ := io.ReadAll(r.Body)
		if f.expired || !strings.Contains(string(body), "synthetic-refresh-token-") {
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"__type":"NotAuthorizedException"}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"AuthenticationResult":{"IdToken":"id-secret","RefreshToken":%q,"ExpiresIn":3600}}`, flashRenewed)
	case r.URL.Path == "/entrance/v1/auth/trpc/listAccesses" && r.Header.Get("Authorization") == "Bearer id-secret" && f.moved:
		_, _ = io.WriteString(w, `{"result":{"data":[{"companyId":"company-1","employeeId":"employee-9","name":"Outra","hidden":false}]}}`)
	case r.URL.Path == "/entrance/v1/auth/trpc/listAccesses" && r.Header.Get("Authorization") == "Bearer id-secret":
		_, _ = io.WriteString(w, `{"result":{"data":[
			{"companyId":"company-1","employeeId":"employee-1","name":"Empresa Exemplo","hidden":false},
			{"companyId":"company-2","employeeId":"employee-2","name":"Oculta","hidden":true}]}}`)
	case r.URL.Path == "/entrance/v1/tokens" && bearer == "Bearer id-secret":
		_, _ = io.WriteString(w, `{"data":{"accessToken":"access-secret"}}`)
	case bearer != "Bearer access-secret" || r.Header.Get("Company-Id") != "company-1":
		w.WriteHeader(401)
	case r.URL.Path == "/bff/person.getStatement":
		var input map[string]struct {
			JSON struct {
				Pagination struct {
					CurrentPage int `json:"currentPage"`
				} `json:"pagination"`
			} `json:"json"`
		}
		_ = json.Unmarshal([]byte(r.URL.Query().Get("input")), &input)
		page := input["0"].JSON.Pagination.CurrentPage
		f.reads++
		if f.onRead != nil {
			f.onRead(f.reads)
		}
		total := 0
		for _, items := range f.pages {
			total += len(items)
		}
		_, _ = fmt.Fprintf(w, `[{"result":{"data":{"json":{"items":[%s],"meta":{"currentPage":%d,"totalPages":%d,"totalItems":%d}}}}}]`,
			strings.Join(f.pages[page], ","), page, len(f.pages), total)
	default:
		w.WriteHeader(404)
	}
}

func item(id, kind, status, date string, cents int) string {
	return itemOf(id, kind, status, date, cents, "meal")
}

func itemOf(id, kind, status, date string, cents int, benefits ...string) string {
	ids, _ := json.Marshal(benefits)
	return fmt.Sprintf(`{"_id":%q,"type":%q,"status":%q,"date":%q,"amount":%d,"description":" Exemplo %s ","benefitIds":%s}`, id, kind, status, date, cents, id, ids)
}

func TestFlashRunImportsTheStatement(t *testing.T) {
	conn := newTestConn(t)
	ctx := context.Background()
	key := bytes.Repeat([]byte{7}, 32)
	secrets := settings.NewSecrets(key)
	if worker.Ready(ctx, conn, secrets) {
		t.Fatal("ready without any credentials")
	}
	if err := flash.SaveSession(ctx, conn, key, flash.Session{RefreshToken: flashToken, StartDate: "2026-01-02"}); err != nil {
		t.Fatal(err)
	}
	if !worker.Ready(ctx, conn, secrets) {
		t.Fatal("a Flash session alone should be enough to work")
	}
	source, err := datasources.Create(ctx, conn, datasources.ProviderFlash, datasources.FlashItemID, nil)
	if err != nil {
		t.Fatal(err)
	}

	bank, err := datasources.Create(ctx, conn, datasources.ProviderPluggy, "item-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !worker.SourceReady(ctx, conn, secrets, source.ID) || worker.SourceReady(ctx, conn, secrets, bank.ID) {
		t.Fatal("only the connection whose provider has credentials is ready")
	}

	fake := &fakeFlash{pages: [][]string{
		{
			item("t6", "SOMETHING_NEW", "COMPLETED", "2026-01-05T12:00:00.000Z", 100),
			item("t5", "OPEN_LOOP_PAYMENT", "CANCELED", "2026-01-05T11:00:00.000Z", 700),
			item("t4", "OPEN_LOOP_PAYMENT", "AUTHORIZED", "2026-01-04T12:00:00.000Z", 1234),
		},
		{
			item("t3", "DEPOSIT", "COMPLETED", "2026-01-03T12:00:00.000Z", 120000),
			item("t2", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-02T03:00:00.000Z", 4990),
			// 23:59 on Jan 1 in São Paulo: before the start date.
			item("t1", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-02T02:59:00.000Z", 999),
			item("t0", "DEPOSIT", "COMPLETED", "2026-01-01T12:00:00.000Z", 10000),
		},
	}}
	server := httptest.NewServer(fake)
	defer server.Close()
	config := flash.DefaultConfig()
	config.AuthURL, config.EntranceURL, config.StatementURL = server.URL+"/auth/", server.URL+"/entrance", server.URL+"/bff"
	run := func() string {
		t.Helper()
		id := uuid.NewString()
		if _, err := conn.Exec(`INSERT INTO sync_runs (id, source_id, status, started_at) VALUES (?, ?, 'in_progress', ?)`,
			id, source.ID, db.FormatTime(time.Now())); err != nil {
			t.Fatal(err)
		}
		// Pluggy alone being ready must not claim a Flash run.
		if _, _, ok, err := worker.ClaimNextRun(ctx, conn, "w", datasources.ProviderPluggy); err != nil || ok {
			t.Fatalf("claimed by the wrong provider: ok=%v err=%v", ok, err)
		}
		claimed, sourceID, ok, err := worker.ClaimNextRun(ctx, conn, "w", datasources.ProviderFlash)
		if err != nil || !ok || claimed != id {
			t.Fatalf("claim: ok=%v err=%v", ok, err)
		}
		if err := worker.ProcessClaim(ctx, conn, secrets, worker.Config{Flash: config}, "w", id, sourceID); err != nil {
			t.Fatal(err)
		}
		var status string
		if err := conn.QueryRow(`SELECT status FROM sync_runs WHERE id = ?`, id).Scan(&status); err != nil {
			t.Fatal(err)
		}
		return status
	}

	// The unknown type is recorded as a failure instead of being guessed.
	if got := run(); got != "completed_with_failures" {
		t.Fatalf("status = %s", got)
	}
	rows, err := conn.Query(`SELECT external_id || ' ' || amount || ' ' || movement_type || ' ' || provider_status || ' ' || description
		FROM financial_transactions ORDER BY external_id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		got = append(got, line)
	}
	rows.Close()
	want := []string{
		"t2:meal -49.90 DEBIT POSTED Exemplo t2", "t3:meal 1200.00 CREDIT POSTED Exemplo t3",
		"t4:meal -12.34 DEBIT PENDING Exemplo t4", "t5:meal -7.00 DEBIT CANCELED Exemplo t5",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("transactions:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var account string
	var balance *string
	if err := conn.QueryRow(`SELECT external_id, balance FROM financial_accounts`).Scan(&account, &balance); err != nil {
		t.Fatal(err)
	}
	if account != "employee-1:meal" || balance != nil {
		t.Fatalf("account = %s; its balance should be unknown", account)
	}
	var leaked int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM raw_imports WHERE instr(payload, 'secret') > 0 OR instr(payload, 'refresh-token') > 0`).Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("raw imports holding a token: %d (err %v)", leaked, err)
	}
	session, _, err := flash.LoadSession(ctx, conn, key)
	if err != nil || session.RefreshToken != flashRenewed || session.StartDate != "2026-01-02" {
		t.Fatalf("renewed session not kept (err %v)", err)
	}

	// The owner names the benefit; the next sync keeps the name.
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := flash.ApplyChoices(ctx, tx, key, nil, []flash.Choice{{ID: "employee-1:meal", Name: " Refeição ", Selected: true}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// The settled payment keeps its row; nothing is duplicated.
	fake.pages[0] = []string{item("t4", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-04T12:00:00.000Z", 1234)}
	if got := run(); got != "completed" {
		t.Fatalf("second status = %s", got)
	}
	var count int
	var status string
	if err := conn.QueryRow(`SELECT COUNT(*), MAX(CASE WHEN external_id = 't4:meal' THEN provider_status END) FROM financial_transactions`).Scan(&count, &status); err != nil {
		t.Fatal(err)
	}
	if count != 4 || status != "POSTED" {
		t.Fatalf("after resync: %d rows, t4 %s", count, status)
	}

	var name string
	if err := conn.QueryRow(`SELECT name FROM financial_accounts`).Scan(&name); err != nil || name != "Flash · Refeição" {
		t.Fatalf("name = %q, err = %v", name, err)
	}
	// The whole statement counts, the start date only limits what is imported.
	if err := conn.QueryRow(`SELECT balance FROM financial_accounts`).Scan(&balance); err != nil || balance == nil || *balance != "1227.77" {
		t.Fatalf("balance = %v, err = %v", balance, err)
	}

	fake.expired = true
	if got := run(); got != "failed" {
		t.Fatalf("expired status = %s", got)
	}
	var code string
	if err := conn.QueryRow(`SELECT error_code FROM sync_failures WHERE stage = 'auth'`).Scan(&code); err != nil || code != "item_invalid_credentials" {
		t.Fatalf("code = %s, err = %v", code, err)
	}
}

func TestRotateSessionKeepsANewerOne(t *testing.T) {
	conn := newTestConn(t)
	ctx := context.Background()
	key := bytes.Repeat([]byte{7}, 32)
	if err := flash.SaveSession(ctx, conn, key, flash.Session{RefreshToken: "pasted-while-syncing-token"}); err != nil {
		t.Fatal(err)
	}
	if err := flash.NewStore(conn, key).RotateSession(ctx, flashToken, flashRenewed); err != nil {
		t.Fatal(err)
	}
	session, _, err := flash.LoadSession(ctx, conn, key)
	if err != nil || session.RefreshToken != "pasted-while-syncing-token" {
		t.Fatalf("a newer session was overwritten (err %v)", err)
	}
}

// flashSyncer runs syncs of a fake statement against a fresh database.
func flashSyncer(t *testing.T, fake *fakeFlash) (conn *sql.DB, run func() string) {
	t.Helper()
	conn = newTestConn(t)
	ctx := context.Background()
	key := bytes.Repeat([]byte{7}, 32)
	if err := flash.SaveSession(ctx, conn, key, flash.Session{RefreshToken: flashToken}); err != nil {
		t.Fatal(err)
	}
	source, err := datasources.Create(ctx, conn, datasources.ProviderFlash, datasources.FlashItemID, nil)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	config := flash.DefaultConfig()
	config.AuthURL, config.EntranceURL, config.StatementURL = server.URL+"/auth/", server.URL+"/entrance", server.URL+"/bff"
	removed := func(context.Context, transactions.Querier, string, *string) error { return nil }
	return conn, func() string {
		t.Helper()
		id := uuid.NewString()
		if _, err := conn.Exec(`INSERT INTO sync_runs (id, source_id, status, started_at) VALUES (?, ?, 'in_progress', ?)`,
			id, source.ID, db.FormatTime(time.Now())); err != nil {
			t.Fatal(err)
		}
		if _, _, ok, err := worker.ClaimNextRun(ctx, conn, "w", datasources.ProviderFlash); err != nil || !ok {
			t.Fatalf("claim: ok=%v err=%v", ok, err)
		}
		if err := worker.ProcessClaim(ctx, conn, settings.NewSecrets(key), worker.Config{Flash: config, OnTransactionRemoved: removed}, "w", id, source.ID); err != nil {
			t.Fatal(err)
		}
		var status string
		if err := conn.QueryRow(`SELECT status FROM sync_runs WHERE id = ?`, id).Scan(&status); err != nil {
			t.Fatal(err)
		}
		return status
	}
}

func liveTransactions(t *testing.T, conn *sql.DB) string {
	t.Helper()
	rows, err := conn.Query(`SELECT external_id || ' ' || amount FROM financial_transactions WHERE deleted_at IS NULL ORDER BY external_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, ", ")
}

func TestFlashUnreadableItemRemovesNothing(t *testing.T) {
	statement := func(kind, status string) [][]string {
		return [][]string{{
			itemOf("mix", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-04T12:00:00Z", 12000, "meal", "flex"),
			itemOf("p", "OPEN_LOOP_PAYMENT", status, "2026-01-03T12:00:00Z", 1000, "flex"),
			itemOf("b", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 5000, "flex"),
			itemOf("a", kind, "COMPLETED", "2026-01-02T12:00:00Z", 10000, "meal"),
		}}
	}
	fake := &fakeFlash{pages: statement("DEPOSIT", "AUTHORIZED")}
	conn, run := flashSyncer(t, fake)
	run()
	before := liveTransactions(t, conn)
	if before != "a:meal 100.00, b:flex 50.00, mix:flex -20.00, mix:meal -100.00, p:flex -10.00" {
		t.Fatalf("first sync: %s", before)
	}
	for _, pages := range [][][]string{
		statement("DEPOSIT", "NEW_STATUS"),
		statement("RENAMED", "AUTHORIZED"), // meal's only deposit
		{{itemOf("a", "RENAMED", "COMPLETED", "2026-01-02T12:00:00Z", 10000, "meal")}},
	} {
		fake.pages = pages
		if got := run(); got != "completed_with_failures" {
			t.Fatalf("status = %s", got)
		}
		if got := liveTransactions(t, conn); got != before {
			t.Fatalf("movements changed: %s", got)
		}
		var known int
		if err := conn.QueryRow(`SELECT COUNT(*) FROM financial_accounts WHERE balance IS NOT NULL`).Scan(&known); err != nil || known != 0 {
			t.Fatalf("%d balances still shown as known, err %v", known, err)
		}
	}
}

func TestFlashNothingReadableOnTheFirstSyncFails(t *testing.T) {
	_, run := flashSyncer(t, &fakeFlash{pages: [][]string{{item("a", "RENAMED", "COMPLETED", "2026-01-02T12:00:00Z", 10000)}}})
	if got := run(); got != "failed" {
		t.Fatalf("status = %s", got)
	}
}

func TestFlashPaymentThatSettlesOnAnotherBenefit(t *testing.T) {
	statement := func(status, benefit string) [][]string {
		return [][]string{{
			itemOf("x", "OPEN_LOOP_PAYMENT", status, "2026-01-03T12:00:00Z", 1000, benefit),
			itemOf("b", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 5000, "flex"),
			itemOf("a", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 10000, "meal"),
		}}
	}
	fake := &fakeFlash{pages: statement("AUTHORIZED", "meal")}
	conn, run := flashSyncer(t, fake)
	run()
	fake.pages = statement("COMPLETED", "flex")
	if got := run(); got != "completed" {
		t.Fatalf("status = %s", got)
	}
	if got := liveTransactions(t, conn); got != "a:meal 100.00, b:flex 50.00, x:flex -10.00" {
		t.Fatalf("transactions: %s", got)
	}
}

func TestFlashRereadsAStatementThatChanged(t *testing.T) {
	one := item("one", "DEPOSIT", "COMPLETED", "2026-01-01T12:00:00Z", 10000)
	two := item("two", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-02T12:00:00Z", 1000)
	gone := item("gone", "OPEN_LOOP_PAYMENT", "AUTHORIZED", "2026-01-03T12:00:00Z", 500)
	last := item("last", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-04T12:00:00Z", 100)
	for name, c := range map[string]struct {
		at     int // the statement changes before this read
		before [][]string
		after  [][]string
	}{
		"first page":       {2, [][]string{{gone}, {last}, {two}, {one}}, [][]string{{last}, {two}, {one}}},
		"below page one":   {3, [][]string{{last}, {gone}, {two}, {one}}, [][]string{{last}, {two}, {one}}},
		"same page count":  {3, [][]string{{last}, {gone, two}, {one}}, [][]string{{last}, {two}, {one}}},
		"item shifts down": {2, [][]string{{two}, {one}}, [][]string{{last}, {two}, {one}}},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeFlash{pages: c.before}
			fake.onRead = func(reads int) {
				if reads == c.at {
					fake.pages = c.after
				}
			}
			conn, run := flashSyncer(t, fake)
			if got := run(); got != "completed" {
				t.Fatalf("status = %s", got)
			}
			if got := liveTransactions(t, conn); got != "last:meal -1.00, one:meal 100.00, two:meal -10.00" {
				t.Fatalf("transactions: %s", got)
			}
		})
	}
}

func TestFlashStartDateKeepsUpdatingWhatWasImported(t *testing.T) {
	statement := func(status string) [][]string {
		return [][]string{{
			item("new", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-15T15:00:00Z", 100),
			// Jan 14 in São Paulo.
			item("late", "OPEN_LOOP_PAYMENT", "AUTHORIZED", "2026-01-15T01:00:00Z", 200),
			item("hold", "OPEN_LOOP_PAYMENT", status, "2026-01-10T12:00:00Z", 300),
			item("in", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 10000),
		}}
	}
	fake := &fakeFlash{pages: statement("AUTHORIZED")}
	conn, run := flashSyncer(t, fake)
	run()
	key := bytes.Repeat([]byte{7}, 32)
	session, _, err := flash.LoadSession(context.Background(), conn, key)
	if err != nil {
		t.Fatal(err)
	}
	session.StartDate = "2026-01-15"
	if err := flash.SaveSession(context.Background(), conn, key, session); err != nil {
		t.Fatal(err)
	}
	fake.pages = statement("CANCELED")
	run()
	if got := liveTransactions(t, conn); got != "hold:meal -3.00, in:meal 100.00, late:meal -2.00, new:meal -1.00" {
		t.Fatalf("transactions: %s", got)
	}
	var status string
	if err := conn.QueryRow(`SELECT provider_status FROM financial_transactions WHERE external_id = 'hold:meal'`).Scan(&status); err != nil || status == "PENDING" {
		t.Fatalf("hold still %s, err %v", status, err)
	}
}

func setFlashStartDate(t *testing.T, conn *sql.DB, date string) {
	t.Helper()
	key := bytes.Repeat([]byte{7}, 32)
	session, _, err := flash.LoadSession(context.Background(), conn, key)
	if err != nil {
		t.Fatal(err)
	}
	session.StartDate = date
	if err := flash.SaveSession(context.Background(), conn, key, session); err != nil {
		t.Fatal(err)
	}
}

func TestFlashDropsHoldsThatVanishedAfterTheStartDate(t *testing.T) {
	deposits := []string{
		itemOf("b", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 5000, "flex"),
		itemOf("a", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 10000, "meal"),
	}
	hold := itemOf("p", "OPEN_LOOP_PAYMENT", "AUTHORIZED", "2026-01-20T12:00:00Z", 1000, "meal")
	for name, c := range map[string]struct{ after, want string }{
		"settled on another benefit": {itemOf("p", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-20T12:00:00Z", 1000, "flex"), "p:flex -10.00"},
		"gone, newer movement":       {itemOf("n", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-25T12:00:00Z", 100, "meal"), "n:meal -1.00"},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &fakeFlash{pages: [][]string{append([]string{hold}, deposits...)}}
			conn, run := flashSyncer(t, fake)
			setFlashStartDate(t, conn, "2026-01-15")
			run()
			fake.pages = [][]string{append([]string{c.after}, deposits...)}
			if got := run(); got != "completed" {
				t.Fatalf("status = %s", got)
			}
			if got := liveTransactions(t, conn); got != c.want {
				t.Fatalf("transactions: %s", got)
			}
			// An empty statement is not trusted to mean that everything is gone.
			fake.pages = [][]string{{}}
			run()
			if got := liveTransactions(t, conn); got != c.want {
				t.Fatalf("after an empty statement: %s", got)
			}
		})
	}
}

func TestFlashRejectsASettledPaymentThatChangedBenefit(t *testing.T) {
	statement := func(benefits ...string) [][]string {
		return [][]string{{
			itemOf("p", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-03T12:00:00Z", 1000, benefits...),
			itemOf("b", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 5000, "flex"),
			itemOf("a", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 10000, "meal"),
		}}
	}
	fake := &fakeFlash{pages: statement("meal")}
	conn, run := flashSyncer(t, fake)
	run()
	for _, benefits := range [][]string{{"flex"}, {"meal", "flex"}} {
		fake.pages = statement(benefits...)
		if got := run(); got != "completed_with_failures" {
			t.Fatalf("status = %s", got)
		}
		if got := liveTransactions(t, conn); got != "a:meal 100.00, b:flex 50.00, p:meal -10.00" {
			t.Fatalf("transactions: %s", got)
		}
	}
}

func TestFlashListsPaymentsWaitingForADivision(t *testing.T) {
	fake := &fakeFlash{pages: [][]string{{
		itemOf("mix", "OPEN_LOOP_PAYMENT", "COMPLETED", "2026-01-04T12:00:00Z", 12000, "meal", "flex"),
		itemOf("new", "CASHBACK", "COMPLETED", "2026-01-03T12:00:00Z", 100, "meal"),
		itemOf("b", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 5000, "flex"),
		itemOf("a", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 10000, "meal"),
	}}}
	conn, run := flashSyncer(t, fake)
	run()
	var waiting int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_failures WHERE error_code = 'payment_not_divided'`).Scan(&waiting); err != nil || waiting != 1 {
		t.Fatalf("%d payments listed as waiting, err %v", waiting, err)
	}
	fake.pages[0][1] = itemOf("new", "DEPOSIT", "COMPLETED", "2026-01-03T12:00:00Z", 100, "meal")
	if got := run(); got != "completed" {
		t.Fatalf("status = %s", got)
	}
	if got := liveTransactions(t, conn); !strings.Contains(got, "mix:flex -19.00, mix:meal -101.00") {
		t.Fatalf("transactions: %s", got)
	}
}

func TestFlashForgetsTheBalanceOfAnUnlistedEmployment(t *testing.T) {
	fake := &fakeFlash{pages: [][]string{{item("a", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 10000)}}}
	conn, run := flashSyncer(t, fake)
	run()
	fake.moved = true
	fake.pages = [][]string{{item("z", "DEPOSIT", "COMPLETED", "2026-01-02T12:00:00Z", 100)}}
	if got := run(); got != "completed" {
		t.Fatalf("status = %s", got)
	}
	var balance *string
	if err := conn.QueryRow(`SELECT balance FROM financial_accounts WHERE external_id = 'employee-1:meal'`).Scan(&balance); err != nil || balance != nil {
		t.Fatalf("balance = %v, err %v", balance, err)
	}
	if got := liveTransactions(t, conn); !strings.Contains(got, "a:meal 100.00") {
		t.Fatalf("transactions: %s", got)
	}
}

// simItem is a movement of a simulated Flash wallet. Deposits have negative cents.
type simItem struct {
	number, cents int
	status        string
	benefits      []string
	taken         map[string]int
}

func (it *simItem) id() string { return fmt.Sprintf("i%02d", it.number) }

// TestFlashRandomHistories runs syncs along random histories of up to three
// benefits, with holds that settle, are cancelled or vanish, declined payments
// and unreadable items. A balance is never wrong and is unknown only for a
// reason, it matches the movements shown, a settled movement never changes, and
// no pending one outlives its hold. Odd seeds use a start date.
func TestFlashRandomHistories(t *testing.T) {
	known, unknown := 0, 0
	for seed := range uint64(40) {
		random := rand.New(rand.NewPCG(seed, 1))
		wallet := map[string]int{}
		var items []*simItem
		created := 0
		// synced: the last sync read every item, so all is divided.
		// doubt: a hold was cancelled before the driver could divide what followed.
		// cancelled: some hold was cancelled since the last such sync.
		synced, doubt, cancelled := false, false, false
		add := func(status string, cents int, benefits ...string) *simItem {
			it := &simItem{number: created, status: status, cents: cents, benefits: benefits, taken: map[string]int{}}
			created++
			synced = false
			items = append(items, it)
			return it
		}
		deposit := func(id string) {
			cents := 5000 + random.IntN(5000)
			wallet[id] += cents
			add("COMPLETED", -cents, id)
		}
		pay := func(status string, cents int, benefits ...string) {
			it, rest := add(status, cents, benefits...), cents
			for i, id := range benefits {
				share := min(rest, wallet[id])
				if i == len(benefits)-1 {
					share = rest
				}
				it.taken[id], wallet[id], rest = share, wallet[id]-share, rest-share
			}
		}
		refund := func(it *simItem) {
			for id, cents := range it.taken {
				wallet[id] += cents
			}
		}
		all := []string{"meal", "flex", "food"}
		for _, id := range all {
			deposit(id)
		}
		fake := &fakeFlash{}
		conn, run := flashSyncer(t, fake)
		dated := seed%2 == 1
		if dated {
			setFlashStartDate(t, conn, "2026-01-04")
		}
		settled := map[string]string{}
		for step := range 10 {
			if synced && random.IntN(3) == 0 {
				for i, it := range items {
					if it.status == "AUTHORIZED" {
						refund(it)
						items = append(items[:i:i], items[i+1:]...)
						break
					}
				}
			}
			for range 1 + random.IntN(3) {
				status := []string{"AUTHORIZED", "COMPLETED"}[random.IntN(2)]
				one := all[random.IntN(3)]
				switch random.IntN(7) {
				case 0:
					deposit(one)
				case 1:
					if wallet[one] > 1 {
						pay(status, 1+random.IntN(wallet[one]), one)
					}
				case 2:
					add("DECLINED", 1+random.IntN(9000), one)
				case 3, 4:
					benefits := make([]string, 0, 3)
					for _, i := range random.Perm(3)[:2+random.IntN(2)] {
						benefits = append(benefits, all[i])
					}
					before, last := 0, wallet[benefits[len(benefits)-1]]
					for _, id := range benefits[:len(benefits)-1] {
						before += wallet[id]
					}
					if last > 0 {
						doubt = doubt || cancelled
						pay(status, before+1+random.IntN(last), benefits...)
					}
				default:
					for _, it := range items {
						if it.status != "AUTHORIZED" || random.IntN(2) == 0 {
							continue
						}
						it.status = "COMPLETED"
						if random.IntN(2) == 0 {
							it.status = "CANCELED"
							refund(it)
							doubt = doubt || !synced || dated
							cancelled = true
						}
					}
				}
			}
			unreadable := -1
			if step > 0 && random.IntN(5) == 0 {
				unreadable = random.IntN(len(items))
				// What waits for this one is divided without knowing whether an
				// earlier cancellation came before or after it.
				doubt = doubt || slices.ContainsFunc(items, func(it *simItem) bool { return it.status == "CANCELED" })
			}
			var page []string
			alive := map[string]bool{}
			for i, it := range items {
				kind, cents, status := "OPEN_LOOP_PAYMENT", it.cents, it.status
				if cents < 0 {
					kind, cents = "DEPOSIT", -cents
				}
				if i == unreadable {
					status = "NEW_STATUS"
				}
				for _, id := range it.benefits {
					alive[it.id()+":"+id] = it.status == "AUTHORIZED"
				}
				at := time.Date(2026, 1, 1, 6*it.number, 0, 0, 0, time.UTC).Format(time.RFC3339)
				page = append([]string{itemOf(it.id(), kind, status, at, cents, it.benefits...)}, page...)
			}
			fake.pages = [][]string{page}
			run()
			synced = unreadable < 0
			cancelled = cancelled && !synced

			rows, err := conn.Query(`SELECT external_id, balance FROM financial_accounts`)
			if err != nil {
				t.Fatal(err)
			}
			balances := map[string]*string{}
			for rows.Next() {
				var id string
				var balance *string
				if err := rows.Scan(&id, &balance); err != nil {
					t.Fatal(err)
				}
				balances[strings.TrimPrefix(id, "employee-1:")] = balance
			}
			rows.Close()
			sums, now := map[string]decimal.Decimal{}, map[string]string{}
			rows, err = conn.Query(`SELECT external_id, amount, provider_status FROM financial_transactions WHERE deleted_at IS NULL`)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next() {
				var id, amount, status string
				if err := rows.Scan(&id, &amount, &status); err != nil {
					t.Fatal(err)
				}
				if status == "POSTED" {
					now[id] = amount
				}
				if status == "PENDING" && synced && !alive[id] {
					t.Fatalf("seed %d step %d: %s is still pending", seed, step, id)
				}
				if status == "POSTED" || status == "PENDING" {
					benefit := id[strings.Index(id, ":")+1:]
					sums[benefit] = sums[benefit].Add(decimal.RequireFromString(amount))
				}
			}
			rows.Close()
			for id, amount := range settled {
				if now[id] != amount {
					t.Fatalf("seed %d step %d: settled %s went from %s to %q", seed, step, id, amount, now[id])
				}
			}
			settled = now
			for id, cents := range wallet {
				balance := balances[id]
				if balance == nil {
					if synced && !doubt {
						t.Fatalf("seed %d step %d: %s unknown for no reason", seed, step, id)
					}
					unknown++
					continue
				}
				if !synced {
					t.Fatalf("seed %d step %d: %s known despite an unreadable item", seed, step, id)
				}
				want := decimal.New(int64(cents), -2)
				if !decimal.RequireFromString(*balance).Equal(want) || (!dated && !sums[id].Equal(want)) {
					t.Fatalf("seed %d step %d: %s balance %s, movements %s, want %s", seed, step, id, *balance, sums[id], want)
				}
				known++
			}
		}
	}
	if known < 400 {
		t.Fatalf("only %d balances were known", known)
	}
	t.Logf("%d balances known and right, %d unknown", known, unknown)
}
