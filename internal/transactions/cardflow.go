package transactions

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/categories"
	"github.com/greg0x46/julius/internal/dates"
	"github.com/greg0x46/julius/internal/db"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
)

// CardDueDates indexes financial_bills so a credit card transaction can be
// projected onto the calendar day its cost actually leaves the paying
// account: the bill's due_date, never its own occurred_at. Two lookup paths
// mirror Pluggy's own transaction metadata: an exact bill (via billId) and,
// failing that, an inferred date from the account's monthly cycle cadence.
type CardDueDates struct {
	byAccount map[string][]*cardBill // known bills per account, sorted by closesOn() ascending (due date as tiebreaker)
	byBillID  map[string]*cardBill   // accountID+"\x00"+billID (external or internal)
	// unbilled holds the synced purchases no known bill took, by transaction
	// id — see EntryDate.
	unbilled map[string]*cardPurchase
	// removed holds the ones the provider withdrew.
	removed []*cardPurchase
}

// cardBill is one known billing cycle: the day it closed (zero when the
// provider hasn't reported one) and the day it is due. The closing day is
// what decides which bill a purchase lands on — a purchase made after a
// bill closed is paid on the *next* cycle, even though that bill's due
// date is still ahead of it on the calendar.
type cardBill struct {
	closing time.Time
	due     time.Time

	// Set only for a bill the provider reported, never for a projected cycle.
	id, externalID string
	total          *decimal.Decimal
	// changedAt is the last change of the bill or of anything linked to it.
	changedAt time.Time
	// What is linked to the bill through billId: purchases net of refunds, bill
	// payments, and how many purchases. unreadable: a linked amount is missing
	// or in another currency, so the sum proves nothing.
	purchases, payments decimal.Decimal
	linked              int
	unreadable          bool
	// reconciled: the linked purchases explain the total, so nothing else is
	// in this bill.
	reconciled bool
}

func cardDueKey(accountID, billID string) string {
	return accountID + "\x00" + billID
}

// FetchCardDueDates loads every financial_bills row's due_date (and its
// closing_date when the provider reported one), keyed for both direct
// billId lookup and cadence inference — see ProjectedEntryDate.
func FetchCardDueDates(ctx context.Context, q Querier) (CardDueDates, error) {
	result := CardDueDates{
		byAccount: make(map[string][]*cardBill),
		byBillID:  make(map[string]*cardBill),
		unbilled:  make(map[string]*cardPurchase),
	}
	// Two steps: SQLite has one connection, so the first result set must be
	// closed before the second query.
	if err := result.loadBills(ctx, q); err != nil {
		return CardDueDates{}, err
	}
	if err := result.reconcileBills(ctx, q); err != nil {
		return CardDueDates{}, err
	}
	return result, nil
}

func (d *CardDueDates) loadBills(ctx context.Context, q Querier) error {
	rows, err := q.QueryContext(ctx, `SELECT account_id, id, external_id, due_date, closing_date, total_amount, updated_at FROM financial_bills WHERE due_date IS NOT NULL`)
	if err != nil {
		return fmt.Errorf("query card bill due dates: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var accountID, internalID, externalID string
		var dueDate, closingDate *time.Time
		var total *decimal.Decimal
		var updatedAt time.Time
		if err := rows.Scan(dbtypes.ID(&accountID), dbtypes.ID(&internalID), dbtypes.ID(&externalID), dbtypes.Date(&dueDate), dbtypes.Date(&closingDate), dbtypes.Decimal(&total), dbtypes.Time(&updatedAt)); err != nil {
			return err
		}
		if dueDate == nil {
			return fmt.Errorf("bill %q has no due_date", internalID)
		}
		bill := &cardBill{due: dates.Day(*dueDate), id: internalID, externalID: externalID, changedAt: updatedAt, total: total}
		if closingDate != nil {
			bill.closing = dates.Day(*closingDate)
		}
		d.byAccount[accountID] = append(d.byAccount[accountID], bill)
		// Pluggy's billId is the external id; the internal id is kept too so
		// locally-created/test data can be matched the same way.
		d.byBillID[cardDueKey(accountID, externalID)] = bill
		d.byBillID[cardDueKey(accountID, internalID)] = bill
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for accountID := range d.byAccount {
		bills := d.byAccount[accountID]
		// closesOn() ascending, not due ascending: cycleOpenOn
		// and mostRecentlyClosedOnOrBefore both walk this slice looking for a
		// closing-date boundary, and the two only coincide with due-date
		// order by the (normally true but unenforced) assumption that a
		// card's cycles never reorder between closing and falling due.
		// Sorting on closesOn() directly makes that a guarantee instead.
		sort.Slice(bills, func(i, j int) bool {
			if !bills[i].closesOn().Equal(bills[j].closesOn()) {
				return bills[i].closesOn().Before(bills[j].closesOn())
			}
			return bills[i].due.Before(bills[j].due)
		})
	}
	return nil
}

// hasBills reports whether accountID has any known bill to infer a cycle from.
func (d CardDueDates) hasBills(accountID string) bool { return len(d.byAccount[accountID]) > 0 }

// cardTransactionMetadata is the subset of Pluggy's credit_card_metadata
// this projection reads. billId identifies the closed bill a transaction
// was assigned to; billForecastDate ("YYYY-MM") is Pluggy's own guess at
// which future bill an installment will land on when no bill exists yet.
type cardTransactionMetadata struct {
	BillID           *string `json:"billId"`
	BillForecastDate *string `json:"billForecastDate"`
}

// ProjectedEntryDate returns the calendar day a credit-card transaction's
// cost should be projected onto, in priority order:
//  1. The due_date of the bill named by the transaction's own billId.
//  2. For anything but a bill-payment leg (see below), the due_date of the
//     bill matching its billForecastDate month, projecting the account's own
//     monthly cadence when that bill does not exist yet.
//  3. For anything but a bill-payment leg, the due date of the first bill
//     that had not closed yet when the transaction happened — projected the
//     same way past the last known bill — for a transaction with neither
//     field.
//  4. For a bill-payment leg only (isPaymentLeg — see
//     categories.IsCardPaymentTransaction), the due date of the bill that
//     had *already* closed by the time it posted (including estimated cycles
//     beyond the synced history), since a payment doesn't
//     accrue new debt on whichever cycle happens to be open — it
//     discharges whatever bill just closed. Falls back to case 3's cadence
//     inference only if no bill had closed yet at all.
//
// isPaymentLeg changes cases 2-4 because billForecastDate and the "still
// open" cadence inference both answer "which future bill will this add
// to", the right question for a purchase but the wrong one for a payment:
// real Pluggy data shows a "Pagamento recebido" transaction's
// billForecastDate pointing at whichever bill is next to close, not the
// one it actually settles, and case 3's "next open cycle" fallback lands
// it there too if billForecastDate doesn't resolve — both misdate a
// payment forward by a full cycle, decoupling it from the purchases it
// was meant to cancel out (see categories.CardPaymentCategoryID's own
// mechanism, which relies on the payment landing on the very same day as
// those purchases).
//
// occurredAt is only the fallback anchor — never itself the answer, since
// a card transaction's own date is exactly what this projection exists to
// correct.
func (d CardDueDates) ProjectedEntryDate(accountID string, occurredAt time.Time, cardMetadataRaw *string, isPaymentLeg bool) time.Time {
	if cardMetadataRaw != nil {
		var meta cardTransactionMetadata
		if err := json.Unmarshal([]byte(*cardMetadataRaw), &meta); err == nil {
			if meta.BillID != nil && *meta.BillID != "" {
				if bill, ok := d.byBillID[cardDueKey(accountID, *meta.BillID)]; ok {
					return bill.due
				}
			}
			if !isPaymentLeg {
				return d.estimate(accountID, dates.Day(occurredAt), meta.BillForecastDate).due
			}
		}
	}
	if isPaymentLeg {
		if due, ok := d.mostRecentlyClosedOnOrBefore(accountID, dates.Day(occurredAt)); ok {
			return due
		}
	}
	return d.cycleOpenOn(accountID, dates.Day(occurredAt)).due
}

// estimate is the bill a purchase is expected on while no bill claims it: the
// provider's forecast month, else the cycle open on the purchase day.
func (d CardDueDates) estimate(accountID string, day time.Time, forecast *string) placement {
	if forecast != nil {
		if cycle, ok := d.cycleForMonth(accountID, *forecast); ok {
			return placement{cardBill: cycle, turn: cycle}
		}
	}
	known, open := d.byAccount[accountID], d.cycleOpenOn(accountID, day)
	return placement{
		cardBill:      open,
		turn:          open,
		beforeHistory: len(known) > 0 && !day.After(dates.AddMonths(known[0].closesOn(), -1)),
	}
}

// mostRecentlyClosedOnOrBefore returns the due date of the last known or
// inferred bill that had already closed by `after` — the bill a payment made on that day
// is most likely settling, since bills are paid in the order they close.
// The second return value is false when no bill had closed by `after` at
// all (an unusually early payment, or no billing history yet), leaving the
// caller to fall back to ProjectedEntryDate's ordinary cadence inference.
func (d CardDueDates) mostRecentlyClosedOnOrBefore(accountID string, after time.Time) (time.Time, bool) {
	known := d.byAccount[accountID]
	var found time.Time
	ok := false
	for _, b := range known {
		if b.closesOn().After(after) {
			break // byAccount is closesOn()-ascending: everything past this one closes later still
		}
		found, ok = b.due, true
	}
	// Purchases already advance past synced history. Advance payments too,
	// stopping at the last closed cycle instead of the next open one. Without
	// an actual closing date, preserve the existing known-bill fallback.
	if len(known) > 0 {
		last := known[len(known)-1]
		if !last.closing.IsZero() && !last.closing.After(after) {
			dueDay, closingDay := last.due.Day(), last.closing.Day()
			next := *last
			for {
				next.closing = nextMonthOn(next.closing, closingDay)
				if next.closing.After(after) {
					break
				}
				next.due = nextMonthOn(next.due, dueDay)
				found, ok = next.due, true
			}
		}
	}
	return found, ok
}

// maxForecastMonths bounds how far past the known bills a forecast is followed,
// so a corrupt month cannot be walked to.
const maxForecastMonths = 120

// cycleForMonth returns the cycle due in the given "YYYY-MM" month: a known
// bill, or the projection of the cadence from the last known bill before it.
func (d CardDueDates) cycleForMonth(accountID, yearMonth string) (cardBill, bool) {
	month, err := time.Parse("2006-01", yearMonth)
	if err != nil {
		return cardBill{}, false
	}
	var cycle *cardBill
	for _, bill := range d.byAccount[accountID] {
		if bill.due.Format("2006-01") == yearMonth {
			return *bill, true
		}
		if bill.due.Before(month) {
			cycle = bill
		}
	}
	if cycle == nil {
		return cardBill{}, false
	}
	next := *cycle
	for range maxForecastMonths {
		next = d.cycleAfter(accountID, next)
		if !next.due.Before(month) {
			return next, next.due.Format("2006-01") == yearMonth
		}
	}
	return cardBill{}, false
}

// consecutive reports whether no bill is missing between two due dates. They
// are up to 45 days apart, or more when the due day changed from one month to the
// next.
func consecutive(due, next time.Time) bool {
	return next.Sub(due) <= 45*24*time.Hour || next.Format("2006-01") == nextMonthOn(due, 1).Format("2006-01")
}

// cycleAfter returns the cycle that follows: the next known bill, or a
// projection one month ahead on the last known bill's days (clamped to shorter
// months).
func (d CardDueDates) cycleAfter(accountID string, cycle cardBill) cardBill {
	known := d.byAccount[accountID]
	for _, bill := range known {
		if bill.due.After(cycle.due) {
			if consecutive(cycle.due, bill.due) {
				return *bill
			}
			break
		}
	}
	last := known[len(known)-1]
	next := cardBill{due: nextMonthOn(cycle.due, last.due.Day())}
	if !cycle.closing.IsZero() {
		day := cycle.closing.Day()
		if !last.closing.IsZero() {
			day = last.closing.Day()
		}
		next.closing = nextMonthOn(cycle.closing, day)
	}
	return next
}

// cycleOpenOn returns the first known bill that was still open on `after` —
// the cycle a purchase made that day lands on — or, past the known history,
// projects the cadence forward month by month (see cycleAfter), the same
// approach httpapi's inferredNextClosing uses for bill closing dates.
//
// A bill is "still open" on `after` when it closed on or after that day.
// Comparing against the closing date rather than the due date is what
// keeps a purchase made in the few days between a bill's closing and its
// due date off that already-closed bill: buying on the 9th when the bill
// closed on the 2nd and is due on the 10th is paid on the *next* cycle,
// and dating it to the 10th would project cash leaving on a bill that no
// longer accepts it — a day that is typically already in the past, so the
// cost silently drops out of a forward-looking projection.
//
// Bills the provider reported without a closing date fall back to the due
// date comparison, which is the best available approximation.
func (d CardDueDates) cycleOpenOn(accountID string, after time.Time) cardBill {
	known := d.byAccount[accountID]
	if len(known) == 0 {
		return cardBill{due: after}
	}
	// Start from the last bill closed before that day and step forward, so a
	// month whose bill is missing is projected instead of skipped.
	next := *known[0]
	for _, bill := range known {
		if !bill.closesOn().Before(after) {
			break
		}
		next = *bill
	}
	for next.closesOn().Before(after) {
		next = d.cycleAfter(accountID, next)
	}
	return next
}

// closesOn is the day this bill stopped accepting purchases: its closing
// date, or its due date when the provider reported no closing.
func (b cardBill) closesOn() time.Time {
	if b.closing.IsZero() {
		return b.due
	}
	return b.closing
}

// nextMonthOn advances date by one month, landing on day-of-month day
// (clamped to the month's actual length).
func nextMonthOn(date time.Time, day int) time.Time {
	nextMonth := time.Date(date.Year(), date.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	if maxDay := dates.DaysInMonth(nextMonth.Year(), nextMonth.Month()); day > maxDay {
		day = maxDay
	}
	return time.Date(nextMonth.Year(), nextMonth.Month(), day, 0, 0, 0, 0, time.UTC)
}

// CreditAccountIDs returns the set of financial_accounts.id whose
// account_type is CREDIT — a credit card's own transactions are debt
// incurred, not cash movement, and must be date-projected via
// ProjectedEntryDate rather than counted on their occurred_at.
func CreditAccountIDs(ctx context.Context, q Querier) (map[string]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT id FROM financial_accounts WHERE account_type = 'CREDIT'`)
	if err != nil {
		return nil, fmt.Errorf("query credit accounts: %w", err)
	}
	defer rows.Close()
	ids := make(map[string]bool)
	for rows.Next() {
		var id string
		if err := rows.Scan(dbtypes.ID(&id)); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// CardTransactionSignal bundles the two raw-provider signals
// ProjectedEntryDate needs per credit-card transaction: the Pluggy
// credit_card_metadata blob (for billId/billForecastDate) and IsPaymentLeg
// (see categories.IsCardPaymentTransaction, for the isPaymentLeg
// parameter). Bundled because both come off the same financial_transactions
// row, so CardTransactionSignals loads them in one query instead of two.
type CardTransactionSignal struct {
	Metadata     *string
	IsPaymentLeg bool
}

// CardTransactionSignals batch-loads CardTransactionSignal for the given
// transaction ids, for accounts whose transactions need ProjectedEntryDate.
// Reads the raw provider fields directly rather than a category decision,
// so IsPaymentLeg works immediately for a freshly synced transaction with
// no category yet.
func CardTransactionSignals(ctx context.Context, q Querier, transactionIDs []string) (map[string]CardTransactionSignal, error) {
	result := make(map[string]CardTransactionSignal, len(transactionIDs))
	if len(transactionIDs) == 0 {
		return result, nil
	}
	in, args := db.InClause(transactionIDs)
	query := `SELECT id, credit_card_metadata, movement_type, source_category, source_category_id, operation_type_additional_info
		FROM financial_transactions WHERE id IN (` + in + `)`
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query credit card transaction signals: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var metadata, movementType, sourceCategory, sourceCategoryID, additionalInfo sql.NullString
		if err := rows.Scan(dbtypes.ID(&id), &metadata, &movementType, &sourceCategory, dbtypes.ID(&sourceCategoryID), &additionalInfo); err != nil {
			return nil, err
		}
		signal := CardTransactionSignal{
			IsPaymentLeg: categories.IsCardPaymentTransaction(movementType.String, sourceCategory.String, sourceCategoryID.String, additionalInfo.String),
		}
		if metadata.Valid {
			value := metadata.String
			signal.Metadata = &value
		}
		result[id] = signal
	}
	return result, rows.Err()
}
