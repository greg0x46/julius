package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/jsonschema-go/jsonschema"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
	"github.com/shopspring/decimal"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/greg0x46/julius/internal/automation"
	"github.com/greg0x46/julius/internal/categories"
	"github.com/greg0x46/julius/internal/goals"
	"github.com/greg0x46/julius/internal/investments"
	"github.com/greg0x46/julius/internal/ledger"
	"github.com/greg0x46/julius/internal/money"
	"github.com/greg0x46/julius/internal/payables"
	"github.com/greg0x46/julius/internal/recurrences"
	"github.com/greg0x46/julius/internal/scenarios"
	"github.com/greg0x46/julius/internal/settings"
	"github.com/greg0x46/julius/internal/transactions"
)

// MCPWriteRequest is an allowlisted domain operation, never a URL or SQL query.
type MCPWriteRequest struct {
	Operation      string          `json:"operation"`
	ID             string          `json:"id,omitempty"`
	ScenarioID     string          `json:"scenario_id,omitempty"`
	Data           json.RawMessage `json:"data"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
}

type MCPWritePreview struct {
	Request       MCPWriteRequest   `json:"request"`
	AffectedIDs   []string          `json:"affected_ids"`
	AffectedCount int               `json:"affected_count"`
	Before        []json.RawMessage `json:"before"`
	Effect        string            `json:"effect"`
}

var plainWriteDecimal = regexp.MustCompile(`^-?[0-9]+(?:\.[0-9]+)?$`)

var errMCPWriteInput = errors.New("invalid financial write; nothing was written. Check the operation, UUID identifiers, idempotency_key and documented fields")

func decodeMCPWrite(data []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return errMCPWriteInput
	}
	if d.Decode(new(any)) != io.EOF {
		return errMCPWriteInput
	}
	return nil
}
func validWriteID(id string) bool          { _, err := uuid.Parse(id); return err == nil }
func validOptionalWriteID(id *string) bool { return id == nil || validWriteID(*id) }

// PreviewMCPWrite validates without writing and captures the data the write
// touches or refers to, as it was before.
func PreviewMCPWrite(ctx context.Context, q transactions.Querier, in MCPWriteRequest) (MCPWritePreview, error) {
	p := MCPWritePreview{Request: in, AffectedIDs: []string{}, Before: []json.RawMessage{}}
	if len(in.Data) > 16<<10 || len(in.Data) == 0 {
		return p, errMCPWriteInput
	}
	create := strings.HasPrefix(in.Operation, "create_")
	cleansLinks := false
	if (create && in.ID != "") || (!create && !validWriteID(in.ID) && !(strings.HasSuffix(in.Operation, "investment_account") && validCustodyID(in.ID))) {
		return p, errMCPWriteInput
	}
	if takesKey := mcpWriteTakesKey(in.Operation); (takesKey && !validManualIdempotencyKey(in.IdempotencyKey)) || (!takesKey && in.IdempotencyKey != "") {
		return p, errMCPWriteInput
	}
	if !strings.HasSuffix(in.Operation, "planned_transaction") && in.ScenarioID != "" {
		return p, errMCPWriteInput
	}
	add := func(v any) error {
		raw, err := json.Marshal(v)
		if err == nil {
			p.Before = append(p.Before, raw)
		}
		return err
	}
	if isMCPAccountsWrite(in.Operation) {
		return previewMCPAccountsWrite(ctx, q, p)
	}
	switch in.Operation {
	case "create_manual_transaction", "update_manual_transaction":
		var req manualTransactionRequest
		if err := decodeMCPWrite(in.Data, &req); err != nil {
			return p, err
		}
		// Exact, bounded plain decimals only; JSON numeric amounts are not accepted.
		var fields map[string]json.RawMessage
		_ = json.Unmarshal(in.Data, &fields)
		var amount string
		if json.Unmarshal(fields["amount"], &amount) != nil || len(amount) > 64 || !plainWriteDecimal.MatchString(amount) || !validWriteID(req.AccountID) || !validOptionalWriteID(req.CategoryID) || len(req.Description) > 1000 {
			return p, errMCPWriteInput
		}
		if _, ok := req.toManualInput(time.UTC); !ok {
			return p, errMCPWriteInput
		}
		if req.CategoryID != nil {
			c, err := categories.Get(ctx, q, *req.CategoryID)
			if err != nil {
				return p, err
			}
			if !c.IsActive {
				return p, categories.ErrCategoryInvalid
			}
			_ = add(toCategoryDTO(c))
		}
		var account string
		var accountName, currency sql.NullString
		if err := q.QueryRowContext(ctx, `SELECT id,name,currency_code FROM financial_accounts WHERE id=? AND archived_at IS NULL AND deleted_at IS NULL`, req.AccountID).Scan(dbtypes.ID(&account), &accountName, &currency); err != nil {
			return p, err
		}
		_ = add(map[string]any{"account_id": account, "account_name": accountName.String, "currency_code": currency.String})
		if create {
			rules, err := automation.List(ctx, q)
			if err != nil {
				return p, err
			}
			if err = add(rules); err != nil {
				return p, err
			}
		}
		p.Effect = "Cria ou altera um lançamento manual com valor assinado exato (positivo: entrada; negativo: saída). Contas manuais recalculam o saldo; saldos de contas sincronizadas continuam definidos pelo provedor. Novos lançamentos seguem as regras de categorização e automação do Julius."
	case "delete_manual_transaction":
		cleansLinks = true
		if string(in.Data) != "{}" {
			return p, errMCPWriteInput
		}
		p.Effect = "Exclui o lançamento manual dos relatórios e recalcula o saldo de contas manuais e as faturas. Desvincula pagamentos de pendências, ocorrências recorrentes e transferências entre contas próprias. As contrapartidas são preservadas e passam a seguir suas decisões de categoria e inclusão. O histórico de decisões é preservado."
	case "assign_transaction_category":
		var req transactionCategoryRequest
		if err := decodeMCPWrite(in.Data, &req); err != nil {
			return p, err
		}
		if !validWriteID(req.CategoryID) {
			return p, errMCPWriteInput
		}
		c, err := categories.Get(ctx, q, req.CategoryID)
		if err != nil {
			return p, err
		}
		if !c.IsActive {
			return p, categories.ErrCategoryInvalid
		}
		_ = add(toCategoryDTO(c))
		ids, err := categories.ManualAssignmentIDs(ctx, q, in.ID)
		if err != nil {
			return p, err
		}
		p.AffectedIDs = ids
		p.Effect = "Aplica a categoria manual a todas as parcelas listadas, substituindo decisões anteriores. Categoria de transferência exclui os valores dos totais de receitas e despesas, sem alterar saldos. A decisão pode ensinar a categoria a lançamentos futuros semelhantes."
	case "set_transaction_inclusion":
		var req transactionInclusionRequest
		if err := decodeMCPWrite(in.Data, &req); err != nil {
			return p, err
		}
		if req.State != "considered" && req.State != "ignored" {
			return p, errMCPWriteInput
		}
		cleansLinks = req.State == "ignored"
		p.Effect = "Altera a inclusão nos totais de receitas e despesas. Ignorar não muda o saldo bancário; remove vínculos com pendências, recorrências e investimentos. Também desfaz o vínculo de transferência entre contas próprias; as contrapartidas preservadas passam a seguir suas decisões de categoria e inclusão. Reconsiderar não restaura esses vínculos."
		if !cleansLinks {
			p.Effect = "Marca o lançamento como considerado nos totais, respeitando as demais regras de elegibilidade e categoria. Não altera o saldo bancário nem restaura vínculos anteriormente removidos."
		}
	case "create_category":
		var req categoryCreateRequest
		if err := decodeMCPWrite(in.Data, &req); err != nil {
			return p, err
		}
		if strings.TrimSpace(req.Name) == "" || len(req.Name) > 200 || !validCategoryKinds[req.Kind] || !validCategoryIcons[req.Icon] || !validCategoryColors[req.Color] {
			return p, errMCPWriteInput
		}
		p.Effect = "Cria uma categoria ativa no catálogo. Nenhum lançamento existente é alterado."
	case "update_category":
		var req categoryUpdateRequest
		if err := decodeMCPWrite(in.Data, &req); err != nil {
			return p, err
		}
		if (req.Name == nil && req.IsActive == nil && req.Icon == nil && req.Color == nil) || (req.Name != nil && (strings.TrimSpace(*req.Name) == "" || len(*req.Name) > 200)) || (req.Icon != nil && !validCategoryIcons[*req.Icon]) || (req.Color != nil && !validCategoryColors[*req.Color]) {
			return p, errMCPWriteInput
		}
		c, err := categories.Get(ctx, q, in.ID)
		if err != nil {
			return p, err
		}
		_ = add(toCategoryDTO(c))
		p.Effect = "Atualiza o catálogo, incluindo o nome exibido nos lançamentos já categorizados. Desativar impede novas atribuições; preserva as decisões existentes."
	case "create_automation_rule", "update_automation_rule":
		var req ruleWriteRequest
		if err := decodeMCPWrite(in.Data, &req); err != nil {
			return p, err
		}
		if req.ApplyRetroactively || len(req.Name) > 200 || len(req.Conditions) > 20 || len(req.Actions) > 10 {
			return p, errMCPWriteInput
		}
		write, ok := req.toWrite()
		if !ok {
			return p, errMCPWriteInput
		}
		for _, c := range req.Conditions {
			if len(c.Value) > 1000 {
				return p, errMCPWriteInput
			}
		}
		for _, a := range write.Actions {
			if !validOptionalWriteID(a.CategoryID) || !validOptionalWriteID(a.ScenarioID) {
				return p, errMCPWriteInput
			}
			if a.CategoryID != nil {
				c, err := categories.Get(ctx, q, *a.CategoryID)
				if err != nil {
					return p, err
				}
				if !c.IsActive {
					return p, categories.ErrCategoryInvalid
				}
				_ = add(toCategoryDTO(c))
			}
		}
		p.Effect = "Altera a automação de lançamentos futuros ou atualizados pela sincronização, respeitando decisões manuais. Pode categorizar, ignorar (desvinculando pagamentos e investimentos) ou reconciliar recorrências. Não aplica retroativamente."
	case "delete_automation_rule":
		if string(in.Data) != "{}" {
			return p, errMCPWriteInput
		}
		p.Effect = "Exclui a regra e suas condições e ações. Decisões anteriores de categoria e inclusão permanecem; a reconciliação automática dependente da regra deixa de ocorrer."
	default:
		if investmentWrite(in.Operation) {
			return previewMCPInvestmentWrite(ctx, q, p)
		}
		return previewMCPPlanningWrite(ctx, q, p)
	}
	if !create {
		if len(p.AffectedIDs) == 0 {
			p.AffectedIDs = []string{in.ID}
		}
		if strings.Contains(in.Operation, "transaction") {
			sort.Strings(p.AffectedIDs)
			if len(p.AffectedIDs) > 100 {
				return p, errMCPWriteAffected
			}
			for _, id := range p.AffectedIDs {
				item, found, err := transactions.GetItem(ctx, q, id)
				if err != nil {
					return p, err
				}
				if !found {
					return p, transactions.ErrTransactionNotFound
				}
				if (in.Operation == "update_manual_transaction" || in.Operation == "delete_manual_transaction") && item.Origin != "manual" {
					return p, transactions.ErrNotManual
				}
				// Manual operations must never gain an implicit installment cascade.
				if in.Operation == "update_manual_transaction" {
					ids, err := categories.ManualAssignmentIDs(ctx, q, id)
					if err != nil {
						return p, err
					}
					if len(ids) != 1 {
						return p, errMCPWriteInput
					}
				}
				if cleansLinks {
					transfer, err := transactions.GetTransferForTransaction(ctx, q, id)
					if err != nil {
						return p, err
					}
					if transfer != nil {
						if err = add(transfer); err != nil {
							return p, err
						}
						participants := []transactions.TransferMovement{transfer.Source, transfer.Destination}
						if transfer.Fee != nil {
							participants = append(participants, *transfer.Fee)
						}
						for _, movement := range participants {
							if movement.TransactionID == id {
								continue
							}
							p.AffectedIDs = append(p.AffectedIDs, movement.TransactionID)
							counterpart, found, err := transactions.GetItem(ctx, q, movement.TransactionID)
							if err != nil {
								return p, err
							}
							if !found {
								return p, transactions.ErrTransactionNotFound
							}
							if err = add(toItemDTO(counterpart)); err != nil {
								return p, err
							}
						}
					}

					links, err := mcpTransactionLinks(ctx, q, id)
					if err != nil {
						return p, err
					}
					if err = add(links); err != nil {
						return p, err
					}
				}
				if err = add(toItemDTO(item)); err != nil {
					return p, err
				}
			}
		}
		if strings.HasSuffix(in.Operation, "automation_rule") {
			rule, err := automation.Get(ctx, q, in.ID)
			if err != nil {
				return p, err
			}
			_ = add(toRuleDTO(rule))
		}
	}
	sort.Strings(p.AffectedIDs)
	p.AffectedCount = len(p.AffectedIDs)
	if create {
		p.AffectedCount = 1
	}
	return p, nil
}

// MCPWriteResult retains the REST Problem/result contract without exposing routing.
type MCPWriteResult struct {
	Status int             `json:"status"`
	Data   json.RawMessage `json:"data,omitempty"`
}

type mcpWriteResponse struct {
	header http.Header
	bytes.Buffer
	status int
}

func (w *mcpWriteResponse) Header() http.Header    { return w.header }
func (w *mcpWriteResponse) WriteHeader(status int) { w.status = status }

// runMCPLedgerWrite covers transactions, categories and automation rules.
func runMCPLedgerWrite(ctx context.Context, tx *sql.Tx, in MCPWriteRequest) (any, error) {
	switch in.Operation {
	case "create_manual_transaction", "update_manual_transaction":
		var req manualTransactionRequest
		_ = json.Unmarshal(in.Data, &req)
		loc, err := settings.Location(ctx, tx)
		if err != nil {
			return nil, err
		}
		input, ok := req.toManualInput(loc)
		if !ok {
			return nil, errMCPWriteInput
		}
		id := in.ID
		if in.Operation == "create_manual_transaction" {
			id, err = ledger.CreateManualWithQuerier(ctx, tx, input, req.CategoryID, onIgnoredHook)
		} else {
			err = ledger.UpdateManualWithQuerier(ctx, tx, id, input, req.CategoryID)
		}
		if err != nil {
			return nil, err
		}
		item, found, err := transactions.GetItem(ctx, tx, id)
		if err == nil && !found {
			err = transactions.ErrTransactionNotFound
		}
		return toItemDTO(item), err
	case "delete_manual_transaction":
		return nil, transactions.DeleteManualWithQuerier(ctx, tx, in.ID, onIgnoredHook)
	case "assign_transaction_category":
		var req transactionCategoryRequest
		_ = json.Unmarshal(in.Data, &req)
		return categories.AssignManualWithQuerier(ctx, tx, in.ID, req.CategoryID)
	case "set_transaction_inclusion":
		var req transactionInclusionRequest
		_ = json.Unmarshal(in.Data, &req)
		c, err := transactions.SetInclusion(ctx, tx, in.ID, money.InclusionState(req.State), transactions.InclusionOriginManual, nil, nil, onIgnoredHook)
		return transactionInclusionResultDTO{TransactionID: c.TransactionID, State: string(c.State), ChangedAt: c.ChangedAt}, err
	case "create_category":
		var req categoryCreateRequest
		_ = json.Unmarshal(in.Data, &req)
		c, err := categories.Create(ctx, tx, req.Name, money.CategoryKind(req.Kind), req.Icon, req.Color)
		return toCategoryDTO(c), err
	case "update_category":
		var req categoryUpdateRequest
		_ = json.Unmarshal(in.Data, &req)
		c, err := categories.Update(ctx, tx, in.ID, req.Name, req.IsActive, req.Icon, req.Color)
		return toCategoryDTO(c), err
	case "create_automation_rule", "update_automation_rule":
		var req ruleWriteRequest
		_ = json.Unmarshal(in.Data, &req)
		write, ok := req.toWrite()
		if !ok {
			return nil, errMCPWriteInput
		}
		var rule automation.Rule
		var err error
		if in.Operation == "create_automation_rule" {
			rule, err = automation.CreateWithQuerier(ctx, tx, write)
		} else {
			rule, err = automation.UpdateWithQuerier(ctx, tx, in.ID, write)
		}
		return ruleWriteResultDTO{Rule: toRuleDTO(rule)}, err
	case "delete_automation_rule":
		return nil, automation.Delete(ctx, tx, in.ID)
	}
	return nil, errMCPWriteInput
}

func checkMCPPreview(ctx context.Context, q transactions.Querier, approved MCPWritePreview) error {
	current, err := PreviewMCPWrite(ctx, q, approved.Request)
	if err != nil {
		return err
	}
	a, _ := json.Marshal(approved)
	b, _ := json.Marshal(current)
	if !bytes.Equal(a, b) {
		return ErrMCPWriteConflict
	}
	return nil
}

// MCPWriteError only exposes domain errors; storage errors never reach clients.
func MCPWriteError(err error) string {
	switch {
	case errors.Is(err, investments.ErrInvalidInput), errors.Is(err, investments.ErrNotManual), errors.Is(err, investments.ErrIntegratedReadOnly), errors.Is(err, investments.ErrTransferAtomic), errors.Is(err, investments.ErrNegativeCash), errors.Is(err, investments.ErrNegativePosition), errors.Is(err, investments.ErrUnsupportedCurrency), errors.Is(err, investments.ErrOperationHasReconciliations), errors.Is(err, investments.ErrPositionHasOperations), errors.Is(err, investments.ErrAccountHasOperations), errors.Is(err, investments.ErrAccountHasPositions), errors.Is(err, investments.ErrPositionAlreadyExists), errors.Is(err, investments.ErrAssetAlreadyExists), errors.Is(err, investments.ErrFinancialAccountLinked), errors.Is(err, investments.ErrReconciliationConflict), errors.Is(err, investments.ErrInvalidReconciliationLink), errors.Is(err, investments.ErrAccountNotFound), errors.Is(err, investments.ErrPositionNotFound), errors.Is(err, investments.ErrOperationNotFound), errors.Is(err, investments.ErrAssetNotFound):
		return err.Error() + "; nothing was written. Check investment eligibility"
	case errors.Is(err, sql.ErrNoRows):
		return "referenced record not found; nothing was written. Check the category or account identifier"
	case errors.Is(err, goals.ErrNotFound), errors.Is(err, goals.ErrInvalidInput), errors.Is(err, scenarios.ErrScenarioNotFound), errors.Is(err, scenarios.ErrTransactionNotFound), errors.Is(err, recurrences.ErrNotFound):
		return err.Error() + "; nothing was written. Check the identifier and planning fields"
	case errors.Is(err, recurrences.ErrLinkedToAutomationRule), errors.Is(err, scenarios.ErrScenarioLinkedToAutomationRule):
		return "recurring commitment is targeted by an automation rule; nothing was written. Remove its reconcile action before deleting"
	case errors.Is(err, payables.ErrNotFound), errors.Is(err, payables.ErrLinkNotFound), errors.Is(err, transactions.ErrAccountNotFound), errors.Is(err, transactions.ErrAccountArchived), errors.Is(err, transactions.ErrAccountNotManual), errors.Is(err, transactions.ErrAccountHasMovements), errors.Is(err, transactions.ErrAccountNotActiveManual), errors.Is(err, transactions.ErrInvalidTransfer), errors.Is(err, transactions.ErrTransferLinked), errors.Is(err, transactions.ErrTransferNotFound), errors.Is(err, transactions.ErrInvestmentLinked), errors.Is(err, transactions.ErrNotManual), errors.Is(err, transactions.ErrTransactionNotFound), errors.Is(err, categories.ErrCategoryInvalid), errors.Is(err, categories.ErrNotFound), errors.Is(err, automation.ErrNotFound), errors.Is(err, automation.ErrInvalidActionTarget), errors.Is(err, recurrences.ErrAccountNotFound), errors.Is(err, categories.ErrTransactionNotFound):
		return err.Error() + "; nothing was written"
	case errors.Is(err, errMCPWriteInput), errors.Is(err, errMCPWriteKey), errors.Is(err, errMCPWriteTooLarge), errors.Is(err, errMCPWriteAffected), errors.Is(err, ErrMCPWriteConflict), errors.Is(err, ErrMCPWriteUncertain), errors.Is(err, ErrMCPWriteForbidden):
		return err.Error()
	default:
		return "financial write unavailable; nothing was written. Try again later"
	}
}

// MCPWriteInputSchema publishes the same body fields as the corresponding REST handler.
func MCPWriteInputSchema(operation string) any {
	var typ reflect.Type
	switch operation {
	case "create_manual_account", "update_manual_account":
		typ = reflect.TypeFor[manualAccountRequest]()
	case "adjust_manual_account":
		typ = reflect.TypeFor[manualAccountAdjustmentRequest]()
	case "create_transfer":
		typ = reflect.TypeFor[transferWriteRequest]()
	case "create_payable":
		typ = reflect.TypeFor[payableCreateRequest]()
	case "update_payable":
		typ = reflect.TypeFor[payableUpdateRequest]()
	case "create_payable_link":
		typ = reflect.TypeFor[payableLinkWriteRequest]()
	case "delete_payable_link":
		typ = reflect.TypeFor[payableUnlinkWriteRequest]()
	case "create_investment_account":
		typ = reflect.TypeFor[investmentAccountCreateRequest]()
	case "update_investment_account":
		typ = reflect.TypeFor[investmentAccountUpdateRequest]()
	case "create_investment_position":
		typ = reflect.TypeFor[investmentPositionCreateRequest]()
	case "update_investment_position":
		typ = reflect.TypeFor[investmentPositionUpdateRequest]()
	case "create_investment_operation", "update_investment_operation":
		typ = reflect.TypeFor[investmentOperationRequest]()
	case "create_manual_transaction", "update_manual_transaction":
		typ = reflect.TypeFor[manualTransactionRequest]()
	case "assign_transaction_category":
		typ = reflect.TypeFor[transactionCategoryRequest]()
	case "set_transaction_inclusion":
		typ = reflect.TypeFor[transactionInclusionRequest]()
	case "create_category":
		typ = reflect.TypeFor[categoryCreateRequest]()
	case "update_category":
		typ = reflect.TypeFor[categoryUpdateRequest]()
	case "create_automation_rule", "update_automation_rule":
		typ = reflect.TypeFor[ruleWriteRequest]()
	case "create_goal", "update_goal":
		typ = reflect.TypeFor[goalRequest]()
	case "create_scenario", "update_scenario":
		typ = reflect.TypeFor[scenarioCreateRequest]()
	case "create_planned_transaction", "update_planned_transaction":
		typ = reflect.TypeFor[scenarioTransactionWriteRequest]()
	case "create_recurring_commitment", "update_recurring_commitment":
		typ = reflect.TypeFor[recurringCommitmentWriteRequest]()
	default:
		typ = reflect.TypeFor[struct{}]()
	}
	schema, err := jsonschema.ForType(typ, &jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{reflect.TypeFor[investmentDecimal](): {Type: "string", Pattern: plainWriteDecimal.String(), MaxLength: new(64), Description: "Exact native BRL decimal string; no exponent."}, reflect.TypeFor[investmentText](): {Types: []string{"string", "null"}}, reflect.TypeFor[decimal.Decimal](): {Type: "string", Description: "Signed exact decimal string, nonzero, at most 64 characters; no exponent; at most 4 decimal places and below 10^13 in absolute value."}}})
	if err != nil {
		panic(err)
	}
	if operation == "create_manual_account" {
		schema.Required = []string{"name"}
	}
	if operation == "update_manual_account" {
		schema.Required = []string{"name", "currency_code", "opening_balance", "archived"}
	}
	if operation == "create_payable" {
		schema.Required = []string{"kind", "name", "total_amount"}
	}
	switch operation {
	case "create_investment_account":
		schema.Required = []string{"name"}
	case "update_investment_account", "update_investment_position":
		schema.Required = nil
	case "create_investment_position":
		schema.Required = []string{"account_id", "occurred_on"}
	case "create_investment_operation", "update_investment_operation":
		schema.Required = []string{"account_id", "kind", "occurred_on"}
		schema.Properties["kind"] = &jsonschema.Schema{Type: "string", Enum: []any{"initial_balance", "deposit", "withdrawal", "buy", "sell", "income", "fee", "tax", "valuation"}}
	}
	// REST PATCH fields and nullable optional category selection remain optional.
	if operation == "update_category" {
		schema.Required = nil
	}
	if operation == "create_goal" || operation == "update_goal" {
		schema.Properties["target_amount"] = &jsonschema.Schema{Type: "string", Description: "Positive exact BRL decimal string; at most 64 characters, no exponent; at most 4 decimal places and below 10^13."}
		first, last := 1.0, float64(goals.LastDayOfMonth)
		schema.Properties["contribution_day"].Minimum, schema.Properties["contribution_day"].Maximum = &first, &last
		schema.Properties["contribution_day"].Description = "Day of the month (1-31) the active goal's contribution is projected on; 31 is the last day of any month. Omitted keeps the stored day (31 on a new goal)."
		schema.Required = []string{"name", "metric", "target_amount"}
	}
	if operation == "create_recurring_commitment" || operation == "update_recurring_commitment" {
		schema.Required = []string{"name", "kind", "amount", "category_id", "cadence", "day_of_month", "start_date", "is_active"}
	}
	if operation == "create_planned_transaction" || operation == "update_planned_transaction" {
		schema.Required = []string{"description", "amount", "projected_at"}
	}
	if operation == "create_manual_transaction" || operation == "update_manual_transaction" {
		schema.Required = []string{"account_id", "description", "amount", "occurred_at"}
	}
	if strings.HasSuffix(operation, "automation_rule") && !strings.HasPrefix(operation, "delete") {
		schema.Required = []string{"name", "is_active", "logic_operator", "conditions", "actions"}
	}
	var optionalTargets func(*jsonschema.Schema)
	optionalTargets = func(s *jsonschema.Schema) {
		if s == nil {
			return
		}
		if operation == "create_transfer" && s.Properties["occurred_at"] != nil {
			s.Required = []string{"account_id", "description", "amount", "occurred_at"}
		}
		if s.Properties["scenario_id"] != nil && s.Properties["type"] != nil {
			s.Required = []string{"type"}
		}
		for _, child := range s.Properties {
			optionalTargets(child)
		}
		for _, child := range s.Defs {
			optionalTargets(child)
		}
		optionalTargets(s.Items)
	}
	optionalTargets(schema)
	properties := map[string]any{"data": schema}
	required := []string{"data"}
	if strings.HasSuffix(operation, "planned_transaction") {
		properties["scenario_id"] = map[string]any{"type": "string", "description": "Parent standalone scenario UUID; the transaction must belong to it."}
		required = append(required, "scenario_id")
	}
	if !strings.HasPrefix(operation, "create_") {
		properties["id"] = map[string]any{"type": "string", "description": "Existing UUID"}
		required = append(required, "id")
	}
	if mcpWriteTakesKey(operation) {
		properties["idempotency_key"] = map[string]any{"type": "string", "minLength": 8, "maxLength": 128, "description": "Unique per intended change: 8-128 printable ASCII characters without spaces or commas. Repeating a call with the same key and arguments returns the first result instead of writing again."}
		required = append(required, "idempotency_key")
	}
	defs := schema.Defs
	schema.Defs = nil
	root := map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	// A null $defs is invalid JSON Schema and clients such as ChatGPT reject the tool.
	if len(defs) > 0 {
		root["$defs"] = defs
	}
	return root
}

func mcpTransactionLinks(ctx context.Context, q transactions.Querier, id string) ([]map[string]string, error) {
	links := []map[string]string{}
	for _, source := range []struct{ kind, query string }{
		{"payable", `SELECT id,payable_id,linked_amount FROM payable_transaction_links WHERE transaction_id=? ORDER BY id`},
		{"scenario", `SELECT id,scenario_id,COALESCE(linked_amount,allocated_amount,0) FROM scenario_realizations WHERE transaction_id=? ORDER BY id`},
		{"investment", `SELECT id,operation_id,amount FROM investment_reconciliations WHERE financial_transaction_id=? ORDER BY id`},
	} {
		rows, err := q.QueryContext(ctx, source.query, id)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var link, target, amount string
			if err = rows.Scan(dbtypes.ID(&link), dbtypes.ID(&target), dbtypes.Decimal(&amount)); err != nil {
				rows.Close()
				return nil, err
			}
			links = append(links, map[string]string{"kind": source.kind, "link_id": link, "target_id": target, "amount": amount})
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return links, nil
}
