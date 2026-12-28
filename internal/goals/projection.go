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

	ProjectedValue    decimal.Decimal
	ProjectedProgress decimal.Decimal
	// MissingThisMonth is the part of this month's contribution not made yet;
	// RequiredMonthlyContribution is what each following month takes.
	MissingThisMonth            decimal.Decimal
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
	// ThisMonth is the net amount put in during the calendar month so far.
	// Dividends and other income are not withdrawals.
	ThisMonth decimal.Decimal
	// ahead is what the current value holds from operations dated after today.
	ahead decimal.Decimal
	// opening is where the month began; nil leaves its amount to today's figures.
	opening *monthOpening
}

// estimateReturn measures the investments over the trailing window ending
// today with the period view, the authority on what a position earned and on
// what was contributed to it.
func estimateReturn(ctx context.Context, q Querier, today time.Time) (ReturnEstimate, error) {
	from := dates.AddMonths(today, -returnWindowMonths)
	// Rates are dated in UTC: where the local day is already the next one, its
	// rate does not exist yet.
	rateDay := today
	if utc := dates.Day(time.Now().UTC()); utc.Before(today) {
		rateDay = utc
	}
	valued := valuation.New(exchange.New(q, nil), rateDay)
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
	if err := est.readMonth(ctx, q, portfolio, valued, today); err != nil {
		return ReturnEstimate{}, err
	}
	if flows.Since != nil && daysBetween(*flows.Since, today) >= minReturnDays {
		months := contributionMonths(*flows.Since, today)
		// Withdrawing more than contributing is no contribution, not a negative one.
		contribution := decimal.Max(flows.Net, decimal.Zero).DivRound(decimal.NewFromInt(int64(months)), 10)
		est.Contribution, est.ContributionPartial = &contribution, flows.Partial
	}
	est.Monthly, est.From = measuredReturn(portfolio, from, today)
	return est, nil
}

// measuredReturn is the monthly rate the portfolio earned over [from, to] and
// the day it starts from; nil when it cannot be measured.
func measuredReturn(portfolio investments.Portfolio, from, today time.Time) (*decimal.Decimal, *time.Time) {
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
		return nil, nil
	}
	if portfolio.Totals.YieldRate == nil {
		return nil, nil
	}
	period := portfolio.Totals.YieldRate.Mul(decimal.NewFromInt(int64(days))).DivRound(decimal.NewFromInt(int64(windowDays)), rateScale)
	if monthly, ok := monthlyRate(period, days); ok {
		return &monthly, &start
	}
	return nil, nil
}

// monthOpening is the last day of the previous month: the invested value and
// the return measured then.
type monthOpening struct {
	day     time.Time
	value   decimal.Decimal
	monthly *decimal.Decimal
}

// readMonth fills what happened since the month began. An operation dated
// ahead only counts on its day, except for the part a bank transaction already
// stands for: the cash figures have that one.
func (est *ReturnEstimate) readMonth(ctx context.Context, q Querier, portfolio investments.Portfolio, valued *valuation.Valuation, today time.Time) error {
	valuedOn := func(day time.Time) *valuation.Valuation { return valuation.New(exchange.New(q, nil), day) }
	opening := monthOpening{day: today.AddDate(0, 0, -today.Day())}
	flows, err := portfolio.ValueFlows(ctx, q, valued, valuedOn, opening.day)
	if err != nil {
		return err
	}
	nextMonth := dates.AddMonths(opening.day.AddDate(0, 0, 1), 1)
	for _, flow := range flows {
		paid := flow.Paid
		if flow.Day.After(today) {
			paid = flow.Linked
			est.ahead = est.ahead.Add(flow.Cash.Sub(flow.Linked))
		}
		if !flow.Income && flow.Day.Before(nextMonth) {
			est.ThisMonth = est.ThisMonth.Add(paid)
		}
	}

	from := dates.AddMonths(opening.day, -returnWindowMonths)
	then, err := investments.BuildPortfolioValued(ctx, q, investments.PortfolioQuery{From: &from, To: opening.day}, valuedOn(opening.day))
	if err != nil {
		return err
	}
	opening.monthly, _ = measuredReturn(then, from, opening.day)
	if opening.value, err = investments.ValueAtClose(ctx, q, opening.day, today, valued, valuedOn); err != nil {
		return err
	}
	est.opening = &opening
	return nil
}

// asked is what the month takes, fixed when it began: price moves and deposits
// since then only change the following months. Not positive when the return
// alone was enough.
func (o *monthOpening) asked(target decimal.Decimal, targetDay time.Time, slots int) *decimal.Decimal {
	if o == nil {
		return nil
	}
	rate := decimal.Zero
	if o.monthly != nil {
		rate = *o.monthly
	}
	growth := compoundOver(rate, averageMonths(daysBetween(o.day, targetDay)))
	amount := requiredContribution(target.Sub(o.value.Mul(growth)), rate, slots)
	return &amount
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

// compound is the growth of one unit over `months` months at the monthly rate.
func compound(rate decimal.Decimal, months int) decimal.Decimal {
	growth := decimal.NewFromInt(1)
	step := rate.Add(growth)
	for i := 0; i < months; i++ {
		growth = growth.Mul(step).Round(rateScale)
	}
	return growth
}

// compoundOver is compound for a span that need not be a whole number of months.
func compoundOver(rate, span decimal.Decimal) decimal.Decimal {
	whole := span.Floor()
	growth := compound(rate, int(whole.IntPart()))
	step, rest := rate.Add(decimal.NewFromInt(1)), span.Sub(whole)
	if rest.IsZero() || !step.IsPositive() {
		return growth
	}
	partial, err := step.PowWithPrecision(rest, rateScale)
	if err != nil {
		return growth
	}
	return growth.Mul(partial).Round(rateScale)
}

func averageMonths(days int) decimal.Decimal {
	return decimal.NewFromInt(int64(days)).DivRound(decimal.RequireFromString(avgMonthDays), rateScale)
}

// horizon is the way to the target date. span is its exact length in average
// months, so appreciation accrues by the day; months is the figure shown and
// slots the deposits left (contributionSlots).
type horizon struct {
	months, slots int
	span          decimal.Decimal
}

// monthSoFar is this month's net contribution, already in the current value, and
// what the month takes (nil when unknown).
type monthSoFar struct {
	contributed decimal.Decimal
	asked       *decimal.Decimal
}

// project compounds current at the monthly rate (nil is no appreciation)
// over the horizon and solves the end-of-month contribution that reaches the
// target, on track when the average contribution covers it (nil is none).
func project(current, target decimal.Decimal, monthly, average *decimal.Decimal, month monthSoFar, h horizon) Projection {
	rate := decimal.Zero
	if monthly != nil {
		rate = *monthly
	}
	growth := compoundOver(rate, h.span)
	projected := current.Mul(growth)
	p := Projection{
		MonthsRemaining:            h.months,
		MonthlyReturn:              monthly,
		ProjectedValue:             projected,
		ProjectedProgress:          projected.Div(target),
		AverageMonthlyContribution: average,
	}
	p.MissingThisMonth, p.RequiredMonthlyContribution = splitContributions(current, target, rate, growth, month, h.slots)
	needed := p.RequiredMonthlyContribution
	if needed.IsZero() {
		needed = p.MissingThisMonth // one last deposit covers the rest
	}
	switch {
	case current.GreaterThanOrEqual(target):
		p.Status = StatusReached
	case needed.IsZero(), average != nil && average.GreaterThanOrEqual(needed):
		p.Status = StatusOnTrack
	default:
		p.Status = StatusBehind
	}
	return p
}

// projectGoal builds the projection of a goal with a future target date, or
// nil when there is nothing to project.
func projectGoal(g Goal, est ReturnEstimate, today time.Time) *Projection {
	if g.TargetDate == nil {
		return nil
	}
	target := dates.Day(*g.TargetDate)
	months := monthsUntil(today, target)
	if months == 0 || months > maxProjectionMonths {
		return nil
	}
	slots := contributionSlots(today, target, g.ContributionDay)
	current := g.CurrentValue.Sub(est.ahead)
	month := monthSoFar{est.ThisMonth, est.opening.asked(g.TargetAmount, target, slots)}
	p := project(current, g.TargetAmount, est.Monthly, est.Contribution, month, horizon{
		months: months,
		slots:  slots,
		span:   averageMonths(daysBetween(today, target)),
	})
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
