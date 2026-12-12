package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/gin-gonic/gin"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/controller/api"
)

const (
	rulesRoute      = "/users/:user_id/rules"
	alertsRoute     = "/users/:user_id/alerts"
	backtestRoute   = rulesRoute + "/:rule_id/backtest"
	ticksRoute      = "/eval/ticks"
	ruleInput       = "RuleInput"
	tickBatch       = "TickBatch"
	conditionField  = "condition"
	symbolsField    = "symbols"
	timestampFormat = "date-time"
)

type bodySchemas map[string]*openapi3.Schema

var requestSchemas = sync.OnceValue(func() bodySchemas {
	doc, err := api.GetSpec()
	if err != nil {
		panic(err)
	}
	if err := doc.Validate(context.Background()); err != nil {
		panic(err)
	}

	// Only validate the envelope here. Recursing through oneOf would hide
	// the precise field paths reported by the domain compiler.
	rule := *doc.Components.Schemas[ruleInput].Value
	rule.Properties = maps.Clone(rule.Properties)
	rule.Properties[conditionField] = openapi3.NewObjectSchema().NewRef()

	// The service validates symbol count and uniqueness.
	symbol := rule.Properties[symbolsField].Value.Items.Value
	rule.Properties[symbolsField] = openapi3.NewArraySchema().WithItems(symbol).NewRef()
	return bodySchemas{rulesRoute: &rule, ticksRoute: doc.Components.Schemas[tickBatch].Value}
})

func (schemas bodySchemas) validateRequest(c *gin.Context) {
	const (
		invalidEncoding = ": invalid URL encoding"
		invalidPath     = ": invalid path value"
	)
	// Match on the raw path to keep escaped slashes inside IDs. Gin's
	// automatic query unescaping would also translate a literal '+' to space.
	for i, param := range c.Params {
		value := param.Value
		if c.Request.URL.RawPath != "" {
			var err error
			value, err = url.PathUnescape(value)
			if err != nil {
				fail(c, http.StatusBadRequest, param.Key+invalidEncoding)
				return
			}
		}
		if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			fail(c, http.StatusBadRequest, param.Key+invalidPath)
			return
		}
		c.Params[i].Value = value
	}

	if raw := c.Request.URL.RawQuery; raw != "" && c.FullPath() != "" {
		if err := checkQuery(c.FullPath(), raw); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
			return
		}
	}
	if c.Request.Method == http.MethodPost {
		if schema := schemas[c.FullPath()]; schema != nil {
			validateBody(c, schema)
		}
	}
}

func checkQuery(route, raw string) error {
	const (
		days         = "days"
		since        = "since"
		invalidQuery = "query: invalid URL encoding"
		noQuery      = "query: this operation accepts no query parameters"
		unknownQuery = "query: only %s is allowed"
		invalidCount = "%s: expected exactly one nonempty value"
		invalidDays  = days + ": expected an integer between 1 and %d"
	)
	query, err := url.ParseQuery(raw)
	if err != nil {
		return errors.New(invalidQuery)
	}
	if len(query) == 0 {
		return nil
	}
	var key string
	switch route {
	case alertsRoute:
		key = since
	case backtestRoute:
		key = days
	default:
		return errors.New(noQuery)
	}
	values, ok := query[key]
	if !ok || len(query) != 1 {
		return fmt.Errorf(unknownQuery, key)
	}
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		return fmt.Errorf(invalidCount, key)
	}
	if key == days {
		n, err := strconv.ParseUint(values[0], 10, strconv.IntSize-1)
		if err != nil || n == 0 || n > engine.MaxBacktestDays {
			return fmt.Errorf(invalidDays, engine.MaxBacktestDays)
		}
	}
	return nil
}

const (
	maxBodyBytes     = 4 << 20
	maxJSONDepth     = 10_000 // encoding/json limit on nested objects and arrays
	ruleListDepth    = 2      // ListRules wraps each rule in a response object and an array.
	contentType      = "Content-Type"
	invalidJSON      = "body: invalid JSON request"
	singleObject     = "body: expected a single JSON object"
	tooLarge         = "body: request exceeds 4 MiB"
	unsupportedMedia = contentType + ": expected " + gin.MIMEJSON
)

// The service parses timestamps with arbitrary precision and both RFC 3339 cases.
var serviceTimestamps = openapi3.WithStringFormatValidator(timestampFormat,
	openapi3.NewCallbackValidator(func(string) error { return nil }))

func validateBody(c *gin.Context, schema *openapi3.Schema) {
	media, _, err := mime.ParseMediaType(c.GetHeader(contentType))
	if err != nil || media != gin.MIMEJSON || len(c.Request.Header.Values(contentType)) != 1 {
		fail(c, http.StatusUnsupportedMediaType, unsupportedMedia)
		return
	}

	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		fail(c, http.StatusRequestEntityTooLarge, tooLarge)
		return
	}
	if err != nil {
		fail(c, http.StatusBadRequest, invalidJSON)
		return
	}

	maxDepth := maxJSONDepth
	if c.FullPath() == rulesRoute {
		maxDepth -= ruleListDepth
	}
	normalized, err := normalizeJSON(raw, maxDepth)
	if err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	var body any
	if err := json.Unmarshal(normalized, &body); err != nil {
		fail(c, http.StatusBadRequest, singleObject)
		return
	}
	if err := schema.VisitJSON(body, serviceTimestamps); err != nil {
		fail(c, http.StatusBadRequest, schemaReason(err))
		return
	}

	// Rule validation and storage need the original decimal literals.
	if c.FullPath() == ticksRoute {
		raw = normalized
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
}

func schemaReason(err error) string {
	const (
		properties        = "properties"
		unexpectedField   = ": unexpected field"
		invalidSymbol     = "expected a nonblank symbol"
		invalidTickSymbol = "expected EVAL: followed by a nonblank symbol"
		invalidEvalSuffix = "expected a nonblank symbol after EVAL:"
		pattern           = "pattern"
		minLength         = "minLength"
		tickSymbol        = "symbol"
		forbidden         = "not"
		separator         = ": "
	)
	// Never return the full schema error, which includes the input data.
	problem, ok := errors.AsType[*openapi3.SchemaError](err)
	if !ok {
		return invalidJSON
	}
	path := problem.JSONPointer()
	switch problem.SchemaField {
	case properties:
		// kin-openapi reports unsupported properties on their parent object.
		object, _ := problem.Value.(map[string]any)
		for key := range object {
			if problem.Schema.Properties[key] == nil {
				return fieldPath(append(path, key)) + unexpectedField
			}
		}
	case forbidden:
		return fieldPath(path) + separator + invalidEvalSuffix
	case pattern, minLength:
		if len(path) > 0 && path[len(path)-1] == tickSymbol {
			return fieldPath(path) + separator + invalidTickSymbol
		}
		if len(path) > 0 && path[0] == symbolsField {
			return fieldPath(path) + separator + invalidSymbol
		}
	}
	return fieldPath(path) + separator + problem.Reason
}
