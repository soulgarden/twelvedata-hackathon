package repository

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	fieldDatetime = "datetime"
	fieldClose    = "close"
	jsonNull      = "null"
	jsonQuote     = '"'
)

type response struct {
	Datetime string                       `json:"datetime"`
	Status   string                       `json:"status"`
	Code     int                          `json:"code"`
	Meta     meta                         `json:"meta"`
	Values   []map[string]json.RawMessage `json:"values"`
}

type meta struct {
	Exchange         string          `json:"exchange"`
	MIC              string          `json:"mic_code"`
	Symbol           string          `json:"symbol"`
	Interval         string          `json:"interval"`
	ExchangeTimezone string          `json:"exchange_timezone"`
	Type             string          `json:"type"`
	Indicator        json.RawMessage `json:"indicator"`
}

type row struct {
	date   time.Time // local midnight of the trading date
	label  string
	fields map[string]json.RawMessage
}

type bar struct {
	row
	instrumentType string
	ordinal        int // includes closed history before the crossing predecessor
	close          float64
	values         map[string]float64
}

// checkMeta rejects responses for another instrument or interval.
func checkMeta(m meta, symbol string) error {
	base, _, _ := strings.Cut(symbol, ":")
	if !strings.EqualFold(m.Symbol, symbol) && !strings.EqualFold(m.Symbol, base) {
		return reasonError(ErrInconsistent, "response is for another symbol")
	}
	if m.Interval != intervalDaily {
		return reasonError(ErrInconsistent, "response is for another interval")
	}
	return nil
}

// parseRows converts the provider's newest-first rows to oldest first and
// requires strictly ordered, unique trading dates.
func parseRows(values []map[string]json.RawMessage, loc *time.Location) ([]row, error) {
	if len(values) == 0 {
		return nil, reasonError(ErrInconsistent, "no candles")
	}
	rows := make([]row, len(values))
	for i, fields := range values {
		r, err := parseRow(fields, loc)
		if err != nil {
			return nil, err
		}
		at := len(values) - 1 - i
		if at+1 < len(rows) && !r.date.Before(rows[at+1].date) {
			return nil, reasonError(ErrInconsistent, "candles are not strictly ordered by date")
		}
		rows[at] = r
	}
	return rows, nil
}

func parseRow(fields map[string]json.RawMessage, loc *time.Location) (row, error) {
	var label string
	if err := json.Unmarshal(fields[fieldDatetime], &label); err != nil {
		return row{}, reasonError(ErrInconsistent, "candle without a date")
	}
	date, err := time.ParseInLocation(time.DateOnly, label, loc)
	if err != nil || date.Format(time.DateOnly) != label {
		return row{}, reasonError(ErrInconsistent, "candle date is not YYYY-MM-DD")
	}
	return row{date: date, label: label, fields: fields}, nil
}

// number parses a provider value. Null and an empty string are undefined,
// as is a result outside the finite float64 range.
// A malformed value is a source error.
func number(raw json.RawMessage) (float64, bool, error) {
	if len(raw) == 0 || string(raw) == jsonNull {
		return 0, false, nil
	}
	text := string(raw)
	if raw[0] == jsonQuote {
		if err := json.Unmarshal(raw, &text); err != nil {
			return 0, false, reasonError(ErrInconsistent, "malformed value")
		}
		if text == "" {
			return 0, false, nil
		}
	}
	value, err := strconv.ParseFloat(text, 64)
	if math.IsInf(value, 0) && json.Valid([]byte(text)) {
		return 0, false, nil
	}
	if err != nil || !json.Valid([]byte(text)) {
		return 0, false, reasonError(ErrInconsistent, "nonnumeric or nonfinite value")
	}
	if value == 0 {
		mantissa, _, _ := strings.Cut(strings.ToLower(text), "e")
		if strings.ContainsAny(mantissa, "123456789") {
			return 0, false, nil // nonzero result rounded to zero
		}
	}
	return value, true, nil
}

// closedWindow keeps the last days+1 final candles. If their readiness
// depends on having reached the beginning of history, return the date to verify.
func closedWindow(resp *response, p plan, cal calendar, now time.Time) ([]bar, string, error) {
	rows, err := parseRows(resp.Values, cal.loc)
	if err != nil {
		return nil, "", err
	}
	if rows[len(rows)-1].date.After(cal.today(now)) {
		return nil, "", reasonError(ErrInconsistent, "candle dated in the future")
	}
	closed := len(rows)
	for closed > 0 && !cal.isClosed(rows[closed-1].date, now) {
		closed--
	}
	if cal.continuous {
		// Work backwards from the last settled midnight, including the
		// predecessor and warm-up. Older rows cannot replace a missing day.
		boundary := cal.today(now.Add(-cal.settle))
		for i := 1; i <= min(closed, p.required); i++ {
			if !rows[closed-i].date.Equal(boundary.AddDate(0, 0, -i)) {
				return nil, "", reasonError(ErrInconsistent, "missing calendar day")
			}
		}
	}
	var firstDate string
	if closed < p.required {
		firstDate = rows[0].label
	}
	start := max(0, closed-p.days-1)
	bars := make([]bar, 0, closed-start)
	for i, r := range rows[:closed] {
		price, ok, err := number(r.fields[fieldClose])
		if err != nil || !ok {
			return nil, "", reasonError(ErrInconsistent, "candle without a close")
		}
		if i >= start {
			bars = append(bars, bar{
				row: r, instrumentType: resp.Meta.Type, ordinal: i + 1,
				close: price, values: map[string]float64{},
			})
		}
	}
	return bars, firstDate, nil
}

// attach aligns each requested line by date. A missing row is only safe if
// no requested line was ready, whereas a null value is explicitly undefined.
func attach(bars []bar, call *indicatorCall, resp *response, cal calendar, now time.Time) error {
	if resp.Values == nil {
		return reasonError(ErrInconsistent, "missing indicator series")
	}
	index, err := indexIndicator(bars, resp.Values, cal, now)
	if err != nil {
		return err
	}
	for _, b := range bars {
		r, ok := index[b.label]
		for path, line := range call.lines {
			if b.ordinal < line.first {
				continue
			}
			if !ok {
				return reasonError(ErrInconsistent, "indicator is missing a closed candle")
			}
			raw, present := r.fields[line.name]
			if !present && !optionalLine(call.endpoint, line.name) {
				return reasonError(ErrInconsistent, "indicator is missing a required output")
			}
			value, defined, err := number(raw)
			if err != nil {
				return err
			}
			if defined {
				b.values[path] = value
			}
		}
	}
	return nil
}

// Only the displaced Ichimoku spans may be absent from an otherwise ready
// row. The service already selects VWAP bands only when bands are enabled.
func optionalLine(method, line string) bool {
	return method == methodIchimoku && (line == lineSenkouA || line == lineSenkouB || line == lineChikou)
}

// Indicator rows can arrive in any order. Ignore extra history before the
// window and open candles, but a newer settled row proves prices are stale.
func indexIndicator(bars []bar, values []map[string]json.RawMessage, cal calendar, now time.Time) (map[string]row, error) {
	dates := make(map[string]struct{}, len(bars))
	for _, b := range bars {
		dates[b.label] = struct{}{}
	}
	index := make(map[string]row, len(values))
	for _, fields := range values {
		r, err := parseRow(fields, cal.loc)
		if err != nil {
			return nil, err
		}
		if _, ok := index[r.label]; ok {
			return nil, reasonError(ErrInconsistent, "duplicate indicator date")
		}
		beforeWindow := len(bars) > 0 && r.date.Before(bars[0].date)
		if _, ok := dates[r.label]; !ok && !beforeWindow && cal.isClosed(r.date, now) {
			return nil, reasonError(ErrInconsistent, "indicator and candle dates differ")
		}
		index[r.label] = r
	}
	return index, nil
}
