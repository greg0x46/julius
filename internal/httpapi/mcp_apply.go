package httpapi

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/greg0x46/julius/internal/db"
	"github.com/greg0x46/julius/internal/quotes"
	"github.com/greg0x46/julius/internal/transactions"
)

// MCPWriteGuard confirms, inside the write's transaction, that the caller may
// still write. An error rolls everything back.
type MCPWriteGuard func(context.Context, transactions.Querier) error

// MCPWriteOutcome is what one applied write reports to the client.
type MCPWriteOutcome struct {
	Operation     string            `json:"operation"`
	Result        MCPWriteResult    `json:"result"`
	AffectedIDs   []string          `json:"affected_ids"`
	AffectedCount int               `json:"affected_count"`
	Before        []json.RawMessage `json:"before,omitempty"`
	Effect        string            `json:"effect,omitempty"`
	Replayed      bool              `json:"replayed,omitempty"`
}

var (
	ErrMCPWriteConflict  = errors.New("the data changed while this write was being applied; nothing was written. Read it again before repeating the call")
	ErrMCPWriteUncertain = errors.New("503: the result could not be confirmed and the change may have been applied. Read the data before repeating; to repeat a call that takes an idempotency_key, send the same key and arguments")
	ErrMCPWriteForbidden = errors.New("write permission was revoked, reduced or expired; nothing was written")

	errMCPWriteKey      = errors.New("idempotency_key was already used with different arguments; nothing was written. Use a new key for a new change")
	errMCPWriteTooLarge = errors.New("this change involves too much data for MCP; nothing was written. Use Julius")
	errMCPWriteAffected = errors.New("this change affects more than 100 records; nothing was written. Use Julius")
	errMCPWriteRace     = errors.New("concurrent write")
)

// mcpOwnerID scopes idempotency keys: auth_owner has exactly one row.
const mcpOwnerID = 1

const mcpWriteAttempts = 5

// mcpWriteTakesKey reports whether repeating the operation could add a record
// again. The others fail or reach the same state when repeated.
func mcpWriteTakesKey(operation string) bool {
	return strings.HasPrefix(operation, "create_") || operation == "adjust_manual_account"
}

// ApplyMCPWrite validates and applies one write. Nothing is written when it
// returns an error, except ErrMCPWriteUncertain.
func ApplyMCPWrite(ctx context.Context, conn *sql.DB, in MCPWriteRequest, guard MCPWriteGuard) (MCPWriteOutcome, error) {
	for attempt := 1; ; attempt++ {
		outcome, err := applyMCPWrite(ctx, conn, in, guard)
		if !errors.Is(err, errMCPWriteRace) {
			return outcome, err
		}
		if attempt == mcpWriteAttempts {
			return MCPWriteOutcome{}, ErrMCPWriteConflict
		}
		select {
		case <-ctx.Done():
			return MCPWriteOutcome{}, ErrMCPWriteConflict
		case <-time.After(time.Duration(attempt)*10*time.Millisecond + rand.N(20*time.Millisecond)):
		}
	}
}

func applyMCPWrite(ctx context.Context, conn *sql.DB, in MCPWriteRequest, guard MCPWriteGuard) (MCPWriteOutcome, error) {
	// Before the preview: the applied write may have made its own repetition
	// invalid, such as a link that now exists.
	if outcome, found, err := mcpWriteReceipt(ctx, conn, in); err != nil {
		return outcome, err
	} else if found {
		// The caller may have lost access while it waited.
		if err = guard(ctx, conn); err != nil {
			return MCPWriteOutcome{}, err
		}
		return outcome, nil
	}
	preview, err := PreviewMCPWrite(ctx, conn, in)
	if err != nil {
		return MCPWriteOutcome{}, err
	}
	if raw, err := json.Marshal(preview); err != nil || len(raw) > mcpMaxOutput {
		return MCPWriteOutcome{}, errMCPWriteTooLarge
	}
	return ExecuteMCPWrite(ctx, conn, preview, guard)
}

// ExecuteMCPWrite applies a preview in one serializable transaction: permission,
// idempotency, the check that the previewed data is still current, every
// mutation and the receipt commit together or not at all.
func ExecuteMCPWrite(ctx context.Context, conn *sql.DB, preview MCPWritePreview, guard MCPWriteGuard) (MCPWriteOutcome, error) {
	outcome, err := executeMCPWrite(ctx, conn, preview, guard)
	if db.IsSerializationFailure(err) {
		err = errMCPWriteRace
	}
	if err != nil {
		return MCPWriteOutcome{}, err
	}
	if !outcome.Replayed && investmentWrite(preview.Request.Operation) {
		// As in REST: the write may have left an asset without its prices.
		quotes.RequestBackfill()
	}
	return outcome, nil
}

func executeMCPWrite(ctx context.Context, conn *sql.DB, preview MCPWritePreview, guard MCPWriteGuard) (MCPWriteOutcome, error) {
	in := preview.Request
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return MCPWriteOutcome{}, err
	}
	defer tx.Rollback()
	if err = guard(ctx, tx); err != nil {
		return MCPWriteOutcome{}, err
	}
	if outcome, found, err := mcpWriteReceipt(ctx, tx, in); found || err != nil {
		return outcome, err
	}
	if err = checkMCPPreview(ctx, tx, preview); err != nil {
		return MCPWriteOutcome{}, err
	}
	result, err := runMCPWrite(ctx, tx, in)
	if err != nil {
		return MCPWriteOutcome{}, err
	}
	outcome := MCPWriteOutcome{
		Operation: in.Operation, Result: result, AffectedCount: preview.AffectedCount, Before: preview.Before, Effect: preview.Effect,
		AffectedIDs: append(append([]string{}, preview.AffectedIDs...), mcpCreatedIDs(in.Operation, result.Data)...),
	}
	if err = saveMCPWriteReceipt(ctx, tx, in, outcome); err != nil {
		return MCPWriteOutcome{}, err
	}
	if err = tx.Commit(); err != nil {
		if db.IsSerializationFailure(err) {
			return MCPWriteOutcome{}, err
		}
		return MCPWriteOutcome{}, ErrMCPWriteUncertain
	}
	return outcome, nil
}

func runMCPWrite(ctx context.Context, tx *sql.Tx, in MCPWriteRequest) (MCPWriteResult, error) {
	run := runMCPLedgerWrite
	switch {
	case isMCPAccountsWrite(in.Operation):
		run = runMCPAccountsWrite
	case investmentWrite(in.Operation):
		run = runMCPInvestmentWrite
	case isMCPPlanningWrite(in.Operation):
		run = runMCPPlanningWrite
	}
	value, err := run(ctx, tx, in)
	if err != nil {
		return MCPWriteResult{}, err
	}
	result := MCPWriteResult{Status: http.StatusOK}
	switch {
	case strings.HasPrefix(in.Operation, "create_"):
		result.Status = http.StatusCreated
	case strings.HasPrefix(in.Operation, "delete_"):
		result.Status = http.StatusNoContent
	}
	if value != nil {
		if result.Data, err = json.Marshal(value); err != nil {
			return MCPWriteResult{}, err
		}
	}
	return result, nil
}

// mcpCreatedIDs lists the records a create returned, for the affected IDs.
func mcpCreatedIDs(operation string, data json.RawMessage) []string {
	if !strings.HasPrefix(operation, "create_") {
		return nil
	}
	if operation == "create_automation_rule" {
		var created ruleWriteResultDTO
		_ = json.Unmarshal(data, &created)
		return []string{created.Rule.ID}
	}
	if operation == "create_transfer" {
		var created transactions.AccountTransfer
		_ = json.Unmarshal(data, &created)
		ids := []string{created.ID, created.Source.TransactionID, created.Destination.TransactionID}
		if created.Fee != nil {
			ids = append(ids, created.Fee.TransactionID)
		}
		return ids
	}
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(data, &created)
	return []string{created.ID}
}

// mcpWriteFingerprint identifies a request regardless of JSON formatting.
func mcpWriteFingerprint(in MCPWriteRequest) (string, error) {
	var data any
	if err := json.Unmarshal(in.Data, &data); err != nil {
		return "", errMCPWriteInput
	}
	encoded, err := json.Marshal([]any{in.Operation, in.ID, in.ScenarioID, data})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

// mcpWriteReceipt returns the outcome already stored for the request's key. The
// receipt omits Before, which described the data prior to the original write.
func mcpWriteReceipt(ctx context.Context, q transactions.Querier, in MCPWriteRequest) (MCPWriteOutcome, bool, error) {
	var outcome MCPWriteOutcome
	if !mcpWriteTakesKey(in.Operation) || !validManualIdempotencyKey(in.IdempotencyKey) {
		return outcome, false, nil // PreviewMCPWrite refuses it
	}
	var hash, response string
	err := q.QueryRowContext(ctx, `SELECT request_hash,response FROM mcp_write_idempotency WHERE owner_id=? AND idempotency_key=?`, mcpOwnerID, in.IdempotencyKey).Scan(&hash, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return outcome, false, nil
	}
	if err != nil {
		return outcome, false, err
	}
	fingerprint, err := mcpWriteFingerprint(in)
	if err != nil {
		return outcome, false, err
	}
	if fingerprint != hash {
		return outcome, false, errMCPWriteKey
	}
	if err = json.Unmarshal([]byte(response), &outcome); err != nil {
		return outcome, false, err
	}
	outcome.Replayed = true
	return outcome, true, nil
}

func saveMCPWriteReceipt(ctx context.Context, q transactions.Querier, in MCPWriteRequest, outcome MCPWriteOutcome) error {
	if !mcpWriteTakesKey(in.Operation) {
		return nil
	}
	fingerprint, err := mcpWriteFingerprint(in)
	if err != nil {
		return err
	}
	outcome.Before = nil
	response, err := json.Marshal(outcome)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(ctx, `INSERT INTO mcp_write_idempotency(owner_id,idempotency_key,request_hash,response,created_at) VALUES(?,?,?,?,?)`, mcpOwnerID, in.IdempotencyKey, fingerprint, string(response), db.FormatTime(time.Now()))
	if db.IsUniqueViolation(err) {
		// Another process applied the same key first; the next attempt replays it.
		return errMCPWriteRace
	}
	return err
}
