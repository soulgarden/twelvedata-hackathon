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

var (
	//go:embed schema.sql
	schemaSQL string

	//go:embed queries/lock_schema.sql
	lockSchemaSQL string

	//go:embed queries/lock_symbols.sql
	lockSymbolsSQL string

	//go:embed queries/create_rule.sql
	createRuleSQL string

	//go:embed queries/list_rules.sql
	listRulesSQL string

	//go:embed queries/get_rule.sql
	getRuleSQL string

	//go:embed queries/get_rule_symbols.sql
	getRuleSymbolsSQL string

	//go:embed queries/delete_rule.sql
	deleteRuleSQL string

	//go:embed queries/list_alerts.sql
	listAlertsSQL string
)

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
		if _, err := tx.Exec(ctx, lockSchemaSQL); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, schemaSQL)
		return err
	})
}

// Always sort the lock keys themselves, so even hash collisions cannot invert
// the order between transactions. A separate READ COMMITTED statement after
// acquiring the locks sees the previous holder's committed state.
func lockSymbols(ctx context.Context, tx pgx.Tx, symbols []string) error {
	_, err := tx.Exec(ctx, lockSymbolsSQL, symbols)
	return err
}

func (s *Store) Create(ctx context.Context, userID string, rule engine.Rule) (string, error) {
	var id string
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockSymbols(ctx, tx, rule.Symbols); err != nil {
			return err
		}
		return tx.QueryRow(ctx, createRuleSQL, userID, rule.Name, rule.Symbols, rule.Condition).Scan(&id)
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

func (s *Store) Delete(ctx context.Context, userID, ruleID string) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// Rules are immutable. Recheck existence after waiting for symbol locks
		// in case a competing delete won.
		var symbols []string
		err := tx.QueryRow(ctx, getRuleSymbolsSQL, userID, ruleID).Scan(&symbols)
		if errors.Is(err, pgx.ErrNoRows) {
			return engine.ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := lockSymbols(ctx, tx, symbols); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, deleteRuleSQL, userID, ruleID)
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
