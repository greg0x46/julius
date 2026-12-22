package flash

import (
	"context"
	"encoding/json"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/settings"
)

const divisionsKey = "flash.divisions"

// division is how a payment was shared among benefits when it was first seen.
// It is kept rather than recomputed: a hold cancelled afterwards would change
// the result, but not what Flash had already taken from each benefit.
type division struct {
	Shares map[string]decimal.Decimal `json:"shares"` // signed, by benefit
	// Settled divisions belong to posted movements, which are never rewritten.
	Settled bool `json:"settled"`
	// Unsure makes the balance of its benefits unknown.
	Unsure bool `json:"unsure,omitempty"`
	// Waiting marks a payment seen but not divided yet, without shares.
	Waiting bool `json:"waiting,omitempty"`
}

// divisions are keyed by accountID(employee, item). Like the statements in
// raw_imports, they are not encrypted.
type divisions map[string]division

// of returns the amount's shares in the order of ids, or ok=false when the
// payment is no longer the one that was divided.
func (d division) of(amount decimal.Decimal, ids []string) (shares []decimal.Decimal, ok bool) {
	total := decimal.Zero
	for _, id := range ids {
		share, listed := d.Shares[id]
		if !listed {
			return nil, false
		}
		shares, total = append(shares, share), total.Add(share)
	}
	return shares, len(ids) == len(d.Shares) && total.Equal(amount)
}

func loadDivisions(ctx context.Context, q settings.Querier) (divisions, error) {
	value, ok, err := settings.Get(ctx, q, divisionsKey, nil)
	if err != nil || !ok {
		return divisions{}, err
	}
	saved := divisions{}
	return saved, json.Unmarshal([]byte(value), &saved)
}

func saveDivisions(ctx context.Context, q settings.Querier, all divisions) error {
	value, err := json.Marshal(all)
	if err != nil {
		return err
	}
	return settings.Set(ctx, q, divisionsKey, string(value), false, nil)
}
