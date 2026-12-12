// Package repository persists engine state and alerts in PostgreSQL.
package repository

import (
	"context"
	_ "embed"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

var (
	//go:embed schema.sql
	schemaSQL string

	//go:embed live_schema.sql
	liveSchemaSQL string

	//go:embed queries/lock_schema.sql
	lockSchemaSQL string

	//go:embed queries/lock_symbols.sql
	lockSymbolsSQL string

	//go:embed queries/advance_revision.sql
	advanceRevisionSQL string

	//go:embed queries/live_revision.sql
	liveRevisionSQL string

	//go:embed queries/create_rule.sql
	createRuleSQL string

	//go:embed queries/activate_rules.sql
	activateRulesSQL string

	//go:embed queries/list_rules.sql
	listRulesSQL string

	//go:embed queries/get_rule.sql
	getRuleSQL string

	//go:embed queries/get_rule_symbols.sql
	getRuleSymbolsSQL string

	//go:embed queries/delete_rule.sql
	deleteRuleSQL string

	//go:embed queries/retire_rule.sql
	retireRuleSQL string

	//go:embed queries/list_alerts.sql
	listAlertsSQL string
)

type Store struct {
	pool             *pgxpool.Pool
	revision         atomic.Int64
	reconcilePending atomic.Bool
	pendingStarts    sync.Map // rule ID -> observed post-commit time, zero for an unknown outcome
}

var _ engine.Store = (*Store)(nil)

func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func (s *Store) Migrate(ctx context.Context) error {
	var revision int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize concurrent startups in the same schema.
		if _, err := tx.Exec(ctx, lockSchemaSQL); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, schemaSQL); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, liveSchemaSQL); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, liveRevisionSQL).Scan(&revision); err != nil {
			return err
		}
		// A crash can leave a committed rule without a daily boundary.
		// Start it conservatively now, never from a pre-commit estimate.
		_, err := tx.Exec(ctx, activateRulesSQL, activationTime(), revision, nil)
		return err
	})
	if err == nil {
		s.publishRevision(revision)
	}
	return err
}

// LiveRevision is the socket reader's ordering point. One engine shares
// one migrated Store. Reads never wait for a transaction or a pool slot.
func (s *Store) LiveRevision() int64 {
	return s.revision.Load()
}

func (s *Store) publishRevision(revision int64) {
	// PostgreSQL orders writers, but their commit replies can arrive in reverse.
	for old := s.revision.Load(); old < revision; old = s.revision.Load() {
		if s.revision.CompareAndSwap(old, revision) {
			return
		}
	}
}

func (s *Store) reconcileRevision(ctx context.Context) error {
	var revision int64
	if err := s.pool.QueryRow(ctx, liveRevisionSQL).Scan(&revision); err != nil {
		// If the database is still unavailable, retry on subscription refresh.
		s.reconcilePending.Store(true)
		return err
	}
	s.publishRevision(revision)
	return nil
}

func activationTime() time.Time {
	// Round up to PostgreSQL precision so even a sub-microsecond close
	// before commit cannot qualify.
	return time.Now().UTC().Add(time.Microsecond - 1).Truncate(time.Microsecond)
}

// A failed activation must not turn a committed creation into a failed POST.
// Retry with the original boundary while this process lives. After a crash
// only the durable NULL is known, so Migrate uses a conservative new boundary.
func (s *Store) retryStarts(ctx context.Context) {
	s.pendingStarts.Range(func(id, value any) bool {
		at := value.(time.Time)
		if at.IsZero() {
			// A lost COMMIT response may also have hidden a rollback. Wait
			// for its outcome before treating a missing row as final.
			if err := s.reconcileRevision(ctx); err != nil {
				return false
			}
			at = activationTime()
			s.pendingStarts.CompareAndSwap(id, value, at)
		}
		if _, err := s.pool.Exec(ctx, activateRulesSQL, at, s.LiveRevision(), id); err == nil {
			s.pendingStarts.Delete(id)
		}
		return ctx.Err() == nil
	})
}

func (s *Store) commitRule(ctx context.Context, tx pgx.Tx, revision int64) error {
	err := tx.Commit(ctx)
	if revision == 0 {
		return err // EVAL-only changes are ordered by symbol locks.
	}
	if err != nil {
		// Cancellation or a lost response doesn't prove rollback. A locked
		// read in a fresh transaction waits for the actual outcome. Preserve
		// the original request error even if we can refresh the snapshot.
		const recoveryTimeout = 5 * time.Second
		recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), recoveryTimeout)
		defer cancel()
		return errors.Join(err, s.reconcileRevision(recovery))
	}
	s.publishRevision(revision)
	return nil
}

// Always sort the lock keys themselves, so even hash collisions cannot invert
// the order between transactions. A separate READ COMMITTED statement after
// acquiring the locks sees the previous holder's committed state.
func lockSymbols(ctx context.Context, tx pgx.Tx, symbols []string) error {
	_, err := tx.Exec(ctx, lockSymbolsSQL, symbols)
	return err
}

func (s *Store) Create(ctx context.Context, userID string, rule engine.Rule) (string, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := lockSymbols(ctx, tx, rule.Symbols); err != nil {
		return "", err
	}
	var revision int64
	if slices.ContainsFunc(rule.Symbols, realSymbol) {
		if err := tx.QueryRow(ctx, advanceRevisionSQL).Scan(&revision); err != nil {
			return "", err
		}
	}
	var id string
	if err := tx.QueryRow(ctx, createRuleSQL, userID, rule.Name, rule.Symbols, rule.Condition, revision).Scan(&id); err != nil {
		return "", err
	}
	if err := s.commitRule(ctx, tx, revision); err != nil {
		if revision != 0 {
			s.pendingStarts.Store(id, time.Time{})
		}
		return "", err
	}
	if revision != 0 {
		at := activationTime()
		if _, err := s.pool.Exec(ctx, activateRulesSQL, at, revision, id); err != nil {
			const deferredActivation = "rule committed, retrying daily activation on refresh"
			s.pendingStarts.Store(id, at)
			slog.Warn(deferredActivation)
		}
	}
	return id, nil
}

func scanRule(row pgx.Row) (engine.Rule, error) {
	var r engine.Rule
	err := row.Scan(&r.ID, &r.Name, &r.Symbols, (*[]byte)(&r.Condition))
	return r, err
}

func (s *Store) List(ctx context.Context, userID string) ([]engine.Rule, error) {
	rows, err := s.pool.Query(ctx, listRulesSQL, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (engine.Rule, error) {
		return scanRule(row)
	})
}

func (s *Store) Get(ctx context.Context, userID, ruleID string) (engine.Rule, error) {
	rule, err := scanRule(s.pool.QueryRow(ctx, getRuleSQL, userID, ruleID))
	if errors.Is(err, pgx.ErrNoRows) {
		return engine.Rule{}, engine.ErrNotFound
	}
	return rule, err
}

func realSymbol(symbol string) bool {
	const evalPrefix = "EVAL:"
	return !strings.HasPrefix(symbol, evalPrefix)
}

func (s *Store) Delete(ctx context.Context, userID, ruleID string) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.ReadCommitted})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Rules are immutable. Recheck existence after waiting for symbol locks
	// in case a competing delete won.
	var symbols []string
	err = tx.QueryRow(ctx, getRuleSymbolsSQL, userID, ruleID).Scan(&symbols)
	if errors.Is(err, pgx.ErrNoRows) {
		return engine.ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := lockSymbols(ctx, tx, symbols); err != nil {
		return err
	}
	// EVAL-only rules cannot have a pending receipt after these locks.
	// Keep their original cascading delete.
	var revision int64
	query := deleteRuleSQL
	args := []any{userID, ruleID}
	if slices.ContainsFunc(symbols, realSymbol) {
		if err := tx.QueryRow(ctx, advanceRevisionSQL).Scan(&revision); err != nil {
			return err
		}
		query = retireRuleSQL
		args = append(args, time.Now().UTC(), revision)
	}
	tag, err := tx.Exec(ctx, query, args...)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return engine.ErrNotFound
	}
	return s.commitRule(ctx, tx, revision)
}

func (s *Store) Alerts(ctx context.Context, userID string, since *time.Time) ([]engine.Alert, error) {
	rows, err := s.pool.Query(ctx, listAlertsSQL, userID, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (engine.Alert, error) {
		var a engine.Alert
		err := row.Scan(&a.ID, &a.UserID, &a.RuleID, &a.Symbol, &a.TriggeredAt, &a.DetectedAt, &a.Values)
		a.DetectedAt = a.DetectedAt.UTC()
		return a, err
	})
}
