package main

import (
	"fmt"
	"maps"

	"github.com/getkin/kin-openapi/openapi3"
)

// Use the same JSON types as encoding/json (including float64 for numbers).
type object = map[string]any

var indicatorOutputs = map[string][]string{
	"macd":   {"macd", "macd_signal", "macd_hist"},
	"bbands": {"upper_band", "middle_band", "lower_band"},
}

func rule(condition any, symbols ...any) object {
	if len(symbols) == 0 {
		symbols = []any{"AAPL"}
	}
	return object{"name": "example", "symbols": symbols, "condition": condition}
}

func compare(left any, op string, right any) object {
	return object{"left": left, "op": op, "right": right}
}

func (c *checks) conditions() {
	price, zero := object{"price": object{}}, object{"value": 0.0}
	cmp := compare(price, "gt", zero)
	for _, op := range []string{"gt", "gte", "lt", "lte", "crosses_above", "crosses_below"} {
		c.shape(c.create, op, rule(compare(price, op, zero)), true)
	}

	field := object{"field": "earnings.earnings.0.surprise_prc"}
	fields := compare(field, "lte", object{"field": "new_endpoint.rows.1.Line-item.Revenue (USD)"})
	nested := compare(
		object{"indicator": object{"name": "roc", "interval": "1day", "time_period": 14.0}},
		"lt",
		object{"indicator": object{"name": "custom_indicator", "interval": "1day", "fast_period": 7.0, "series_type": "close"}},
	)
	for i := 0; i < 12; i++ {
		branch := []string{"all", "any"}[i%2]
		nested = object{branch: []any{fields, nested}}
	}
	c.shape(c.create, "recursive daily condition", rule(nested), true)
	news := object{"news": object{}}
	c.shape(c.create, "root news", rule(news), true)
	for label, condition := range map[string]any{
		"empty condition":      object{},
		"empty group":          object{"all": []any{}},
		"non-array children":   object{"any": object{}},
		"ambiguous groups":     object{"all": []any{cmp}, "any": []any{cmp}},
		"group and comparison": object{"all": []any{cmp}, "left": price, "op": "gt", "right": zero},
		"news under all":       object{"all": []any{news}},
		"news under any":       object{"any": []any{news}},
		"nested news":          object{"all": []any{cmp, object{"any": []any{news}}}},
		"nested invalid child": object{"any": []any{object{"all": []any{cmp, object{}}}}},
	} {
		c.shape(c.create, label, rule(condition), false)
	}
	for i, operand := range []object{
		{}, {"unknown": 0.0}, {"price": object{}, "value": 1.0}, {"value": "0"},
		{"price": nil}, {"price": []any{}}, {"price": object{"period": 1.0}},
		{"field": 4.0}, {"field": ""}, {"field": "earnings"}, {"field": "earnings.rows..value"},
	} {
		c.shape(c.create, fmt.Sprintf("invalid right operand %d", i), rule(compare(price, "gt", operand)), false)
	}
	for _, name := range []string{"https://example.com/rsi", "rsi?symbol=AAPL", "../rsi"} {
		c.shape(c.create, "invalid field "+name, rule(compare(object{"field": name + ".rows.0.value"}, "gt", field)), false)
		c.shape(c.create, "invalid indicator "+name, rule(compare(object{"indicator": object{"name": name, "interval": "1day"}}, "gt", zero)), false)
	}
	for name, outputs := range indicatorOutputs {
		indicator := object{"name": name, "interval": "5min"}
		body := rule(compare(object{"indicator": indicator}, "gt", zero))
		c.shape(c.create, name+" default output", body, true)
		for _, output := range outputs {
			indicator["output"] = output
			c.shape(c.create, name+" output "+output, body, true)
		}
		for _, bad := range []any{1.0, object{}, nil, " "} {
			indicator["output"] = bad
			c.shape(c.create, fmt.Sprintf("%s invalid output %v", name, bad), body, false)
		}
	}
	c.shape(c.create, "multiple eval symbols", rule(cmp, "EVAL:A", "EVAL:B"), true)
	for _, symbols := range [][]any{{""}, {" \t"}, {"EUR/USD", "EUR/USD"}, {"EVAL:A", "EVAL:A"}, {"EVAL:"}, {"EVAL: \t"}} {
		c.shape(c.create, fmt.Sprintf("invalid symbols %q", symbols), rule(cmp, symbols...), false)
	}
}

func (c *checks) envelopes() {
	c.shape(c.created, "created rule", object{"rule_id": "r1"}, true)
	c.shape(c.created, "missing rule_id", object{"id": "r1"}, false)
	c.shape(c.accepted, "fractional accepted", object{"accepted": 1.5}, false)
	c.shape(c.accepted, "missing accepted", object{}, false)
	for _, test := range []struct {
		name, key string
		schema    *openapi3.Schema
	}{
		{"list", "rules", c.list}, {"live", "alerts", c.alerts}, {"backtest", "alerts", c.backtest},
	} {
		c.shape(test.schema, test.name+" empty array", object{test.key: []any{}}, true)
		c.shape(test.schema, test.name+" bare array", []any{}, false)
		c.shape(test.schema, test.name+" absent key", object{}, false)
		c.shape(test.schema, test.name+" null array", object{test.key: nil}, false)
	}
	c.shape(c.list, "missing original condition", object{"rules": []any{object{"rule_id": "r1", "name": "x", "symbols": []any{"AAPL"}}}}, false)
	c.shape(c.alerts, "missing detected_at", object{"alerts": []any{object{"alert_id": "a1", "rule_id": "r1", "symbol": "AAPL", "triggered_at": "2026-12-12T15:00:00Z", "values": object{}}}}, false)
	c.shape(c.backtest, "date-time instead of date", object{"alerts": []any{object{"symbol": "AAPL", "triggered_at": "2026-12-12T15:00:00Z", "values": object{}}}}, false)
	c.shape(c.backtest, "missing values", object{"alerts": []any{object{"symbol": "AAPL", "triggered_at": "2026-12-12"}}}, false)

	c.shape(c.ticks, "bare tick array", []any{}, false)
	c.shape(c.ticks, "missing ticks", object{}, false)
	tick := object{"symbol": "EVAL:A", "price": 1.0, "timestamp": "2026-12-12T15:00:00Z"}
	for key, bad := range map[string][]any{"symbol": {"EVAL:", "EVAL: \t", "AAPL"}, "price": {"1"}, "timestamp": {"2026-12-12"}} {
		item := maps.Clone(tick)
		body := object{"ticks": []any{tick, item}}
		delete(item, key)
		c.shape(c.ticks, "tick missing "+key, body, false)
		for _, value := range bad {
			item[key] = value
			c.shape(c.ticks, fmt.Sprintf("tick invalid %s %v", key, value), body, false)
		}
	}
}
