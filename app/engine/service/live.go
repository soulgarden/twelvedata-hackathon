package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"sync/atomic"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const skippedLiveRule = "skipping stored rules with incompatible conditions during live processing"

// Bound warnings across both the subscription poller and inbox transactions.
// Never retain rule identifiers or log user-supplied conditions and errors.
var nextLiveWarning atomic.Int64

// Keep compiled trees only for the current snapshot or transaction. This
// bounds retention even when clients continuously create and remove rules.
type liveConditions map[string]*condition

func (cache liveConditions) get(raw json.RawMessage) *condition {
	if c, found := cache[string(raw)]; found {
		return c
	}
	c, err := compile(raw)
	if err != nil {
		now, next := time.Now(), nextLiveWarning.Load()
		if now.Unix() >= next && nextLiveWarning.CompareAndSwap(next, now.Add(time.Minute).Unix()) {
			slog.Warn(skippedLiveRule)
		}
		// Cache the failure too, so one legacy rule cannot stall every tick.
		c = nil
	}
	cache[string(raw)] = c
	return c
}

// LiveSymbols shares one subscription across all users watching a symbol.
// Mixed real and injected symbol lists subscribe only their real entries.
func (*Service) LiveSymbols(rules []engine.ScheduledRule) ([]string, error) {
	cache := make(liveConditions)
	symbols := make(map[string]struct{})
	for _, rule := range rules {
		c := cache.get(rule.Condition)
		if c == nil || c.daily != "" || c.news {
			continue
		}
		for _, symbol := range rule.Symbols {
			if isRealSymbol(symbol) {
				symbols[symbol] = struct{}{}
			}
		}
	}
	return slices.Sorted(maps.Keys(symbols)), nil
}

const receiptLayout = utcSecondLayout + fractionSeparator + microsPadding + utcSuffix

// LiveBatch returns the evaluator for one ordered inbox transaction. The
// repository selects rules at receipt time and carries gaps across corrections.
// Until intraday inputs are ready, preserve the affected latches intact.
func (*Service) LiveBatch(ctx context.Context) func(engine.LiveTick, *engine.StreamState, func(engine.Alert) error) error {
	cache := make(liveConditions)
	return func(input engine.LiveTick, state *engine.StreamState, emit func(engine.Alert) error) error {
		prices := engine.StreamState{Last: state.Last, Observations: state.Observations}
		if input.Gap {
			// Discard only the unproven predecessor, never the root latches.
			prices.Last = nil
		}
		var indexes []int
		var expressions []*expression
		for i, rule := range state.Rules {
			if err := ctx.Err(); err != nil {
				return err
			}
			c := cache.get(rule.Condition)
			if c != nil && c.priceOnly() {
				prices.Rules = append(prices.Rules, rule)
				indexes = append(indexes, i)
				expressions = append(expressions, c.root)
			}
		}
		layout := receiptLayout
		if input.ReceivedAt.Nanosecond()%int(time.Microsecond) != 0 {
			layout = time.RFC3339Nano
		}
		tick := engine.Tick{
			Symbol:    input.Symbol,
			Price:     input.Price,
			Timestamp: input.ReceivedAt.UTC().Format(layout),
		}
		if err := applyTick(ctx, &tick, &prices, expressions, emit); err != nil {
			return err
		}
		for i, index := range indexes {
			state.Rules[index].Latched = prices.Rules[i].Latched
		}
		state.Last, state.Observations = prices.Last, prices.Observations
		return nil
	}
}
