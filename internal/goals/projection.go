package goals

import (
	"context"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/dates"
	"github.com/greg0x46/julius/internal/exchange"
	"github.com/greg0x46/julius/internal/investments"
	"github.com/greg0x46/julius/internal/valuation"
)

const (
	// returnWindowMonths is the trailing window the average monthly return and
	// the average monthly contribution are measured over.
	returnWindowMonths = 12
	// minReturnDays is the shortest measured history that is extrapolated to a
	// monthly rate or contribution; less is noise.
	minReturnDays = 30
	// maxProjectionMonths bounds the horizon of a projection.
	maxProjectionMonths = 1200
	// avgMonthDays is a mean calendar month (365.25 / 12).
	avgMonthDays = "30.4375"
	// rateScale keeps compounding exact enough without growing unboundedly.
	rateScale = 12
)

// Status says where the projection leaves the goal at its target date.
type Status string

const (
	// StatusReached: the metric is already at or above the target.
	StatusReached Status = "reached"
	// StatusOnTrack: appreciation, plus the average contribution when it is
	// needed, carries the metric to the target.
	StatusOnTrack Status = "on_track"
	// StatusBehind: reaching the target takes more than the average contribution.
	StatusBehind Status = "behind"
)

// Projection is the goal at its target date. It is computed on read and never
// stored. Appreciation is the portfolio's average monthly return over a
// trailing window; ProjectedValue assumes no new contributions, and
// RequiredMonthlyContribution is the end-of-month deposit that closes the gap.
// The status compares it with AverageMonthlyContribution.
type Projection struct {
	Status          Status
	MonthsRemaining int
	// MonthlyReturn is the compounded average monthly return (0.01 = 1%),
	// negative for a depreciation. Nil when the history is too short to state
	// one; the projection then assumes no appreciation.
	MonthlyReturn *decimal.Decimal
	// ReturnFrom is the first day of the history MonthlyReturn was measured
	// over; nil together with MonthlyReturn. ReturnPartial says some position
	// could not be measured and was left out.
	ReturnFrom    *time.Time
	ReturnPartial bool

	ProjectedValue              decimal.Decimal
	ProjectedProgress           decimal.Decimal
	RequiredMonthlyContribution decimal.Decimal
	// AverageMonthlyContribution is contributions minus withdrawals per month
	// over the trailing window, zero for a net withdrawal. Nil when the
	// history is too short; the status then assumes no contributions.
	AverageMonthlyContribution *decimal.Decimal
	// AverageContributionPartial says some movements are unknown, so the
	// average may be off.
	AverageContributionPartial bool
}

// ReturnEstimate is the average monthly return of the investments and the
// average net amount put into them each month.
type ReturnEstimate struct {
	Monthly      *decimal.Decimal
	From         *time.Time
	Partial      bool
	Contribution *decimal.Decimal
	// ContributionPartial says some movements are unknown.
	ContributionPartial bool
}

// estimateReturn measures the investments over the trailing window ending
// today with the period view, the authority on what a position earned and on
// what was contributed to it.
func estimateReturn(ctx context.Context, q Querier, today time.Time) (ReturnEstimate, error) {
	from := dates.AddMonths(today, -returnWindowMonths)
	valued := valuation.New(exchange.New(q, nil), today)
	portfolio, err := investments.BuildPortfolioValued(ctx, q, investments.PortfolioQuery{From: &from, To: today}, valued)
	if err != nil {
		return ReturnEstimate{}, err
	}
	est := ReturnEstimate{Partial: portfolio.Totals.Partial()}
	// (from, today] is exactly the window's months: a deposit on the same day
	// of every month falls in it once per month.
	flows, err := portfolio.NetContributions(ctx, valued, from)
	if err != nil {
		return ReturnEstimate{}, err
	}
	if flows.Since != nil && daysBetween(*flows.Since, today) >= minReturnDays {
		months := contributionMonths(*flows.Since, today)
		// Withdrawing more than contributing is no contribution, not a negative one.
		contribution := decimal.Max(flows.Net, decimal.Zero).DivRound(decimal.NewFromInt(int64(months)), 10)
		est.Contribution, est.ContributionPartial = &contribution, flows.Partial
	}
	// The Dietz rate averages capital over the whole requested window; when no
	// position held capital from its start, rescale it to the history actually
	// held (Dietz over [start, today]).
	opening := from.AddDate(0, 0, -1)
	start := today
	for _, group := range portfolio.Groups {
		for _, p := range group.Positions {
			if since, ok := p.CapitalSince(); ok && p.UnavailableReason == "" && since.Before(start) {
				start = since
			}
		}
	}
	windowDays, days := daysBetween(opening, today), daysBetween(start, today)
	if days < minReturnDays || windowDays <= 0 {
		return est, nil
	}
	if portfolio.Totals.YieldRate == nil {
		return est, nil
	}
	period := portfolio.Totals.YieldRate.Mul(decimal.NewFromInt(int64(days))).DivRound(decimal.NewFromInt(int64(windowDays)), rateScale)
	if monthly, ok := monthlyRate(period, days); ok {
		est.Monthly, est.From = &monthly, &start
	}
	return est, nil
}

// contributionMonths is how many months counted back from today it takes to
// include the day capital was first held, up to the whole window. The month of
// the first contribution counts, since the contribution does.
func contributionMonths(since, today time.Time) int {
	n := 1
	for n < returnWindowMonths && !dates.AddMonths(today, -n).Before(since) {
		n++
	}
	return n
}

func daysBetween(from, to time.Time) int { return int(to.Sub(from) / (24 * time.Hour)) }

// monthlyRate converts a return over `days` days to its compounded monthly
// equivalent. It is not defined for a total loss or worse.
func monthlyRate(period decimal.Decimal, days int) (decimal.Decimal, bool) {
	growth := period.Add(decimal.NewFromInt(1))
	if days <= 0 || !growth.IsPositive() {
		return decimal.Zero, false
	}
	exponent := decimal.RequireFromString(avgMonthDays).DivRound(decimal.NewFromInt(int64(days)), rateScale)
	monthly, err := growth.PowWithPrecision(exponent, rateScale)
	if err != nil {
		return decimal.Zero, false
	}
	return monthly.Sub(decimal.NewFromInt(1)).Round(rateScale), true
}

// monthsUntil is the number of whole months from today that reaches the
// target day, counting a partial last month as a month. Zero when the target
// is not after today.
func monthsUntil(today, target time.Time) int {
	n := 0
	for dates.AddMonths(today, n).Before(target) {
		n++
		if n > maxProjectionMonths {
			return n
		}
	}
	return n
}

// project compounds current at the monthly rate (nil is no appreciation) for
// `months` months and solves the end-of-month contribution that reaches the
// target, on track when the average contribution covers it (nil is none).
// months must be positive.
func project(current, target decimal.Decimal, monthly, average *decimal.Decimal, months int) Projection {
	rate := decimal.Zero
	if monthly != nil {
		rate = *monthly
	}
	growth := decimal.NewFromInt(1)
	step := rate.Add(growth)
	for i := 0; i < months; i++ {
		growth = growth.Mul(step).Round(rateScale)
	}
	projected := current.Mul(growth)
	p := Projection{
		MonthsRemaining:            months,
		MonthlyReturn:              monthly,
		ProjectedValue:             projected,
		ProjectedProgress:          projected.Div(target),
		AverageMonthlyContribution: average,
	}
	switch {
	case current.GreaterThanOrEqual(target):
		p.Status = StatusReached
		return p
	case projected.GreaterThanOrEqual(target):
		p.Status = StatusOnTrack
		return p
	}
	gap := target.Sub(projected)
	annuity := growth.Sub(decimal.NewFromInt(1))
	if rate.IsZero() || annuity.IsZero() {
		p.RequiredMonthlyContribution = gap.DivRound(decimal.NewFromInt(int64(months)), 10)
	} else {
		p.RequiredMonthlyContribution = gap.Mul(rate).DivRound(annuity, 10)
	}
	p.Status = StatusBehind
	if average != nil && average.GreaterThanOrEqual(p.RequiredMonthlyContribution) {
		p.Status = StatusOnTrack
	}
	return p
}

// projectGoal builds the projection of a goal with a future target date, or
// nil when there is nothing to project.
func projectGoal(g Goal, est ReturnEstimate, today time.Time) *Projection {
	if g.TargetDate == nil {
		return nil
	}
	months := monthsUntil(today, dates.Day(*g.TargetDate))
	if months == 0 || months > maxProjectionMonths {
		return nil
	}
	p := project(g.CurrentValue, g.TargetAmount, est.Monthly, est.Contribution, months)
	p.ReturnFrom, p.ReturnPartial = est.From, est.Partial
	p.AverageContributionPartial = est.ContributionPartial
	return &p
}

// needsProjection says whether any goal has a target date to project to.
func needsProjection(list []Goal) bool {
	for _, g := range list {
		if g.TargetDate != nil {
			return true
		}
	}
	return false
}
