package transactions

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/greg0x46/julius/internal/datasources"
	"github.com/greg0x46/julius/internal/db"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
)

// ErrAccountNotDeletable rejects accounts of automatic connections: the next
// sync would bring them back.
var ErrAccountNotDeletable = errors.New("account belongs to an automatic connection")

// ErrAccountDeletionBlocked means the owner must undo something first; see
// AccountDeletion.Blockers for what.
var ErrAccountDeletionBlocked = errors.New("account deletion blocked by links")

// Deletable reports whether the owner may delete an account or transaction of
// this origin and provider: what they typed or imported from a file.
func Deletable(origin, provider string) bool {
	return origin == "manual" || provider == datasources.ProviderFile
}

type DeletionBlockerKind string

const (
	// BlockerInvestmentLink is a movement reconciled with an investment operation.
	BlockerInvestmentLink DeletionBlockerKind = "investment_link"
	// BlockerInvestmentAccount is a custody account whose cash is this account.
	// Unlinking it silently would put that cash back into wealth.
	BlockerInvestmentAccount DeletionBlockerKind = "investment_account"
	// BlockerRecurringCommitment is a commitment expected on this account.
	BlockerRecurringCommitment DeletionBlockerKind = "recurring_commitment"
)

// DeletionBlocker names one record that keeps the account from being deleted.
type DeletionBlocker struct {
	Kind DeletionBlockerKind
	ID   string
	Name string
	// OccurredAt is set for BlockerInvestmentLink only.
	OccurredAt *time.Time
}

// AccountDeletion is what deleting an account removes and what prevents it.
type AccountDeletion struct {
	Name            string
	Transactions    int
	Adjustments     int
	Transfers       int
	PayableLinks    int
	Reconciliations int
	Blockers        []DeletionBlocker
}

// PlanAccountDeletion reads the effects of DeleteAccount without writing.
func PlanAccountDeletion(ctx context.Context, q Querier, id string) (AccountDeletion, error) {
	var plan AccountDeletion
	var origin string
	var provider, name sql.NullString
	err := q.QueryRowContext(ctx, `SELECT fa.origin, ds.provider, fa.name
		FROM financial_accounts fa LEFT JOIN data_sources ds ON ds.id = fa.source_id
		WHERE fa.id = ? AND fa.deleted_at IS NULL`, id).Scan(&origin, &provider, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return plan, ErrAccountNotFound
	}
	if err != nil {
		return plan, err
	}
	if !Deletable(origin, provider.String) {
		return plan, ErrAccountNotDeletable
	}
	plan.Name = name.String

	const live = `(SELECT id FROM financial_transactions WHERE account_id = ? AND deleted_at IS NULL)`
	for _, count := range []struct {
		into  *int
		query string
	}{
		{&plan.Transactions, `SELECT COUNT(*) FROM financial_transactions WHERE account_id = ? AND deleted_at IS NULL`},
		{&plan.Adjustments, `SELECT COUNT(*) FROM account_balance_adjustments WHERE account_id = ?`},
		{&plan.Transfers, `SELECT COUNT(DISTINCT transfer_id) FROM transfer_transaction_links WHERE transaction_id IN ` + live},
		{&plan.PayableLinks, `SELECT COUNT(*) FROM payable_transaction_links WHERE transaction_id IN ` + live},
		{&plan.Reconciliations, `SELECT COUNT(*) FROM scenario_realizations WHERE relation_type = 'reconciliation' AND transaction_id IN ` + live},
	} {
		if err := q.QueryRowContext(ctx, count.query, id).Scan(count.into); err != nil {
			return plan, err
		}
	}

	rows, err := q.QueryContext(ctx, `
		SELECT 'investment_link', ft.id, COALESCE(ft.description, ''), ft.occurred_at
		FROM financial_transactions ft
		WHERE ft.account_id = ? AND ft.deleted_at IS NULL
		  AND EXISTS (SELECT 1 FROM investment_reconciliations ir WHERE ir.financial_transaction_id = ft.id)
		ORDER BY ft.occurred_at, ft.id`, id)
	if plan.Blockers, err = appendBlockers(plan.Blockers, rows, err); err != nil {
		return plan, err
	}
	rows, err = q.QueryContext(ctx, `SELECT 'investment_account', id, name, NULL FROM investment_accounts
		WHERE financial_account_id = ? ORDER BY name, id`, id)
	if plan.Blockers, err = appendBlockers(plan.Blockers, rows, err); err != nil {
		return plan, err
	}
	rows, err = q.QueryContext(ctx, `SELECT 'recurring_commitment', s.id, s.name, NULL
		FROM scenario_recurring_schedules r JOIN scenarios s ON s.id = r.scenario_id
		WHERE r.account_id = ? ORDER BY s.name, s.id`, id)
	plan.Blockers, err = appendBlockers(plan.Blockers, rows, err)
	return plan, err
}

func appendBlockers(blockers []DeletionBlocker, rows *sql.Rows, err error) ([]DeletionBlocker, error) {
	if err != nil {
		return blockers, err
	}
	defer rows.Close()
	for rows.Next() {
		var b DeletionBlocker
		if err := rows.Scan(&b.Kind, dbtypes.ID(&b.ID), &b.Name, dbtypes.Time(&b.OccurredAt)); err != nil {
			return blockers, err
		}
		blockers = append(blockers, b)
	}
	return blockers, rows.Err()
}

// DeleteAccount soft-deletes an account together with its live movements,
// detaching each one as DeleteManual does. The caller owns the database
// transaction and must roll it back on error. With ErrAccountDeletionBlocked
// the returned plan names what blocks it.
//
// The account and the movements that go with it share one deleted_at, which is
// how categories.learnedCategoryFor tells them from movements the owner
// deleted one by one.
func DeleteAccount(ctx context.Context, q Querier, id string, onIgnored OnIgnoredHook) (AccountDeletion, error) {
	// Lock before planning: writers of movements take the same locks.
	if _, err := q.ExecContext(ctx, `UPDATE financial_accounts SET updated_at = updated_at WHERE id = ? AND deleted_at IS NULL`, id); err != nil {
		return AccountDeletion{}, err
	}
	if _, err := q.ExecContext(ctx, `UPDATE financial_transactions SET id = id WHERE account_id = ? AND deleted_at IS NULL`, id); err != nil {
		return AccountDeletion{}, err
	}
	plan, err := PlanAccountDeletion(ctx, q, id)
	if err != nil {
		return plan, err
	}
	if len(plan.Blockers) > 0 {
		return plan, ErrAccountDeletionBlocked
	}

	ids, err := liveTransactionIDs(ctx, q, id)
	if err != nil {
		return plan, err
	}
	for _, transactionID := range ids {
		if err := detachTransaction(ctx, q, transactionID, onIgnored); err != nil {
			return plan, err
		}
	}
	now := db.FormatTime(time.Now())
	if _, err := q.ExecContext(ctx, `UPDATE financial_transactions SET deleted_at = ? WHERE account_id = ? AND deleted_at IS NULL`, now, id); err != nil {
		return plan, err
	}
	_, err = q.ExecContext(ctx, `UPDATE financial_accounts SET deleted_at = ? WHERE id = ?`, now, id)
	return plan, err
}

func liveTransactionIDs(ctx context.Context, q Querier, accountID string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM financial_transactions WHERE account_id = ? AND deleted_at IS NULL ORDER BY id`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(dbtypes.ID(&id)); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
