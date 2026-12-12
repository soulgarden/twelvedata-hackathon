package repository

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	endpointTimeSeries = "time_series"
	endpointEarliest   = "earliest_timestamp"

	methodSMA       = "sma"
	methodEMA       = "ema"
	methodRSI       = "rsi"
	methodROC       = "roc"
	methodBBands    = "bbands"
	methodMACD      = "macd"
	methodIchimoku  = "ichimoku"
	lineHistogram   = "macd_hist"
	lineSenkouA     = "senkou_span_a"
	lineSenkouB     = "senkou_span_b"
	lineChikou      = "chikou_span"
	paramTimePeriod = "time_period"
	paramFast       = "fast_period"
	paramSlow       = "slow_period"
	paramSignal     = "signal_period"
	paramMA         = "ma_type"
	maSimple        = "SMA"

	paramSymbol     = "symbol"
	paramInterval   = "interval"
	paramOutputSize = "outputsize"
	paramFormat     = "format"
	paramOrder      = "order"
	querySeparator  = "?"

	intervalDaily = "1day"
	formatJSON    = "JSON"
	orderDesc     = "desc"

	// maxOutputSize is the provider's largest outputsize.
	maxOutputSize = 5000
	// openRowMargin covers today's open candle and a previous session that is
	// still settling. indicatorRowMargin tolerates a session closing between
	// the series and indicator requests.
	openRowMargin      = 2
	indicatorRowMargin = 1

	maxSymbolLength = 64
	maxValueLength  = 64
)

// namePattern accepts endpoint and parameter names. Lowercase only, so
// case variants of request controls cannot slip past reservedParams.
var namePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// reservedParams are request controls the client owns. Calculation
// parameters cannot change the instrument, credentials, dates or format.
var reservedParams = map[string]struct{}{
	"apikey": {}, "symbol": {}, "figi": {}, "isin": {}, "cusip": {},
	"exchange": {}, "mic_code": {}, "country": {}, "type": {},
	"interval": {}, "outputsize": {}, "format": {}, "delimiter": {},
	"order": {}, "timezone": {}, "date": {}, "start_date": {}, "end_date": {},
	"dp": {}, "prepost": {}, "previous_close": {}, "adjust": {},
	"include_ohlc": {}, "name": {}, "output": {},
}

// request is one provider call. Its key is the relative HTTP target.
type request struct {
	endpoint string
	query    url.Values
	key      string
}

// withKey snapshots the completed query. Treat it as read-only from here on.
func (r request) withKey() request {
	if r.key == "" {
		r.key = r.endpoint + querySeparator + r.query.Encode()
	}
	return r
}

// indicatorCall merges operands that differ only in the selected line.
type indicatorCall struct {
	request
	lines map[string]indicatorLine // keyed by operand path
}

type indicatorLine struct {
	name  string
	first int // first eligible closed candle, counting from one
}

type plan struct {
	days     int
	required int // closed candles including warm-up and the crossing predecessor
	series   request
	calls    []*indicatorCall
}

func newPlan(symbol string, days int, indicators map[string]engine.IndicatorRequest) (plan, error) {
	if err := validateSymbol(symbol); err != nil {
		return plan{}, err
	}
	if days < 1 || days > engine.MaxBacktestDays {
		return plan{}, reasonError(ErrInvalidRequest, fmt.Sprintf("days must be between 1 and %d", engine.MaxBacktestDays))
	}
	size := days + 1 + openRowMargin
	calls, err := groupIndicators(symbol, size+indicatorRowMargin, indicators)
	if err != nil {
		return plan{}, err
	}
	// Only prices need the extra history to establish readiness. Indicator
	// endpoints compute the requested values using the provider's own history.
	required := days + 1
	for _, call := range calls {
		for _, line := range call.lines {
			required = max(required, days+line.first)
		}
	}
	series := newRequest(endpointTimeSeries, symbol, min(required+openRowMargin, maxOutputSize)).withKey()
	return plan{days: days, required: required, series: series, calls: calls}, nil
}

func validateSymbol(symbol string) error {
	if symbol == "" || len(symbol) > maxSymbolLength {
		return reasonError(ErrInvalidRequest, "symbol must have 1 to 64 bytes")
	}
	for _, r := range symbol {
		if unicode.IsSpace(r) || unicode.IsControl(r) || r == unicode.ReplacementChar {
			return reasonError(ErrInvalidRequest, "symbol contains whitespace or control characters")
		}
	}
	return nil
}

func newRequest(endpoint, symbol string, size int) request {
	query := url.Values{}
	query.Set(paramSymbol, symbol)
	query.Set(paramInterval, intervalDaily)
	query.Set(paramOutputSize, strconv.Itoa(size))
	query.Set(paramFormat, formatJSON)
	query.Set(paramOrder, orderDesc)
	return request{endpoint: endpoint, query: query}
}

func groupIndicators(symbol string, size int, indicators map[string]engine.IndicatorRequest) ([]*indicatorCall, error) {
	paths := make([]string, 0, len(indicators))
	for path := range indicators {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	byKey := map[string]*indicatorCall{}
	var calls []*indicatorCall
	for _, path := range paths {
		req, err := indicatorRequest(path, symbol, size, indicators[path])
		if err != nil {
			return nil, err
		}
		call, ok := byKey[req.key]
		if !ok {
			call = &indicatorCall{request: req, lines: map[string]indicatorLine{}}
			byKey[req.key] = call
			calls = append(calls, call)
		}
		name := indicators[path].Output
		call.lines[path] = indicatorLine{name: name, first: firstEligible(req, name)}
	}
	return calls, nil
}

// firstEligible applies the measured boundaries in docs/engine-semantics.md.
// For unverified methods and parameter combinations, use the provider's
// defined values as delivered. A numeric zero never signals readiness.
func firstEligible(req request, line string) int {
	period := func(key string, fallback int) int {
		if !req.query.Has(key) {
			return fallback
		}
		n, err := strconv.ParseFloat(req.query.Get(key), 64)
		if err != nil || n < 1 || n > maxOutputSize || n != math.Trunc(n) {
			return 0
		}
		return int(n)
	}
	switch req.endpoint {
	case methodSMA, methodEMA:
		return period(paramTimePeriod, 9)
	case methodROC:
		return period(paramTimePeriod, 9) + 1
	case methodRSI:
		return period(paramTimePeriod, 14) + 1
	case methodBBands:
		if ma := req.query.Get(paramMA); ma == "" || ma == maSimple {
			return period(paramTimePeriod, 20)
		}
	case methodMACD:
		f, s, h := period(paramFast, 12), period(paramSlow, 26), period(paramSignal, 9)
		switch [3]int{f, s, h} {
		case [3]int{12, 26, 9}, [3]int{3, 7, 3}, [3]int{3, 7, 2}, [3]int{3, 7, 5}, [3]int{5, 12, 4}:
			if line == lineHistogram {
				return s + h - 1
			}
			return s + h - 2
		}
	}
	return 1
}

func indicatorRequest(path, symbol string, size int, in engine.IndicatorRequest) (request, error) {
	if !namePattern.MatchString(in.Name) || in.Name == endpointTimeSeries || in.Name == endpointEarliest {
		return request{}, reasonError(ErrInvalidRequest, path+": invalid indicator name")
	}
	if in.Output == "" {
		return request{}, reasonError(ErrInvalidRequest, path+": output line is required")
	}
	req := newRequest(in.Name, symbol, size)
	for name, value := range in.Params {
		if err := addParam(req.query, name, value); err != nil {
			return request{}, reasonError(ErrInvalidRequest, path+"."+name+": "+err.Error())
		}
	}
	return req.withKey(), nil
}

func addParam(query url.Values, name string, value any) error {
	if !namePattern.MatchString(name) {
		return fmt.Errorf("invalid parameter name")
	}
	if _, ok := reservedParams[name]; ok {
		return fmt.Errorf("reserved request parameter")
	}
	text, err := formatParam(value)
	if err != nil {
		return err
	}
	query.Set(name, text)
	return nil
}

func formatParam(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return formatString(v)
	case json.Number:
		return formatNumber(v)
	case float64:
		return formatFloat(v)
	case float32:
		return formatFloat(float64(v))
	case int:
		return strconv.Itoa(v), nil
	case int64:
		return strconv.FormatInt(v, 10), nil
	case int32:
		return strconv.FormatInt(int64(v), 10), nil
	case uint:
		return strconv.FormatUint(uint64(v), 10), nil
	case uint64:
		return strconv.FormatUint(v, 10), nil
	case uint32:
		return strconv.FormatUint(uint64(v), 10), nil
	case bool:
		return strconv.FormatBool(v), nil
	default:
		return "", fmt.Errorf("expected a string, number or boolean")
	}
}

func formatString(v string) (string, error) {
	if v == "" || len(v) > maxValueLength {
		return "", fmt.Errorf("expected 1 to %d bytes", maxValueLength)
	}
	for _, r := range v {
		if unicode.IsControl(r) || r == unicode.ReplacementChar {
			return "", fmt.Errorf("contains control characters")
		}
	}
	return v, nil
}

func formatNumber(v json.Number) (string, error) {
	raw := v.String()
	if !json.Valid([]byte(raw)) {
		return "", fmt.Errorf("expected a finite JSON number")
	}
	if integer, ok := compactInteger(raw); ok {
		raw = integer
	}
	if len(raw) > maxValueLength {
		return "", fmt.Errorf("number is too long")
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsInf(f, 0) {
		return "", fmt.Errorf("expected a finite JSON number")
	}
	return raw, nil
}

// compactInteger works on the exact digits of a JSON number. A long decimal
// can denote a small period, and a nearby fraction may round to it in float64.
// Bound the result before expanding any exponent.
func compactInteger(raw string) (string, bool) {
	mantissa, power, hasPower := strings.Cut(strings.ToLower(raw), "e")
	unsigned, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(unsigned, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0", true
	}
	significant := strings.TrimRight(digits, "0")
	shift := 0
	if hasPower {
		var err error
		shift, err = strconv.Atoi(power)
		if err != nil {
			return "", false
		}
	}
	// Trailing zeros cancel an equal number of fractional places.
	minShift := len(fraction) - (len(digits) - len(significant))
	if negative {
		significant = "-" + significant
	}
	if shift < minShift || shift > minShift+maxValueLength-len(significant) {
		return "", false
	}
	return significant + strings.Repeat("0", shift-minShift), true
}

func formatFloat(v float64) (string, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "", fmt.Errorf("expected a finite number")
	}
	return strconv.FormatFloat(v, 'f', -1, 64), nil
}
