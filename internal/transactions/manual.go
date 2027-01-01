package transactions

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/db"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
	"github.com/greg0x46/julius/internal/money"
)

// ErrAccountNotFound also covers archived accounts, which reject new movements.
var ErrAccountNotFound = errors.New("account not found")
var ErrAccountArchived = errors.New("account archived")

// ErrNotManual is returned by UpdateManual when transactionID names a row the
// user did not type, and by DeleteManual when an automatic connection brought
// it: the provider is the source of truth for that row, and a sync would
// restore it. File-imported rows can be deleted, not edited (see Deletable).
var ErrNotManual = errors.New("transaction is not manual")

var ErrInvestmentLinked = errors.New("transaction has investment reconciliations")

func requireNoInvestmentLinks(ctx context.Context, q Querier, id string) error {
	var linked bool
	if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM investment_reconciliations WHERE financial_transaction_id = ?)`, id).Scan(dbtypes.Bool(&linked)); err != nil {
		return err
	}
	if linked {
		return ErrInvestmentLinked
	}
	return nil
}

// ManualInput is what the user supplies to author a lançamento by hand.
// Amount is already signed — positive for money coming in (CREDIT),
// negative for money going out (DEBIT) — mirroring how amount/movement_type
// already relate for a synced row; callers reject a zero amount before it
// reaches here (the HTTP handlers validate it before calling ledger.Service), since money.Eligibility
// would just report it as ReasonZeroValue.
type ManualInput struct {
	AccountID   string
	Description string
	Amount      decimal.Decimal
	OccurredAt  time.Time
}

// CreateManual inserts a new origin='manual' financial_transactions row:
// same entity as a synced row, minus every column that only means something
// for one (source_id/external_id/current_raw_import_id/normalized_hash stay
// NULL — see the CHECK constraint the manual_transactions migration adds).
// provider_status is hardcoded to POSTED: there is no "pending" for
// something the user is asserting already happened. Returns the new row's
// id; the caller (ledger.Service) is responsible for running automation and any
// explicit category choice afterward, exactly like a sync does for its own
// insert — this function only owns the base row.
func CreateManual(ctx context.Context, conn Querier, in ManualInput) (string, error) {
	if err := LockAccount(ctx, conn, in.AccountID); err != nil {
		return "", err
	}
	var currencyCode sql.NullString
	err := conn.QueryRowContext(ctx,
		`SELECT currency_code FROM financial_accounts WHERE id = ?`, in.AccountID,
	).Scan(&currencyCode)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrAccountNotFound
	}
	if err != nil {
		return "", err
	}

	movementType := "CREDIT"
	if in.Amount.IsNegative() {
		movementType = "DEBIT"
	}
	amount := money.CanonicalDecimal(in.Amount)

	id := uuid.NewString()
	now := db.FormatTime(time.Now())
	_, err = conn.ExecContext(ctx, `
		INSERT INTO financial_transactions (
			id, account_id, description, amount, amount_in_account_currency,
			currency_code, occurred_at, provider_status, movement_type,
			origin, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 'POSTED', ?, 'manual', ?, ?)`,
		id, in.AccountID, in.Description, amount, amount,
		currencyCode, db.FormatTime(in.OccurredAt), movementType, now, now,
	)
	if err != nil {
		return "", err
	}
	return id, nil
}

// transactionSource loads who a live transaction comes from; provider is empty
// for a manual one.
func transactionSource(ctx context.Context, q Querier, transactionID string) (origin, provider string, err error) {
	err = q.QueryRowContext(ctx, `SELECT ft.origin, COALESCE(ds.provider, '')
		FROM financial_transactions ft LEFT JOIN data_sources ds ON ds.id = ft.source_id
		WHERE ft.id = ? AND ft.deleted_at IS NULL`, transactionID,
	).Scan(&origin, &provider)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrTransactionNotFound
	}
	return origin, provider, err
}

// UpdateManual overwrites a manual lançamento's core fields — account,
// description, signed amount, date. Category and inclusion keep going
// through their own existing endpoints (categories.AssignManual,
// SetInclusion), which are already agnostic of origin and need no change.
func UpdateManual(ctx context.Context, conn Querier, transactionID string, in ManualInput) error {
	if dbConn, ok := conn.(*sql.DB); ok {
		tx, err := dbConn.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := UpdateManual(ctx, tx, transactionID, in); err != nil {
			return err
		}
		return tx.Commit()
	}
	// Account before transaction, the order DeleteAccount locks them in. The
	// account's own error waits: what is wrong with the transaction comes first.
	accountErr := LockAccount(ctx, conn, in.AccountID)
	if accountErr != nil && !errors.Is(accountErr, ErrAccountNotFound) && !errors.Is(accountErr, ErrAccountArchived) {
		return accountErr
	}
	if err := LockTransaction(ctx, conn, transactionID); err != nil {
		return err
	}
	origin, _, err := transactionSource(ctx, conn, transactionID)
	if err != nil {
		return err
	}
	if origin != "manual" {
		return ErrNotManual
	}
	if err := RequireNoTransferLink(ctx, conn, transactionID); err != nil {
		return err
	}
	if err := requireNoInvestmentLinks(ctx, conn, transactionID); err != nil {
		return err
	}
	if accountErr != nil {
		return accountErr
	}
	var currencyCode sql.NullString
	err = conn.QueryRowContext(ctx,
		`SELECT currency_code FROM financial_accounts WHERE id = ?`, in.AccountID,
	).Scan(&currencyCode)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrAccountNotFound
	}
	if err != nil {
		return err
	}

	movementType := "CREDIT"
	if in.Amount.IsNegative() {
		movementType = "DEBIT"
	}
	amount := money.CanonicalDecimal(in.Amount)

	_, err = conn.ExecContext(ctx, `
		UPDATE financial_transactions SET
			account_id = ?, description = ?, amount = ?, amount_in_account_currency = ?,
			currency_code = ?, occurred_at = ?, movement_type = ?, updated_at = ?
		WHERE id = ? AND origin = 'manual'`,
		in.AccountID, in.Description, amount, amount,
		currencyCode, db.FormatTime(in.OccurredAt), movementType, db.FormatTime(time.Now()),
		transactionID,
	)
	return err
}

// DeleteManual removes a manual or file-imported lançamento from every view this package
// serves (the ledger, totals, GetItem — see viewSelect's deleted_at filter),
// by marking it deleted rather than physically removing the row.
//
// A hard DELETE is not available here: transaction_category_events and
// transaction_inclusion_events are append-only (their reject_delete
// triggers) and RESTRICT deleting the financial_transactions row they point
// at, so a manual row that was ever categorized or ignored/restored —
// essentially every one worth keeping — could never be hard-deleted. Soft
// deletion sidesteps that entirely: nothing about the row's history needs to
// change, it just stops matching viewSelect's WHERE.
//
// A file-imported row keeps its identity, so importing the file again reports
// it as a duplicate instead of bringing it back. Its account balance is the
// statement's and does not change.
//
// onIgnored runs first, inside the same transaction, to detach whatever a
// real inclusion change would detach (payable links, recurring
// reconciliations — see ledger.OnIgnored) — a soft-deleted transaction
// must not keep counting toward a payable's settled amount or a recurring
// commitment's occurrence.
func DeleteManual(ctx context.Context, conn *sql.DB, transactionID string, onIgnored OnIgnoredHook) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := DeleteManualWithQuerier(ctx, tx, transactionID, onIgnored); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteManualWithQuerier participates in the caller's transaction.
func DeleteManualWithQuerier(ctx context.Context, q Querier, transactionID string, onIgnored OnIgnoredHook) error {
	if _, err := q.ExecContext(ctx, `UPDATE financial_transactions SET id = id WHERE id = ?`, transactionID); err != nil {
		return err
	}
	origin, provider, err := transactionSource(ctx, q, transactionID)
	if err != nil {
		return err
	}
	if !Deletable(origin, provider) {
		return ErrNotManual
	}
	if err := requireNoInvestmentLinks(ctx, q, transactionID); err != nil {
		return err
	}
	if err := detachTransaction(ctx, q, transactionID, onIgnored); err != nil {
		return err
	}
	_, err = q.ExecContext(ctx,
		`UPDATE financial_transactions SET deleted_at = ? WHERE id = ?`,
		db.FormatTime(time.Now()), transactionID,
	)
	return err
}

// detachTransaction undoes what a movement about to be deleted is linked to.
// Investment links are the caller's to refuse first.
func detachTransaction(ctx context.Context, q Querier, transactionID string, onIgnored OnIgnoredHook) error {
	if err := UnlinkTransferForTransaction(ctx, q, transactionID); err != nil {
		return err
	}
	if onIgnored == nil {
		return nil
	}
	return onIgnored(ctx, q, transactionID)
}
