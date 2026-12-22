package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/db/dbtest"
	"github.com/greg0x46/julius/internal/ledger"
	"github.com/greg0x46/julius/internal/transactions"
)

// waitForLock returns once some query of this database waits for a row lock.
// It fails if the operation finishes instead of waiting.
func (f deletionFixture) waitForLock(ctx context.Context, finished <-chan struct{}) {
	f.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-finished:
			f.Fatal("the operation did not wait for the account deletion")
		case <-ctx.Done():
			f.Fatal("the operation never reached the lock")
		case <-ticker.C:
			var waiting bool
			if err := f.conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
				f.Fatal(err)
			}
			if waiting {
				return
			}
		}
	}
}

// Whatever links to an account or its movements while the account is being
// deleted waits for the deletion and then finds nothing to link to.
func TestLinkingWaitsForConcurrentAccountDeletion(t *testing.T) {
	const day = "2026-09-07"
	for _, tc := range []struct {
		name    string
		problem string
		status  int
		left    string
		// prepare returns the request that races with the deletion.
		prepare func(f deletionFixture, account, movement string) func() *httptest.ResponseRecorder
	}{
		{"payable link", "payable-transaction-not-found", 404, `SELECT COUNT(*) FROM payable_transaction_links`,
			func(f deletionFixture, _, movement string) func() *httptest.ResponseRecorder {
				var payable struct {
					ID string `json:"id"`
				}
				f.decode(f.must(201, f.call(handleCreatePayable(f.conn), "POST", "/", "", `{"kind":"debt","name":"Empréstimo","total_amount":"200","initial_remaining_amount":"200"}`)), &payable)
				return func() *httptest.ResponseRecorder {
					return f.call(handleCreatePayableLink(f.conn), "POST", "/", payable.ID, `{"transaction_id":"`+movement+`"}`)
				}
			}},
		{"recurring occurrence", "transaction-not-found", 404, `SELECT COUNT(*) FROM scenario_realizations`,
			func(f deletionFixture, _, movement string) func() *httptest.ResponseRecorder {
				var commitment struct {
					ID string `json:"id"`
				}
				f.decode(f.must(201, f.call(handleCreateRecurringCommitment(f.conn), "POST", "/", "",
					`{"name":"Aluguel","kind":"expense","amount":"20","category_id":"`+f.expenseCategory("Casa")+`","cadence":"monthly","day_of_month":7,"start_date":"2026-09-01","is_active":true}`)), &commitment)
				return func() *httptest.ResponseRecorder {
					r := httptest.NewRequest(http.MethodPut, "/", strings.NewReader(`{"state":"linked","transaction_id":"`+movement+`"}`))
					r.SetPathValue("id", commitment.ID)
					r.SetPathValue("date", day)
					w := httptest.NewRecorder()
					handlePutRecurrenceReconciliation(f.conn)(w, r)
					return w
				}
			}},
		{"new investment account", "invalid-investment-input", 400, `SELECT COUNT(*) FROM investment_accounts`,
			func(f deletionFixture, account, _ string) func() *httptest.ResponseRecorder {
				return func() *httptest.ResponseRecorder {
					return f.call(handleCreateInvestmentAccount(f.conn), "POST", "/", "", `{"name":"Corretora","financial_account_id":"`+account+`"}`)
				}
			}},
		{"existing investment account", "invalid-investment-input", 400, `SELECT COUNT(*) FROM investment_accounts WHERE financial_account_id IS NOT NULL`,
			func(f deletionFixture, account, _ string) func() *httptest.ResponseRecorder {
				var custody struct {
					ID string `json:"id"`
				}
				f.decode(f.must(201, f.call(handleCreateInvestmentAccount(f.conn), "POST", "/", "", `{"name":"Corretora"}`)), &custody)
				return func() *httptest.ResponseRecorder {
					return f.call(handleUpdateInvestmentAccount(f.conn), "PATCH", "/", custody.ID, `{"financial_account_id":"`+account+`"}`)
				}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeletionFixture(t, dbtest.OpenPostgres(t))
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			account := f.manualAccount("Conta antiga", "0")
			movement := f.manualTransaction(account, "Aluguel", "-20", day)
			request := tc.prepare(f, account, movement)

			// The hook runs after the deletion took its locks.
			locked, release := make(chan struct{}), make(chan struct{})
			deleting := &ledger.Service{DB: f.conn, OnIgnored: func(ctx context.Context, q transactions.Querier, id string) error {
				close(locked)
				<-release
				return onIgnoredHook(ctx, q, id)
			}}
			deleted := make(chan error, 1)
			go func() {
				_, err := deleting.DeleteAccount(ctx, account)
				deleted <- err
			}()
			select {
			case <-locked:
			case err := <-deleted:
				t.Fatalf("deletion ended early: %v", err)
			}

			var response *httptest.ResponseRecorder
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				response = request()
			}()
			func() {
				defer close(release)
				f.waitForLock(ctx, finished)
			}()
			if err := <-deleted; err != nil {
				t.Fatalf("delete account: %v", err)
			}
			<-finished
			requireProblem(t, response, tc.status, tc.problem)
			if n := countWhere(t, f.conn, tc.left); n != 0 {
				t.Errorf("%d links to a deleted account survived", n)
			}
		})
	}
}

// Editing a movement takes the locks in the order of DeleteAccount, so the two
// queue instead of deadlocking.
func TestEditingAMovementDoesNotDeadlockAccountDeletion(t *testing.T) {
	f := newDeletionFixture(t, dbtest.OpenPostgres(t))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	account := f.manualAccount("Conta antiga", "0")
	movement := f.manualTransaction(account, "Aluguel", "-20", "2026-09-07")

	deleting, err := f.conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer deleting.Rollback()
	// The first lock of DeleteAccount, held while the edit arrives.
	if _, err := deleting.ExecContext(ctx, `UPDATE financial_accounts SET updated_at = updated_at WHERE id = ?`, account); err != nil {
		t.Fatal(err)
	}
	var edit error
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, edit = f.svc.UpdateManual(ctx, movement, transactions.ManualInput{
			AccountID: account, Description: "Aluguel editado", Amount: decimal.RequireFromString("-21"), OccurredAt: time.Now(),
		}, nil)
	}()
	f.waitForLock(ctx, finished)
	if _, err := transactions.DeleteAccount(ctx, deleting, account, onIgnoredHook); err != nil {
		t.Fatalf("delete account: %v", err)
	}
	if err := deleting.Commit(); err != nil {
		t.Fatal(err)
	}
	<-finished
	if edit != transactions.ErrTransactionNotFound {
		t.Fatalf("edit of a deleted movement: %v", edit)
	}
}
