package repository

import (
	"context"
	_ "embed"

	"github.com/jackc/pgx/v5"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

var (
	//go:embed queries/load_ticks.sql
	loadTicksSQL string

	//go:embed queries/load_rules.sql
	loadRulesSQL string

	//go:embed queries/save_ticks.sql
	saveTicksSQL string

	//go:embed queries/save_latches.sql
	saveLatchesSQL string
)

type ruleSymbol struct {
	ruleID, symbol string
}

const (
	alertBatchSize = 256
	symbolColumn   = "symbol"
)

func (s *Store) Process(ctx context.Context, symbols []string, apply func(map[string]*engine.StreamState, func(engine.Alert) error) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockSymbols(ctx, tx, symbols); err != nil {
			return err
		}
		states := make(map[string]*engine.StreamState, len(symbols))
		for _, symbol := range symbols {
			states[symbol] = &engine.StreamState{}
		}
		if err := loadTicks(ctx, tx, symbols, states); err != nil {
			return err
		}
		latched, err := loadRules(ctx, tx, symbols, states)
		if err != nil {
			return err
		}

		// Flush large batches inside the same transaction. An error on even
		// the last observation must roll back all earlier chunks.
		var alerts []engine.Alert
		var emitErr error
		emit := func(a engine.Alert) error {
			if emitErr != nil {
				return emitErr
			}
			alerts = append(alerts, a)
			if len(alerts) == alertBatchSize {
				emitErr = saveAlerts(ctx, tx, alerts)
				clear(alerts)
				alerts = alerts[:0]
			}
			return emitErr
		}
		if err := apply(states, emit); err != nil {
			return err
		}
		if emitErr != nil {
			return emitErr
		}
		if err := saveTicks(ctx, tx, states); err != nil {
			return err
		}
		if err := saveLatches(ctx, tx, states, latched); err != nil {
			return err
		}
		return saveAlerts(ctx, tx, alerts)
	})
}

func loadTicks(ctx context.Context, tx pgx.Tx, symbols []string, states map[string]*engine.StreamState) error {
	rows, err := tx.Query(ctx, loadTicksSQL, symbols)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tick engine.Tick
		if err := rows.Scan(&tick.Symbol, &tick.Price, &tick.Timestamp); err != nil {
			return err
		}
		states[tick.Symbol].Last = &tick
	}
	return rows.Err()
}

func loadRules(ctx context.Context, tx pgx.Tx, symbols []string, states map[string]*engine.StreamState) (map[ruleSymbol]bool, error) {
	// Fetch each definition once even when many of its symbols share a batch.
	rows, err := tx.Query(ctx, loadRulesSQL, symbols)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	latched := make(map[ruleSymbol]bool)
	for rows.Next() {
		var r engine.ActiveRule
		var matched []string
		var flags []bool
		if err := rows.Scan(&r.ID, &r.UserID, &r.Name, &r.Symbols, (*[]byte)(&r.Condition), &matched, &flags); err != nil {
			return nil, err
		}
		for i, symbol := range matched {
			r.Latched = flags[i]
			if r.Latched {
				latched[ruleSymbol{r.ID, symbol}] = true
			}
			states[symbol].Rules = append(states[symbol].Rules, r)
		}
	}
	return latched, rows.Err()
}

func saveTicks(ctx context.Context, tx pgx.Tx, states map[string]*engine.StreamState) error {
	var symbols, times []string
	var prices []float64
	var batches [][]engine.Tick
	for symbol, state := range states {
		if len(state.Observations) > 0 {
			batches = append(batches, state.Observations)
		}
		if tick := state.Last; tick != nil {
			symbols = append(symbols, symbol)
			times = append(times, tick.Timestamp)
			prices = append(prices, tick.Price)
		}
	}
	if len(batches) > 0 {
		if err := appendObservations(ctx, tx, batches); err != nil {
			return err
		}
	}
	if len(symbols) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, saveTicksSQL, symbols, times, prices)
	return err
}

// Stream from the per-symbol slices, including equal timestamps and ticks
// with no active rule. Only order within each symbol is significant.
func appendObservations(ctx context.Context, tx pgx.Tx, batches [][]engine.Tick) error {
	const (
		ticksTable   = "engine_eval_ticks"
		tickAtColumn = "tick_at"
		priceColumn  = "price"
	)
	columns := []string{symbolColumn, tickAtColumn, priceColumn}
	_, err := tx.CopyFrom(ctx, pgx.Identifier{ticksTable}, columns, pgx.CopyFromFunc(func() ([]any, error) {
		if len(batches) == 0 {
			return nil, nil
		}
		tick := batches[0][0]
		batches[0] = batches[0][1:]
		if len(batches[0]) == 0 {
			batches = batches[1:]
		}
		return []any{tick.Symbol, tick.Timestamp, tick.Price}, nil
	}))
	return err
}

func saveLatches(ctx context.Context, tx pgx.Tx, states map[string]*engine.StreamState, before map[ruleSymbol]bool) error {
	var ids, symbols []string
	var flags []bool
	for symbol, state := range states {
		for _, r := range state.Rules {
			if before[ruleSymbol{r.ID, symbol}] != r.Latched {
				ids = append(ids, r.ID)
				symbols = append(symbols, symbol)
				flags = append(flags, r.Latched)
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	_, err := tx.Exec(ctx, saveLatchesSQL, ids, symbols, flags)
	return err
}

func saveAlerts(ctx context.Context, tx pgx.Tx, alerts []engine.Alert) error {
	if len(alerts) == 0 {
		return nil
	}
	const (
		alertsTable       = "engine_alerts"
		userIDColumn      = "user_id"
		ruleIDColumn      = "rule_id"
		triggeredAtColumn = "triggered_at"
		detectedAtColumn  = "detected_at"
		valuesColumn      = "operand_values"
	)
	columns := []string{userIDColumn, ruleIDColumn, symbolColumn, triggeredAtColumn, detectedAtColumn, valuesColumn}
	_, err := tx.CopyFrom(ctx, pgx.Identifier{alertsTable}, columns, pgx.CopyFromSlice(len(alerts), func(i int) ([]any, error) {
		a := alerts[i]
		return []any{a.UserID, a.RuleID, a.Symbol, a.TriggeredAt, a.DetectedAt, a.Values}, nil
	}))
	return err
}
