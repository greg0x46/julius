package syncsvc

import (
	"context"
	"log"
	"time"

	"github.com/google/uuid"

	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/pluggy"
	"github.com/greg0x46/julius/internal/settings"
	"github.com/greg0x46/julius/internal/transactions"
)

const (
	billMismatchCode   = "bill_total_mismatch"
	billUnreadableCode = "bill_total_unverifiable"
)

// checkLatestBill records when the account's newest bill does not match the
// purchases assigned to it, or cannot be compared with them. It changes no
// assignment: which bill a purchase is on is derived on read
// (transactions.CardDueDates.EntryDate), which falls back to the estimate for a
// bill that does not add up. It runs after the bills because both the links and
// the totals are current only then.
//
// A mismatch is recorded again only after the bill or one of its purchases
// changes or is removed, so repeated syncs do not repeat it. Older bills are left
// out: their purchases may predate the history the provider gives.
func (s *Service) checkLatestBill(ctx context.Context, accountID, externalAccountID string) error {
	dueDates, err := transactions.FetchCardDueDates(ctx, s.DB)
	if err != nil {
		return err
	}
	loc, err := settings.Location(ctx, s.DB)
	if err != nil {
		return err
	}
	mismatch, ok := dueDates.LatestBillMismatch(accountID, loc)
	if !ok {
		return nil
	}
	code := billMismatchCode
	if mismatch.Unreadable {
		code = billUnreadableCode
	}
	tx, err := s.beginOwnedTx(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
		INSERT INTO sync_failures (
			id, sync_run_id, raw_import_id, account_id, external_account_id, bill_id, external_bill_id,
			stage, error_code, safe_message, created_at
		)
		SELECT ?, ?, fb.current_raw_import_id, fb.account_id, ?, fb.id, fb.external_id, ?, ?, ?, ?
		FROM financial_bills fb
		WHERE fb.id = ? AND NOT EXISTS (
			SELECT 1 FROM sync_failures sf
			WHERE sf.bill_id = fb.id AND sf.error_code = ? AND sf.created_at >= ?)`,
		uuid.NewString(), s.SyncRunID, externalAccountID, string(pluggy.StageBills), code,
		SafeMessage(code), db.FormatTime(time.Now()), mismatch.BillID, code, db.FormatTime(mismatch.ChangedAt))
	if err != nil {
		return err
	}
	if recorded, err := result.RowsAffected(); err != nil {
		return err
	} else if recorded > 0 {
		log.Printf("%s run_id=%s account=%s bill=%s", code, s.SyncRunID, externalAccountID, mismatch.ExternalID)
	}
	return tx.Commit()
}
