package repository

import (
	"container/list"
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	fieldTTL     = 24 * time.Hour
	maxDocuments = 4096
	// Limit the combined wire size of cache keys and response bodies.
	maxDocumentBytes = 32 << 20
)

// Fields resolves all operands against one current document per endpoint.
// A missing key means confirmed absence. An error invalidates the whole set.
func (d *Daily) Fields(ctx context.Context, symbol string, requests map[string]engine.FieldRequest) (map[string]float64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	calls, err := d.fieldRequests(symbol, requests)
	if err != nil {
		return nil, err
	}
	values := make(map[string]float64, len(requests))
	for _, endpoint := range slices.Sorted(maps.Keys(calls)) {
		call := calls[endpoint]
		doc, err := d.loadDocument(ctx, call.request)
		if err != nil {
			return nil, fieldFailure(err)
		}
		call.receivedAt = doc.receivedAt
		for _, path := range call.paths {
			if value, ok := doc.resolve(requests[path]); ok {
				values[path] = value
			}
		}
	}
	// A later endpoint may have waited for credits past an earlier expiry.
	now := d.now()
	for _, call := range calls {
		if !freshDocument(call.receivedAt, now) {
			return nil, reasonError(ErrUnavailable, "field snapshot expired during the request")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

// Preserve the reason for a refusal without turning it into a missing field.
func fieldFailure(err error) error {
	if errors.Is(err, ErrRejected) {
		return errors.Join(ErrUnavailable, err)
	}
	return err
}

type fieldCall struct {
	request
	paths      []string
	receivedAt time.Time
}

func (d *Daily) fieldRequests(symbol string, fields map[string]engine.FieldRequest) (map[string]*fieldCall, error) {
	if err := validateSymbol(symbol); err != nil {
		return nil, err
	}
	// A symbol is one instrument, never a batch, URL or encoded query.
	if strings.HasPrefix(strings.ToUpper(symbol), "EVAL:") || strings.ContainsAny(symbol, ",;?=#%\\") || strings.Contains(symbol, "//") {
		return nil, reasonError(ErrInvalidRequest, "expected a single real symbol")
	}
	base, err := url.Parse(d.baseURL)
	if err != nil || base.Hostname() == "" || (base.Scheme != "https" && base.Scheme != "http") ||
		base.User != nil || base.ForceQuery || base.RawQuery != "" || strings.Contains(d.baseURL, "#") {
		return nil, reasonError(ErrInvalidRequest, "invalid provider base URL")
	}
	calls := make(map[string]*fieldCall)
	for path, field := range fields {
		if !field.Valid() {
			return nil, reasonError(ErrInvalidRequest, "invalid financial field request")
		}
		call := calls[field.Endpoint]
		if call == nil {
			req := request{endpoint: field.Endpoint, query: url.Values{
				paramSymbol: {symbol}, paramFormat: {formatJSON},
			}}
			call = &fieldCall{request: req.withKey()}
			calls[field.Endpoint] = call
		}
		call.paths = append(call.paths, path)
	}
	if d.budget == nil || d.apiKey == "" {
		return nil, reasonError(ErrRejected, "market data client is not configured")
	}
	for _, call := range calls {
		if err := d.checkAccess(call.request); err != nil {
			return nil, fieldFailure(err)
		}
	}
	return calls, nil
}

// Documents are immutable after publication. No path, rule or user state
// is retained by the shared cache.
type fieldDocument struct {
	data       any
	receivedAt time.Time
	size       int
}

// The brief addresses statistics groups directly. Some provider responses
// wrap them in "statistics". Resolve explicit top-level paths first, without
// copying fields into the validated document or overwriting a present null.
func (doc fieldDocument) resolve(r engine.FieldRequest) (float64, bool) {
	if r.Endpoint == endpointStatistics {
		obj, _ := doc.data.(map[string]any)
		if _, exists := obj[r.Segments[0]]; !exists {
			return r.Resolve(obj[endpointStatistics])
		}
	}
	return r.Resolve(doc.data)
}

func freshDocument(receivedAt, now time.Time) bool {
	age := now.Sub(receivedAt)
	return age >= 0 && age <= fieldTTL
}

func (d *Daily) loadDocument(ctx context.Context, req request) (fieldDocument, error) {
	if err := ctx.Err(); err != nil {
		return fieldDocument{}, err
	}
	c := d.cache
	c.mu.Lock()
	if err := c.ctx.Err(); err != nil {
		c.mu.Unlock()
		return fieldDocument{}, err
	}
	if doc, ok := c.documents[req.key]; ok {
		if freshDocument(doc.receivedAt, d.now()) {
			c.mu.Unlock()
			return doc.fieldDocument, nil
		}
		c.dropDocument(req.key)
	}
	f := joinFlight(d, req, c.fieldFlights, d.fetchDocument, func(doc fieldDocument) {
		c.saveDocument(req.key, doc)
	})
	c.mu.Unlock()
	return f.wait(ctx)
}

func (d *Daily) fetchDocument(ctx context.Context, req request) (fieldDocument, error) {
	if err := d.acquire(ctx, req); err != nil {
		return fieldDocument{}, err
	}
	status, body, err := d.do(ctx, req)
	if err != nil {
		return fieldDocument{}, err
	}
	received := d.now()
	data, err := d.fieldPayload(ctx, req, status, body)
	if err != nil {
		return fieldDocument{}, endpointError(req.endpoint, err)
	}
	return fieldDocument{data: data, receivedAt: received, size: len(body) + len(req.key)}, nil
}

type cachedDocument struct {
	fieldDocument
	position *list.Element
}

// Callers hold mu. Evict in insertion order without scanning the entire
// cache for each removal when a large response displaces many small ones.
func (c *cache) saveDocument(key string, doc fieldDocument) {
	if doc.size > maxDocumentBytes || c.ctx.Err() != nil {
		return
	}
	for len(c.documents) >= maxDocuments || c.documentBytes+doc.size > maxDocumentBytes {
		c.dropDocument(c.documentOrder.Front().Value.(string))
	}
	c.documents[key] = cachedDocument{fieldDocument: doc, position: c.documentOrder.PushBack(key)}
	c.documentBytes += doc.size
}

func (c *cache) dropDocument(key string) {
	doc := c.documents[key]
	c.documentOrder.Remove(doc.position)
	c.documentBytes -= doc.size
	delete(c.documents, key)
}
