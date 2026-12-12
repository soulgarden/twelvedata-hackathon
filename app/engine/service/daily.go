package service

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"math"
	"strings"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

// The store checks the cursor again and commits root transitions and alerts
// atomically. No transaction spans a provider request.
type dailyStore interface {
	ActiveRules(context.Context) ([]engine.ScheduledRule, error)
	SaveDaily(ctx context.Context, ruleID, symbol string, checks []engine.DailyCheck) error
}

// Live sources can skip a poll only when the rule's own activation or
// durable cursor excludes all confirmed closes. Replay always uses History.
type liveDailySource interface {
	LiveHistory(ctx context.Context, symbol string, days int, indicators map[string]engine.IndicatorRequest, createdAt time.Time, cursor string) ([]engine.DailyBar, error)
}

// A successful response omits confirmed missing operands. Any error blocks
// the whole observation, even if another branch would decide the result.
type fieldSource interface {
	Fields(ctx context.Context, symbol string, requests map[string]engine.FieldRequest) (map[string]float64, error)
}

func (s *Service) supportsFields(c *condition) bool {
	_, ok := s.source.(fieldSource)
	return len(c.fields) == 0 || ok
}

const (
	typeETF          = "ETF"
	endpointEarnings = "earnings"
)

func (s *Service) loadFields(ctx context.Context, c *condition, symbol string, bars []engine.DailyBar) (map[string]float64, error) {
	if len(c.fields) == 0 {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	requests := c.fields
	// All bars share the series metadata. Corporate earnings do not apply
	// to ETFs even when the provider returns numbers for the fund.
	if len(bars) > 0 && strings.EqualFold(bars[len(bars)-1].InstrumentType, typeETF) {
		requests = maps.Clone(requests)
		maps.DeleteFunc(requests, func(_ string, r engine.FieldRequest) bool {
			return strings.EqualFold(r.Endpoint, endpointEarnings)
		})
		if len(requests) == 0 {
			return map[string]float64{}, nil
		}
	}
	values, err := s.source.(fieldSource).Fields(ctx, symbol, requests)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, engine.ErrUnavailable
	}
	// Own one immutable snapshot for this symbol. Even an empty snapshot
	// replaces all previously observed fields when the cursor advances.
	fields := make(map[string]float64, len(values))
	for path := range requests {
		if value, ok := finiteAt(values, path); ok {
			fields[path] = value
		}
	}
	return fields, nil
}

func (s *Service) history(ctx context.Context, c *condition, symbol string, days int, rule *engine.ScheduledRule) ([]engine.DailyBar, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.source == nil || !s.supportsFields(c) {
		return nil, engine.ErrUnavailable
	}
	var bars []engine.DailyBar
	var err error
	if live, ok := s.source.(liveDailySource); ok && rule != nil {
		bars, err = live.LiveHistory(ctx, symbol, days, c.indicators, rule.CreatedAt, rule.DailyDates[symbol])
	} else {
		bars, err = s.source.History(ctx, symbol, days, c.indicators)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		// Provider errors can contain credentials. Never expose them to callers.
		return nil, engine.ErrUnavailable
	}
	for i, bar := range bars {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := time.Parse(time.DateOnly, bar.Date); err != nil || i > 0 && bars[i-1].Date >= bar.Date {
			return nil, engine.ErrUnavailable
		}
		if math.IsNaN(bar.Close) || math.IsInf(bar.Close, 0) {
			return nil, engine.ErrUnavailable
		}
	}
	return bars, nil
}

func (e *expression) matchDaily(bars []engine.DailyBar, i int, currentFields, previousFields map[string]float64) (observation, bool) {
	now := observation{price: bars[i].Close, indicators: bars[i].Values, fields: currentFields}
	var previous *observation
	if i > 0 {
		previous = &observation{price: bars[i-1].Close, indicators: bars[i-1].Values, fields: previousFields}
	}
	return now, e.match(now, previous)
}

func (s *Service) replay(ctx context.Context, c *condition, symbols []string, days int) ([]engine.BacktestAlert, error) {
	alerts := make([]engine.BacktestAlert, 0)
	for _, symbol := range symbols {
		bars, err := s.history(ctx, c, symbol, days, nil)
		if err != nil {
			return nil, err
		}
		if len(bars) == 0 {
			continue
		}
		// Freeze today's snapshot for the entire window, including context.
		fields, err := s.loadFields(ctx, c, symbol, bars)
		if err != nil {
			return nil, err
		}
		// The predecessor supplies only a crossing pair. Start each symbol's
		// window armed, even when the previous day's threshold was true.
		latched := false
		for i := max(0, len(bars)-days); i < len(bars); i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			obs, matched := c.root.matchDaily(bars, i, fields, fields)
			if matched && !latched {
				alerts = append(alerts, engine.BacktestAlert{
					Symbol: symbol, Date: bars[i].Date, Values: c.root.snapshot(obs),
				})
			}
			latched = matched
		}
	}
	return alerts, nil
}

const (
	dailyPollInterval = time.Minute
	dailyPollFailure  = "daily evaluation incomplete"
)

// RunDaily polls immediately on startup, then repeats until cancellation.
// A failed symbol keeps its cursor and cannot prevent other symbols advancing.
func (s *Service) RunDaily(ctx context.Context) error {
	store, ok := s.store.(dailyStore)
	if !ok || s.source == nil {
		return engine.ErrUnavailable
	}
	for {
		err := s.pollDaily(ctx, store, time.Now().UTC())
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			slog.Warn(dailyPollFailure)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(dailyPollInterval):
		}
	}
}

func (s *Service) pollDaily(ctx context.Context, store dailyStore, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rules, err := store.ActiveRules(ctx)
	if err != nil {
		return err
	}
	var failure error
	for _, rule := range rules {
		if err := ctx.Err(); err != nil {
			return err
		}
		c, err := compile(rule.Condition)
		if err != nil {
			if _, legacy := errors.AsType[unsupportedInputError](err); !legacy {
				failure = engine.ErrUnavailable
			}
			continue
		}
		if c.daily == "" || !s.supportsFields(c) {
			continue
		}
		for _, symbol := range rule.Symbols {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !isRealSymbol(symbol) {
				continue
			}
			if err := s.catchUp(ctx, store, rule, c, symbol, now); err != nil {
				failure = err
			}
		}
	}
	return failure
}

func (s *Service) catchUp(ctx context.Context, store dailyStore, rule engine.ScheduledRule, c *condition, symbol string, now time.Time) error {
	cursor := rule.DailyDates[symbol]
	since := rule.CreatedAt
	if cursor != "" {
		date, err := time.Parse(time.DateOnly, cursor)
		if err != nil {
			return engine.ErrUnavailable
		}
		since = date
	}
	// Bound sessions by elapsed calendar days, including partial days at
	// both ends. History also supplies the previous session for crossings.
	days := max(1, int(now.Sub(since)/(24*time.Hour))+2)
	bars, err := s.history(ctx, c, symbol, days, &rule)
	if err != nil {
		return err
	}
	window, err := pendingDaily(ctx, bars, cursor, rule.CreatedAt, now)
	if err != nil || window.first == len(window.bars) {
		return err
	}
	fields, err := s.loadFields(ctx, c, symbol, window.bars)
	if err != nil {
		return err
	}
	checks, err := c.root.dailyChecks(ctx, window, fields, rule.DailyFields[symbol])
	if err != nil {
		return err
	}
	return store.SaveDaily(ctx, rule.ID, symbol, checks)
}

type dailyWindow struct {
	bars   []engine.DailyBar
	first  int // First eligible close. Earlier bars supply crossing context.
	cursor string
}

// Validate the full pending range before spending credits on fields.
func pendingDaily(ctx context.Context, bars []engine.DailyBar, cursor string, createdAt, now time.Time) (dailyWindow, error) {
	window := dailyWindow{bars: bars, cursor: cursor}
	foundCursor := cursor == ""
	for i, bar := range bars {
		if err := ctx.Err(); err != nil {
			return dailyWindow{}, err
		}
		if bar.ClosedAt.IsZero() || i > 0 && !bar.ClosedAt.After(bars[i-1].ClosedAt) {
			return dailyWindow{}, engine.ErrUnavailable
		}
		if bar.ClosedAt.After(now) {
			window.bars = bars[:i]
			break
		}
		if bar.Date <= cursor {
			foundCursor = bar.Date == cursor
			window.first = i + 1
			continue
		}
		// If we have committed a close before, the fetched history must
		// overlap it. A truncated page could hide a crossing or a rearm.
		if !foundCursor {
			return dailyWindow{}, engine.ErrUnavailable
		}
		if !bar.ClosedAt.After(createdAt) {
			window.first = i + 1
		}
	}
	return window, nil
}

func (e *expression) dailyChecks(ctx context.Context, window dailyWindow, fields, previousFields map[string]float64) ([]engine.DailyCheck, error) {
	bars, cursor := window.bars, window.cursor
	// Revisions update prices and indicators. Only the exact committed
	// predecessor can supply observed fields, never a pre-activation bar.
	if window.first == 0 || bars[window.first-1].Date != cursor {
		previousFields = nil
	}
	checks := make([]engine.DailyCheck, 0, len(bars)-window.first)
	for i := window.first; i < len(bars); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		bar := bars[i]
		obs, matched := e.matchDaily(bars, i, fields, previousFields)
		check := engine.DailyCheck{Date: bar.Date, ClosedAt: bar.ClosedAt, Matched: matched}
		if fields != nil {
			check.Fields, check.PreviousDate = fields, cursor
			previousFields, cursor = fields, bar.Date
		}
		if matched {
			check.Values = e.snapshot(obs)
		}
		checks = append(checks, check)
	}
	return checks, nil
}
