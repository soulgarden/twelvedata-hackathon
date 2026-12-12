// Package service validates rules and evaluates them against ordered observations.
package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

type Service struct {
	store engine.Store
}

func New(store engine.Store) *Service {
	return &Service{store: store}
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", engine.ErrInvalid, fmt.Sprintf(format, args...))
}

const evalPrefix = "EVAL:"

func (s *Service) Create(ctx context.Context, userID string, rule engine.Rule) (string, error) {
	if len(rule.Symbols) == 0 {
		return "", invalid("symbols: supply at least one symbol")
	}
	seen := make(map[string]int, len(rule.Symbols))
	for i, symbol := range rule.Symbols {
		if strings.TrimSpace(strings.TrimPrefix(symbol, evalPrefix)) == "" {
			return "", invalid("symbols[%d]: expected a nonblank symbol or an EVAL: symbol with a nonblank suffix", i)
		}
		if first, exists := seen[symbol]; exists {
			return "", invalid("symbols[%d]: duplicate of symbols[%d]", i, first)
		}
		seen[symbol] = i
	}
	condition, err := compile(rule.Condition)
	if err != nil {
		return "", err
	}
	if condition.daily != "" || condition.news {
		if err := requireRealSymbols(rule.Symbols, "daily and news rules"); err != nil {
			return "", err
		}
	}
	return s.store.Create(ctx, userID, rule)
}

func requireRealSymbols(symbols []string, operation string) error {
	for i, symbol := range symbols {
		if strings.HasPrefix(symbol, evalPrefix) {
			return invalid("symbols[%d]: %s do not support %q", i, operation, symbol)
		}
	}
	return nil
}

func (s *Service) List(ctx context.Context, userID string) ([]engine.Rule, error) {
	return s.store.List(ctx, userID)
}

func (s *Service) Delete(ctx context.Context, userID, ruleID string) error {
	return s.store.Delete(ctx, userID, ruleID)
}

func (s *Service) Alerts(ctx context.Context, userID, since string) ([]engine.Alert, error) {
	if since == "" {
		return s.store.Alerts(ctx, userID, nil)
	}
	ts, ok := parseTimestamp(since)
	if !ok {
		return nil, invalid("since: expected an RFC 3339 timestamp with a time zone")
	}
	lowerBound := ts.ceilMicrosecond()
	return s.store.Alerts(ctx, userID, &lowerBound)
}

func (s *Service) Backtest(ctx context.Context, userID, ruleID string, days int) error {
	if days < 1 {
		return invalid("days: expected a positive integer")
	}
	rule, err := s.store.Get(ctx, userID, ruleID)
	if err != nil {
		return err
	}
	if err := requireRealSymbols(rule.Symbols, "backtests"); err != nil {
		return err
	}
	condition, err := compile(rule.Condition)
	if err != nil {
		return engine.ErrUnavailable
	}
	if condition.news {
		return invalid("condition.news: news rules do not support backtests")
	}
	if condition.intraday != "" {
		return invalid("%s: backtests require the 1day interval", condition.intraday)
	}
	return fmt.Errorf("%w: daily candles unavailable", engine.ErrUnavailable)
}
