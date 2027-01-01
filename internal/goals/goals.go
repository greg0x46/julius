// Package goals tracks a target against one global metric (today the market
// value of everything invested). A goal stores only its target; the current
// value and progress are recomputed on read from the engines that own the
// figure, so a goal never restates or persists money.
package goals

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/dates"
	"github.com/greg0x46/julius/internal/db"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
	"github.com/greg0x46/julius/internal/money"
	"github.com/greg0x46/julius/internal/networth"
)

// Querier is satisfied by *sql.DB and *sql.Tx.
type Querier = networth.Querier

// Metric names the figure a goal measures. The schema already admits the
// metrics planned next; Input.validate only accepts those listed in metrics.
type Metric string

const (
	// MetricInvestedValue is the market value of every investment, gains and
	// losses included: the investments line of wealth.
	MetricInvestedValue Metric = "invested_value"
)

// figures holds the metric values read once per request, so every goal in it
// agrees. Only the investments are valued: an unrelated foreign-currency
// account without a rate must not make goals fail.
type figures struct {
	investedValue decimal.Decimal
}

var metrics = map[Metric]func(figures) decimal.Decimal{
	MetricInvestedValue: func(f figures) decimal.Decimal { return f.investedValue },
}

func readFigures(ctx context.Context, q Querier) (figures, error) {
	invested, err := networth.InvestmentValue(ctx, q)
	if err != nil {
		return figures{}, err
	}
	return figures{investedValue: invested}, nil
}

var (
	ErrNotFound     = errors.New("goal not found")
	ErrInvalidInput = errors.New("invalid goal input")
)

type Goal struct {
	ID           string
	Name         string
	Metric       Metric
	TargetAmount decimal.Decimal
	TargetDate   *time.Time
	Notes        *string
	// IsActive marks the one goal Today shows and the cash projection funds.
	IsActive bool
	// ContributionDay is the day of the month its contribution is projected on,
	// clamped to the month's last day.
	ContributionDay int
	// CurrentValue and Progress are computed on read, in BRL. Progress is
	// CurrentValue / TargetAmount and may exceed 1 once the goal is reached.
	CurrentValue decimal.Decimal
	Progress     decimal.Decimal
	// Projection is set when the goal has a future target date.
	Projection *Projection
	// ahead is the part of CurrentValue from operations dated after today.
	ahead     decimal.Decimal
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Input struct {
	Name         string
	Metric       Metric
	TargetAmount decimal.Decimal
	TargetDate   *time.Time
	Notes        *string
	// ContributionDay is 1 to 31; nil keeps the stored day (LastDayOfMonth on a
	// new goal).
	ContributionDay *int
}

// LastDayOfMonth is the default ContributionDay: every month clamps it.
const LastDayOfMonth = 31

func (in Input) validate() (string, error) {
	name := strings.TrimSpace(in.Name)
	if _, ok := metrics[in.Metric]; !ok || name == "" || !in.TargetAmount.IsPositive() {
		return "", ErrInvalidInput
	}
	if in.ContributionDay != nil && (*in.ContributionDay < 1 || *in.ContributionDay > LastDayOfMonth) {
		return "", ErrInvalidInput
	}
	return name, nil
}

const columns = `id, name, metric, target_amount, target_date, notes, is_active, contribution_day, created_at, updated_at`

func scan(row interface{ Scan(...any) error }) (Goal, error) {
	var (
		g                          Goal
		metric, targetAmount       string
		targetDate, notes          sql.NullString
		createdAtRaw, updatedAtRaw string
	)
	if err := row.Scan(dbtypes.ID(&g.ID), &g.Name, &metric, dbtypes.Decimal(&targetAmount), dbtypes.Date(&targetDate), &notes,
		&g.IsActive, &g.ContributionDay,
		dbtypes.Time(&createdAtRaw), dbtypes.Time(&updatedAtRaw)); err != nil {
		return Goal{}, err
	}
	g.Metric = Metric(metric)
	var err error
	if g.TargetAmount, err = decimal.NewFromString(targetAmount); err != nil {
		return Goal{}, err
	}
	if targetDate.Valid {
		day, err := dbtypes.ParseDate(targetDate.String)
		if err != nil {
			return Goal{}, err
		}
		g.TargetDate = &day
	}
	if notes.Valid {
		g.Notes = &notes.String
	}
	if g.CreatedAt, err = dbtypes.ParseTime(createdAtRaw); err != nil {
		return Goal{}, err
	}
	if g.UpdatedAt, err = dbtypes.ParseTime(updatedAtRaw); err != nil {
		return Goal{}, err
	}
	return g, nil
}

func nullable(s *string) any {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return strings.TrimSpace(*s)
}

func nullableDay(t *time.Time) any {
	if t == nil {
		return nil
	}
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).Format("2006-01-02")
}

// now is the clock of the projections; tests replace it. "Today" is its
// calendar day in the caller's zone, never the process zone.
var now = time.Now

// withComputed fills the computed fields from figures read once for all
// the goals of a request, so they agree with each other. The return the
// projections compound is measured once too, and only when a goal has a date.
func withComputed(ctx context.Context, q Querier, list []Goal, loc *time.Location) ([]Goal, error) {
	return withComputedOn(ctx, q, list, dates.Day(now().In(loc)))
}

func withComputedOn(ctx context.Context, q Querier, list []Goal, today time.Time) ([]Goal, error) {
	f, err := readFigures(ctx, q)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].CurrentValue = metrics[list[i].Metric](f)
		list[i].Progress = list[i].CurrentValue.Div(list[i].TargetAmount)
	}
	if !needsProjection(list) {
		return list, nil
	}
	est, err := estimateReturn(ctx, q, today)
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].Projection = projectGoal(list[i], est, today)
		list[i].ahead = est.ahead
	}
	return list, nil
}

func rawGet(ctx context.Context, q Querier, id string) (Goal, error) {
	g, err := scan(q.QueryRowContext(ctx, `SELECT `+columns+` FROM goals WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Goal{}, ErrNotFound
	}
	return g, err
}

func Get(ctx context.Context, q Querier, id string, loc *time.Location) (Goal, error) {
	g, err := rawGet(ctx, q, id)
	if err != nil {
		return Goal{}, err
	}
	list, err := withComputed(ctx, q, []Goal{g}, loc)
	if err != nil {
		return Goal{}, err
	}
	return list[0], nil
}

func List(ctx context.Context, q Querier, loc *time.Location) ([]Goal, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+columns+` FROM goals ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	goals := []Goal{}
	for rows.Next() {
		g, err := scan(rows)
		if err != nil {
			return nil, err
		}
		goals = append(goals, g)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(goals) == 0 {
		return goals, nil
	}
	return withComputed(ctx, q, goals, loc)
}

func Create(ctx context.Context, conn *sql.DB, in Input, loc *time.Location) (Goal, error) {
	return inTx(ctx, conn, func(tx *sql.Tx) (Goal, error) { return CreateWithQuerier(ctx, tx, in, loc) })
}

func inTx(ctx context.Context, conn *sql.DB, write func(*sql.Tx) (Goal, error)) (Goal, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return Goal{}, err
	}
	defer tx.Rollback()
	goal, err := write(tx)
	if err != nil {
		return Goal{}, err
	}
	if err := tx.Commit(); err != nil {
		return Goal{}, err
	}
	return goal, nil
}

// CreateWithQuerier participates in the caller's transaction.
func CreateWithQuerier(ctx context.Context, q Querier, in Input, loc *time.Location) (Goal, error) {
	name, err := in.validate()
	if err != nil {
		return Goal{}, err
	}
	id := uuid.NewString()
	day := LastDayOfMonth
	if in.ContributionDay != nil {
		day = *in.ContributionDay
	}
	now := db.FormatTime(time.Now())
	if _, err := q.ExecContext(ctx, `
		INSERT INTO goals (id, name, metric, target_amount, target_date, notes, contribution_day, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, name, string(in.Metric), money.CanonicalDecimal(in.TargetAmount), nullableDay(in.TargetDate), nullable(in.Notes), day, now, now); err != nil {
		return Goal{}, err
	}
	return Get(ctx, q, id, loc)
}

func Update(ctx context.Context, conn *sql.DB, id string, in Input, loc *time.Location) (Goal, error) {
	return inTx(ctx, conn, func(tx *sql.Tx) (Goal, error) { return UpdateWithQuerier(ctx, tx, id, in, loc) })
}

// UpdateWithQuerier participates in the caller's transaction.
func UpdateWithQuerier(ctx context.Context, q Querier, id string, in Input, loc *time.Location) (Goal, error) {
	name, err := in.validate()
	if err != nil {
		return Goal{}, err
	}
	stored, err := rawGet(ctx, q, id)
	if err != nil {
		return Goal{}, err
	}
	day := stored.ContributionDay
	if in.ContributionDay != nil {
		day = *in.ContributionDay
	}
	if _, err := q.ExecContext(ctx, `
		UPDATE goals SET name = ?, metric = ?, target_amount = ?, target_date = ?, notes = ?, contribution_day = ?, updated_at = ?
		WHERE id = ?`,
		name, string(in.Metric), money.CanonicalDecimal(in.TargetAmount), nullableDay(in.TargetDate), nullable(in.Notes), day,
		db.FormatTime(time.Now()), id); err != nil {
		return Goal{}, err
	}
	return Get(ctx, q, id, loc)
}

// SetActive makes the goal the active one, replacing any other, or leaves none
// active when it is turned off. On Postgres a concurrent activation can commit
// first and trip uq_goals_one_active; the retry then replaces it.
func SetActive(ctx context.Context, conn *sql.DB, id string, active bool, loc *time.Location) (Goal, error) {
	const attempts = 5
	for i := 1; ; i++ {
		goal, err := setActive(ctx, conn, id, active, loc)
		if i == attempts || !db.IsUniqueViolation(err) {
			return goal, err
		}
	}
}

func setActive(ctx context.Context, conn *sql.DB, id string, active bool, loc *time.Location) (Goal, error) {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return Goal{}, err
	}
	defer tx.Rollback()
	if _, err := rawGet(ctx, tx, id); err != nil {
		return Goal{}, err
	}
	now := db.FormatTime(time.Now())
	if active {
		// Activations queue on one same row, or two of them would lock each
		// other's goals in opposite orders and deadlock on Postgres.
		if _, err := tx.ExecContext(ctx, `UPDATE goals SET is_active = is_active WHERE id = (SELECT id FROM goals ORDER BY id LIMIT 1)`); err != nil {
			return Goal{}, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE goals SET is_active = ?, updated_at = ? WHERE is_active = ? AND id <> ?`, false, now, true, id); err != nil {
			return Goal{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE goals SET is_active = ?, updated_at = ? WHERE id = ?`, active, now, id); err != nil {
		return Goal{}, err
	}
	goal, err := Get(ctx, tx, id, loc)
	if err != nil {
		return Goal{}, err
	}
	if err := tx.Commit(); err != nil {
		return Goal{}, err
	}
	return goal, nil
}

func Delete(ctx context.Context, q Querier, id string) error {
	res, err := q.ExecContext(ctx, `DELETE FROM goals WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}
