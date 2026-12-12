package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	reasonTickSymbol        = "ticks[%d].symbol: expected EVAL: followed by a nonblank symbol"
	reasonTickPrice         = "ticks[%d].price: expected a finite number"
	reasonTickTimestamp     = "ticks[%d].timestamp: expected an RFC 3339 timestamp with a time zone"
	reasonTickOrder         = "ticks[%d].timestamp: %s %s is before the previous tick %s"
	reasonUnavailableInputs = "%w: condition requires data beyond stream prices"
)

// Submit validates the injection envelope before locking any symbols. The
// order check uses the committed position under the same lock as evaluation.
func (s *Service) Submit(ctx context.Context, ticks []engine.Tick) error {
	if len(ticks) == 0 {
		return nil
	}
	batch := slices.Clone(ticks)
	symbols := make(map[string]struct{})
	for i := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		tick := &batch[i]
		if validate.Var(tick.Symbol, injectedSymbolTags) != nil {
			return invalid(reasonTickSymbol, i)
		}
		if validate.Var(tick.Price, finiteTag) != nil {
			return invalid(reasonTickPrice, i)
		}
		ts, ok := parseTimestamp(tick.Timestamp)
		if !ok {
			return invalid(reasonTickTimestamp, i)
		}
		tick.Timestamp = ts.String()
		symbols[tick.Symbol] = struct{}{}
	}
	keys := slices.Sorted(maps.Keys(symbols))
	return s.store.Process(ctx, keys, func(states map[string]*engine.StreamState, emit func(engine.Alert) error) error {
		if err := validateOrder(batch, states); err != nil {
			return err
		}
		rules, err := prepare(ctx, keys, states)
		if err != nil {
			return err
		}
		for i := range batch {
			if err := ctx.Err(); err != nil {
				return err
			}
			tick := &batch[i]
			if err := applyTick(ctx, tick, states[tick.Symbol], rules[tick.Symbol], emit); err != nil {
				return err
			}
		}
		return ctx.Err()
	})
}

func validateOrder(ticks []engine.Tick, states map[string]*engine.StreamState) error {
	previous := make(map[string]string, len(states))
	for symbol, state := range states {
		if state.Last == nil {
			continue
		}
		ts, ok := parseTimestamp(state.Last.Timestamp)
		if !ok {
			return engine.ErrUnavailable
		}
		previous[symbol] = ts.String()
	}
	for i, tick := range ticks {
		// Canonical UTC timestamps sort lexically once the trailing Z is
		// removed. Equal fractions always have the same canonical length.
		if strings.TrimSuffix(tick.Timestamp, utcSuffix) < strings.TrimSuffix(previous[tick.Symbol], utcSuffix) {
			return invalid(reasonTickOrder, i, tick.Symbol, tick.Timestamp, previous[tick.Symbol])
		}
		previous[tick.Symbol] = tick.Timestamp
	}
	return nil
}

// Compile each distinct condition once per batch, even for multi-symbol rules.
// Check every dependency before making any change to the transaction's state.
func prepare(ctx context.Context, symbols []string, states map[string]*engine.StreamState) (map[string][]*expression, error) {
	compiled := make(map[string]*expression)
	bySymbol := make(map[string][]*expression, len(symbols))
	for _, symbol := range symbols {
		for _, rule := range states[symbol].Rules {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			key := string(rule.Condition)
			expr, found := compiled[key]
			if !found {
				condition, err := compile(rule.Condition)
				switch {
				case err != nil:
					if _, legacy := errors.AsType[unsupportedInputError](err); !legacy {
						return nil, engine.ErrUnavailable
					}
				case condition.priceOnly():
					expr = condition.root
				case condition.intraday == "":
					return nil, fmt.Errorf(reasonUnavailableInputs, engine.ErrUnavailable)
				}
				// Keep a nil slot for legacy and intraday rules. Skip the
				// entire tree until its inputs are available, even under any.
				compiled[key] = expr
			}
			bySymbol[symbol] = append(bySymbol[symbol], expr)
		}
	}
	return bySymbol, nil
}

// For price/constant conditions the previous tick determines both preceding
// operands of every comparison, including branches skipped by short-circuiting.
// Save it even without rules so a newly activated crossing has a predecessor.
func applyTick(ctx context.Context, tick *engine.Tick, state *engine.StreamState, conditions []*expression, emit func(engine.Alert) error) error {
	now := observation{price: tick.Price}
	var previous *observation
	if state.Last != nil {
		previous = &observation{price: state.Last.Price}
	}
	for i, expr := range conditions {
		if err := ctx.Err(); err != nil {
			return err
		}
		if expr == nil {
			continue // Preserve the stored latch of an incompatible rule.
		}
		rule := &state.Rules[i]
		matched := expr.match(now, previous)
		if matched && !rule.Latched {
			alert := engine.Alert{
				UserID:      rule.UserID,
				RuleID:      rule.ID,
				Symbol:      tick.Symbol,
				TriggeredAt: tick.Timestamp,
				DetectedAt:  time.Now().UTC().Truncate(time.Microsecond),
				Values:      expr.snapshot(now),
			}
			if err := emit(alert); err != nil {
				return err
			}
		}
		rule.Latched = matched
	}
	state.Last = tick
	state.Observations = append(state.Observations, *tick)
	return nil
}
