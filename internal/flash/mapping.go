package flash

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/greg0x46/julius/internal/pluggy"
)

type statementItem struct {
	ID          string       `json:"_id"`
	BenefitIDs  []string     `json:"benefitIds"`
	Amount      *json.Number `json:"amount"`
	Date        string       `json:"date"`
	Description *string      `json:"description"`
	Type        string       `json:"type"`
	Status      string       `json:"status"`
}

// movementTypes gives each statement type its direction: Flash reports
// magnitudes. A type missing here is rejected, never guessed.
var movementTypes = map[string]string{
	"OPEN_LOOP_PAYMENT":   "DEBIT",
	"CLOSED_LOOP_PAYMENT": "DEBIT",
	"BILLET_PAYMENT":      "DEBIT",
	"VOUCHER_PURCHASE":    "DEBIT",
	"CASH_OUT_PIX":        "DEBIT",
	"PIX_CASH_OUT":        "DEBIT",
	"CASH_OUT_TED":        "DEBIT",
	"TED_CASH_OUT":        "DEBIT",
	"COMPANY_WITHDRAW":    "DEBIT",
	"EMPLOYEE_WITHDRAW":   "DEBIT",
	"DEPOSIT":             "CREDIT",
	"CASH_IN_PIX":         "CREDIT",
	"PIX_CASH_IN":         "CREDIT",
	"CASH_IN_TED":         "CREDIT",
}

// providerStatuses translates to the statuses money.Eligibility knows. The
// cancelled ones pass through: they stay visible and out of totals.
var providerStatuses = map[string]string{
	"COMPLETED":  "POSTED",
	"SETTLED":    "POSTED",
	"AUTHORIZED": "PENDING",
	"PROCESSING": "PENDING",
	"PENDING":    "PENDING",
	"CANCELED":   "CANCELED",
	"REVERTED":   "REVERTED",
	"DECLINED":   "DECLINED",
}

var errMapping = errors.New("flash record could not be mapped")

// cents converts Flash's integer cents to an exact amount.
func cents(n json.Number) (decimal.Decimal, error) {
	value, err := decimal.NewFromString(n.String())
	if err != nil || !value.Equal(value.Truncate(0)) {
		return decimal.Zero, errMapping
	}
	return decimal.New(value.IntPart(), -2), nil
}

func mapItem(item statementItem) (movement, error) {
	kind, known := movementTypes[item.Type]
	status, knownStatus := providerStatuses[item.Status]
	if item.ID == "" || item.Amount == nil || !known || !knownStatus || len(item.BenefitIDs) == 0 || slices.Contains(item.BenefitIDs, "") {
		return movement{}, errMapping
	}
	amount, err := cents(*item.Amount)
	if err != nil || amount.IsNegative() {
		return movement{}, errMapping
	}
	if kind == "DEBIT" {
		amount = amount.Neg()
	}
	occurredAt, err := time.Parse(time.RFC3339, item.Date)
	if err != nil {
		return movement{}, errMapping
	}
	occurredAt = occurredAt.UTC()
	description := item.Description
	if description != nil {
		trimmed := strings.TrimSpace(*description)
		description = &trimmed
	}
	currency, operation := "BRL", item.Type
	var benefits []string
	for _, id := range item.BenefitIDs {
		if !slices.Contains(benefits, id) {
			benefits = append(benefits, id)
		}
	}
	return movement{benefits: benefits, record: pluggy.TransactionSnapshot{
		ExternalID:  item.ID,
		Description: description, DescriptionRaw: item.Description,
		Amount: &amount, AmountInAccountCurrency: &amount, CurrencyCode: &currency,
		OccurredAt: &occurredAt, ProviderStatus: &status, MovementType: &kind,
		OperationType: &operation,
	}}, nil
}
