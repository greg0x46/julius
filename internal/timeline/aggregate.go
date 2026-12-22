package timeline

import (
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/dates"
	"github.com/greg0x46/julius/internal/money"
	"github.com/greg0x46/julius/internal/reporting"
	"github.com/greg0x46/julius/internal/transactions"
)

func reportingAmount(e Entry) decimal.Decimal {
	if e.ReportableAmount != nil {
		return *e.ReportableAmount
	}
	return e.Amount
}

// PeriodTotals is the income/expense reading of a whole window, not
// bucketed by calendar month.
type PeriodTotals struct {
	Income  decimal.Decimal
	Expense decimal.Decimal // positive magnitude, not signed
	Result  decimal.Decimal // Income - Expense
}

// TotalsForPeriod sums Income and Expense across every entry in the series
// on the reportingAmount basis (a transfer between the user's own accounts,
// or a settled credit-card entry's re-dated purchase, reports as zero — see
// TestBuildSeriesTransferMovesCashButIsNeitherIncomeNorExpense). It exists
// because a window a caller cares about — a custom range, "últimos 30
// dias", "todo o período" — is rarely a whole number of calendar months.
//
// This deliberately walks series.Entries, not series.Points: Points is
// filtered by cashEntries for the balance walk alone (see its doc comment)
// and would silently drop a settled credit-card purchase's spend with no
// substitute, since the bill payment that replaces it on the balance curve
// carries a transfer-kind category and reports as zero itself.
func TotalsForPeriod(series Series) PeriodTotals {
	var totals PeriodTotals
	for _, e := range series.Entries {
		amount := reportingAmount(e)
		if amount.IsPositive() {
			totals.Income = totals.Income.Add(amount)
		} else {
			totals.Expense = totals.Expense.Add(amount.Neg())
		}
	}
	totals.Result = totals.Income.Sub(totals.Expense)
	return totals
}

// PeriodFlow is one side of a window's income/expense, with its conversion
// coverage and native per-currency totals. PeriodTotals is zero while
// Reporting has missing rates.
type PeriodFlow struct {
	PeriodTotals
	Reporting reporting.Summary
	Totals    []reporting.Totals
}

// flowTotals accumulates signed amounts: consolidated coverage and native totals.
type flowTotals struct {
	coverage        reporting.Accumulator
	byCurrency      map[string]*reporting.Accumulator
	income, expense decimal.Decimal
}

func directionOf(amount decimal.Decimal) money.Classification {
	if amount.IsNegative() {
		return money.Outflow
	}
	return money.Inflow
}

func (f *flowTotals) add(converted reporting.Conversion, original decimal.Decimal, currency string) {
	if !original.IsZero() {
		if f.byCurrency == nil {
			f.byCurrency = map[string]*reporting.Accumulator{}
		}
		if f.byCurrency[currency] == nil {
			f.byCurrency[currency] = &reporting.Accumulator{}
		}
		f.byCurrency[currency].Add(reporting.Conversion{Amount: &original, Status: "complete"}, directionOf(original))
	}
	if converted.Amount == nil {
		f.coverage.Add(converted, money.Unclassified)
		return
	}
	if converted.Amount.IsZero() {
		return
	}
	f.coverage.Add(converted, directionOf(*converted.Amount))
	if converted.Amount.IsNegative() {
		f.expense = f.expense.Add(converted.Amount.Neg())
	} else {
		f.income = f.income.Add(*converted.Amount)
	}
}

func (f *flowTotals) native() []reporting.Totals {
	totals := make([]reporting.Totals, 0, len(f.byCurrency))
	for currency, a := range f.byCurrency {
		t := *a.Summary().Totals
		t.CurrencyCode = currency
		totals = append(totals, t)
	}
	sort.Slice(totals, func(i, j int) bool { return totals[i].CurrencyCode < totals[j].CurrencyCode })
	return totals
}

func (f *flowTotals) period() PeriodFlow {
	flow := PeriodFlow{Reporting: f.coverage.Summary(), Totals: f.native()}
	if flow.Reporting.Missing == 0 {
		flow.PeriodTotals = PeriodTotals{Income: f.income, Expense: f.expense, Result: f.income.Sub(f.expense)}
	}
	return flow
}

// realizedTotals sums the window's ledger income and expense. It places each
// item on ReportingDate, not on its entry's cash date, so it equals
// transactions.Query's totals for the same period under either period basis.
// Investment income and costs recorded outside the ledger are added on top.
func realizedTotals(items []transactions.Item, entries []Entry, from, to time.Time, loc *time.Location) PeriodFlow {
	var flow flowTotals
	for _, item := range items {
		if !item.TotalsEligibility.Included || item.ReportingDate == nil || item.ReportableAmount == nil {
			continue
		}
		if day := dates.Day(item.ReportingDate.In(loc)); day.Before(from) || day.After(to) {
			continue
		}
		original, err := decimal.NewFromString(*item.ReportableAmount)
		if err != nil {
			continue // CanonicalDecimal output always parses
		}
		converted := item.Reporting
		if item.Classification == money.Outflow {
			original = original.Neg()
			if converted.Amount != nil {
				amount := converted.Amount.Neg()
				converted.Amount = &amount
			}
		}
		flow.add(converted, original, item.EffectiveMoney.CurrencyCode)
	}
	for _, e := range entries {
		if e.Source == SourceInvestment {
			amount := reportingAmount(e)
			flow.add(reporting.Conversion{Amount: &amount, Status: e.ReportingStatus}, amount, reporting.ReferenceCurrency)
		}
	}
	return flow.period()
}
