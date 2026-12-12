package service

import (
	"encoding/json"
	"slices"
	"strings"
)

const (
	keyName          = "name"
	keyInterval      = "interval"
	keyOutput        = "output"
	keySD            = "sd"
	keySDPeriod      = "sd_time_period"
	methodVWAP       = "vwap"
	methodStochRSI   = "stochrsi"
	intervalDaily    = "1day"
	intervalTags     = "oneof=1min 5min 1h " + intervalDaily
	streamMethodTags = "oneof=sma ema rsi roc macd bbands"

	reasonIndicator       = "%s: expected an object"
	reasonIndicatorName   = "%s.name: expected an indicator identifier"
	reasonInterval        = "%s.interval: expected 1min, 5min, 1h or 1day, got %q"
	reasonStreamIndicator = "%s.name: unsupported stream indicator %q, use sma, ema, rsi, roc, macd or bbands"
	reasonVWAPBands       = "%s: set sd and sd_time_period together for vwap bands"
	reasonUnknownSelector = "%s.output: no known selector for this indicator, omit output"
	reasonInvalidSelector = "%s.output: %q is invalid for %s, use %s"
	reasonParameter       = "%s.%s: %s"
	reasonReserved        = "reserved for the engine, omit this parameter"
	reasonParameterCase   = "use the exact parameter name "
)

func validateIndicator(input any, path string) (string, error) {
	params, ok := input.(map[string]any)
	if !ok {
		return "", invalid(reasonIndicator, path)
	}
	name, _ := params[keyName].(string)
	interval, _ := params[keyInterval].(string)
	if !identifier.MatchString(name) {
		return "", invalid(reasonIndicatorName, path)
	}
	if validate.Var(interval, intervalTags) != nil {
		return "", invalid(reasonInterval, path, interval)
	}
	if interval != intervalDaily && validate.Var(name, streamMethodTags) != nil {
		return "", invalid(reasonStreamIndicator, path, name)
	}
	for key, value := range params {
		if reason := parameterError(name, key, value, interval != intervalDaily); reason != "" {
			return "", invalid(reasonParameter, path, key, reason)
		}
	}
	return interval, validateOutput(name, path, params)
}

func validateOutput(name, path string, params map[string]any) error {
	allowed := outputKeys[name]
	if slices.Contains(singleOutput, name) {
		allowed = []string{name}
	}
	if name == methodVWAP {
		_, sd := params[keySD]
		_, period := params[keySDPeriod]
		if sd != period {
			return invalid(reasonVWAPBands, path)
		}
		if !sd {
			allowed = []string{methodVWAP}
		}
	}
	raw, exists := params[keyOutput]
	if !exists {
		return nil
	}
	if len(allowed) == 0 {
		return invalid(reasonUnknownSelector, path)
	}
	output, _ := raw.(string)
	if !slices.Contains(allowed, output) {
		return invalid(reasonInvalidSelector, path, output, name, strings.Join(allowed, choiceSeparator))
	}
	return nil
}

func parameterError(name, key string, value any, stream bool) string {
	lower := strings.ToLower(key)
	if slices.Contains(engineParameters, lower) {
		return reasonReserved
	}
	rule, known := parameterRules[lower]
	switch {
	case lower == keyName || lower == keyInterval || lower == keyOutput:
		// These are mandatory or conditional fields checked above.
	case periodLimits[lower] != nil:
		rule = period
		if slices.Contains(periodLimits[lower], name) {
			rule = boundedPeriod
		}
	case slices.Contains(seriesKeys, lower):
		rule = dailySeries
		if stream || name == methodStochRSI {
			rule = priceSeries
		}
	case !known:
		return extensionError(value)
	}
	if key != lower {
		return reasonParameterCase + lower
	}
	if rule.tags != "" && !rule.accepts(value) {
		return rule.reason
	}
	return ""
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

// UseNumber also defers range checks on numbers inside extension values.
func extensionError(value any) string {
	switch v := value.(type) {
	case json.Number:
		if _, ok := finiteValue(v); !ok {
			return numeric.reason
		}
	case []any:
		for _, item := range v {
			if reason := extensionError(item); reason != "" {
				return reason
			}
		}
	case map[string]any:
		for _, item := range v {
			if reason := extensionError(item); reason != "" {
				return reason
			}
		}
	}
	return ""
}
