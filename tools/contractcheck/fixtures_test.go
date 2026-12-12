package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"
)

func TestReadme(t *testing.T) {
	// Deliberately put the list before create and the backtest before live.
	required := []string{
		`{"rules":[{"name":"...", "condition":{}}]}`,
		`{"alerts":[{"triggered_at":"2026-12-11"}]}`,
		`{"accepted":2}`,
		`{"error":"reason"}`,
		`{"condition":{"left":{"price":{}}}}`,
		`{"alerts":[{"alert_id":"a1"}]}`,
		`{"ticks":[]}`,
	}
	block := func(body string) string { return "```json\n" + body + "\n```\n" }
	var original string
	for _, body := range required {
		original += block(body)
	}
	for _, body := range required {
		// Keep the count unchanged. An empty alert list cannot
		// substitute for a required example.
		missing := strings.Replace(original, block(body), block(`{"alerts":[]}`), 1)
		if _, err := readmeExamples([]byte(missing)); err == nil {
			t.Errorf("accepted missing example %s", body)
		}
	}

	// Minimal schemas exercise routing and validation without a checkout
	// of the organizer or a particular revision of the OpenAPI draft.
	obj := func(required ...string) *openapi3.Schema {
		return &openapi3.Schema{Type: "object", Required: required}
	}
	indicator := obj("interval")
	left := obj().WithProperty("indicator", indicator)
	condition := obj("left").WithProperty("left", left)
	input := obj("condition").WithProperty("condition", condition)
	list := func(key string, item *openapi3.Schema) *openapi3.Schema {
		return obj().WithProperty(key, openapi3.NewArraySchema().WithItems(item))
	}
	macd := block(`{"indicator":{"name":"macd","interval":"1day","output":"macd_signal"}}`)
	for _, test := range []struct {
		name, extra string
		valid       bool
	}{
		{"original", "", true},
		{"standalone and extra", macd + block(`{"accepted":0}`) + block(`{"alerts":[]}`), true},
		{"custom daily", block(`{"indicator":{"name":"custom","interval":"1day","output":"line"}}`), true},
		{"missing interval", block(`{"indicator":{"name":"macd"}}`), false},
		{"wrong line", macd + block(`{"indicator":{"name":"macd","interval":"1day","output":"upper_band"}}`), false},
		{"invalid duplicate", block(`{"accepted":"2"}`), false},
		{"invalid reason", block(`{"error":1}`), false},
		{"unknown", block(`{"typo":1}`), false},
		{"bad JSON", block(`{"indicator":}`), false},
		{"unclosed", "```json\n{}", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "README.md")
			if err := os.WriteFile(path, []byte(original+test.extra), 0600); err != nil {
				t.Fatal(err)
			}
			c := checks{
				create: input, list: list("rules", input), ticks: obj("ticks"),
				errors:   map[string]*openapi3.Schema{"route": obj("error").WithProperty("error", openapi3.NewStringSchema())},
				accepted: obj().WithProperty("accepted", openapi3.NewIntegerSchema()),
				alerts:   list("alerts", obj("alert_id")),
				backtest: list("alerts", obj("triggered_at")),
			}
			err := c.readme(path)
			if (err == nil && c.failed == 0) != test.valid {
				t.Fatalf("readme error %v, schema failures %d, want valid=%v", err, c.failed, test.valid)
			}
		})
	}
}
