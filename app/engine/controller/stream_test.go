package controller

import (
	"context"
	"testing"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

type tickStore struct {
	engine.Store
	state engine.StreamState
	fired []engine.Alert
}

func (s *tickStore) Create(_ context.Context, user string, rule engine.Rule) (string, error) {
	rule.ID = user + "-rule"
	s.state.Rules = append(s.state.Rules, engine.ActiveRule{Rule: rule, UserID: user})
	return rule.ID, nil
}

func (s *tickStore) Process(_ context.Context, symbols []string, apply func(map[string]*engine.StreamState, func(engine.Alert) error) error) error {
	return apply(map[string]*engine.StreamState{symbols[0]: &s.state}, func(alert engine.Alert) error {
		s.fired = append(s.fired, alert)
		return nil
	})
}

func TestHTTPInjectedPricesWithAnotherUsersIndicator(t *testing.T) {
	store := new(tickStore)
	h := New(service.New(store))
	const sma = `{"name":"SMA","symbols":["EVAL:A"],"condition":{"left":{"indicator":{"name":"sma","interval":"1min"}},"op":"gt","right":{"value":1}}}`
	request(t, h, "POST", "/users/bob/rules", sma, 201)
	id := createRule(t, h, "gt")
	if got := request(t, h, "POST", ticks, batch(tick("EVAL:A", 101, 1)), 200); got != `{"accepted":1}` {
		t.Fatal(got)
	}
	if len(store.fired) != 1 || store.fired[0].UserID != "alice" || store.fired[0].RuleID != id {
		t.Fatalf("expected only Alice's price alert, got %+v", store.fired)
	}
}
