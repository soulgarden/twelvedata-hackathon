package service

import (
	"math"
	"slices"
	"strings"
)

// Twelve Data values keys in declared order (docs/indicator-research.md).
// Single-line indicators use the method name except maxindex and minindex.
var outputKeys = map[string][]string{
	"aroon":                        {"aroon_down", "aroon_up"},
	"bbands":                       {"upper_band", "middle_band", "lower_band"},
	"heikinashicandles":            {"heikinhighs", "heikinopens", "heikincloses", "heikinlows"},
	"ht_phasor":                    {"in_phase", "quadrature"},
	"ht_sine":                      {"ht_sine", "ht_leadsine"},
	"ichimoku":                     {"tenkan_sen", "kijun_sen", "senkou_span_a", "senkou_span_b", "chikou_span"},
	"keltner":                      {"upper_line", "middle_line", "lower_line"},
	"kst":                          {"kst", "kst_signal"},
	"macd":                         {"macd", "macd_signal", "macd_hist"},
	"macd_slope":                   {"macd_slope", "macd_signal_slope", "macd_hist_slope"},
	"macdext":                      {"macd", "macd_signal", "macd_hist"},
	"mama":                         {"mama", "fama"},
	"maxindex":                     {"maxidx"},
	"minindex":                     {"minidx"},
	"minmax":                       {"min", "max"},
	"minmaxindex":                  {"minidx", "maxidx"},
	"pivot_points_hl":              {"pivot_point_h", "pivot_point_l"},
	"stoch":                        {"slow_k", "slow_d"},
	"stochf":                       {"fast_k", "fast_d"},
	"stochrsi":                     {"k", "d"},
	"supertrend_heikinashicandles": {"supertrend", "heikinhighs", "heikinopens", "heikincloses", "heikinlows"},
	"vwap":                         {"vwap_lower", "vwap", "vwap_upper"},
}

// Only these method/parameter pairs specify a 1–800 range. In particular
// signal_period has no confirmed upper bound.
var periodLimits = map[string][]string{
	"atr_time_period":        {"keltner"},
	"base_line_period":       {"ichimoku"},
	"conversion_line_period": {"ichimoku"},
	"d_period":               {"stochrsi"},
	"fast_d_period":          {"stochf"},
	"fast_k_period":          {"stoch", "stochf"},
	"fast_period":            {"adosc", "apo", "macd", "macd_slope", "macdext", "ppo"},
	"k_period":               {"stochrsi"},
	"lagging_span_period":    {"ichimoku"},
	"leading_span_b_period":  {"ichimoku"},
	"long_roc_period":        {"coppock"},
	"percent_rank_period":    {"crsi"},
	"period":                 {"supertrend", "supertrend_heikinashicandles"},
	"rsi_length":             {"stochrsi"},
	"rsi_period":             {"crsi"},
	"short_roc_period":       {"coppock"},
	"slow_d_period":          {"stoch"},
	"slow_k_period":          {"stoch"},
	"slow_period":            {"adosc", "apo", "macd", "macd_slope", "macdext", "ppo"},
	"stoch_length":           {"stochrsi"},
	"time_period": {"adx", "adxr", "aroon", "aroonosc", "atr", "avg", "bbands", "beta",
		"cci", "cmo", "correl", "dema", "dpo", "dx", "ema", "kama",
		"keltner", "linearreg", "linearregangle", "linearregintercept", "linearregslope", "ma", "macd_slope", "max",
		"maxindex", "mcginley_dynamic", "mfi", "midpoint", "midprice", "min", "minindex", "minmax",
		"minmaxindex", "minus_di", "minus_dm", "mom", "natr", "percent_b", "pivot_points_hl", "plus_di",
		"plus_dm", "roc", "rocp", "rocr", "rocr100", "rsi", "rvol", "sma",
		"stddev", "sum", "t3ma", "trima", "tsf", "var", "willr", "wma"},
	"time_period_1":  {"ultosc"},
	"time_period_2":  {"ultosc"},
	"time_period_3":  {"ultosc"},
	"up_down_length": {"crsi"},
	"wma_period":     {"coppock"},
}

func indicatorOutputs(name string, params map[string]any) []string {
	switch name {
	case "ad", "add", "adosc", "adx", "adxr", "apo", "aroonosc", "atr",
		"avg", "avgprice", "beta", "bop", "cci", "ceil", "cmo", "coppock",
		"correl", "crsi", "dema", "div", "dpo", "dx", "ema", "exp",
		"floor", "hlc3", "ht_dcperiod", "ht_dcphase", "ht_trendline", "ht_trendmode", "kama", "linearreg",
		"linearregangle", "linearregintercept", "linearregslope", "ln", "log10", "ma", "max", "mcginley_dynamic",
		"medprice", "mfi", "midpoint", "midprice", "min", "minus_di", "minus_dm", "mom",
		"mult", "natr", "obv", "percent_b", "plus_di", "plus_dm", "ppo", "roc",
		"rocp", "rocr", "rocr100", "rsi", "rvol", "sar", "sarext", "sma",
		"sqrt", "stddev", "sub", "sum", "supertrend", "t3ma", "tema", "trange",
		"trima", "tsf", "typprice", "ultosc", "var", "wclprice", "willr", "wma":
		return []string{name}
	case "vwap":
		if params["sd"] == nil {
			return []string{"vwap"}
		}
	}
	return outputKeys[name]
}

func validateIndicator(input any, path string) (string, error) {
	obj, ok := input.(map[string]any)
	if !ok {
		return "", invalid("%s: expected an object", path)
	}
	name, _ := obj["name"].(string)
	if !identifier.MatchString(name) {
		return "", invalid("%s.name: expected an indicator identifier", path)
	}
	interval, _ := obj["interval"].(string)
	switch interval {
	case "1day":
	case "1min", "5min", "1h":
		switch name {
		case "sma", "ema", "rsi", "roc", "macd", "bbands":
		default:
			return "", invalid("%s.name: unsupported stream indicator %q, use sma, ema, rsi, roc, macd or bbands", path, name)
		}
	default:
		return "", invalid("%s.interval: expected 1min, 5min, 1h or 1day, got %q", path, interval)
	}
	if name == "vwap" {
		_, sd := obj["sd"]
		_, period := obj["sd_time_period"]
		if sd != period {
			return "", invalid("%s: set sd and sd_time_period together for vwap bands", path)
		}
	}
	if raw, exists := obj["output"]; exists {
		output, _ := raw.(string)
		allowed := indicatorOutputs(name, obj)
		if len(allowed) == 0 {
			return "", invalid("%s.output: no known selector for this indicator, omit output", path)
		}
		if !slices.Contains(allowed, output) {
			return "", invalid("%s.output: %q is invalid for %s, use %s", path, output, name, strings.Join(allowed, ", "))
		}
	}
	for key, value := range obj {
		if reason := parameterError(name, key, value, interval != "1day"); reason != "" {
			return "", invalid("%s.%s: %s", path, key, reason)
		}
	}
	return interval, nil
}

// Preserve extension parameters. Check known types and ranges only where
// established, e.g. fractional standard deviations are valid for bbands.
func parameterError(name, key string, value any, stream bool) string {
	number, numeric := value.(float64)
	text, _ := value.(string)
	lower := strings.ToLower(key)
	if methods, ok := periodLimits[lower]; ok {
		if key != lower {
			return "use the exact parameter name " + lower
		}
		if !numeric || number < 1 || math.Trunc(number) != number {
			return "expected a positive integer"
		}
		if number > 800 && slices.Contains(methods, name) {
			return "expected an integer from 1 to 800"
		}
		return ""
	}
	switch lower {
	case "symbol", "isin", "figi", "cusip", "outputsize", "exchange", "mic_code", "country", "type", "timezone", "start_date", "end_date",
		"date", "order", "prepost", "format", "delimiter", "dp", "previous_close", "adjust", "include_ohlc", "apikey", "api_key", "api-key", "access_token", "authorization":
		return "reserved for the engine, omit this parameter"
	case "name", "interval", "output":
	case "signal_period", "sd_time_period", "sma_period_1", "sma_period_2", "sma_period_3", "sma_period_4", "roc_period_1", "roc_period_2", "roc_period_3", "roc_period_4":
		if !numeric || number < 1 || math.Trunc(number) != number {
			return "expected a positive integer"
		}
	case "series_type", "series_type_1", "series_type_2":
		switch text {
		case "open", "high", "low", "close":
		case "volume":
			if stream || name == "stochrsi" {
				return "expected open, high, low or close"
			}
		default:
			return "expected a supported series such as close"
		}
	case "ma_type", "fast_ma_type", "slow_ma_type", "signal_ma_type", "fast_dma_type", "slow_dma_type", "slow_kma_type":
		switch text {
		case "SMA", "EMA", "WMA", "DEMA", "TEMA", "TRIMA", "KAMA", "MAMA", "T3MA":
		default:
			return "expected a moving average type such as SMA or EMA"
		}
	case "sd":
		if !numeric || number <= 0 {
			return "expected a positive number"
		}
	case "v_factor":
		if !numeric || number < 0 || number > 1 {
			return "expected a number between 0 and 1"
		}
	case "centered", "include_ahead_span_period":
		if _, ok := value.(bool); !ok {
			return "expected a boolean"
		}
	case "multiplier":
		if !numeric || math.Trunc(number) != number {
			return "expected an integer"
		}
	case "acceleration", "acceleration_limit_long", "acceleration_limit_short", "acceleration_long", "acceleration_max_long",
		"acceleration_max_short", "acceleration_short", "fast_limit", "maximum", "offset_on_reverse", "slow_limit", "start_value":
		if !numeric {
			return "expected a number"
		}
	default:
		return ""
	}
	if key != lower {
		return "use the exact parameter name " + lower
	}
	return ""
}
