// Package service validates rules and evaluates them against ordered observations.
package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

type Service struct {
	store  engine.Store
	source engine.DailySource
}

func New(store engine.Store) *Service {
	return NewWithDaily(store, nil)
}

func NewWithDaily(store engine.Store, source engine.DailySource) *Service {
	return &Service{store: store, source: source}
}

const (
	evalPrefix           = "EVAL:"
	batchSeparator       = ","
	operationDailyNews   = "daily and news rules"
	operationBacktest    = "backtests"
	invalidFormat        = "%w: %s"
	reasonRealSymbols    = "symbols[%d]: %s do not support %q"
	reasonSince          = "since: expected an RFC 3339 timestamp with a time zone"
	reasonDays           = "days: expected an integer between 1 and %d"
	reasonNewsReplay     = "condition.news: news rules do not support backtests"
	reasonIntradayReplay = "%s: backtests require the 1day interval"
)

func invalid(format string, args ...any) error {
	return fmt.Errorf(invalidFormat, engine.ErrInvalid, fmt.Sprintf(format, args...))
}

func (s *Service) Create(ctx context.Context, userID string, rule engine.Rule) (string, error) {
	if err := validateSymbols(rule.Symbols); err != nil {
		return "", err
	}
	condition, err := compile(rule.Condition)
	if err != nil {
		return "", err
	}
	if condition.daily != "" || condition.news {
		if err := requireRealSymbols(rule.Symbols, operationDailyNews); err != nil {
			return "", err
		}
	}
	return s.store.Create(ctx, userID, rule)
}

// Stored rules can predate symbol validation. The provider treats commas
// as batch separators even within a single symbol parameter.
func isRealSymbol(symbol string) bool {
	return symbol != "" && strings.TrimSpace(symbol) == symbol && !strings.Contains(symbol, batchSeparator) &&
		(len(symbol) < len(evalPrefix) || !strings.EqualFold(symbol[:len(evalPrefix)], evalPrefix))
}

func requireRealSymbols(symbols []string, operation string) error {
	for i, symbol := range symbols {
		if !isRealSymbol(symbol) {
			return invalid(reasonRealSymbols, i, operation, symbol)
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
		return nil, invalid(reasonSince)
	}
	lowerBound := ts.ceilMicrosecond()
	return s.store.Alerts(ctx, userID, &lowerBound)
}

func (s *Service) Backtest(ctx context.Context, userID, ruleID string, days int) ([]engine.BacktestAlert, error) {
	if validate.Var(days, positiveTag) != nil || days > engine.MaxBacktestDays {
		return nil, invalid(reasonDays, engine.MaxBacktestDays)
	}
	rule, err := s.store.Get(ctx, userID, ruleID)
	if err != nil {
		return nil, err
	}
	if err := requireRealSymbols(rule.Symbols, operationBacktest); err != nil {
		return nil, err
	}
	condition, err := compile(rule.Condition)
	if err != nil {
		return nil, engine.ErrUnavailable
	}
	if condition.news {
		return nil, invalid(reasonNewsReplay)
	}
	if condition.intraday != "" {
		return nil, invalid(reasonIntradayReplay, condition.intraday)
	}
	return s.replay(ctx, condition, rule.Symbols, days)
}
