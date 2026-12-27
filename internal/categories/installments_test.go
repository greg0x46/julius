package categories_test

import (
	"context"
	"testing"

	"github.com/greg0x46/julius/internal/categories"
)

// Providers may omit the description: such a card entry must not stop another
// purchase of the same account from being categorized.
func TestInstallmentCascadeSkipsCardEntriesWithoutDescription(t *testing.T) {
	conn := newTestDB(t)
	ctx := context.Background()
	accountID, rawImportID := newTestAccount(t, conn)

	first, second := "Loja X 1/2", "Loja X 2/2"
	firstMeta, secondMeta := installmentMetadata(t, "1234", 1, 2), installmentMetadata(t, "1234", 2, 2)
	insertTransactionOnAccount(t, conn, accountID, rawImportID, "", nil, &firstMeta)
	a := insertTransactionOnAccount(t, conn, accountID, rawImportID, "", &first, &firstMeta)
	b := insertTransactionOnAccount(t, conn, accountID, rawImportID, "", &second, &secondMeta)

	if _, err := categories.AssignManual(ctx, conn, a, seededExpenseCategory); err != nil {
		t.Fatalf("AssignManual: %v", err)
	}
	if got, err := getDecision(t, conn, b); err != nil || got.categoryID != seededExpenseCategory {
		t.Errorf("sibling decision = %+v, err = %v", got, err)
	}
}
