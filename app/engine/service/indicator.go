package service

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	keyName          = "name"
	keyInterval      = "interval"
	keyOutput        = "output"
	keySD            = "sd"
	keySDPeriod      = "sd_time_period"
	methodVWAP       = "vwap"
	keySeries        = "series_type"
	intervalDaily    = "1day"
	intervalTags     = "oneof=1min 5min 1h " + intervalDaily
	streamMethodTags = "oneof=sma ema rsi roc macd bbands"

	reasonIndicator            = "%s: expected an object"
	reasonIndicatorName        = "%s.name: expected an indicator identifier"
	reasonInterval             = "%s.interval: expected 1min, 5min, 1h or 1day, got %q"
	reasonStreamIndicator      = "%s.name: unsupported stream indicator %q, use sma, ema, rsi, roc, macd or bbands"
	reasonVWAPBands            = "%s.%s: set sd and sd_time_period together for vwap bands"
	reasonUnknownIndicator     = "%s.name: unknown indicator %q"
	reasonInvalidSelector      = "%s.output: %q is invalid for %s, use %s"
	reasonParameter            = "%s.%s: %s"
	reasonReserved             = "reserved for the engine, omit this parameter"
	reasonUnsupportedParameter = "%s.%s: unsupported parameter for %s"
)

// A stored indicator may predate the current catalog. Callers processing
// several rules can isolate it without treating malformed JSON as legacy.
type indicatorError struct{ error }

func (e indicatorError) Unwrap() error { return e.error }

func parseIndicator(input any, path string) (engine.IndicatorRequest, string, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return engine.IndicatorRequest{}, "", invalid(reasonIndicator, path)
	}
	name, _ := params[keyName].(string)
	interval, _ := params[keyInterval].(string)
	if !identifier.MatchString(name) {
		return engine.IndicatorRequest{}, "", invalid(reasonIndicatorName, path)
	}
	if validate.Var(interval, intervalTags) != nil {
		return engine.IndicatorRequest{}, "", invalid(reasonInterval, path, interval)
	}
	if interval != intervalDaily && validate.Var(name, streamMethodTags) != nil {
		return engine.IndicatorRequest{}, "", indicatorError{invalid(reasonStreamIndicator, path, name)}
	}
	definition, known := indicatorCatalog[name]
	if !known {
		return engine.IndicatorRequest{}, "", indicatorError{invalid(reasonUnknownIndicator, path, name)}
	}
	if err := definition.params.validate(name, interval, path, params); err != nil {
		return engine.IndicatorRequest{}, "", err
	}
	output, err := selectOutput(name, path, params, definition.outputs)
	if err != nil {
		return engine.IndicatorRequest{}, "", err
	}
	// The decoder owns this map. Keep the original raw rule unchanged.
	delete(params, keyName)
	delete(params, keyInterval)
	delete(params, keyOutput)
	return engine.IndicatorRequest{Name: name, Output: output, Params: params}, interval, nil
}

func (allowed parameters) validate(name, interval, path string, params map[string]any) error {
	for key, value := range params {
		switch key {
		case keyName, keyInterval, keyOutput:
			continue
		}
		if slices.Contains(engineParameters, strings.ToLower(key)) {
			return invalid(reasonParameter, path, key, reasonReserved)
		}
		rule, ok := allowed[key]
		if !ok {
			return indicatorError{invalid(reasonUnsupportedParameter, path, key, name)}
		}
		if interval != intervalDaily && key == keySeries {
			rule = priceSeries
		}
		if !rule.accepts(value) {
			return invalid(reasonParameter, path, key, rule.reason)
		}
	}
	return nil
}

func selectOutput(name, path string, params map[string]any, allowed []string) (string, error) {
	if name == methodVWAP {
		_, sd := params[keySD]
		_, period := params[keySDPeriod]
		switch {
		case sd && !period:
			return "", invalid(reasonVWAPBands, path, keySDPeriod)
		case period && !sd:
			return "", invalid(reasonVWAPBands, path, keySD)
		case !sd:
			allowed = []string{methodVWAP}
		}
	}
	raw, exists := params[keyOutput]
	if !exists {
		return allowed[0], nil
	}
	output, _ := raw.(string)
	if !slices.Contains(allowed, output) {
		return "", invalid(reasonInvalidSelector, path, output, name, strings.Join(allowed, choiceSeparator))
	}
	return output, nil
}

func (rule parameterRule) accepts(value any) bool {
	if n, ok := value.(json.Number); ok {
		// Use float64 for standard validator tags and keep the original
		// number as the parent for checks that need exact digits.
		approx, valid := finiteValue(n)
		return valid && validate.VarWithValue(approx, n, rule.tags) == nil
	}
	return validate.Var(value, rule.tags) == nil
}
