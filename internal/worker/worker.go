// Package worker ports worker.py's background sync loop: it repeatedly
// claims the oldest unclaimed run, keeps a heartbeat on it while executing,
// and periodically recovers runs whose owner stopped heartbeating.
//
// Several instances may share one Postgres database: a claim is a single
// conditional UPDATE, so exactly one claimant wins each run, and only the
// owner can finish it (see syncsvc.ErrClaimLost).
package worker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/greg0x46/julius/internal/datasources"
	"github.com/greg0x46/julius/internal/db"
	dbtypes "github.com/greg0x46/julius/internal/db/types"
	"github.com/greg0x46/julius/internal/flash"
	"github.com/greg0x46/julius/internal/pluggy"
	"github.com/greg0x46/julius/internal/settings"
	"github.com/greg0x46/julius/internal/syncsvc"
)

// Config mirrors the reference's worker-relevant Settings fields. Zero
// durations use the defaults (syncsvc.DefaultHeartbeatInterval,
// syncsvc.DefaultLeaseTimeout).
type Config struct {
	PollInterval      time.Duration
	HeartbeatInterval time.Duration
	LeaseTimeout      time.Duration
	// UnclaimedDeadline fails runs nobody claimed within it (default
	// syncsvc.DefaultClaimDeadline).
	UnclaimedDeadline     time.Duration
	Pluggy                pluggy.Config
	Flash                 flash.Config
	OnTransactionUpserted syncsvc.TransactionUpsertedHook
	OnTransactionRemoved  syncsvc.TransactionRemovedHook
}

func (c Config) withDefaults() Config {
	if c.PollInterval <= 0 {
		c.PollInterval = time.Second
	}
	if c.HeartbeatInterval <= 0 {
		c.HeartbeatInterval = syncsvc.DefaultHeartbeatInterval
	}
	if c.LeaseTimeout <= 0 {
		c.LeaseTimeout = syncsvc.DefaultLeaseTimeout
	}
	if c.UnclaimedDeadline <= 0 {
		c.UnclaimedDeadline = syncsvc.DefaultClaimDeadline
	}
	return c
}

// WorkerID identifies this process for sync_runs.worker_id, the claim owner
// checked by heartbeats and terminal updates.
func WorkerID() string {
	host, _ := os.Hostname()
	return fmt.Sprintf("%s:%d:%s", host, os.Getpid(), uuid.NewString()[:8])
}

const claimAttempts = 3

// ClaimNextRun claims the oldest unclaimed run of the given providers (every
// syncable one when none is named) with one conditional UPDATE. A claimant that loses the row to a concurrent one gets zero rows
// (Postgres re-checks worker_id IS NULL once the winner commits), so it
// retries a few times to take the next pending run instead of idling.
func ClaimNextRun(ctx context.Context, conn *sql.DB, workerID string, providers ...string) (syncRunID, sourceID string, ok bool, err error) {
	if len(providers) == 0 {
		providers = []string{datasources.ProviderPluggy, datasources.ProviderFlash}
	}
	in := `(?` + strings.Repeat(", ?", len(providers)-1) + `)`
	names := make([]any, len(providers))
	for i, provider := range providers {
		names[i] = provider
	}
	for attempt := 0; attempt < claimAttempts; attempt++ {
		err = conn.QueryRowContext(ctx, `
			UPDATE sync_runs SET worker_id = ?, heartbeat_at = ?
			WHERE id = (
				SELECT sr.id FROM sync_runs sr
				JOIN data_sources ds ON ds.id = sr.source_id
				WHERE sr.status = 'in_progress' AND sr.worker_id IS NULL
				  AND sr.run_type = 'sync' AND ds.provider IN `+in+`
				ORDER BY sr.started_at, sr.id LIMIT 1
			) AND worker_id IS NULL AND status = 'in_progress'
			RETURNING id, source_id`,
			append([]any{workerID, db.FormatTime(time.Now())}, names...)...,
		).Scan(dbtypes.ID(&syncRunID), dbtypes.ID(&sourceID))
		if err == nil {
			log.Printf("sync_run_claimed run_id=%s worker_id=%s", syncRunID, workerID)
			return syncRunID, sourceID, true, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return "", "", false, err
		}
		var pending bool
		if err := conn.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM sync_runs sr
				JOIN data_sources ds ON ds.id = sr.source_id
				WHERE sr.status = 'in_progress' AND sr.worker_id IS NULL
				  AND sr.run_type = 'sync' AND ds.provider IN `+in+`)`, names...,
		).Scan(dbtypes.Bool(&pending)); err != nil {
			return "", "", false, err
		}
		if !pending {
			break
		}
	}
	return "", "", false, nil
}

// heartbeat refreshes heartbeat_at on the owned run every interval until ctx
// ends. When the update matches no row the claim was lost (recovered or
// taken over): onLost is called once and heartbeat returns.
func heartbeat(ctx context.Context, conn *sql.DB, runID, workerID string, interval time.Duration, onLost func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		result, err := conn.ExecContext(ctx,
			`UPDATE sync_runs SET heartbeat_at = ? WHERE id = ? AND worker_id = ? AND status = 'in_progress'`,
			db.FormatTime(time.Now()), runID, workerID)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("sync_run_heartbeat_failed run_id=%s: %v", runID, err)
			}
			continue
		}
		if affected, err := result.RowsAffected(); err == nil && affected == 0 {
			if ctx.Err() == nil {
				log.Printf("sync_run_claim_lost run_id=%s worker_id=%s", runID, workerID)
				onLost()
			}
			return
		}
	}
}

// errCredentialsUnavailable means the Pluggy credentials are not configured.
var errCredentialsUnavailable = errors.New("pluggy credentials not configured")

var errFlashSessionUnavailable = errors.New("flash session not configured")

// pluggyCredentials reads the decrypted Pluggy API credentials from settings.
// A non-nil error means the caller should wait rather than claim; it never
// contains secret values.
//
// These are application-wide: every connection is an item under the same
// Pluggy application. Which item a run covers is not read here — it comes
// from the run's own source_id, see ProcessClaim.
func pluggyCredentials(ctx context.Context, conn *sql.DB, secrets *settings.Secrets) (clientID, clientSecret string, err error) {
	key, available := secrets.Key()
	if !available {
		return "", "", errors.New("master key unavailable")
	}
	clientID, found, err := settings.Get(ctx, conn, "pluggy.client_id", key)
	if err != nil {
		return "", "", fmt.Errorf("read pluggy.client_id: %w", err)
	}
	if !found {
		return "", "", errCredentialsUnavailable
	}
	clientSecret, found, err = settings.Get(ctx, conn, "pluggy.client_secret", key)
	if err != nil {
		return "", "", fmt.Errorf("read pluggy.client_secret: %w", err)
	}
	if !found {
		return "", "", errCredentialsUnavailable
	}
	return clientID, clientSecret, nil
}

// flashSession reads the stored Flash session, with the same contract as
// pluggyCredentials.
func flashSession(ctx context.Context, conn *sql.DB, secrets *settings.Secrets) (flash.Session, []byte, error) {
	key, available := secrets.Key()
	if !available {
		return flash.Session{}, nil, errors.New("master key unavailable")
	}
	session, found, err := flash.LoadSession(ctx, conn, key)
	if err != nil {
		return flash.Session{}, nil, fmt.Errorf("read flash session: %w", err)
	}
	if !found {
		return flash.Session{}, nil, errFlashSessionUnavailable
	}
	return session, key, nil
}

// readyProviders lists the providers whose credentials can be read now. When
// there is none, err says why.
func readyProviders(ctx context.Context, conn *sql.DB, secrets *settings.Secrets) (ready []string, err error) {
	_, _, pluggyErr := pluggyCredentials(ctx, conn, secrets)
	if pluggyErr == nil {
		ready = append(ready, datasources.ProviderPluggy)
	}
	_, _, flashErr := flashSession(ctx, conn, secrets)
	if flashErr == nil {
		ready = append(ready, datasources.ProviderFlash)
	}
	if len(ready) == 0 {
		return nil, errors.Join(pluggyErr, flashErr)
	}
	return ready, nil
}

// Ready reports whether the worker can read the credentials of at least one
// provider, without returning them.
func Ready(ctx context.Context, conn *sql.DB, secrets *settings.Secrets) bool {
	if secrets == nil {
		return false
	}
	_, err := readyProviders(ctx, conn, secrets)
	return err == nil
}

// SourceReady is Ready for the provider of one connection. One that is unknown
// or never syncs is left for the caller's own checks.
func SourceReady(ctx context.Context, conn *sql.DB, secrets *settings.Secrets, sourceID string) bool {
	if secrets == nil {
		return false
	}
	source, err := datasources.Get(ctx, conn, sourceID)
	if err != nil || !datasources.IsSyncable(source.Provider) {
		return Ready(ctx, conn, secrets)
	}
	ready, _ := readyProviders(ctx, conn, secrets)
	return slices.Contains(ready, source.Provider)
}

// ProcessClaim mirrors process_claim: it executes a run workerID claimed,
// heartbeating it meanwhile, and cancels the execution if the claim is lost.
func ProcessClaim(ctx context.Context, conn *sql.DB, secrets *settings.Secrets, cfg Config, workerID, syncRunID, sourceID string) error {
	cfg = cfg.withDefaults()
	runCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		heartbeat(runCtx, conn, syncRunID, workerID, cfg.HeartbeatInterval, cancel)
	}()
	defer wg.Wait()
	defer cancel()

	// The item comes from the connection this run was created for, not from
	// global config: with several connections registered, reading a single
	// configured item id here would sync one bank's data into another's run.
	source, err := datasources.Get(runCtx, conn, sourceID)
	if err != nil {
		return fmt.Errorf("resolve data source %s: %w", sourceID, err)
	}
	if !datasources.IsSyncable(source.Provider) {
		return fmt.Errorf("source %s cannot be synced", sourceID)
	}
	// The connection can be deactivated after ClaimNextRun claims this run
	// but before we get here — ClaimNextRun only looks at unclaimed rows, so
	// it has no way to see that. Check here, before syncing an item the user
	// no longer wants synced.
	if !source.IsActive {
		return syncsvc.FailRun(runCtx, conn, syncRunID, workerID, "connection_inactive")
	}
	writer := &syncsvc.RawImportWriter{DB: conn, SyncRunID: syncRunID, SourceID: sourceID, WorkerID: workerID}
	provider, err := newProvider(runCtx, conn, secrets, cfg, source, writer)
	if err != nil {
		return err
	}
	service := &syncsvc.Service{
		DB: conn, Provider: provider, SyncRunID: syncRunID, SourceID: sourceID,
		OnTransactionUpserted: cfg.OnTransactionUpserted, OnTransactionRemoved: cfg.OnTransactionRemoved,
		WorkerID: workerID,
	}
	return service.Execute(runCtx)
}

// newProvider builds the driver of the connection's provider.
func newProvider(ctx context.Context, conn *sql.DB, secrets *settings.Secrets, cfg Config, source datasources.DataSource, writer pluggy.RawEnvelopeWriter) (syncsvc.Provider, error) {
	if source.Provider == datasources.ProviderFlash {
		session, key, err := flashSession(ctx, conn, secrets)
		if err != nil {
			return nil, fmt.Errorf("flash session unavailable: %w", err)
		}
		return flash.NewAdapter(cfg.Flash, session, writer, nil, flash.NewStore(conn, key)), nil
	}
	clientID, clientSecret, err := pluggyCredentials(ctx, conn, secrets)
	if err != nil {
		return nil, fmt.Errorf("pluggy credentials unavailable: %w", err)
	}
	config := cfg.Pluggy
	config.ClientID, config.ClientSecret, config.ItemID = clientID, clientSecret, source.ExternalItemID
	return pluggy.NewAdapter(config, writer, &http.Client{Timeout: config.ConnectTimeout + config.ReadTimeout}), nil
}

func recoverStale(ctx context.Context, conn *sql.DB, cfg Config) {
	recovered, err := syncsvc.RecoverStaleRuns(ctx, conn, time.Now(), cfg.LeaseTimeout)
	if err != nil {
		log.Printf("recover_stale_runs failed: %v", err)
	}
	for _, id := range recovered {
		log.Printf("sync_run_recovered run_id=%s", id)
	}
	unclaimed, err := syncsvc.FailUnclaimedRuns(ctx, conn, time.Now(), cfg.UnclaimedDeadline)
	if err != nil {
		log.Printf("fail_unclaimed_runs failed: %v", err)
	}
	for _, id := range unclaimed {
		log.Printf("sync_run_worker_unavailable run_id=%s", id)
	}
}

// Run mirrors run_worker: loops claiming and executing runs until ctx is
// cancelled. Lease recovery runs independently so a long sync cannot delay it.
func Run(ctx context.Context, conn *sql.DB, secrets *settings.Secrets, cfg Config) {
	cfg = cfg.withDefaults()
	workerID := WorkerID()
	recoveryEvery := cfg.LeaseTimeout / 2
	recoverStale(ctx, conn, cfg)
	recoveryDone := make(chan struct{})
	go func() {
		defer close(recoveryDone)
		ticker := time.NewTicker(recoveryEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				recoverStale(ctx, conn, cfg)
			}
		}
	}()
	defer func() { <-recoveryDone }()

	var credentialsLogged string
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		// Check credentials before claiming: a run claimed here but blocked
		// before credentials exist would sit claimed until its lease expired.
		// Waiting to claim until we can actually proceed keeps every claimed
		// run either running or finished.
		providers, err := readyProviders(ctx, conn, secrets)
		if err != nil {
			// Log once per distinct reason, not on every poll.
			if reason := err.Error(); reason != credentialsLogged {
				log.Printf("worker_waiting_for_credentials: %v", err)
				credentialsLogged = reason
			}
			sleep(ctx, cfg.PollInterval)
			continue
		}
		credentialsLogged = ""

		syncRunID, sourceID, ok, err := ClaimNextRun(ctx, conn, workerID, providers...)
		if err != nil {
			log.Printf("claim_next_run failed: %v", err)
			sleep(ctx, cfg.PollInterval)
			continue
		}
		if !ok {
			sleep(ctx, cfg.PollInterval)
			continue
		}
		if err := ProcessClaim(ctx, conn, secrets, cfg, workerID, syncRunID, sourceID); err != nil {
			log.Printf("sync_run_processing_failed run_id=%s: %v", syncRunID, err)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
