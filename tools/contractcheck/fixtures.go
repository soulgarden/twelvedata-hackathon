package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"

	"github.com/getkin/kin-openapi/openapi3"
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
	examples, err := readmeExamples(data)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	// Only the list illustration uses {} as shorthand for the original
	// condition. Resolve it after collecting the examples in any order.
	for _, list := range examples["rules"] {
		if rules, ok := list["rules"].([]any); ok && len(rules) > 0 {
			rule, _ := rules[0].(object)
			if condition, ok := rule["condition"].(object); ok && len(condition) == 0 && rule["name"] == "..." {
				rule["condition"] = examples["rule"][0]["condition"]
			}
		}
	}
	for kind, schema := range map[string]*openapi3.Schema{
		"rule": c.create, "ticks": c.ticks, "accepted": c.accepted, "created": c.created,
		"rules": c.list, "alerts": c.alerts, "backtest": c.backtest,
	} {
		for _, value := range examples[kind] {
			c.shape(schema, "README "+kind, value, true)
		}
	}
	for _, value := range examples["empty alerts"] {
		c.shape(c.alerts, "README empty alerts", value, true)
		c.shape(c.backtest, "README empty backtest", value, true)
	}
	for _, operand := range examples["operand"] {
		c.readmeOperand(operand)
	}
	for route, schema := range c.errors {
		for _, value := range examples["error"] {
			c.shape(schema, route+" README 400", value, true)
		}
		c.shape(schema, route+" missing error", object{"message": "reason"}, false)
		c.shape(schema, route+" numeric error", object{"error": 5.0}, false)
	}
	return nil
}

func readmeExamples(data []byte) (map[string][]object, error) {
	fence := regexp.MustCompile("(?ms)^```json[ \t]*\r?\n(.*?)(^```[ \t]*\r?$|\\z)")
	examples := make(map[string][]object)
	for i, block := range fence.FindAllSubmatch(data, -1) {
		if len(block[2]) == 0 {
			return nil, fmt.Errorf("unclosed JSON block %d", i+1)
		}
		var value object
		if err := json.Unmarshal(block[1], &value); err != nil {
			return nil, fmt.Errorf("JSON block %d: %w", i+1, err)
		}
		kind := exampleKind(value)
		if kind == "" {
			return nil, fmt.Errorf("unrecognized JSON block %d", i+1)
		}
		examples[kind] = append(examples[kind], value)
	}
	for _, kind := range []string{"rule", "ticks", "accepted", "error", "alerts", "rules", "backtest"} {
		if len(examples[kind]) == 0 {
			return nil, fmt.Errorf("missing %s example", kind)
		}
	}
	return examples, nil
}

func exampleKind(value object) string {
	if _, ok := value["condition"]; ok {
		return "rule"
	}
	if len(value) != 1 {
		return ""
	}
	for key := range value {
		switch key {
		case "ticks", "accepted", "error", "rules":
			return key
		case "rule_id":
			return "created"
		case "indicator", "price", "value", "field":
			return "operand"
		case "alerts":
			rows, ok := value[key].([]any)
			if !ok {
				return ""
			}
			if len(rows) == 0 {
				return "empty alerts"
			}
			first, _ := rows[0].(object)
			if _, ok := first["alert_id"]; ok {
				return "alerts"
			}
			return "backtest"
		}
	}
	return ""
}

func (c *checks) readmeOperand(operand object) {
	label := "README operand"
	indicator, _ := operand["indicator"].(object)
	if indicator != nil {
		label = fmt.Sprintf("README indicator name=%#v interval=%#v output=%#v",
			indicator["name"], indicator["interval"], indicator["output"])
	}
	body := rule(compare(operand, "gt", object{"value": 0.0}))
	c.shape(c.create, label, body, true)

	// OpenAPI keeps output open for other daily indicators. The brief
	// explicitly enumerates the available lines for these two.
	name, _ := indicator["name"].(string)
	output, selected := indicator["output"].(string)
	if lines, known := indicatorOutputs[name]; known && selected && !slices.Contains(lines, output) {
		c.fail(label, fmt.Sprintf("unknown %s output %q", name, output))
	}
}
