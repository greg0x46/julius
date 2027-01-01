package httpapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/greg0x46/julius/internal/db/dbtest"
	"github.com/greg0x46/julius/internal/httpapi"
	"github.com/greg0x46/julius/internal/transactions"
)

// TestMCPWriteUsesOneTransaction runs a lifecycle of every operation on a
// connection that refuses any statement outside a serializable transaction.
func TestMCPWriteUsesOneTransaction(t *testing.T) {
	conn := dbtest.OpenSQLite(t)
	account := planningCash(t, conn, "BRL", "1000")
	var seq int
	var name, path string
	if err := conn.QueryRow("PRAGMA database_list").Scan(&seq, &name, &path); err != nil {
		t.Fatal(err)
	}
	interceptor := &planningAtomicConnector{backend: conn.Driver(), path: path}
	guarded := sql.OpenDB(interceptor)
	guarded.SetMaxOpenConns(1)
	defer guarded.Close()

	writes := 0
	apply := func(operation, scenario, id string, data map[string]any) string {
		t.Helper()
		outcome, err := executeWrite(context.Background(), guarded, plannedPreview(t, conn, operation, scenario, id, data))
		writes++
		if err != nil || interceptor.begins != writes {
			t.Fatalf("%s: %v, %d transactions for %d writes", operation, err, interceptor.begins, writes)
		}
		for _, affected := range outcome.AffectedIDs {
			if affected == "" {
				t.Fatalf("%s reported an empty ID: %v", operation, outcome.AffectedIDs)
			}
		}
		if outcome.Result.Status == 204 || len(outcome.AffectedIDs) == 0 {
			return ""
		}
		if operation == "create_automation_rule" {
			return outcome.AffectedIDs[len(outcome.AffectedIDs)-1]
		}
		var item struct{ ID string }
		_ = json.Unmarshal(outcome.Result.Data, &item)
		return item.ID
	}
	type data = map[string]any
	none := data{}

	category := apply("create_category", "", "", data{"name": "Synthetic", "kind": "expense", "icon": "coffee", "color": "#2a78d6"})
	apply("update_category", "", category, data{"name": "Synthetic food"})
	rule := data{"name": "Synthetic", "is_active": true, "logic_operator": "and", "conditions": []any{data{"field": "description", "operator": "contains", "value": "Synthetic"}}, "actions": []any{data{"type": "set_category", "category_id": category}}}
	ruleID := apply("create_automation_rule", "", "", rule)
	apply("update_automation_rule", "", ruleID, rule)
	movement := func(amount string) data {
		return data{"account_id": account, "description": "Synthetic", "amount": amount, "occurred_at": "2026-10-01"}
	}
	entry := apply("create_manual_transaction", "", "", movement("-10"))
	apply("update_manual_transaction", "", entry, movement("-11"))
	apply("assign_transaction_category", "", entry, data{"category_id": category})
	apply("set_transaction_inclusion", "", entry, data{"state": "ignored"})
	apply("set_transaction_inclusion", "", entry, data{"state": "considered"})
	payable := apply("create_payable", "", "", data{"name": "Synthetic", "kind": "debt", "total_amount": "50"})
	apply("update_payable", "", payable, data{"name": "Synthetic debt", "total_amount": "60"})
	link := apply("create_payable_link", "", "", data{"payable_id": payable, "transaction_id": entry})
	apply("delete_payable_link", "", link, data{"payable_id": payable})
	apply("delete_payable", "", payable, none)
	apply("delete_manual_transaction", "", entry, none)
	apply("delete_automation_rule", "", ruleID, none)

	goal := data{"name": "Synthetic", "metric": "invested_value", "target_amount": "1000"}
	goalID := apply("create_goal", "", "", goal)
	apply("update_goal", "", goalID, goal)
	apply("delete_goal", "", goalID, none)
	scenario := apply("create_scenario", "", "", data{"name": "Synthetic"})
	apply("update_scenario", "", scenario, data{"name": "Synthetic trip"})
	planned := data{"description": "Synthetic", "amount": "-5", "projected_at": "2026-11-10"}
	plannedID := apply("create_planned_transaction", scenario, "", planned)
	apply("update_planned_transaction", scenario, plannedID, planned)
	apply("delete_planned_transaction", scenario, plannedID, none)
	apply("delete_scenario", "", scenario, none)
	recurring := data{"name": "Synthetic", "kind": "expense", "amount": "10", "category_id": category, "cadence": "monthly", "day_of_month": 5, "start_date": "2026-01-01", "is_active": true}
	recurringID := apply("create_recurring_commitment", "", "", recurring)
	apply("update_recurring_commitment", "", recurringID, recurring)
	apply("delete_recurring_commitment", "", recurringID, none)

	other := apply("create_manual_account", "", "", mcpAccountData("BRL", "0"))
	apply("update_manual_account", "", other, mcpAccountData("BRL", "1"))
	apply("adjust_manual_account", "", other, data{"amount": "1", "description": "Synthetic"})
	incoming := movement("10")
	incoming["account_id"] = other
	transfer := apply("create_transfer", "", "", data{"source": movement("-10"), "destination": incoming})
	apply("delete_transfer", "", transfer, none)

	custody := apply("create_investment_account", "", "", data{"name": "Synthetic"})
	apply("update_investment_account", "", custody, data{"name": "Synthetic custody"})
	position := apply("create_investment_position", "", "", data{"account_id": custody, "name": "Synthetic asset", "occurred_on": "2026-09-01"})
	apply("update_investment_position", "", position, data{"notes": "Synthetic"})
	deposit := data{"account_id": custody, "kind": "deposit", "amount": "10", "occurred_on": "2026-09-01"}
	operation := apply("create_investment_operation", "", "", deposit)
	apply("update_investment_operation", "", operation, deposit)
	apply("delete_investment_operation", "", operation, none)
	apply("delete_investment_position", "", position, none)
	apply("delete_investment_account", "", custody, none)
}

// The receipt answers before validation: the write itself may have made its
// repetition invalid.
func TestApplyMCPWriteReplaysAfterTheDataChanged(t *testing.T) {
	dbtest.Each(t, func(t *testing.T, conn *sql.DB) {
		ctx := context.Background()
		account := planningCash(t, conn, "BRL", "100")
		raw, _ := json.Marshal(map[string]any{"account_id": account, "description": "Synthetic", "amount": "-10", "occurred_at": "2026-10-01"})
		in := httpapi.MCPWriteRequest{Operation: "create_manual_transaction", Data: raw, IdempotencyKey: uuid.NewString()}
		first, err := httpapi.ApplyMCPWrite(ctx, conn, in, allowWrite)
		if err != nil {
			t.Fatal(err)
		}
		planningExec(t, conn, `UPDATE financial_accounts SET archived_at=created_at WHERE id=?`, account)
		again, err := httpapi.ApplyMCPWrite(ctx, conn, in, allowWrite)
		if err != nil || !again.Replayed || again.AffectedIDs[0] != first.AffectedIDs[0] {
			t.Fatalf("replay: %+v %v", again, err)
		}
		forbid := func(context.Context, transactions.Querier) error { return httpapi.ErrMCPWriteForbidden }
		if denied, err := httpapi.ApplyMCPWrite(ctx, conn, in, forbid); !errors.Is(err, httpapi.ErrMCPWriteForbidden) || denied.Result.Data != nil {
			t.Fatalf("replay without permission: %+v %v", denied, err)
		}
		in.IdempotencyKey = uuid.NewString()
		if _, err = httpapi.ApplyMCPWrite(ctx, conn, in, allowWrite); err == nil {
			t.Fatal("new write on an archived account accepted")
		}
		mcpCount(t, conn, "financial_transactions", 1)
	})
}
