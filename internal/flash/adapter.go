// Package flash syncs a Flash (benefits card) statement through the API its
// own web app uses. That API is private and undocumented: everything read
// from it is validated, and an unknown value is rejected instead of guessed.
//
// The web login is protected by a captcha, so this package never signs in. It
// renews a session the owner opened in the browser; when Flash refuses it, the
// run fails asking for new credentials.
package flash

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/greg0x46/julius/internal/pluggy"
)

// Config holds the endpoints and limits; tests point the URLs at a local server.
type Config struct {
	AuthURL       string // Cognito endpoint of the web app
	ClientID      string // public Cognito client id of the web app
	EntranceURL   string // access list and access tokens
	StatementURL  string // tRPC root of the statement
	Timeout       time.Duration
	MaxAttempts   int
	MaxPages      int
	MaxRetryAfter time.Duration
}

func DefaultConfig() Config {
	return Config{
		AuthURL:       "https://hros-auth.flashapp.services/",
		ClientID:      "4r4ki1jqohppg2dko3uf7rvq13",
		EntranceURL:   "https://flashos-entrance.us.flashapp.services",
		StatementURL:  "https://corporate-card-bff.us.flashapp.services/bff/trpc",
		Timeout:       35 * time.Second,
		MaxAttempts:   3,
		MaxPages:      1000,
		MaxRetryAfter: time.Minute,
	}
}

const (
	institution      = "Flash"
	pageSize         = 10 // what the web app requests
	maxResponseBytes = 32 << 20
	expiryMargin     = 2 * time.Minute
	// accessTokenTTL is under the 30 minutes Flash issues them for.
	accessTokenTTL = 25 * time.Minute
)

// access is one employment the signed-in person can open.
type access struct {
	CompanyID  string `json:"companyId"`
	EmployeeID string `json:"employeeId"`
	Name       string `json:"name"`
	Hidden     bool   `json:"hidden"`
}

type token struct {
	value   string
	expires time.Time
}

// Adapter implements syncsvc.Provider for one Flash session.
type Adapter struct {
	config  Config
	session Session
	writer  pluggy.RawEnvelopeWriter
	client  *http.Client
	store   Store
	sleep   func(context.Context, time.Duration) error

	idToken      token
	accessTokens map[string]token
	accesses     []access
	accessesRaw  string
	pagesRead    map[string]int                       // statement pages by employment, re-reads included
	statements   map[string][]pluggy.TransactionsPage // by account id
	stored       map[string]string                    // status of the movements already imported
}

func NewAdapter(config Config, session Session, writer pluggy.RawEnvelopeWriter, client *http.Client, store Store) *Adapter {
	if client == nil {
		client = &http.Client{Timeout: config.Timeout}
	}
	return &Adapter{config: config, session: session, writer: writer, client: client, store: store,
		sleep: sleepContext, accessTokens: map[string]token{}, statements: map[string][]pluggy.TransactionsPage{}, pagesRead: map[string]int{}}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

var safeMessages = map[string]string{
	"item_invalid_credentials": "The financial connection requires updated credentials",
	"item_unavailable":         "The financial connection has no safely updated products",
	"provider_unavailable":     "Financial provider is temporarily unavailable",
	"provider_rate_limited":    "Financial provider rate limit was exceeded",
	"provider_request_failed":  "Financial provider rejected a read request",
	"invalid_provider_payload": "The provider returned data that could not be processed safely",
	"payment_not_divided":      "A payment made with several benefits is waiting for the whole statement to be readable",
}

func providerError(code string, stage pluggy.FailureStage, rawID string, accountID *string) *pluggy.ProviderError {
	e := &pluggy.ProviderError{Code: code, Stage: stage, SafeMessage: safeMessages[code], ExternalAccountID: accountID}
	if rawID != "" {
		e.RawImportID = &rawID
	}
	return e
}

type request struct {
	method  string
	url     string
	body    []byte
	headers map[string]string
	stage   pluggy.FailureStage
	// scope is empty for token exchanges, whose responses are never stored.
	scope     pluggy.Scope
	accountID *string
	page      int
}

// do sends a request, retrying network errors, 429 and 5xx. It returns any
// other response as is.
func (a *Adapter) do(ctx context.Context, r request) (status int, content []byte, rawID string, err error) {
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, r.method, r.url, bytes.NewReader(r.body))
		if err != nil {
			return 0, nil, "", err
		}
		for name, value := range r.headers {
			req.Header.Set(name, value)
		}
		last := attempt >= a.config.MaxAttempts
		wait := time.Duration(attempt) * 250 * time.Millisecond

		resp, err := a.client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return 0, nil, "", ctx.Err()
			}
			if last {
				return 0, nil, "", providerError("provider_unavailable", r.stage, "", r.accountID)
			}
			if err := a.sleep(ctx, wait); err != nil {
				return 0, nil, "", err
			}
			continue
		}
		content, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
		resp.Body.Close()
		if len(content) > maxResponseBytes {
			return 0, nil, "", providerError("invalid_provider_payload", r.stage, "", r.accountID)
		}
		if readErr != nil {
			if ctx.Err() != nil {
				return 0, nil, "", ctx.Err()
			}
			if last {
				return 0, nil, "", providerError("provider_unavailable", r.stage, "", r.accountID)
			}
			if err := a.sleep(ctx, wait); err != nil {
				return 0, nil, "", err
			}
			continue
		}

		rawID := ""
		if r.scope != "" {
			headers := map[string]string{}
			for name := range resp.Header {
				headers[name] = resp.Header.Get(name)
			}
			rawID, err = a.writer.Write(ctx, pluggy.RawResponseEnvelope{
				Scope: r.scope, Method: r.method, Path: r.url, StatusCode: resp.StatusCode, Headers: headers,
				Content: content, PageSequence: r.page, RequestAttempt: attempt, ExternalAccountID: r.accountID,
				ReceivedAt: time.Now().UTC(),
			})
			if err != nil {
				return 0, nil, "", fmt.Errorf("persist raw import: %w", err)
			}
		}

		code := ""
		switch {
		case resp.StatusCode == http.StatusTooManyRequests:
			code = "provider_rate_limited"
			if seconds, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && seconds >= 0 {
				wait = time.Duration(seconds) * time.Second
			}
		case resp.StatusCode >= 500:
			code = "provider_unavailable"
		default:
			return resp.StatusCode, content, rawID, nil
		}
		if last || wait > a.config.MaxRetryAfter {
			return 0, nil, "", providerError(code, r.stage, rawID, r.accountID)
		}
		if err := a.sleep(ctx, wait); err != nil {
			return 0, nil, "", err
		}
	}
}

// identity returns a valid id token, renewing the browser session when needed.
func (a *Adapter) identity(ctx context.Context) (string, error) {
	if a.idToken.value != "" && time.Now().Before(a.idToken.expires) {
		return a.idToken.value, nil
	}
	params := map[string]string{"REFRESH_TOKEN": a.session.RefreshToken}
	if a.session.DeviceKey != "" {
		params["DEVICE_KEY"] = a.session.DeviceKey
	}
	body, err := json.Marshal(map[string]any{
		"AuthFlow": "REFRESH_TOKEN_AUTH", "ClientId": a.config.ClientID, "AuthParameters": params,
	})
	if err != nil {
		return "", err
	}
	status, content, _, err := a.do(ctx, request{
		method: http.MethodPost, url: a.config.AuthURL, body: body, stage: pluggy.StageAuth,
		headers: map[string]string{
			"Content-Type": "application/x-amz-json-1.1",
			"X-Amz-Target": "AWSCognitoIdentityProviderService.InitiateAuth",
		},
	})
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		var failure struct {
			Type string `json:"__type"`
		}
		_ = json.Unmarshal(content, &failure)
		if failure.Type == "NotAuthorizedException" {
			return "", providerError("item_invalid_credentials", pluggy.StageAuth, "", nil)
		}
		return "", providerError("provider_request_failed", pluggy.StageAuth, "", nil)
	}
	var payload struct {
		AuthenticationResult struct {
			IDToken      string `json:"IdToken"`
			RefreshToken string `json:"RefreshToken"`
			ExpiresIn    int    `json:"ExpiresIn"`
		} `json:"AuthenticationResult"`
	}
	if json.Unmarshal(content, &payload) != nil || payload.AuthenticationResult.IDToken == "" {
		return "", providerError("invalid_provider_payload", pluggy.StageAuth, "", nil)
	}
	result := payload.AuthenticationResult
	if result.RefreshToken != "" && result.RefreshToken != a.session.RefreshToken {
		// Kept even if the run is being cancelled: the old token may be gone.
		storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := a.store.RotateSession(storeCtx, a.session.RefreshToken, result.RefreshToken); err != nil {
			return "", fmt.Errorf("store renewed flash session: %w", err)
		}
		a.session.RefreshToken = result.RefreshToken
	}
	a.idToken = token{result.IDToken, time.Now().Add(time.Duration(result.ExpiresIn)*time.Second - expiryMargin)}
	return result.IDToken, nil
}

// accessToken exchanges the identity for a token scoped to one employment.
func (a *Adapter) accessToken(ctx context.Context, employeeID string) (string, error) {
	if cached := a.accessTokens[employeeID]; cached.value != "" && time.Now().Before(cached.expires) {
		return cached.value, nil
	}
	id, err := a.identity(ctx)
	if err != nil {
		return "", err
	}
	body, err := json.Marshal(map[string]string{"employeeId": employeeID})
	if err != nil {
		return "", err
	}
	status, content, _, err := a.do(ctx, request{
		method: http.MethodPost, url: a.config.EntranceURL + "/v1/tokens", body: body, stage: pluggy.StageAuth, accountID: &employeeID,
		headers: map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + id, "X-Flash-Auth": "Bearer " + id},
	})
	if err != nil {
		return "", err
	}
	if status < 200 || status > 299 {
		return "", providerError("provider_request_failed", pluggy.StageAuth, "", &employeeID)
	}
	var payload struct {
		Data struct {
			AccessToken string `json:"accessToken"`
		} `json:"data"`
	}
	if json.Unmarshal(content, &payload) != nil || payload.Data.AccessToken == "" {
		return "", providerError("invalid_provider_payload", pluggy.StageAuth, "", &employeeID)
	}
	a.accessTokens[employeeID] = token{payload.Data.AccessToken, time.Now().Add(accessTokenTTL)}
	return payload.Data.AccessToken, nil
}

// query runs one tRPC procedure for an employment and decodes its result into out.
func (a *Adapter) query(ctx context.Context, who access, procedure string, input any, scope pluggy.Scope, stage pluggy.FailureStage, page int, out any) (string, error) {
	accessToken, err := a.accessToken(ctx, who.EmployeeID)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(map[string]any{"0": input})
	if err != nil {
		return "", err
	}
	values := url.Values{"batch": {"1"}, "input": {string(encoded)}}
	status, content, rawID, err := a.do(ctx, request{
		method: http.MethodGet, url: a.config.StatementURL + "/" + procedure + "?" + values.Encode(),
		stage: stage, scope: scope, accountID: &who.EmployeeID, page: page,
		headers: map[string]string{"X-Flash-Auth": "Bearer " + accessToken, "Company-Id": who.CompanyID},
	})
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", providerError("provider_request_failed", stage, rawID, &who.EmployeeID)
	}
	var batch []struct {
		Result *struct {
			Data struct {
				JSON json.RawMessage `json:"json"`
			} `json:"data"`
		} `json:"result"`
	}
	if json.Unmarshal(content, &batch) != nil || len(batch) != 1 || batch[0].Result == nil ||
		len(batch[0].Result.Data.JSON) == 0 || json.Unmarshal(batch[0].Result.Data.JSON, out) != nil {
		return "", providerError("invalid_provider_payload", stage, rawID, &who.EmployeeID)
	}
	return rawID, nil
}

// GetSource lists the person's employments, the closest Flash has to an item.
func (a *Adapter) GetSource(ctx context.Context) (pluggy.SourceSnapshot, string, error) {
	id, err := a.identity(ctx)
	if err != nil {
		return pluggy.SourceSnapshot{}, "", err
	}
	status, content, rawID, err := a.do(ctx, request{
		method: http.MethodGet, url: a.config.EntranceURL + "/v1/auth/trpc/listAccesses",
		stage: pluggy.StageItem, scope: pluggy.ScopeItem, page: 1,
		headers: map[string]string{"Authorization": "Bearer " + id},
	})
	if err != nil {
		return pluggy.SourceSnapshot{}, "", err
	}
	if status != http.StatusOK {
		return pluggy.SourceSnapshot{}, "", providerError("provider_request_failed", pluggy.StageItem, rawID, nil)
	}
	var payload struct {
		Result struct {
			Data []access `json:"data"`
		} `json:"result"`
	}
	if json.Unmarshal(content, &payload) != nil {
		return pluggy.SourceSnapshot{}, "", providerError("invalid_provider_payload", pluggy.StageItem, rawID, nil)
	}
	a.accesses = nil
	for _, item := range payload.Result.Data {
		if item.Hidden {
			continue
		}
		if item.EmployeeID == "" || item.CompanyID == "" {
			return pluggy.SourceSnapshot{}, "", providerError("invalid_provider_payload", pluggy.StageItem, rawID, nil)
		}
		a.accesses = append(a.accesses, item)
	}
	if len(a.accesses) == 0 {
		return pluggy.SourceSnapshot{}, "", providerError("item_unavailable", pluggy.StageItem, rawID, nil)
	}
	a.accessesRaw = rawID
	name := institution
	return pluggy.SourceSnapshot{
		ExternalItemID: "flash", InstitutionName: &name,
		SafeProducts: map[string]bool{"ACCOUNTS": true, "TRANSACTIONS": true},
	}, rawID, nil
}

// GetAccounts returns one account per selected benefit. The web API has no
// benefit balance (getWallet is the corporate card's), so it comes from the
// whole statement, which the transactions step then reuses. An employment
// Flash refuses (e.g. a former employer) is rejected alone.
func (a *Adapter) GetAccounts(ctx context.Context) (pluggy.AccountsPage, error) {
	page := pluggy.AccountsPage{RawImportID: a.accessesRaw}
	var refused error
	var found []Account
	statements := map[string][]statementPage{} // by employment
	employers := map[string]string{}           // employment of each account
	benefits := map[string]*benefit{}
	imported, saved, err := a.store.Known(ctx)
	if err != nil {
		return pluggy.AccountsPage{}, fmt.Errorf("load flash accounts: %w", err)
	}
	if a.stored, err = a.store.StoredMovements(ctx); err != nil {
		return pluggy.AccountsPage{}, fmt.Errorf("load flash movements: %w", err)
	}
	for _, who := range a.accesses {
		statement, err := a.readStatement(ctx, who)
		if err != nil {
			var provErr *pluggy.ProviderError
			if !errors.As(err, &provErr) || (provErr.Code != "provider_request_failed" && provErr.Code != "invalid_provider_payload") {
				return pluggy.AccountsPage{}, err
			}
			refused = err
			id := who.EmployeeID
			page.Rejections = append(page.Rejections, pluggy.RejectedRecord{
				EntityType: "account", ExternalID: &id, Code: provErr.Code, SafeMessage: provErr.SafeMessage,
			})
			continue
		}
		statements[who.EmployeeID] = statement
		for _, b := range splitByBenefit(who.EmployeeID, statement, saved, a.stored) {
			if b.last.IsZero() {
				continue // listed on a payment that took nothing from it
			}
			id := accountID(who.EmployeeID, b.id)
			benefits[id], employers[id] = b, who.EmployeeID
			found = append(found, Account{ID: id, Company: who.Name, Balance: b.balance, LastMovement: b.last})
		}
		// An account whose movements are all gone or unreadable must not keep
		// showing its old balance.
		for id := range imported {
			if benefits[id] == nil && strings.HasPrefix(id, accountID(who.EmployeeID, "")) {
				benefits[id], employers[id] = newBenefit(id, statement), who.EmployeeID
				found = append(found, Account{ID: id, Company: who.Name})
			}
		}
	}
	if len(found) == 0 && refused != nil {
		return pluggy.AccountsPage{}, refused
	}
	// Nor must one of an employment Flash no longer lists.
	for id := range imported {
		if !slices.ContainsFunc(a.accesses, func(who access) bool { return strings.HasPrefix(id, accountID(who.EmployeeID, "")) }) {
			benefits[id] = &benefit{}
			found = append(found, Account{ID: id})
		}
	}
	accounts, err := a.store.MergeAccounts(ctx, found, saved)
	if err != nil {
		return pluggy.AccountsPage{}, fmt.Errorf("store flash accounts: %w", err)
	}
	carried := map[string]bool{} // employments whose rejections were handed over
	for _, account := range accounts {
		b, employeeID := benefits[account.ID], employers[account.ID]
		if b == nil || !account.Selected {
			continue
		}
		// What could not be read may belong to any benefit: report it once, but
		// trust none of the listings.
		for i, source := range statements[employeeID] {
			b.pages[i].Partial = hasRejections(statements[employeeID])
			b.pages[i].Complete = source.items > 0
			if !carried[employeeID] {
				b.pages[i].Rejections = source.rejections
			}
		}
		carried[employeeID] = true
		a.statements[account.ID] = b.pages
		name, kind, subtype, currency, bank := account.DisplayName(), "BANK", "CHECKING_ACCOUNT", "BRL", institution
		page.Accounts = append(page.Accounts, pluggy.AccountSnapshot{
			ExternalID: account.ID, Institution: &bank, Name: &name,
			AccountType: &kind, AccountSubtype: &subtype, CurrencyCode: &currency,
			Balance: b.balance,
		})
	}
	// Without an account to carry them, unreadable statements would look synced.
	for _, who := range a.accesses {
		understood := slices.Contains(slices.Collect(maps.Values(employers)), who.EmployeeID)
		if hasRejections(statements[who.EmployeeID]) && !carried[who.EmployeeID] && (!understood || len(page.Accounts) == 0) {
			id := who.EmployeeID
			page.Rejections = append(page.Rejections, pluggy.RejectedRecord{
				EntityType: "account", ExternalID: &id, Code: "invalid_provider_payload", SafeMessage: safeMessages["invalid_provider_payload"],
			})
		}
	}
	return page, nil
}

// postedBenefits lists the benefits of the settled movements, by item.
func postedBenefits(stored map[string]string) map[string][]string {
	posted := map[string][]string{}
	for externalID, status := range stored {
		if i := strings.LastIndexByte(externalID, ':'); i > 0 && status == "POSTED" {
			posted[externalID[:i]] = append(posted[externalID[:i]], externalID[i+1:])
		}
	}
	return posted
}

func hasRejections(statement []statementPage) bool {
	return slices.ContainsFunc(statement, func(p statementPage) bool { return len(p.rejections) > 0 })
}

// statementReads is how many times a statement that changes while it is read
// is read again.
const statementReads = 3

// readStatement reads every page, newest first. An item that enters or leaves
// meanwhile shifts the others across pages, so the pages must add up to one
// unchanged statement.
func (a *Adapter) readStatement(ctx context.Context, who access) ([]statementPage, error) {
	for range statementReads {
		var pages []statementPage
		for number, total := 0, 1; number < total; number++ {
			if number >= a.config.MaxPages {
				return nil, providerError("invalid_provider_payload", pluggy.StageTransactions, "", &who.EmployeeID)
			}
			page, err := a.readPage(ctx, who, number)
			if err != nil {
				return nil, err
			}
			total = page.total
			pages = append(pages, page)
		}
		if !consistent(pages) {
			continue
		}
		if len(pages) == 1 {
			return pages, nil
		}
		again, err := a.readPage(ctx, who, 0)
		if err != nil {
			return nil, err
		}
		if again.items == pages[0].items && slices.Equal(again.ids, pages[0].ids) {
			return pages, nil
		}
	}
	return nil, providerError("provider_unavailable", pluggy.StageTransactions, "", &who.EmployeeID)
}

// consistent says that the pages hold every item once.
func consistent(pages []statementPage) bool {
	seen, count := map[string]bool{}, 0
	for _, page := range pages {
		if page.items != pages[0].items {
			return false
		}
		for _, id := range page.ids {
			if id != "" && seen[id] {
				return false
			}
			seen[id] = true
			count++
		}
	}
	return count == pages[0].items
}

func rejectedItem(id, code string) pluggy.RejectedRecord {
	rejected := pluggy.RejectedRecord{EntityType: "transaction", Code: code, SafeMessage: safeMessages[code]}
	if id != "" {
		rejected.ExternalID = &id
	}
	return rejected
}

func (a *Adapter) readPage(ctx context.Context, who access, number int) (statementPage, error) {
	var statement struct {
		Items []json.RawMessage `json:"items"`
		Meta  *struct {
			CurrentPage int `json:"currentPage"`
			TotalPages  int `json:"totalPages"`
			TotalItems  int `json:"totalItems"`
		} `json:"meta"`
	}
	a.pagesRead[who.EmployeeID]++ // raw imports are unique by sequence
	rawID, err := a.query(ctx, who, "person.getStatement", map[string]any{"json": map[string]any{
		"pagination": map[string]int{"currentPage": number, "pageSize": pageSize},
		"filter":     map[string]any{},
	}}, pluggy.ScopeTransactions, pluggy.StageTransactions, a.pagesRead[who.EmployeeID], &statement)
	if err != nil {
		return statementPage{}, err
	}
	if statement.Items == nil || statement.Meta == nil || statement.Meta.CurrentPage != number ||
		(len(statement.Items) > 0 && (statement.Meta.TotalPages <= number || statement.Meta.TotalItems < 1)) {
		return statementPage{}, providerError("invalid_provider_payload", pluggy.StageTransactions, rawID, &who.EmployeeID)
	}
	page := statementPage{rawID: rawID, total: statement.Meta.TotalPages, items: statement.Meta.TotalItems}
	for _, raw := range statement.Items {
		var item statementItem
		var m movement
		err := json.Unmarshal(raw, &item)
		if err == nil {
			m, err = mapItem(item)
		}
		page.ids = append(page.ids, item.ID)
		if err != nil {
			page.rejections = append(page.rejections, rejectedItem(item.ID, "invalid_provider_payload"))
			continue
		}
		page.movements = append(page.movements, m)
	}
	return page, nil
}

// IterTransactionPages hands over the statement GetAccounts read, from the
// start date on. Movements already imported still get their updates.
func (a *Adapter) IterTransactionPages(ctx context.Context, externalAccountID string, handle func(pluggy.TransactionsPage) error) error {
	statement, ok := a.statements[externalAccountID]
	if !ok {
		return providerError("provider_request_failed", pluggy.StageTransactions, "", &externalAccountID)
	}
	var start time.Time
	if a.session.StartDate != "" {
		var err error
		if start, err = time.ParseInLocation(time.DateOnly, a.session.StartDate, location()); err != nil {
			return fmt.Errorf("invalid flash start date: %w", err)
		}
	}
	for _, page := range statement {
		kept := pluggy.TransactionsPage{RawImportID: page.RawImportID, Rejections: page.Rejections, Partial: page.Partial, Complete: page.Complete}
		for _, record := range page.Transactions {
			if !record.OccurredAt.Before(start) || a.stored[record.ExternalID] != "" {
				kept.Transactions = append(kept.Transactions, record)
			}
		}
		if err := handle(kept); err != nil {
			return err
		}
	}
	return nil
}

// Flash has no investments or card bills; GetSource and the account type keep
// sync from asking for them.
func (a *Adapter) GetInvestments(context.Context) (pluggy.InvestmentsPage, error) {
	return pluggy.InvestmentsPage{}, nil
}

func (a *Adapter) GetInvestmentTransactions(context.Context, string) (pluggy.InvestmentTransactionsPage, error) {
	return pluggy.InvestmentTransactionsPage{}, nil
}

func (a *Adapter) GetBills(context.Context, string) (pluggy.BillsPage, error) {
	return pluggy.BillsPage{}, nil
}
