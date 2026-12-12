package engine

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/soulgarden/twelvedata-hackathon/app/engine/internal/jsonnumber"
)

// FieldRequest separates the provider endpoint from the local response path.
type FieldRequest struct {
	Endpoint string
	Segments []string
}

const fieldSeparator = "."

var (
	fieldEndpoint     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	fieldIndex        = regexp.MustCompile(`^[0-9]+$`)
	invalidFieldIndex = regexp.MustCompile(`^(0[0-9]+|[-+][0-9]+)$`)
	fieldNumber       = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)
)

// ParseField preserves the spelling of the endpoint and each response key.
func ParseField(path string) (FieldRequest, bool) {
	parts := strings.Split(path, fieldSeparator)
	r := FieldRequest{Endpoint: parts[0], Segments: parts[1:]}
	if !r.Valid() {
		return FieldRequest{}, false
	}
	return r, true
}

// Valid also checks requests constructed directly by a caller.
func (r FieldRequest) Valid() bool {
	if !fieldEndpoint.MatchString(r.Endpoint) || len(r.Segments) == 0 {
		return false
	}
	// Keep unfamiliar financial methods usable, but exclude account and
	// request-management methods regardless of casing.
	switch strings.ToLower(r.Endpoint) {
	case "api_usage", "usage", "api_credits", "credits", "account", "api_key", "apikey", "api_keys",
		"batch", "batch_requests", "complex", "complex_data":
		return false
	}
	for _, segment := range r.Segments {
		if strings.TrimSpace(segment) == "" || strings.Contains(segment, fieldSeparator) || invalidFieldIndex.MatchString(segment) {
			return false
		}
	}
	return true
}

// Resolve reads a successful response decoded with json.Decoder.UseNumber.
// The caller must handle provider failures before resolving individual fields.
func (r FieldRequest) Resolve(document any) (float64, bool) {
	if !r.Valid() {
		return 0, false
	}
	for _, segment := range r.Segments {
		switch node := document.(type) {
		case map[string]any:
			if fieldIndex.MatchString(segment) {
				return 0, false
			}
			document = node[segment]
		case []any:
			index, err := strconv.Atoi(segment)
			if err != nil || index < 0 || index >= len(node) {
				return 0, false
			}
			document = node[index]
		default:
			return 0, false
		}
	}

	var raw string
	switch value := document.(type) {
	case json.Number:
		raw = value.String()
	case string:
		raw = strings.TrimSpace(value)
	default:
		return 0, false
	}
	if !fieldNumber.MatchString(raw) {
		return 0, false
	}
	value, ok := jsonnumber.Float64(raw)
	if !ok {
		return 0, false
	}
	return value, true
}
