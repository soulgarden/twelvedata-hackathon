package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
)

type publicCase struct {
	ID           string
	Body         any
	RawBody      *string `json:"raw_body"`
	ExpectStatus int     `json:"expect_status"`
	Rule         any
	Days         float64
	Expected     []struct{ Symbol, Date string }
}

func (c *checks) fixtures(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read organizer fixtures (check EVAL_DIR): %w", err)
	}
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(data, &sections); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, name := range []string{"validation", "daily", "fundamentals", "stream"} {
		var cases []publicCase
		if err := json.Unmarshal(sections[name], &cases); err != nil || len(cases) == 0 {
			return fmt.Errorf("%s: missing, empty or invalid %q section", path, name)
		}
		c.cases += len(cases)
		for _, test := range cases {
			if test.ID == "" {
				return fmt.Errorf("%s: missing case ID in %s", path, name)
			}
			if name == "validation" {
				switch {
				case test.RawBody != nil:
					// Malformed JSON fails before a schema can be applied.
					if json.Valid([]byte(*test.RawBody)) || test.ExpectStatus != 400 {
						c.fail(test.ID, "expected malformed JSON with status 400")
					}
				case test.Body == nil || test.ExpectStatus != 201 && test.ExpectStatus != 400:
					c.fail(test.ID, "expected body and status 201 or 400")
				default:
					c.shape(c.create, test.ID, test.Body, test.ExpectStatus == 201)
				}
				continue
			}
			c.shape(c.create, test.ID, test.Rule, true)
			if name == "stream" {
				continue
			}
			c.shape(c.days, test.ID+" days", test.Days, true)
			// Fixtures provide symbol/date pairs, not value snapshots.
			alerts := []any{}
			for _, row := range test.Expected {
				alerts = append(alerts, object{"symbol": row.Symbol, "triggered_at": row.Date, "values": object{}})
			}
			c.shape(c.backtest, test.ID+" backtest", object{"alerts": alerts}, true)
		}
	}
	return nil
}

func (c *checks) readme(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read organizer README (expected beside EVAL_DIR): %w", err)
	}
	// The organizer publishes these JSON blocks in contract order.
	blocks := regexp.MustCompile("(?s)```json\\s*\n(.*?)\n```").FindAllSubmatch(data, -1)
	names := []string{"rule", "ticks", "accepted", "error", "alerts", "rules", "backtest"}
	if len(blocks) != len(names) {
		return fmt.Errorf("%s: expected JSON examples %v, found %d blocks", path, names, len(blocks))
	}
	examples := make(map[string]object)
	for i, name := range names {
		var value object
		if err := json.Unmarshal(blocks[i][1], &value); err != nil {
			return fmt.Errorf("%s: %s: %w", path, name, err)
		}
		examples[name] = value
	}
	// Only the list illustration uses {} as shorthand for the original
	// condition. Keep validating the actual definition on create and list.
	if rules, ok := examples["rules"]["rules"].([]any); ok && len(rules) > 0 {
		rule, _ := rules[0].(object)
		if condition, ok := rule["condition"].(object); ok && len(condition) == 0 {
			rule["condition"] = examples["rule"]["condition"]
		}
	}
	c.shape(c.create, "README rule", examples["rule"], true)
	c.shape(c.ticks, "README ticks", examples["ticks"], true)
	c.shape(c.accepted, "README accepted", examples["accepted"], true)
	c.shape(c.list, "README rules", examples["rules"], true)
	c.shape(c.alerts, "README alerts", examples["alerts"], true)
	c.shape(c.backtest, "README backtest", examples["backtest"], true)
	for route, schema := range c.errors {
		c.shape(schema, route+" README 400", examples["error"], true)
		c.shape(schema, route+" missing error", object{"message": "reason"}, false)
		c.shape(schema, route+" numeric error", object{"error": 5.0}, false)
	}
	return nil
}
