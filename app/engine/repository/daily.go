package repository

import (
	"context"
	_ "embed"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

var (
	//go:embed queries/load_daily.sql
	loadDailySQL string

	//go:embed queries/save_daily.sql
	saveDailySQL string
)

// SaveDaily rechecks membership and the trading-date cursor under the same
// symbol lock as deletion. Provider calls need not hold a transaction open.
func (s *Store) SaveDaily(ctx context.Context, ruleID, symbol string, checks []engine.DailyCheck) error {
	if len(checks) == 0 {
		return nil
	}
	ordered := slices.Clone(checks)
	slices.SortStableFunc(ordered, func(a, b engine.DailyCheck) int {
		return strings.Compare(a.Date, b.Date)
	})
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockSymbols(ctx, tx, []string{symbol}); err != nil {
			return err
		}
		var userID, cursor string
		var createdAt time.Time
		var latched bool
		err := tx.QueryRow(ctx, loadDailySQL, ruleID, symbol).Scan(&userID, &createdAt, &latched, &cursor)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // The rule was removed during the fetch.
		}
		if err != nil {
			return err
		}

		alerts := alertBuffer{ctx: ctx, tx: tx}
		start := cursor
		var fields map[string]float64
		now := time.Now().UTC()
		for _, check := range ordered {
			if _, err := time.Parse(time.DateOnly, check.Date); err != nil || check.ClosedAt.IsZero() {
				return engine.ErrInvalid
			}
			// Even an already committed date may have different field values.
			// Recompute the dependent suffix from the winner on the next poll.
			if check.Fields != nil && check.PreviousDate != cursor {
				break
			}
			if check.Date <= cursor || !check.ClosedAt.After(createdAt) {
				continue
			}
			if check.ClosedAt.After(now) {
				break
			}
			if check.Matched && !latched {
				alert := engine.Alert{
					UserID: userID, RuleID: ruleID, Symbol: symbol,
					TriggeredAt: check.ClosedAt.UTC().Format(time.RFC3339Nano),
					DetectedAt:  time.Now().UTC().Truncate(time.Microsecond), Values: check.Values,
				}
				if err := alerts.emit(alert); err != nil {
					return err
				}
			}
			cursor, latched, fields = check.Date, check.Matched, check.Fields
		}
		if cursor == start {
			return nil
		}
		if _, err := tx.Exec(ctx, saveDailySQL, ruleID, symbol, cursor, latched, fields); err != nil {
			return err
		}
		return alerts.flush()
	})
}
