package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/httpapi"
	"github.com/greg0x46/julius/internal/mcpaccess"
	"github.com/greg0x46/julius/internal/settings"
	"github.com/greg0x46/julius/internal/transactions"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// writeIdentity is the caller of a tool: the hash of its access token, the
// authorization behind it, which outlives the token, and the current scope.
type writeIdentity struct{ Hash, Authorization, Scope string }
type writeContextKey struct{}
type writeToolInput struct {
	ID             string         `json:"id,omitempty"`
	ScenarioID     string         `json:"scenario_id,omitempty"`
	Data           map[string]any `json:"data"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
}

// writeToolOutput only describes an applied write; anything else is a tool error.
type writeToolOutput struct {
	State string `json:"state"`
	httpapi.MCPWriteOutcome
}

var writeOperations = []string{"assign_transaction_category", "set_transaction_inclusion", "create_manual_transaction", "update_manual_transaction", "delete_manual_transaction", "create_category", "update_category", "create_automation_rule", "update_automation_rule", "delete_automation_rule", "create_goal", "update_goal", "delete_goal", "create_scenario", "update_scenario", "delete_scenario", "create_planned_transaction", "update_planned_transaction", "delete_planned_transaction", "create_recurring_commitment", "update_recurring_commitment", "delete_recurring_commitment", "create_manual_account", "update_manual_account", "adjust_manual_account", "create_transfer", "delete_transfer", "create_payable", "update_payable", "delete_payable", "create_payable_link", "delete_payable_link", "create_investment_account", "update_investment_account", "delete_investment_account", "create_investment_position", "update_investment_position", "delete_investment_position", "create_investment_operation", "update_investment_operation", "delete_investment_operation"}

// writeAnnotations: creations and balance adjustments only add records, the
// rest replace or remove data. Repeating any of them has no further effect,
// because the ones that add records take an idempotency_key.
func writeAnnotations(operation string) *sdk.ToolAnnotations {
	destructive, openWorld := !strings.HasPrefix(operation, "create_") && operation != "adjust_manual_account", false
	return &sdk.ToolAnnotations{DestructiveHint: &destructive, IdempotentHint: true, OpenWorldHint: &openWorld}
}

func writeDescription(operation string) string {
	text := "Runs " + operation + " in Julius and saves it immediately, with no further confirmation in Julius. Requires mcp:write. "
	if strings.HasPrefix(operation, "delete_") {
		text += "Deletion cannot be undone through MCP; pass data {}. "
	}
	if strings.HasPrefix(operation, "create_") || operation == "adjust_manual_account" {
		text += "Requires idempotency_key: after a timeout or an unconfirmed result, repeat with the same key and arguments to get the first result instead of a duplicate. "
	}
	return text + "Returns state applied with the result, affected_ids and the data before the change (before), which also lists linked and referenced records. An error means nothing was written, unless it says the result could not be confirmed: then read the data before repeating. Data fields are published in inputSchema. Planning, payable and manual investment amounts are BRL. Account balances, adjustments and transfer movements use each account's original currency. Investment operations preserve provider-owned holdings and balances; local manual positions inside integrated custody are editable. Fees/taxes follow the investment ledger; no transfers or reconciliation writes. Standalone scenarios affect MCP projections only when explicitly selected in scenario_ids; recurrence schedules follow active commitment selection. No retroactive rule application."
}

func (o *oauthServer) registerWrites(server *sdk.Server) {
	outputSchema, err := jsonschema.For[writeToolOutput](&jsonschema.ForOptions{TypeSchemas: map[reflect.Type]*jsonschema.Schema{reflect.TypeFor[json.RawMessage](): {}}})
	if err != nil {
		panic(err)
	}
	// One write at a time in this process, so that parallel calls queue instead
	// of failing as conflicts. Other processes are held off by the database.
	queue := make(chan struct{}, 1)
	for _, operation := range writeOperations {
		sdk.AddTool(server, &sdk.Tool{Name: operation, OutputSchema: outputSchema, InputSchema: httpapi.MCPWriteInputSchema(operation), Description: writeDescription(operation), Annotations: writeAnnotations(operation)}, func(ctx context.Context, _ *sdk.CallToolRequest, in writeToolInput) (*sdk.CallToolResult, writeToolOutput, error) {
			identity, _ := ctx.Value(writeContextKey{}).(writeIdentity)
			if !canWrite(identity.Scope) {
				return nil, writeToolOutput{}, errors.New("mcp:write scope required; nothing was written")
			}
			data, err := json.Marshal(in.Data)
			if err != nil {
				return nil, writeToolOutput{}, errors.New("invalid data; nothing was written")
			}
			select {
			case queue <- struct{}{}:
				defer func() { <-queue }()
			case <-ctx.Done():
				return nil, writeToolOutput{}, errors.New("timed out waiting for other writes; nothing was written")
			}
			outcome, err := httpapi.ApplyMCPWrite(ctx, o.store.DB, httpapi.MCPWriteRequest{Operation: operation, ID: in.ID, ScenarioID: in.ScenarioID, Data: data, IdempotencyKey: in.IdempotencyKey}, func(ctx context.Context, q transactions.Querier) error {
				return o.requireWriteGrant(ctx, q, identity.Hash)
			})
			if err != nil {
				return nil, writeToolOutput{}, errors.New(httpapi.MCPWriteError(err))
			}
			return nil, writeToolOutput{State: "applied", MCPWriteOutcome: outcome}, nil
		})
	}
}

// requireWriteGrant checks the access token against the current settings and
// authorization: the call may have waited in the queue since it was authenticated.
func (o *oauthServer) requireWriteGrant(ctx context.Context, q transactions.Querier, hash string) error {
	enabled, err := mcpaccess.Enabled(ctx, q)
	if err != nil {
		return err
	}
	authenticated, err := settings.AuthenticationEnabled(ctx, q)
	if err != nil {
		return err
	}
	if !enabled || !authenticated {
		return httpapi.ErrMCPWriteForbidden
	}
	var scope, tokenScope string
	now := db.FormatTime(o.store.Now())
	err = q.QueryRowContext(ctx, `SELECT a.scope,g.scope FROM oauth_grants g JOIN mcp_authorizations a ON a.id=g.authorization_id WHERE g.token_hash=? AND g.kind='access' AND g.resource=? AND g.expires_at>? AND g.revision=(SELECT revision FROM auth_owner WHERE id=1) AND a.revoked_at IS NULL AND a.expires_at>? AND a.revision=(SELECT revision FROM auth_owner WHERE id=1)`, hash, o.resource(), now, now).Scan(&scope, &tokenScope)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && !canWrite(mcpaccess.Narrowest(scope, tokenScope))) {
		return httpapi.ErrMCPWriteForbidden
	}
	return err
}
