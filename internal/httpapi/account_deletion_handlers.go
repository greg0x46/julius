package httpapi

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/greg0x46/julius/internal/ledger"
	"github.com/greg0x46/julius/internal/transactions"
)

type accountDeletionBlockerDTO struct {
	Kind       transactions.DeletionBlockerKind `json:"kind"`
	ID         string                           `json:"id"`
	Name       string                           `json:"name"`
	OccurredAt *time.Time                       `json:"occurred_at"`
}

// accountDeletionDTO is what the confirmation shows before DELETE.
type accountDeletionDTO struct {
	Name            string                      `json:"name"`
	Transactions    int                         `json:"transactions"`
	Adjustments     int                         `json:"adjustments"`
	Transfers       int                         `json:"transfers"`
	PayableLinks    int                         `json:"payable_links"`
	Reconciliations int                         `json:"reconciliations"`
	Blockers        []accountDeletionBlockerDTO `json:"blockers"`
}

func handleGetAccountDeletion(conn *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		plan, err := transactions.PlanAccountDeletion(r.Context(), conn, r.PathValue("id"))
		if err != nil {
			accountDeletionProblem(w, plan, time.UTC, err)
			return
		}
		dto := accountDeletionDTO{
			Name: plan.Name, Transactions: plan.Transactions, Adjustments: plan.Adjustments,
			Transfers: plan.Transfers, PayableLinks: plan.PayableLinks, Reconciliations: plan.Reconciliations,
			Blockers: []accountDeletionBlockerDTO{},
		}
		for _, b := range plan.Blockers {
			dto.Blockers = append(dto.Blockers, accountDeletionBlockerDTO(b))
		}
		writeJSON(w, http.StatusOK, dto)
	}
}

func handleDeleteAccount(svc *ledger.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		loc, ok := configuredZone(w, r, svc.DB)
		if !ok {
			return
		}
		plan, err := svc.DeleteAccount(r.Context(), r.PathValue("id"))
		if err != nil {
			accountDeletionProblem(w, plan, loc, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func accountDeletionProblem(w http.ResponseWriter, plan transactions.AccountDeletion, loc *time.Location, err error) {
	switch {
	case errors.Is(err, transactions.ErrAccountNotFound):
		accountNotFoundProblem(w)
	case errors.Is(err, transactions.ErrAccountNotDeletable):
		writeProblem(w, 409, "account-not-deletable", "Conta de conexão automática",
			"Só contas manuais ou de arquivo podem ser excluídas. A próxima sincronização traria esta conta de volta.")
	case errors.Is(err, transactions.ErrAccountDeletionBlocked):
		writeProblem(w, 409, "account-deletion-blocked", "Conta com vínculos", describeDeletionBlockers(plan.Blockers, loc))
	default:
		accountsUnavailableProblem(w)
	}
}

// describeDeletionBlockers names what to undo, up to a few records per kind.
func describeDeletionBlockers(blockers []transactions.DeletionBlocker, loc *time.Location) string {
	const shown = 5
	parts := []string{}
	for _, group := range []struct {
		kind  transactions.DeletionBlockerKind
		label string
	}{
		{transactions.BlockerInvestmentLink, "Lançamentos vinculados a investimentos"},
		{transactions.BlockerInvestmentAccount, "Contas de investimento que usam o saldo desta conta"},
		{transactions.BlockerRecurringCommitment, "Recorrências previstas nesta conta"},
	} {
		names, total := []string{}, 0
		for _, b := range blockers {
			if b.Kind != group.kind {
				continue
			}
			total++
			if total > shown {
				continue
			}
			name := b.Name
			if b.OccurredAt != nil {
				name += b.OccurredAt.In(loc).Format(" (02/01/2006)")
			}
			names = append(names, name)
		}
		if total == 0 {
			continue
		}
		text := group.label + ": " + strings.Join(names, ", ")
		if total > shown {
			text += fmt.Sprintf(" e mais %d", total-shown)
		}
		parts = append(parts, text+".")
	}
	return "Desfaça estes vínculos antes de excluir. " + strings.Join(parts, " ")
}
