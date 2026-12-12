package service

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
)

// Exercise each line and all supplied calculation parameters together.
// Counts come from the reviewed snapshot in docs/indicator-research.md.
func TestIndicatorCatalog(t *testing.T) {
	var outputs, singles, params int
	keys := make(map[string]bool)
	for name, definition := range indicatorCatalog {
		outputs += len(definition.outputs)
		if len(definition.outputs) == 1 {
			singles++
		}
		params += len(definition.params)
		want := make(map[string]any)
		for key := range definition.params {
			keys[key] = true
			switch {
			case strings.HasPrefix(key, "series_type"):
				want[key] = "close"
			case strings.HasSuffix(key, "ma_type"):
				want[key] = "SMA"
			case key == "centered" || key == "include_ahead_span_period":
				want[key] = false
			default:
				want[key] = json.Number("1")
			}
		}

		for _, line := range append(slices.Clone(definition.outputs), "") {
			input := maps.Clone(want)
			input["name"], input["interval"] = name, "1day"
			if line != "" {
				input["output"] = line
			} else {
				line = definition.outputs[0]
			}
			got, interval, err := parseIndicator(input, "condition.left.indicator")
			if err != nil || interval != "1day" || got.Name != name || got.Output != line || !maps.Equal(got.Params, want) {
				t.Fatalf("%s.%s: unexpected request %+v, interval %q, err %v", name, line, got, interval, err)
			}
		}
	}
	if len(indicatorCatalog) != 102 || singles != 82 || outputs != 136 || params != 213 || len(keys) != 63 {
		t.Errorf("methods=%d single=%d lines=%d parameters=%d unique=%d", len(indicatorCatalog), singles, outputs, params, len(keys))
	}
}

func TestEngineControlsOverrideCatalogMetadata(t *testing.T) {
	for _, key := range engineParameters {
		allowed := parameters{key: integer}
		err := allowed.validate("sma", "1day", "condition.right.indicator", map[string]any{key: json.Number("1")})
		assertInvalid(t, err, "condition.right.indicator."+key, "reserved")
	}
}
