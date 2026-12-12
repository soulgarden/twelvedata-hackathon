package service

import (
	"context"
	"errors"
	"log/slog"
	"math"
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

func (s *Service) history(ctx context.Context, c *condition, symbol string, days int, rule *engine.ScheduledRule) ([]engine.DailyBar, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.source == nil || c.hasField {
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

func (e *expression) matchDaily(bars []engine.DailyBar, i int) (observation, bool) {
	now := observation{price: bars[i].Close, values: bars[i].Values}
	var previous *observation
	if i > 0 {
		previous = &observation{price: bars[i-1].Close, values: bars[i-1].Values}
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
		// The predecessor supplies only a crossing pair. Start each symbol's
		// window armed, even when the previous day's threshold was true.
		latched := false
		for i := max(0, len(bars)-days); i < len(bars); i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			obs, matched := c.root.matchDaily(bars, i)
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
			if _, legacy := errors.AsType[indicatorError](err); !legacy {
				failure = engine.ErrUnavailable
			}
			continue
		}
		if c.daily == "" || c.hasField {
			continue
		}
		for _, symbol := range rule.Symbols {
			if err := ctx.Err(); err != nil {
				return err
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
	checks, err := c.root.dailyChecks(ctx, bars, cursor, rule.CreatedAt, now)
	if err != nil {
		return err
	}
	if len(checks) == 0 {
		return nil
	}
	return store.SaveDaily(ctx, rule.ID, symbol, checks)
}

// Keep the full history for crossings, even when the previous close is
// excluded by activation or the cursor.
func (e *expression) dailyChecks(ctx context.Context, bars []engine.DailyBar, cursor string, createdAt, now time.Time) ([]engine.DailyCheck, error) {
	var checks []engine.DailyCheck
	foundCursor := cursor == ""
	for i, bar := range bars {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if bar.ClosedAt.IsZero() || i > 0 && !bar.ClosedAt.After(bars[i-1].ClosedAt) {
			return nil, engine.ErrUnavailable
		}
		if bar.ClosedAt.After(now) {
			break
		}
		if bar.Date <= cursor {
			foundCursor = bar.Date == cursor
			continue
		}
		// If we have committed a close before, the fetched history must
		// overlap it. A truncated page could hide a crossing or a rearm.
		if !foundCursor {
			return nil, engine.ErrUnavailable
		}
		if !bar.ClosedAt.After(createdAt) {
			continue
		}
		obs, matched := e.matchDaily(bars, i)
		check := engine.DailyCheck{Date: bar.Date, ClosedAt: bar.ClosedAt, Matched: matched}
		if matched {
			check.Values = e.snapshot(obs)
		}
		checks = append(checks, check)
	}
	return checks, nil
}
