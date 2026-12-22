package flash

import (
	"maps"
	"slices"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/pluggy"
)

// movement is one statement item and the benefits it moved.
type movement struct {
	record   pluggy.TransactionSnapshot
	benefits []string
}

type statementPage struct {
	rawID      string
	total      int      // pages in the statement
	items      int      // items in the statement
	ids        []string // of every item, rejected or not
	movements  []movement
	rejections []pluggy.RejectedRecord
}

// benefit is one benefit's share of an employment's statement.
type benefit struct {
	id      string
	pages   []pluggy.TransactionsPage // same order as the statement's
	balance *decimal.Decimal
	last    time.Time
}

func accountID(employeeID, benefitID string) string { return employeeID + ":" + benefitID }

func newBenefit(id string, statement []statementPage) *benefit {
	b := &benefit{id: id, pages: make([]pluggy.TransactionsPage, len(statement))}
	for number := range statement {
		b.pages[number].RawImportID = statement[number].rawID
	}
	return b
}

// splitByBenefit replays a whole statement, oldest first, into one ledger per
// benefit. Flash does not say how a payment that used several benefits was
// divided: it drains them in the listed order and the last one pays the rest.
// Each division is made once and added to saved. stored holds the status of the
// movements already imported, by external id.
//
// A balance is credits minus settled and held payments. It is nil when it
// cannot be trusted: a movement was not understood, a division is unsure, or a
// prepaid balance was ever negative (history missing).
func splitByBenefit(employeeID string, statement []statementPage, saved divisions, stored map[string]string) []*benefit {
	type entry struct {
		movement
		page int
	}
	posted := postedBenefits(stored)
	var entries []entry
	for number := range statement {
		page := &statement[number]
		for _, m := range page.movements {
			old, known := saved[accountID(employeeID, m.record.ExternalID)]
			_, same := old.of(*m.record.Amount, m.benefits)
			changed := known && old.Settled && !same
			for _, id := range posted[m.record.ExternalID] {
				changed = changed || !slices.Contains(m.benefits, id) || (len(m.benefits) > 1 && (!known || old.Waiting))
			}
			if changed {
				page.rejections = append(page.rejections, rejectedItem(m.record.ExternalID, "invalid_provider_payload"))
				continue // its posted movements stay as they are
			}
			entries = append(entries, entry{m, number})
		}
	}
	rejected := hasRejections(statement)
	slices.Reverse(entries)
	slices.SortStableFunc(entries, func(a, b entry) int { return a.record.OccurredAt.Compare(*b.record.OccurredAt) })

	var benefits []*benefit
	byID := map[string]*benefit{}
	totals := map[string]decimal.Decimal{}
	var cancelled []cancelledPayment
	var shared [][]string // benefits of each division
	unknown := map[string]bool{}
	for _, e := range entries {
		amount, status := *e.record.Amount, *e.record.ProviderStatus
		if status == "PENDING" && !amount.IsNegative() {
			continue // not in the balance yet, so not a movement either
		}
		counts := status == "POSTED" || status == "PENDING"
		shares := make([]decimal.Decimal, len(e.benefits))
		shares[0] = amount
		var taken []decimal.Decimal // what a cancelled payment held; nil if unknown
		if len(e.benefits) > 1 {
			key := accountID(employeeID, e.record.ExternalID)
			kept, known := saved[key]
			waited := kept.Waiting
			known = known && !waited
			if old, same := kept.of(amount, e.benefits); known && same {
				shares, taken = old, old
				if status == "POSTED" && !kept.Settled {
					kept.Settled = true
					saved[key] = kept
				}
			} else if counts {
				if rejected {
					// Not divisible without the whole statement: a later sync brings it.
					statement[e.page].rejections = append(statement[e.page].rejections, rejectedItem(e.record.ExternalID, "payment_not_divided"))
					saved[key] = division{Waiting: true}
					continue
				}
				var fits bool
				shares, fits = divide(amount, e.benefits, totals)
				same := !changedByCancelled(amount, shares, e.movement, totals, cancelled, waited)
				kept = division{Shares: map[string]decimal.Decimal{}, Settled: status == "POSTED", Unsure: known || !fits || !same}
				for i, id := range e.benefits {
					kept.Shares[id] = shares[i]
				}
				saved[key] = kept
			}
			for _, id := range e.benefits {
				unknown[id] = unknown[id] || (counts && kept.Unsure)
			}
			if counts && !amount.IsZero() {
				shared = append(shared, e.benefits)
			}
		}
		if status == "CANCELED" || status == "REVERTED" { // a declined one never held money
			if len(e.benefits) == 1 {
				taken = shares
			}
			c := cancelledPayment{movement: e.movement, shares: taken, before: true}
			for i, id := range e.benefits {
				old := stored[e.record.ExternalID+":"+id]
				c.before = c.before && taken != nil && (taken[i].IsZero() || old == "CANCELED" || old == "REVERTED")
			}
			cancelled = append(cancelled, c)
		}
		for i, id := range e.benefits {
			b := byID[id]
			if b == nil {
				b = newBenefit(id, statement)
				byID[id] = b
				benefits = append(benefits, b)
			}
			share := shares[i]
			if share.IsZero() && (i > 0 || !amount.IsZero()) {
				continue
			}
			record := e.record
			record.ExternalAccountID = accountID(employeeID, id)
			// The benefit is part of the id: a payment may settle on another one.
			record.ExternalID += ":" + id
			record.Amount, record.AmountInAccountCurrency = &share, &share
			b.pages[e.page].Transactions = append(b.pages[e.page].Transactions, record)
			b.last = *record.OccurredAt
			if counts {
				totals[id] = totals[id].Add(share)
				unknown[id] = unknown[id] || totals[id].IsNegative()
			}
		}
	}
	// A division made from an unknown balance is as uncertain on the other side.
	for changed := true; changed; {
		changed = false
		for _, ids := range shared {
			some := slices.ContainsFunc(ids, func(id string) bool { return unknown[id] })
			for _, id := range ids {
				changed = changed || (some && !unknown[id])
				unknown[id] = unknown[id] || some
			}
		}
	}
	for _, b := range benefits {
		if total := totals[b.id]; !rejected && !unknown[b.id] {
			b.balance = &total
		}
	}
	return benefits
}

// cancelledReach is how long before a payment a cancelled one still matters.
// Without a limit, one cancellation would make every later division unsure.
const cancelledReach = 30 * 24 * time.Hour

// cancelledPayment is a payment that held money for a while. shares is nil
// when how it was divided is not known.
type cancelledPayment struct {
	movement
	shares []decimal.Decimal
	// before says an earlier sync already saw it cancelled, so it held nothing
	// when a payment that is new in this one was made.
	before bool
}

// changedByCancelled says whether m could have been divided differently, had
// the recently cancelled payments still been holding money then. waited says
// that an earlier sync saw m and could not divide it.
func changedByCancelled(amount decimal.Decimal, shares []decimal.Decimal, m movement, totals map[string]decimal.Decimal, cancelled []cancelledPayment, waited bool) bool {
	before := maps.Clone(totals)
	for _, c := range cancelled {
		if m.record.OccurredAt.Sub(*c.record.OccurredAt) > cancelledReach || c.record.Amount.IsPositive() || (c.before && !waited) {
			continue
		}
		for i, id := range c.benefits {
			if c.shares != nil {
				before[id] = before[id].Add(c.shares[i])
			} else if slices.Contains(m.benefits, id) {
				return true
			}
		}
	}
	held, _ := divide(amount, m.benefits, before)
	return !slices.EqualFunc(shares, held, decimal.Decimal.Equal)
}

// divide shares an amount among benefits, given their balances before it.
// fits is false when the result contradicts more than one having been used.
func divide(amount decimal.Decimal, ids []string, balances map[string]decimal.Decimal) (shares []decimal.Decimal, fits bool) {
	shares = make([]decimal.Decimal, len(ids))
	if len(ids) == 1 || !amount.IsNegative() {
		shares[0] = amount
		return shares, len(ids) == 1 || amount.IsZero()
	}
	rest, last := amount.Neg(), len(ids)-1
	for i, id := range ids[:last] {
		share := decimal.Min(rest, decimal.Max(balances[id], decimal.Zero))
		shares[i] = share.Neg()
		rest = rest.Sub(share)
	}
	shares[last] = rest.Neg()
	return shares, rest.IsPositive()
}
