package goals

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/dates"
)

// doneShare is how much of the month's contribution counts as having made it,
// so a rounded or slightly smaller deposit does not leave a remainder.
const doneShare = "0.95"

// Contribution is one planned deposit towards the active goal, still to happen.
type Contribution struct {
	GoalID   string
	GoalName string
	Date     time.Time
	Amount   decimal.Decimal // positive, in cents
}

// requiredContribution is the end-of-month deposit that, made n times, adds up
// to gap on the target date.
func requiredContribution(gap, rate decimal.Decimal, n int) decimal.Decimal {
	annuity := compound(rate, n).Sub(decimal.NewFromInt(1))
	if rate.IsZero() || annuity.IsZero() {
		return gap.DivRound(decimal.NewFromInt(int64(n)), 10)
	}
	return gap.Mul(rate).DivRound(annuity, 10)
}

// splitContributions separates what is still missing this month from what each
// of the following months takes. growth is what one unit held today becomes by
// the target date and slots the deposits left, this month's included. The month
// takes month.asked less what already went in, never more than the goal needs;
// the following months share whatever is left. The last month takes it all.
func splitContributions(current, target, rate, growth decimal.Decimal, month monthSoFar, slots int) (thisMonth, monthly decimal.Decimal) {
	gap := target.Sub(current.Mul(growth))
	if current.GreaterThanOrEqual(target) || !gap.IsPositive() {
		return decimal.Zero, decimal.Zero
	}
	contributed := decimal.Max(month.contributed, decimal.Zero)
	even := requiredContribution(gap.Add(contributed.Mul(growth)), rate, slots)
	if slots == 1 {
		return gap, even
	}
	asked := even
	if month.asked != nil {
		asked = *month.asked
	}
	carry := compound(rate, slots-1)
	if contributed.LessThan(asked.Mul(decimal.RequireFromString(doneShare))) {
		thisMonth = asked.Sub(contributed)
		// A steep loss over a long horizon rounds carry to zero: no deposit made
		// now would be left by then, so there is nothing to cap.
		if carry.IsPositive() {
			thisMonth = decimal.Min(thisMonth, gap.DivRound(carry, 10))
		}
	}
	rest := decimal.Max(gap.Sub(thisMonth.Mul(carry)), decimal.Zero)
	return thisMonth, requiredContribution(rest, rate, slots-1)
}

// contributionDate is the goal's day in the i-th calendar month from today's,
// clamped to the month's last day.
func contributionDate(today time.Time, day, i int) time.Time {
	month := dates.AddMonths(time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC), i)
	return month.AddDate(0, 0, min(day, dates.DaysInMonth(month.Year(), month.Month()))-1)
}

// contributionSlots counts the deposits left: one per calendar month whose day
// is not after the target, this month's included even when its day has passed.
// Unlike monthsUntil it only changes when the month does, so a month already
// paid is not reopened halfway. At least one.
func contributionSlots(today, target time.Time, day int) int {
	n := 1
	for !contributionDate(today, day, n).After(target) {
		n++
	}
	return n
}

// contributionSchedule dates the projected deposits. This month's stays due
// today once its day has passed, and none falls after the target.
func contributionSchedule(g Goal, today time.Time) []Contribution {
	if g.Projection == nil {
		return nil
	}
	var out []Contribution
	target := dates.Day(*g.TargetDate)
	for i := 0; i < contributionSlots(today, target, g.ContributionDay); i++ {
		day, amount := contributionDate(today, g.ContributionDay, i), g.Projection.RequiredMonthlyContribution
		if i == 0 {
			amount = g.Projection.MissingThisMonth
			if day.Before(today) {
				day = today
			}
		}
		if day.After(target) {
			day = target
		}
		if amount = amount.Round(2); amount.IsPositive() {
			out = append(out, Contribution{GoalID: g.ID, GoalName: g.Name, Date: day, Amount: amount})
		}
	}
	return out
}

// PlannedContributions lists the active goal's deposits still to happen in
// [from, to]; on the target day, whatever is missing. Empty without an active
// goal, once the target date has passed or when there is nothing to contribute.
// today is the caller's calendar day.
func PlannedContributions(ctx context.Context, q Querier, from, to, today time.Time) ([]Contribution, error) {
	today = dates.Day(today)
	if dates.Day(to).Before(today) {
		return nil, nil
	}
	g, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM goals WHERE is_active = ?`, true))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if g.TargetDate == nil || dates.Day(*g.TargetDate).Before(today) {
		return nil, nil // nothing to project: don't value the investments
	}
	list, err := withComputedOn(ctx, q, []Goal{g}, today)
	if err != nil {
		return nil, err
	}
	g = list[0]
	schedule := contributionSchedule(g, today)
	if missing := g.TargetAmount.Sub(g.CurrentValue.Sub(g.ahead)).Round(2); dates.Day(*g.TargetDate).Equal(today) && missing.IsPositive() {
		// No projection is left on the target day, but the last deposit is due.
		schedule = []Contribution{{GoalID: g.ID, GoalName: g.Name, Date: today, Amount: missing}}
	}
	var out []Contribution
	for _, c := range schedule {
		if !c.Date.Before(dates.Day(from)) && !c.Date.After(dates.Day(to)) {
			out = append(out, c)
		}
	}
	return out, nil
}
