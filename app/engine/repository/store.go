// Package repository persists engine state and alerts in PostgreSQL.
package repository

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

//go:embed schema.sql
var schema string

type Store struct {
	pool *pgxpool.Pool
}

var _ engine.Store = (*Store)(nil)

func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func (s *Store) Migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serialize concurrent startups in the same schema.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext(current_schema()), hashtext('engine_schema'))`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schema)
		return err
	})
}

// Always sort the lock keys themselves, so even hash collisions cannot invert
// the order between transactions. A separate READ COMMITTED statement after
// acquiring the locks sees the previous holder's committed state.
func lockSymbols(ctx context.Context, tx pgx.Tx, symbols []string) error {
	_, err := tx.Exec(ctx, `
		SELECT pg_advisory_xact_lock(lock_id)
		FROM (
			SELECT DISTINCT hashtextextended(symbol, hashtextextended(current_schema(), 0)) AS lock_id
			FROM unnest($1::text[]) AS symbols(symbol)
		) AS keys
		ORDER BY lock_id`, symbols)
	return err
}

func (s *Store) Create(ctx context.Context, userID string, rule engine.Rule) (string, error) {
	var id string
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockSymbols(ctx, tx, rule.Symbols); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
			WITH created AS (
				INSERT INTO engine_rules (user_id, name, symbols, condition_json)
				VALUES ($1, $2, $3, $4) RETURNING rule_id, symbols
			), indexed AS (
				INSERT INTO engine_rule_symbols (rule_id, symbol)
				SELECT rule_id, unnest(symbols) FROM created
			)
			SELECT rule_id FROM created`, userID, rule.Name, rule.Symbols, rule.Condition).Scan(&id)
	})
	if err != nil {
		return "", err
	}
	return id, nil
}

func scanRule(row pgx.Row) (engine.Rule, error) {
	var r engine.Rule
	err := row.Scan(&r.ID, &r.Name, &r.Symbols, (*[]byte)(&r.Condition))
	return r, err
}

func (s *Store) List(ctx context.Context, userID string) ([]engine.Rule, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT rule_id, name, symbols, condition_json FROM engine_rules
		WHERE user_id = $1 ORDER BY write_order`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (engine.Rule, error) {
		return scanRule(row)
	})
}

func (s *Store) Get(ctx context.Context, userID, ruleID string) (engine.Rule, error) {
	rule, err := scanRule(s.pool.QueryRow(ctx, `
		SELECT rule_id, name, symbols, condition_json FROM engine_rules
		WHERE user_id = $1 AND rule_id = $2`, userID, ruleID))
	if errors.Is(err, pgx.ErrNoRows) {
		return engine.Rule{}, engine.ErrNotFound
	}
	return rule, err
}

func (s *Store) Delete(ctx context.Context, userID, ruleID string) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// Rules are immutable. Recheck existence after waiting for symbol locks
		// in case a competing delete won.
		var symbols []string
		err := tx.QueryRow(ctx, `
			SELECT symbols FROM engine_rules WHERE user_id = $1 AND rule_id = $2`, userID, ruleID).Scan(&symbols)
		if errors.Is(err, pgx.ErrNoRows) {
			return engine.ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := lockSymbols(ctx, tx, symbols); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM engine_rules WHERE user_id = $1 AND rule_id = $2`, userID, ruleID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return engine.ErrNotFound
		}
		return nil
	})
}

func (s *Store) Alerts(ctx context.Context, userID string, since *time.Time) ([]engine.Alert, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT alert_id, user_id, rule_id, symbol, triggered_at, detected_at, operand_values
		FROM engine_alerts
		WHERE user_id = $1 AND ($2::timestamptz IS NULL OR detected_at >= $2)
		ORDER BY detected_at, write_order`, userID, since)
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
