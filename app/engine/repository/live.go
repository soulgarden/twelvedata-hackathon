package repository

import (
	"context"
	_ "embed"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

var (
	//go:embed queries/active_rules.sql
	activeRulesSQL string

	//go:embed queries/append_live.sql
	appendLiveSQL string

	//go:embed queries/pending_live.sql
	pendingLiveSQL string

	//go:embed queries/load_live.sql
	loadLiveSQL string

	//go:embed queries/save_live.sql
	saveLiveSQL string
)

// ActiveRules returns each current definition with at least one real symbol once.
// Mixed definitions retain their original symbols, including any EVAL: members.
func (s *Store) ActiveRules(ctx context.Context) ([]engine.ScheduledRule, error) {
	if s.reconcilePending.Swap(false) {
		if err := s.reconcileRevision(ctx); err != nil {
			return nil, err
		}
	}
	s.retryStarts(ctx)
	rows, err := s.pool.Query(ctx, activeRulesSQL)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (engine.ScheduledRule, error) {
		var r engine.ScheduledRule
		err := row.Scan(&r.ID, &r.Name, &r.Symbols, (*[]byte)(&r.Condition), &r.CreatedAt, &r.DailyDates, &r.DailyFields)
		r.CreatedAt = r.CreatedAt.UTC()
		return r, err
	})
}

// AppendLive accepts an ordered batch from the socket writer. A lost commit
// response is safe to retry with the same event IDs, even after consumption.
func (s *Store) AppendLive(ctx context.Context, ticks []engine.LiveTick) error {
	n := len(ticks)
	if n == 0 {
		return nil
	}
	ids, symbols := make([]string, n), make([]string, n)
	prices, receipts := make([]float64, n), make([]int64, n)
	minutes, gaps := make([]time.Time, n), make([]bool, n)
	revisions := make([]int64, n)
	for i, t := range ticks {
		if t.ID == "" || t.Symbol == "" || !realSymbol(t.Symbol) || t.ReceivedAt.IsZero() || t.Minute.IsZero() || t.Revision < 0 {
			return engine.ErrInvalid
		}
		ids[i], symbols[i] = t.ID, t.Symbol
		prices[i], receipts[i] = t.Price, t.ReceivedAt.UnixNano()
		minutes[i], gaps[i] = t.Minute.UTC().Truncate(time.Minute), t.Gap
		revisions[i] = t.Revision
	}
	_, err := s.pool.Exec(ctx, appendLiveSQL, ids, symbols, prices, receipts, minutes, gaps, revisions)
	return err
}

type receipt struct {
	engine.LiveTick
	sequence int64
}

func pendingLive(ctx context.Context, tx pgx.Tx, limit int) ([]receipt, error) {
	rows, err := tx.Query(ctx, pendingLiveSQL, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (receipt, error) {
		var r receipt
		var ns int64
		err := row.Scan(&r.sequence, &r.ID, &r.Symbol, &r.Price, &ns, &r.Minute, &r.Gap, &r.Revision)
		r.ReceivedAt = time.Unix(0, ns).UTC()
		r.Minute = r.Minute.UTC()
		return r, err
	})
}

type livePosition struct {
	sequence int64
	minute   time.Time
	gap      bool
}

type liveHandler = func(engine.LiveTick, *engine.StreamState, func(engine.Alert) error) error

// ProcessLive commits a contiguous prefix with its alerts, positions and
// latches. It counts corrections too, although only ordinary ticks reach apply.
func (s *Store) ProcessLive(ctx context.Context, limit int, apply liveHandler) (int, error) {
	if limit <= 0 {
		return 0, engine.ErrInvalid
	}
	var count int
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		pending, err := pendingLive(ctx, tx, limit)
		if err != nil || len(pending) == 0 {
			return err
		}
		count = len(pending)
		states := make(map[string]*engine.StreamState)
		var symbols []string
		var bounds receiptBounds
		for i := range pending {
			t := &pending[i]
			if states[t.Symbol] == nil {
				states[t.Symbol] = &engine.StreamState{}
				symbols = append(symbols, t.Symbol)
			}
			if t.Revision == 0 {
				if bounds.legacy == nil || t.ReceivedAt.Before(*bounds.legacy) {
					bounds.legacy = &t.ReceivedAt
				}
			} else if bounds.revision == nil || t.Revision < *bounds.revision {
				bounds.revision = &t.Revision
			}
		}
		// The locked inbox prefix serializes live consumers. Rule changes
		// retain old memberships, so a slow mutation need not stall this batch.
		positions, err := loadLive(ctx, tx, symbols, states)
		if err != nil {
			return err
		}
		before, err := loadRules(ctx, tx, symbols, states, bounds)
		if err != nil {
			return err
		}

		alerts := alertBuffer{ctx: ctx, tx: tx}
		sequences, corrections := make([]int64, count), make([]bool, count)
		for i, t := range pending {
			if err := ctx.Err(); err != nil {
				return err
			}
			pos := positions[t.Symbol]
			pos.sequence = t.sequence
			pos.gap = pos.gap || t.Gap
			sequences[i] = t.sequence
			corrections[i] = t.Minute.Before(pos.minute)
			if !corrections[i] {
				t.Gap = pos.gap
				if err := applyLive(t.LiveTick, states[t.Symbol], before, apply, alerts.emit); err != nil {
					return err
				}
				pos.minute, pos.gap = t.Minute, false
			}
			positions[t.Symbol] = pos
		}
		if err := saveLive(ctx, tx, states, positions, sequences, corrections); err != nil {
			return err
		}
		if err := saveLatches(ctx, tx, states, before); err != nil {
			return err
		}
		return alerts.flush()
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

func (r ruleState) owns(t engine.LiveTick) bool {
	if t.Revision == 0 {
		// Legacy receipts precede every post-upgrade change, even if a
		// clock regression would place a new creation or deletion first.
		const migration = 1
		if r.createdRevision != migration || r.createdAt == nil || t.ReceivedAt.Before(*r.createdAt) {
			return false
		}
		return r.deletedAt == nil || (r.deletedRevision != nil && *r.deletedRevision > migration) || t.ReceivedAt.Before(*r.deletedAt)
	}
	return t.Revision >= r.createdRevision && (r.deletedRevision == nil || t.Revision < *r.deletedRevision)
}

// Membership can change between receipts in the same pending batch. Give the
// evaluator only eligible rules, then carry forward their updated latches.
// Its Observations are transient here because the journal already owns them.
func applyLive(t engine.LiveTick, state *engine.StreamState, before map[ruleSymbol]ruleState, apply liveHandler, emit func(engine.Alert) error) error {
	event := engine.StreamState{Last: state.Last}
	if t.Gap {
		event.Last = nil
	}
	indices := make([]int, 0, len(state.Rules))
	event.Rules = make([]engine.ActiveRule, 0, len(state.Rules))
	for i, rule := range state.Rules {
		window := before[ruleSymbol{rule.ID, t.Symbol}]
		if !window.owns(t) {
			continue
		}
		indices = append(indices, i)
		event.Rules = append(event.Rules, rule)
	}
	if err := apply(t, &event, emit); err != nil {
		return err
	}
	if event.Last == nil || len(event.Rules) != len(indices) {
		const invalidState = "live evaluator did not preserve the rule set or set the last tick"
		return errors.New(invalidState)
	}
	state.Last = event.Last
	for i, index := range indices {
		state.Rules[index].Latched = event.Rules[i].Latched
	}
	return nil
}

func loadLive(ctx context.Context, tx pgx.Tx, symbols []string, states map[string]*engine.StreamState) (map[string]livePosition, error) {
	rows, err := tx.Query(ctx, loadLiveSQL, symbols)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	positions := make(map[string]livePosition, len(symbols))
	for rows.Next() {
		var tick engine.Tick
		var pos livePosition
		if err := rows.Scan(&tick.Symbol, &tick.Price, &tick.Timestamp, &pos.minute, &pos.gap); err != nil {
			return nil, err
		}
		states[tick.Symbol].Last = &tick
		positions[tick.Symbol] = pos
	}
	return positions, rows.Err()
}

func saveLive(ctx context.Context, tx pgx.Tx, states map[string]*engine.StreamState, positions map[string]livePosition, sequences []int64, corrections []bool) error {
	var symbols, times []string
	var prices []float64
	var cursors []int64
	var minutes []time.Time
	var gaps []bool
	for symbol, pos := range positions {
		tick := states[symbol].Last
		symbols = append(symbols, symbol)
		prices = append(prices, tick.Price)
		times = append(times, tick.Timestamp)
		cursors = append(cursors, pos.sequence)
		minutes = append(minutes, pos.minute)
		gaps = append(gaps, pos.gap)
	}
	_, err := tx.Exec(ctx, saveLiveSQL, sequences, corrections, symbols, prices, times, cursors, minutes, gaps)
	return err
}
