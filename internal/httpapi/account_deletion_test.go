package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/greg0x46/julius/internal/categories"
	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/db/dbtest"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
	"github.com/greg0x46/julius/internal/ledger"
	"github.com/greg0x46/julius/internal/transactions"
)

// deletionFixture drives the handlers with synthetic data only.
type deletionFixture struct {
	*testing.T
	conn *sql.DB
	svc  *ledger.Service
}

func newDeletionFixture(t *testing.T, conn *sql.DB) deletionFixture {
	return deletionFixture{T: t, conn: conn, svc: &ledger.Service{DB: conn, OnIgnored: onIgnoredHook}}
}

func (f deletionFixture) call(handler http.HandlerFunc, method, target, id, body string) *httptest.ResponseRecorder {
	f.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func (f deletionFixture) must(status int, w *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	f.Helper()
	if w.Code != status {
		f.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	return w
}

func (f deletionFixture) decode(w *httptest.ResponseRecorder, into any) {
	f.Helper()
	if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
		f.Fatalf("decode %s: %v", w.Body.String(), err)
	}
}

func (f deletionFixture) exec(query string, args ...any) {
	f.Helper()
	if _, err := f.conn.Exec(query, args...); err != nil {
		f.Fatalf("exec %q: %v", query, err)
	}
}

func (f deletionFixture) manualAccount(name, opening string) string {
	f.Helper()
	w := f.must(201, f.call(handleWriteManualAccount(f.conn, true), "POST", "/api/accounts", "", `{"name":"`+name+`","opening_balance":"`+opening+`"}`))
	var d accountDTO
	f.decode(w, &d)
	if !d.Deletable {
		f.Fatalf("manual account must be deletable: %+v", d)
	}
	return d.ID
}

func (f deletionFixture) manualTransaction(accountID, description, amount, day string) string {
	f.Helper()
	w := f.must(201, f.call(handleCreateManualTransaction(f.svc), "POST", "/api/transactions", "",
		`{"account_id":"`+accountID+`","description":"`+description+`","amount":"`+amount+`","occurred_at":"`+day+`"}`))
	var d struct {
		ID string `json:"id"`
	}
	f.decode(w, &d)
	return d.ID
}

func (f deletionFixture) transactionID(accountID, description string) string {
	f.Helper()
	var id string
	if err := f.conn.QueryRow(`SELECT id FROM financial_transactions WHERE account_id = ? AND description = ?`, accountID, description).Scan(dbtypes.ID(&id)); err != nil {
		f.Fatal(err)
	}
	return id
}

func (f deletionFixture) deleteAccount(id string) *httptest.ResponseRecorder {
	f.Helper()
	return f.call(handleDeleteAccount(f.svc), "DELETE", "/api/accounts/"+id, id, "")
}

func (f deletionFixture) deleteTransaction(id string) *httptest.ResponseRecorder {
	f.Helper()
	return f.call(handleDeleteManualTransaction(f.svc), "DELETE", "/api/transactions/"+id, id, "")
}

func (f deletionFixture) deletionPlan(id string) accountDeletionDTO {
	f.Helper()
	var plan accountDeletionDTO
	f.decode(f.must(200, f.call(handleGetAccountDeletion(f.conn), "GET", "/", id, "")), &plan)
	return plan
}

// category returns the category and decision origin of a transaction.
func (f deletionFixture) category(id string) (categoryID, origin string) {
	f.Helper()
	err := f.conn.QueryRow(`SELECT category_id, origin FROM transaction_category_decisions WHERE transaction_id = ?`, id).Scan(dbtypes.ID(&categoryID), &origin)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		f.Fatal(err)
	}
	return categoryID, origin
}

func (f deletionFixture) expenseCategory(name string) string {
	f.Helper()
	c, err := categories.Create(context.Background(), f.conn, name, "expense", "ellipsis", "#6c757d")
	if err != nil {
		f.Fatal(err)
	}
	return c.ID
}

// readClock matches the fields that carry the time of the read itself.
var readClock = regexp.MustCompile(`"(fetched_at|confirmed_at)":"[^"]*"`)

// views reads every surface an account can appear on.
func (f deletionFixture) views() map[string]string {
	f.Helper()
	today := time.Now().UTC().Format(dateOnlyLayout)
	read := map[string]*httptest.ResponseRecorder{
		"accounts":           f.call(handleListAccounts(f.conn), "GET", "/", "", ""),
		"statement accounts": f.call(handleStatementAccounts(f.conn), "GET", "/", "", ""),
		"statement history":  f.call(handleStatementHistory(f.conn), "GET", "/", "", ""),
		"transactions":       f.call(handleQueryTransactions(f.conn), "POST", "/", "", `{"timezone":"UTC","group_by":"none","page":1,"page_size":50,"filters":{}}`),
		"categories":         f.call(handleCategoryBreakdown(f.conn), "GET", "/?period=all&classification=outflow", "", ""),
		"net worth":          f.call(handleGetNetWorth(f.conn), "GET", "/", "", ""),
		"timeline":           f.call(handleGetTimeline(f.conn), "GET", "/?reference_date="+today+"&from=2026-09-01&to="+today, "", ""),
		"timeline range":     f.call(handleGetTimelineDataRange(f.conn), "GET", "/", "", ""),
		"rule options":       f.call(handleListConditionOptions(f.conn), "GET", "/", "", ""),
	}
	out := map[string]string{}
	for name, w := range read {
		out[name] = readClock.ReplaceAllString(f.must(200, w).Body.String(), "")
	}
	return out
}

func TestDeletedAccountsLeaveEveryViewAndHistory(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newDeletionFixture(t, conn)
		kept := f.manualAccount("Conta mantida", "1000")
		f.manualTransaction(kept, "Mercado", "-40.10", "2026-09-20")
		before := f.views()

		// An adjustment and an opening balance reach wealth on their own paths.
		manual := f.manualAccount("Conta antiga", "300")
		f.manualTransaction(manual, "Salário", "200", "2026-09-02")
		f.must(200, f.call(handleAdjustManualAccount(conn), "POST", "/", manual, `{"amount":"-7.25","description":"Correção"}`))
		file, _ := importStatementFile(t, conn, flashFile(rowCafe, rowDeposit), map[string]string{"new_account_name": "Cartão antigo"})
		during := f.views()
		for name := range before {
			if before[name] == during[name] {
				t.Errorf("%s: the accounts never showed up, so this proves nothing", name)
			}
		}

		plan := f.deletionPlan(manual)
		if plan.Name != "Conta antiga" || plan.Transactions != 1 || plan.Adjustments != 1 || len(plan.Blockers) != 0 {
			t.Fatalf("manual plan: %+v", plan)
		}
		if plan = f.deletionPlan(file); plan.Name != "Cartão antigo" || plan.Transactions != 2 {
			t.Fatalf("file plan: %+v", plan)
		}
		for _, id := range []string{manual, file} {
			f.must(204, f.deleteAccount(id))
		}

		after := f.views()
		for name := range before {
			if before[name] != after[name] {
				t.Errorf("%s changed:\nbefore %s\nafter  %s", name, before[name], after[name])
			}
		}
		for _, id := range []string{manual, file} {
			requireProblem(t, f.call(handleGetAccount(conn), "GET", "/", id, ""), 404, "account-not-found")
			requireProblem(t, f.call(handleGetAccountDeletion(conn), "GET", "/", id, ""), 404, "account-not-found")
			requireProblem(t, f.deleteAccount(id), 404, "account-not-found")
			requireProblem(t, f.call(handleCreateManualTransaction(f.svc), "POST", "/", "",
				`{"account_id":"`+id+`","description":"Tarde","amount":"-1","occurred_at":"2026-09-21"}`), 404, "account-not-found")
		}
		requireProblem(t, f.call(handleWriteManualAccount(conn, false), "PUT", "/", manual, `{"name":"Volta","opening_balance":"300"}`), 404, "account-not-found")
		requireProblem(t, f.call(handleAdjustManualAccount(conn), "POST", "/", manual, `{"amount":"1","description":"Tarde"}`), 404, "account-not-found")
		requireProblem(t, f.call(handleCreateRecurringCommitment(conn), "POST", "/", "",
			`{"name":"Aluguel","kind":"expense","amount":"10","category_id":"`+f.expenseCategory("Moradia")+`","account_id":"`+manual+`","cadence":"monthly","day_of_month":5,"start_date":"2026-09-01","is_active":true}`), 422, "invalid-recurring-commitment")
	})
}

func TestDeleteAccountRejectsAutomaticConnections(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newDeletionFixture(t, conn)
		insertPluggyStatementRow(t, conn, "Compra", "-5", cafeOccurredAt)
		for _, provider := range []string{"pluggy", "flash"} {
			f.exec(`UPDATE data_sources SET provider = ?`, provider)
			var account, transaction string
			if err := conn.QueryRow(`SELECT account_id, id FROM financial_transactions`).Scan(dbtypes.ID(&account), dbtypes.ID(&transaction)); err != nil {
				t.Fatal(err)
			}
			var d accountDTO
			f.decode(f.must(200, f.call(handleGetAccount(conn), "GET", "/", account, "")), &d)
			if d.Deletable {
				t.Errorf("%s account offered for deletion", provider)
			}
			requireProblem(t, f.call(handleGetAccountDeletion(conn), "GET", "/", account, ""), 409, "account-not-deletable")
			requireProblem(t, f.deleteAccount(account), 409, "account-not-deletable")
			requireProblem(t, f.deleteTransaction(transaction), 409, "transaction-not-manual")
		}
		if n := countWhere(t, conn, `SELECT COUNT(*) FROM financial_transactions WHERE deleted_at IS NOT NULL`); n != 0 {
			t.Errorf("%d synced rows deleted", n)
		}
	})
}

func TestDeleteAccountDetachesLinksAndKeepsTheOtherLeg(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newDeletionFixture(t, conn)
		category := f.expenseCategory("Moradia")
		kept, old := f.manualAccount("Conta mantida", "100"), f.manualAccount("Conta antiga", "100")
		out, in := f.manualTransaction(old, "Envio", "-30", "2026-09-05"), f.manualTransaction(kept, "Recebimento", "30", "2026-09-05")
		f.must(201, f.call(handleCreateTransfer(f.svc), "POST", "/", "", `{"source_transaction_id":"`+out+`","destination_transaction_id":"`+in+`"}`))

		paid := f.manualTransaction(old, "Parcela", "-50", "2026-09-06")
		var payable struct {
			ID string `json:"id"`
		}
		f.decode(f.must(201, f.call(handleCreatePayable(conn), "POST", "/", "", `{"kind":"debt","name":"Empréstimo","total_amount":"200","initial_remaining_amount":"200"}`)), &payable)
		f.must(201, f.call(handleCreatePayableLink(conn), "POST", "/", payable.ID, `{"transaction_id":"`+paid+`"}`))

		// The commitment names no account, so it does not block; only its
		// occurrence was reconciled with a movement of the old account.
		rent := f.manualTransaction(old, "Aluguel", "-20", "2026-09-07")
		var commitment struct {
			ID string `json:"id"`
		}
		f.decode(f.must(201, f.call(handleCreateRecurringCommitment(conn), "POST", "/", "",
			`{"name":"Aluguel","kind":"expense","amount":"20","category_id":"`+category+`","cadence":"monthly","day_of_month":7,"start_date":"2026-09-01","is_active":true}`)), &commitment)
		r := httptest.NewRequest("PUT", "/", strings.NewReader(`{"state":"linked","transaction_id":"`+rent+`"}`))
		r.SetPathValue("id", commitment.ID)
		r.SetPathValue("date", "2026-09-07")
		w := httptest.NewRecorder()
		handlePutRecurrenceReconciliation(conn)(w, r)
		f.must(200, w)

		plan := f.deletionPlan(old)
		if plan.Transactions != 3 || plan.Transfers != 1 || plan.PayableLinks != 1 || plan.Reconciliations != 1 || len(plan.Blockers) != 0 {
			t.Fatalf("plan: %+v", plan)
		}

		// A failure on the last movement undoes everything done before it.
		calls := 0
		failing := &ledger.Service{DB: conn, OnIgnored: func(ctx context.Context, q transactions.Querier, id string) error {
			if calls++; calls == 3 {
				return errors.New("synthetic failure")
			}
			return onIgnoredHook(ctx, q, id)
		}}
		requireProblem(t, f.call(handleDeleteAccount(failing), "DELETE", "/", old, ""), 503, "accounts-unavailable")
		if again := f.deletionPlan(old); again.Transactions != 3 || again.Transfers != 1 || again.PayableLinks != 1 || again.Reconciliations != 1 {
			t.Fatalf("partial deletion survived: %+v", again)
		}

		f.must(204, f.deleteAccount(old))
		for _, table := range []string{"transfer_links", "transfer_transaction_links", "payable_transaction_links", "scenario_realizations"} {
			if n := countWhere(t, conn, `SELECT COUNT(*) FROM `+table); n != 0 {
				t.Errorf("%s kept %d rows", table, n)
			}
		}
		item, found, err := transactions.GetItem(context.Background(), conn, in)
		if err != nil || !found {
			t.Fatalf("other leg: found=%v err=%v", found, err)
		}
		if !item.TotalsEligibility.Included {
			t.Errorf("other leg must count again: %+v", item.TotalsEligibility)
		}
	})
}

func TestDeleteAccountNamesWhatBlocksIt(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newDeletionFixture(t, conn)
		category := f.expenseCategory("Moradia")
		id := f.manualAccount("Conta antiga", "0")
		funding := f.manualTransaction(id, "Aporte", "-100", "2026-09-10")
		var custody struct {
			ID string `json:"id"`
		}
		f.decode(f.must(201, f.call(handleCreateInvestmentAccount(conn), "POST", "/", "", `{"name":"Corretora","financial_account_id":"`+id+`"}`)), &custody)
		var commitment struct {
			ID string `json:"id"`
		}
		f.decode(f.must(201, f.call(handleCreateRecurringCommitment(conn), "POST", "/", "",
			`{"name":"Academia","kind":"expense","amount":"20","category_id":"`+category+`","account_id":"`+id+`","cadence":"monthly","day_of_month":7,"start_date":"2026-09-01","is_active":true}`)), &commitment)
		now := db.FormatTime(time.Now())
		operation, link := "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
		f.exec(`INSERT INTO investment_operations (id,account_id,kind,occurred_on,amount,created_at,updated_at) VALUES (?,?,'deposit','2026-09-10','100',?,?)`, operation, custody.ID, now, now)
		f.exec(`INSERT INTO investment_reconciliations (id,operation_id,financial_transaction_id,amount,created_at) VALUES (?,?,?,'100',?)`, link, operation, funding, now)

		plan := f.deletionPlan(id)
		if len(plan.Blockers) != 3 || plan.Blockers[0].ID != funding || plan.Blockers[1].ID != custody.ID || plan.Blockers[2].ID != commitment.ID {
			t.Fatalf("blockers: %+v", plan.Blockers)
		}
		detail := requireProblem(t, f.deleteAccount(id), 409, "account-deletion-blocked").Detail
		for _, want := range []string{"Aporte (10/09/2026)", "Corretora", "Academia"} {
			if !strings.Contains(detail, want) {
				t.Errorf("detail %q does not name %q", detail, want)
			}
		}
		if n := countWhere(t, conn, `SELECT COUNT(*) FROM financial_transactions WHERE deleted_at IS NOT NULL`); n != 0 {
			t.Fatal("a blocked deletion deleted movements")
		}

		f.exec(`DELETE FROM investment_reconciliations WHERE id = ?`, link)
		f.exec(`UPDATE investment_accounts SET financial_account_id = NULL WHERE id = ?`, custody.ID)
		f.must(204, f.call(handleDeleteRecurringCommitment(conn), "DELETE", "/", commitment.ID, ""))
		f.must(204, f.deleteAccount(id))
		requireProblem(t, f.call(handleCreateInvestmentAccount(conn), "POST", "/", "", `{"name":"Outra","financial_account_id":"`+id+`"}`), 400, "invalid-investment-input")
	})
}

func TestReimportAfterDeletingAFileTransaction(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newDeletionFixture(t, conn)
		file := flashFile(rowCafe, rowDeposit)
		id, _ := importStatementFile(t, conn, file, map[string]string{"new_account_name": "Cartão"})
		cafe := f.transactionID(id, "Café")
		requireProblem(t, f.call(handleUpdateManualTransaction(f.svc), "PUT", "/", cafe,
			`{"account_id":"`+id+`","description":"Outro","amount":"-1","occurred_at":"2026-09-09"}`), 409, "transaction-not-manual")
		category := f.expenseCategory("Lanches")
		f.must(200, f.call(handleSetTransactionCategory(conn), "PUT", "/", cafe, `{"category_id":"`+category+`"}`))

		stale := previewStatementFile(t, conn, file, map[string]string{"account_id": id})
		f.must(204, f.deleteTransaction(cafe))
		requireProblem(t, f.deleteTransaction(cafe), 404, "transaction-not-found")
		var d accountDTO
		f.decode(f.must(200, f.call(handleGetAccount(conn), "GET", "/", id, "")), &d)
		if d.Balance == nil || *d.Balance != "90" && *d.Balance != "90.00" {
			t.Errorf("the statement balance must stay: %v", d.Balance)
		}

		// The preview says why the row is skipped, and one taken before the
		// deletion no longer confirms.
		requireProblem(t, confirmStatementFile(t, conn, file, stale, map[string]string{"account_id": id}), 409, "preview-changed")
		if p := previewStatementFile(t, conn, file, map[string]string{"account_id": id}); p.Counts.New != 0 || p.Counts.Duplicate != 2 || !p.hasWarning(warnDeleted) {
			t.Fatalf("preview: %+v", p)
		}
		if _, counts := importStatementFile(t, conn, file, map[string]string{"account_id": id}); counts.New != 0 || counts.Duplicate != 2 {
			t.Fatalf("reimport: %+v", counts)
		}
		if n := countWhere(t, conn, `SELECT COUNT(*) FROM financial_transactions WHERE deleted_at IS NULL`); n != 1 {
			t.Fatalf("%d live rows, want the deposit only", n)
		}

		// The same movement with another balance asks, and says it was deleted.
		other := flashFile(`09/09/2026,12:00,Café,"-R$ 10,00",Cartão,"R$ 80,00"`)
		p := previewStatementFile(t, conn, other, map[string]string{"account_id": id})
		if p.Counts.Ambiguous != 1 || len(p.Conflicts) != 1 {
			t.Fatalf("changed balance: %+v", p)
		}
		for _, conflict := range p.Conflicts {
			if !conflict.Deleted || conflict.ID != cafe {
				t.Errorf("conflict: %+v", conflict)
			}
		}

		// A row deleted on its own no longer teaches its category.
		if _, origin := f.category(f.manualTransaction(id, "Café", "-10", "2026-09-22")); origin != "" {
			t.Errorf("learned from a deleted row: %q", origin)
		}
	})
}

func TestReimportAfterDeletingTheAccountStartsOverWithItsCategories(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		f := newDeletionFixture(t, conn)
		file := flashFile(rowCafe, rowDeposit)
		old, _ := importStatementFile(t, conn, file, map[string]string{"new_account_name": "Cartão"})
		category := f.expenseCategory("Lanches")
		f.must(200, f.call(handleSetTransactionCategory(conn), "PUT", "/", f.transactionID(old, "Café"), `{"category_id":"`+category+`"}`))
		// Deleted before the account, so it is the owner's own retraction.
		deposit := f.transactionID(old, "Depósito")
		f.must(200, f.call(handleSetTransactionCategory(conn), "PUT", "/", deposit, `{"category_id":"`+category+`"}`))
		f.must(204, f.deleteTransaction(deposit))
		f.must(204, f.deleteAccount(old))

		requireProblem(t, uploadStatement(t, handleStatementPreview(conn), file, map[string]string{"account_id": old}), 422, "invalid-account")
		fresh, counts := importStatementFile(t, conn, file, map[string]string{"new_account_name": "Cartão"})
		if fresh == old || counts.New != 2 {
			t.Fatalf("new account: %s %+v", fresh, counts)
		}
		if got, origin := f.category(f.transactionID(fresh, "Café")); got != category || origin != "learned" {
			t.Errorf("Café: category %q origin %q, want the one taught on the deleted account", got, origin)
		}
		if _, origin := f.category(f.transactionID(fresh, "Depósito")); origin != "" {
			t.Errorf("Depósito learned from a row deleted on its own: %q", origin)
		}
	})
}
