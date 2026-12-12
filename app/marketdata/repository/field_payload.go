package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-json-experiment/json/jsontext"
)

const (
	endpointEarnings   = "earnings"
	endpointStatistics = "statistics"
	fieldMeta          = "meta"
	fieldStatus        = "status"
	fieldCode          = "code"
	fieldMessage       = "message"
	statusOK           = "ok"
)

// Decode independently of candle metadata and rows. Validate the entire input,
// including duplicate keys and UTF-8, without converting any number to float.
func (d *Daily) fieldPayload(ctx context.Context, req request, status int, body []byte) (any, error) {
	var data any
	if jsontext.Value(body).IsValid() {
		decoder := json.NewDecoder(bytes.NewReader(body))
		decoder.UseNumber()
		if err := decoder.Decode(&data); err != nil {
			data = nil
		}
	}
	obj, _ := data.(map[string]any)
	code := fieldCodeValue(obj[fieldCode])
	failed := obj[fieldStatus] == statusError
	if confirmedNoReports(req, status, code, obj) {
		// Never expose an error document's numeric code as a field value.
		return nil, nil
	}
	if err := d.providerStatus(ctx, req, status, failed, code); err != nil {
		return nil, err
	}
	if req.endpoint == endpointStatistics {
		if metrics, ok := obj[endpointStatistics].(map[string]any); ok {
			if err := d.providerStatus(ctx, req, status, metrics[fieldStatus] == statusError, fieldCodeValue(metrics[fieldCode])); err != nil {
				return nil, err
			}
		}
	}
	if !applicableDocument(req, data) {
		return nil, reasonError(ErrInconsistent, "invalid financial document")
	}
	return data, nil
}

func fieldCodeValue(value any) int {
	var raw string
	switch v := value.(type) {
	case json.Number:
		raw = v.String()
	case string:
		raw = v
	}
	code, _ := strconv.Atoi(raw)
	return code
}

func applicableDocument(req request, data any) bool {
	obj, ok := data.(map[string]any)
	if !ok {
		_, array := data.([]any)
		return array && req.endpoint != endpointEarnings && req.endpoint != endpointStatistics
	}
	symbol := req.query.Get(paramSymbol)
	if !validFieldObject(obj, symbol) {
		return false
	}
	switch req.endpoint {
	case endpointEarnings:
		reports, ok := obj[endpointEarnings].([]any)
		if !ok {
			return false
		}
		for _, report := range reports {
			if _, ok := report.(map[string]any); !ok {
				return false
			}
		}
	case endpointStatistics:
		if wrapped, exists := obj[endpointStatistics]; exists {
			metrics, ok := wrapped.(map[string]any)
			return ok && validFieldObject(metrics, symbol) && hasStatistics(metrics)
		}
		return hasStatistics(obj)
	}
	return true
}

// Recognize the endpoint independently of the requested paths. A payload
// from another method cannot establish that a requested metric is absent.
func hasStatistics(obj map[string]any) bool {
	for _, group := range []string{"valuations_metrics", "financials", "stock_statistics", "stock_price_summary", "dividends_and_splits"} {
		if _, ok := obj[group].(map[string]any); ok {
			return true
		}
	}
	return false
}

func validFieldObject(obj map[string]any, symbol string) bool {
	if !matchesInstrument(obj, symbol) {
		return false
	}
	hasPayload := false
	for key, value := range obj {
		switch key {
		case fieldStatus:
			if value != statusOK {
				return false
			}
		case fieldCode:
			if fieldCodeValue(value) != http.StatusOK {
				return false
			}
		case fieldMessage, statusError, "errors":
			return false
		case fieldMeta, paramSymbol:
			// Identity alone does not confirm that a response is complete.
		default:
			hasPayload = true
		}
	}
	return hasPayload
}

// Both top-level and metadata symbols, when supplied, must agree with the
// request. Like daily prices, a venue-qualified symbol can return its base.
func matchesInstrument(obj map[string]any, symbol string) bool {
	base, _, _ := strings.Cut(symbol, ":")
	matches := func(m map[string]any) bool {
		value, exists := m[paramSymbol]
		if !exists {
			return true
		}
		got, ok := value.(string)
		return ok && got != "" && (strings.EqualFold(got, symbol) || strings.EqualFold(got, base))
	}
	if !matches(obj) {
		return false
	}
	if raw, exists := obj[fieldMeta]; exists {
		meta, ok := raw.(map[string]any)
		return ok && matches(meta)
	}
	return true
}

// Only an explicit, matching no-reports envelope can establish absence on
// a failed HTTP request. Never infer it from status, symbol type or substrings.
func confirmedNoReports(req request, status, code int, obj map[string]any) bool {
	if (status != http.StatusNotFound && status != http.StatusBadRequest) || code != status ||
		obj[fieldStatus] != statusError || !matchesInstrument(obj, req.query.Get(paramSymbol)) {
		return false
	}
	for key := range obj {
		switch key {
		case fieldStatus, fieldCode, fieldMessage, fieldMeta, paramSymbol:
		default:
			return false
		}
	}
	message, _ := obj[fieldMessage].(string)
	switch strings.TrimSuffix(strings.ToLower(strings.TrimSpace(message)), ".") {
	case "no reports for this symbol", "no reports available for this symbol":
		return true
	case "no earnings data available for this symbol", "no earnings data found for this symbol",
		"no earnings reports for this symbol":
		return req.endpoint == endpointEarnings
	}
	return false
}
