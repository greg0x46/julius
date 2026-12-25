package transactions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/categories"
	"github.com/greg0x46/julius/internal/dates"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
	"github.com/greg0x46/julius/internal/money"
)

// billTolerance absorbs the provider's truncated totals (999.9999 for a bill
// of 1000).
var billTolerance = decimal.New(1, -2)

const (
	// lateDays is how long before the closing a purchase may be made and still
	// miss the bill, because it settled after it.
	lateDays = 10
	// closingToDueDays estimates the closing of a bill reported without one.
	closingToDueDays = 7
	// purchaseDateSlack absorbs issuers that shift the date of an installment
	// by a day or two (time zone, weekend).
	purchaseDateSlack = 3 * 24 * time.Hour
)

// cardPurchase is a synced card entry other than a bill payment.
type cardPurchase struct {
	accountID   string
	occurredAt  time.Time
	metadata    cardPurchaseMetadata
	description string
	// amount is what the entry adds to a bill, negative for a refund; nil when
	// it is not known in the account's currency.
	amount    *decimal.Decimal
	bill      *cardBill // the known bill its billId names, nil while unbilled
	changedAt time.Time
	// previous is the nearest earlier installment of the same purchase.
	previous *cardPurchase
}

type cardPurchaseMetadata struct {
	cardTransactionMetadata
	CardNumber        *string `json:"cardNumber"`
	InstallmentNumber *int    `json:"installmentNumber"`
	TotalInstallments *int    `json:"totalInstallments"`
	PurchaseDate      *string `json:"purchaseDate"`
}

// BillMismatch is a closed bill whose purchases do not add up to its total, or
// cannot be added up.
type BillMismatch struct {
	BillID     string
	ExternalID string
	Total      decimal.Decimal
	Assigned   decimal.Decimal
	// Unreadable: an amount is missing or in another currency.
	Unreadable bool
	// ChangedAt is when the bill or a purchase on it last changed or was removed.
	ChangedAt time.Time
}

// EntryDate is ProjectedEntryDate for a stored transaction, corrected by the
// bills that already closed. The provider names the bill of every purchase that
// entered it (billId), so once those add up to the bill's total, a synced
// purchase made near the closing without that link was left out, whatever its
// date or forecast says: it goes to the next bill. Installments follow the one
// before them, a bill per month. Until the bill arrives, or if it does not add
// up, the estimate stands.
//
// Nothing is stored: the same rows always give the same answer. Manual and file
// entries never carry a billId, so their absence from a bill proves nothing and
// they keep the estimate.
func (d CardDueDates) EntryDate(transactionID, accountID string, occurredAt time.Time, cardMetadataRaw *string, isPaymentLeg bool) time.Time {
	if purchase, ok := d.unbilled[transactionID]; ok {
		return d.cycleOf(purchase, occurredAt.Location()).due
	}
	return d.ProjectedEntryDate(accountID, occurredAt, cardMetadataRaw, isPaymentLeg)
}

// placement is the bill a purchase is on and how it got there.
type placement struct {
	cardBill
	// turn is the bill the purchase was due on: another one only for an
	// installment paid ahead of time. The later installments count from it.
	turn cardBill
	// moved: a closed bill put it on another one than expected, which outdates
	// the forecasts of the later installments.
	moved bool
	// chained: it follows the previous installment.
	chained bool
	// beforeHistory: it is older than the known bills. The oldest one stands in
	// for its own, which says nothing about that bill or the later installments.
	beforeHistory bool
}

func (d CardDueDates) cycleOf(p *cardPurchase, loc *time.Location) placement {
	if p.bill != nil {
		return d.linkedCycle(p, loc)
	}
	day := dates.Day(p.occurredAt.In(loc))
	at, chained := d.afterPrevious(p, loc)
	if !chained {
		at = d.estimate(p.accountID, day, p.metadata.BillForecastDate)
	}
	// A single step: a purchase still missing from the following bill is not
	// carried along bill after bill, it shows as a mismatch there.
	if at.reconciled && at.closedSoonAfter(day) {
		at.cardBill, at.moved = d.cycleAfter(p.accountID, at.cardBill), true
		at.turn = at.cardBill
	}
	return at
}

func (d CardDueDates) linkedCycle(p *cardPurchase, loc *time.Location) placement {
	at := placement{cardBill: *p.bill, turn: *p.bill}
	// Only another link proves it was paid ahead; an estimate may be wrong.
	if p.previous != nil && p.previous.bill != nil {
		if due, _ := d.inTurn(p, loc); at.due.Before(due.turn.due) {
			at.turn = due.turn
		}
	}
	return at
}

// inTurn places an installment a bill per month after the previous one, and
// returns where that one is.
func (d CardDueDates) inTurn(p *cardPurchase, loc *time.Location) (at, before placement) {
	before = d.cycleOf(p.previous, loc)
	at = placement{turn: before.turn, moved: before.moved, chained: true}
	for n := *p.previous.metadata.InstallmentNumber; n < *p.metadata.InstallmentNumber; n++ {
		at.turn = d.cycleAfter(p.accountID, at.turn)
	}
	at.cardBill = at.turn
	return at, before
}

// afterPrevious places an unlinked installment from the one before it; false
// when there is none, or its own bill is unknown.
func (d CardDueDates) afterPrevious(p *cardPurchase, loc *time.Location) (placement, bool) {
	if p.previous == nil {
		return placement{}, false
	}
	at, before := d.inTurn(p, loc)
	if before.beforeHistory {
		return placement{}, false
	}
	if at.moved || p.metadata.BillForecastDate == nil {
		return at, true
	}
	forecast, ok := d.cycleForMonth(p.accountID, *p.metadata.BillForecastDate)
	switch {
	case !ok || !forecast.due.Before(at.due):
	case forecast.linked > 0 || forecast.reconciled:
		// That bill closed without it, whether or not it adds up: the forecast is
		// from before the purchase moved, and so are the later ones.
		at.moved = true
	case p.previous.bill != nil && forecast.id != "" && forecast.due.Before(before.due):
		// Known, and older than the closed bill of the previous installment.
	default:
		// An installment paid ahead of time is forecast before its turn.
		at.cardBill = forecast
	}
	return at, true
}

// closedSoonAfter reports whether a purchase made on day was close enough to
// the closing, or after it, to have missed the bill.
func (b cardBill) closedSoonAfter(day time.Time) bool {
	closing := b.closing
	if closing.IsZero() {
		closing = b.due.AddDate(0, 0, -closingToDueDays)
	}
	return !day.Before(closing.AddDate(0, 0, -lateDays))
}

// LatestBillMismatch compares the total of the account's most recent bill with
// every synced purchase assigned to it, linked or estimated, except those that
// belong to a bill outside the history: older than it, or linked to a bill that is
// not in it. A bill nothing is linked to yet cannot be checked and is not reported.
func (d CardDueDates) LatestBillMismatch(accountID string, loc *time.Location) (BillMismatch, bool) {
	known := d.byAccount[accountID]
	if len(known) == 0 {
		return BillMismatch{}, false
	}
	last := len(known) - 1
	bill := *known[last]
	if bill.total == nil {
		return BillMismatch{}, false
	}
	mismatch := BillMismatch{BillID: bill.id, ExternalID: bill.externalID, Total: *bill.total, ChangedAt: bill.changedAt}
	if bill.unreadable {
		mismatch.Unreadable, mismatch.Assigned = true, bill.purchases
		return mismatch, true
	}
	if !bill.verifiable() {
		return BillMismatch{}, false
	}
	onBill := func(purchase *cardPurchase) bool {
		if purchase.accountID != accountID || stringOr(purchase.metadata.BillID, "") != "" {
			return false
		}
		at := d.cycleOf(purchase, loc)
		if at.id != bill.id || at.beforeHistory {
			return false
		}
		if purchase.changedAt.After(mismatch.ChangedAt) {
			mismatch.ChangedAt = purchase.changedAt
		}
		return true
	}
	for _, purchase := range d.unbilled {
		switch {
		case !onBill(purchase):
		case purchase.amount == nil:
			mismatch.Unreadable = true
		default:
			bill.purchases = bill.purchases.Add(*purchase.amount)
		}
	}
	for _, purchase := range d.removed {
		onBill(purchase)
	}
	if !mismatch.Unreadable && bill.addsUp(previousBill(known, last)) {
		return BillMismatch{}, false
	}
	mismatch.Assigned = bill.purchases
	return mismatch, true
}

// verifiable reports whether the provider linked enough to check the total: a
// purchase, or a payment on a bill that owes nothing.
func (b cardBill) verifiable() bool {
	if b.total == nil || b.unreadable {
		return false
	}
	return b.linked > 0 || (b.payments.IsPositive() && b.total.Abs().LessThanOrEqual(billTolerance))
}

// addsUp reports whether the purchases explain the bill's total. A payment made
// before the closing lowers the total, and the payment of the previous bill is
// linked to this one without lowering it.
func (b cardBill) addsUp(previous *cardBill) bool {
	if !b.verifiable() {
		return false
	}
	difference := b.purchases.Sub(*b.total)
	if difference.Abs().LessThanOrEqual(billTolerance) {
		return true
	}
	early := b.payments
	if previous != nil {
		if previous.total == nil {
			return false
		}
		early = early.Sub(*previous.total)
	}
	return early.IsPositive() && difference.Sub(early).Abs().LessThanOrEqual(billTolerance)
}

// previousBill returns the bill right before known[i], or nil if it is not in
// the history.
func previousBill(known []*cardBill, i int) *cardBill {
	if i == 0 || !consecutive(known[i-1].due, known[i].due) {
		return nil
	}
	return known[i-1]
}

// reconcileBills loads the synced card entries, decides which bills are fully
// explained by their linked purchases and indexes the purchases no known bill
// took. Removed entries only date the last change.
func (d *CardDueDates) reconcileBills(ctx context.Context, q Querier) error {
	if len(d.byAccount) == 0 {
		return nil
	}
	rows, err := q.QueryContext(ctx, `
		SELECT ft.id, ft.account_id, ft.occurred_at, ft.description, ft.amount,
		       ft.amount_in_account_currency, ft.currency_code, fa.currency_code, ft.movement_type,
		       ft.source_category, ft.source_category_id, ft.operation_type_additional_info,
		       ft.credit_card_metadata, ft.updated_at, ft.deleted_at IS NOT NULL
		FROM financial_transactions ft
		JOIN financial_accounts fa ON fa.id = ft.account_id
		WHERE ft.origin = 'synced' AND fa.deleted_at IS NULL
		  AND EXISTS (SELECT 1 FROM financial_bills fb WHERE fb.account_id = ft.account_id AND fb.due_date IS NOT NULL)`)
	if err != nil {
		return fmt.Errorf("query billed card transactions: %w", err)
	}
	defer rows.Close()

	plans := make(map[string][]*cardPurchase)
	for rows.Next() {
		var id, accountID string
		var occurredAt *time.Time
		var updatedAt time.Time
		var removed bool
		var amount, accountAmount *decimal.Decimal
		var description, currency, accountCurrency, movement, category, categoryID, additionalInfo, raw sql.NullString
		if err := rows.Scan(dbtypes.ID(&id), dbtypes.ID(&accountID), dbtypes.Time(&occurredAt), &description, dbtypes.Decimal(&amount),
			dbtypes.Decimal(&accountAmount), &currency, &accountCurrency, &movement,
			&category, dbtypes.ID(&categoryID), &additionalInfo, &raw, dbtypes.Time(&updatedAt), &removed); err != nil {
			return err
		}
		purchase := &cardPurchase{accountID: accountID, description: description.String, changedAt: updatedAt}
		if raw.Valid {
			// Unreadable metadata is no metadata, as in ProjectedEntryDate. A field
			// of the wrong type is skipped and the others still count.
			var wrongType *json.UnmarshalTypeError
			if err := json.Unmarshal([]byte(raw.String), &purchase.metadata); err != nil && !errors.As(err, &wrongType) {
				purchase.metadata = cardPurchaseMetadata{}
			}
		}
		if billID := purchase.metadata.BillID; billID != nil && *billID != "" {
			purchase.bill = d.byBillID[cardDueKey(accountID, *billID)]
		}
		payment := categories.IsCardPaymentTransaction(movement.String, category.String, categoryID.String, additionalInfo.String)
		effective := money.SelectEffectiveMoney(accountAmount, nullString(accountCurrency), amount, nullString(currency))
		purchase.amount = billAmount(money.Classify(nullString(movement)), effective, accountCurrency.String)
		if occurredAt != nil {
			purchase.occurredAt = *occurredAt
		}
		if removed {
			switch {
			case purchase.bill != nil:
				purchase.bill.touch(updatedAt)
			case !payment && occurredAt != nil:
				d.removed = append(d.removed, purchase)
			}
			continue
		}
		if purchase.bill != nil {
			purchase.bill.link(purchase, payment)
		}
		if payment {
			continue
		}
		if purchase.bill == nil {
			if occurredAt == nil {
				continue
			}
			d.unbilled[id] = purchase
		}
		if key, ok := purchase.planKey(); ok {
			plans[key] = append(plans[key], purchase)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	for _, known := range d.byAccount {
		for i, bill := range known {
			bill.reconciled = bill.addsUp(previousBill(known, i))
		}
	}
	shift := make(map[string]int)
	for _, plan := range plans {
		shift[plan[0].accountID] += dateShift(plan)
	}
	for _, plan := range plans {
		chainInstallments(plan, shift[plan[0].accountID])
	}
	return nil
}

// billAmount signs an entry's value the way a bill adds it up; nil when it is
// unknown in the account's currency, the one bills are in.
func billAmount(classification money.Classification, effective *money.EffectiveMoney, accountCurrency string) *decimal.Decimal {
	if effective == nil || (accountCurrency != "" && effective.CurrencyCode != accountCurrency) {
		return nil
	}
	value := effective.Value.Abs()
	switch classification {
	case money.Outflow:
	case money.Inflow:
		value = value.Neg()
	default:
		return nil
	}
	return &value
}

func (b *cardBill) touch(at time.Time) {
	if at.After(b.changedAt) {
		b.changedAt = at
	}
}

func (b *cardBill) link(p *cardPurchase, payment bool) {
	b.touch(p.changedAt)
	switch {
	case p.amount == nil:
		b.unreadable = true
	case payment:
		b.payments = b.payments.Sub(*p.amount)
	default:
		b.purchases = b.purchases.Add(*p.amount)
		b.linked++
	}
}

// planKey identifies an installment purchase the way package categories does:
// the provider sends no purchase id, only a description ending in " N/M".
func (p *cardPurchase) planKey() (string, bool) {
	number, total := p.metadata.InstallmentNumber, p.metadata.TotalInstallments
	if number == nil || total == nil || *total <= 1 || p.amount == nil {
		return "", false
	}
	base, ok := strings.CutSuffix(p.description, fmt.Sprintf(" %d/%d", *number, *total))
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%s\x00%s\x00%d\x00%s", p.accountID, stringOr(p.metadata.CardNumber, ""), *total, base), true
}

// chainInstallments points each installment at the one before it. Purchases in
// the same shop with the same number of installments share a plan key; amount and
// purchase date tell them apart. An installment that could follow two purchases
// equally well is left on its own estimate.
//
// For the same purchase repeated a month apart, the date reads both ways: shift
// says which one the account's issuer uses, and 0 that nothing tells.
func chainInstallments(plan []*cardPurchase, shift int) {
	for _, p := range plan {
		best, tied, shifted, kept := noFit, false, false, false
		for _, option := range p.nearestEarlier(plan) {
			fit := option.fit
			if fit == monthlyDate {
				shifted = true
				if shift > 0 {
					fit = usualShift
				}
			} else if fit >= sameDay {
				kept = true
			}
			switch {
			case fit > best:
				best, tied = fit, false
				p.previous = option.purchase
			case fit == best:
				tied = true
			}
		}
		if tied || (shifted && kept && shift == 0) {
			p.previous = nil
		}
	}
}

// dateShift counts how the installments of a plan date their purchase: positive
// when most move it a month each time, negative when most repeat it.
func dateShift(plan []*cardPurchase) int {
	shift := 0
	for _, p := range plan {
		for _, option := range p.nearestEarlier(plan) {
			switch {
			case option.fit == monthlyDate:
				shift++
			case option.fit >= sameDay:
				shift--
			}
		}
	}
	return shift
}

type planOption struct {
	purchase *cardPurchase
	fit      planFit
}

// nearestEarlier lists what p may continue: the matching installments with the
// highest number below its own.
func (p *cardPurchase) nearestEarlier(plan []*cardPurchase) []planOption {
	var options []planOption
	number := 0
	for _, candidate := range plan {
		n := *candidate.metadata.InstallmentNumber
		if n >= *p.metadata.InstallmentNumber || n < number {
			continue
		}
		fit := p.follows(candidate)
		if fit == noFit {
			continue
		}
		if n > number {
			number, options = n, nil
		}
		options = append(options, planOption{candidate, fit})
	}
	return options
}

type planFit int

const (
	noFit planFit = iota
	monthlyDate
	noDate
	sameDay
	sameInstant
	usualShift // monthlyDate from an issuer known to do so
)

// follows rates how well p continues the purchase of an earlier installment.
// Most issuers repeat the purchase date in every installment; some move it a
// month each time.
func (p *cardPurchase) follows(earlier *cardPurchase) planFit {
	// Installments differ by the cents that did not divide evenly.
	cents := decimal.New(int64(*p.metadata.TotalInstallments), -2)
	if p.amount.Sub(*earlier.amount).Abs().GreaterThan(cents) {
		return noFit
	}
	mine, okMine := p.purchaseDay()
	theirs, okTheirs := earlier.purchaseDay()
	if !okMine || !okTheirs {
		return noDate
	}
	if *p.metadata.PurchaseDate == *earlier.metadata.PurchaseDate {
		return sameInstant
	}
	if mine.Sub(theirs).Abs() <= purchaseDateSlack {
		return sameDay
	}
	months := *p.metadata.InstallmentNumber - *earlier.metadata.InstallmentNumber
	if mine.Sub(dates.AddMonths(theirs, months)).Abs() <= purchaseDateSlack {
		return monthlyDate
	}
	return noFit
}

func (p *cardPurchase) purchaseDay() (time.Time, bool) {
	raw := stringOr(p.metadata.PurchaseDate, "")
	if len(raw) < len(time.DateOnly) {
		return time.Time{}, false
	}
	day, err := time.Parse(time.DateOnly, raw[:len(time.DateOnly)])
	return day, err == nil
}
