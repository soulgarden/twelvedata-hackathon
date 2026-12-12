// Package engine defines the shared rule, stream and storage contracts.
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

const (
	notFoundMessage    = "rule not found"
	invalidMessage     = "invalid request"
	unavailableMessage = "service unavailable"
)

var (
	ErrNotFound    = errors.New(notFoundMessage)
	ErrInvalid     = errors.New(invalidMessage)
	ErrUnavailable = errors.New(unavailableMessage)
)

type Rule struct {
	ID        string
	Name      string
	Symbols   []string
	Condition json.RawMessage
}

type Tick struct {
	Symbol    string
	Price     float64
	Timestamp string
}

type Alert struct {
	ID, UserID, RuleID, Symbol, TriggeredAt string
	DetectedAt                              time.Time
	Values                                  map[string]any
}

type ActiveRule struct {
	Rule
	UserID  string
	Latched bool
}

type StreamState struct {
	Last         *Tick
	Rules        []ActiveRule
	Observations []Tick // New observations in this transaction, in symbol order.
}

type Store interface {
	Create(ctx context.Context, userID string, rule Rule) (string, error)
	List(ctx context.Context, userID string) ([]Rule, error)
	Get(ctx context.Context, userID, ruleID string) (Rule, error)
	Delete(ctx context.Context, userID, ruleID string) error
	Alerts(ctx context.Context, userID string, since *time.Time) ([]Alert, error)

	// Process serializes affected symbols with rule changes and other batches.
	// The callback updates Last, Observations and Latched on transaction-local state
	// and emits each firing into the same transaction.
	// On success the store assigns alert IDs and commits alerts and state
	// together. On error no changes become visible.
	Process(ctx context.Context, symbols []string, apply func(map[string]*StreamState, func(Alert) error) error) error
}
