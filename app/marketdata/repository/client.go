package repository

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	defaultBaseURL = "https://api.twelvedata.com"
	defaultTimeout = 30 * time.Second
	pathSeparator  = "/"

	headerAuthorization = "Authorization"
	headerAccept        = "Accept"
	authScheme          = "apikey "
	mediaJSON           = "application/json"

	maxBodyBytes = 8 << 20
	statusError  = "error"
)

// Budget grants provider credits shared by the whole engine.
type Budget interface {
	// TakeCredit returns zero when a credit was granted. A positive duration
	// asks the caller to wait that long and try again.
	TakeCredit(context.Context) (time.Duration, error)
	// BlockCredits stops spending until the next minute after a provider 429.
	BlockCredits(context.Context) error
}

// Daily reads closed daily candles, indicators and current financial fields.
// It is safe for concurrent use.
type Daily struct {
	baseURL string
	apiKey  string
	client  *http.Client
	budget  Budget
	now     func() time.Time
	cache   *cache
}

// NewDaily uses the public API when baseURL is empty and a client with a
// timeout when client is nil. Redirects are never followed, so the key
// cannot leave the configured host.
func NewDaily(baseURL, apiKey string, client *http.Client, budget Budget) *Daily {
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	own := http.Client{Timeout: defaultTimeout}
	if client != nil {
		own = *client
	}
	own.CheckRedirect = refuseRedirect
	return &Daily{
		baseURL: strings.TrimRight(baseURL, pathSeparator),
		apiKey:  apiKey,
		client:  &own,
		budget:  budget,
		now:     time.Now,
		cache:   newCache(),
	}
}

func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// fetch spends one credit and performs one provider call. It returns the
// time the call started after the credit was granted.
func (d *Daily) fetch(ctx context.Context, req request) (entry, error) {
	if err := d.acquire(ctx, req); err != nil {
		return entry{}, err
	}
	startedAt := d.now()
	status, body, err := d.do(ctx, req)
	if err != nil {
		return entry{}, err
	}
	resp, err := d.classify(ctx, req, status, body)
	if err != nil {
		return entry{}, endpointError(req.endpoint, err)
	}
	return entry{resp: resp, fetchedAt: startedAt}, nil
}

func (d *Daily) checkAccess(req request) error {
	c := d.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if c.keyRejected {
		return endpointError(req.endpoint, rejection(http.StatusUnauthorized))
	}
	if until, ok := c.forbidden[req.resource()]; ok && d.now().Before(until) {
		return endpointError(req.endpoint, rejection(http.StatusForbidden))
	}
	return nil
}

func (d *Daily) acquire(ctx context.Context, req request) error {
	for {
		if err := d.checkAccess(req); err != nil {
			return err
		}
		wait, err := d.budget.TakeCredit(ctx)
		if err != nil {
			return transportError(ctx, err)
		}
		if wait <= 0 {
			// A concurrent call may have been rejected during reservation.
			return d.checkAccess(req)
		}
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
}

func sleep(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (d *Daily) do(ctx context.Context, req request) (int, []byte, error) {
	target := d.baseURL + pathSeparator + req.key
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return 0, nil, reasonError(ErrInvalidRequest, "cannot build the provider request")
	}
	httpReq.Header.Set(headerAuthorization, authScheme+d.apiKey)
	httpReq.Header.Set(headerAccept, mediaJSON)
	resp, err := d.client.Do(httpReq)
	if err != nil {
		// url.Error contains the request URL. Never wrap it.
		return 0, nil, endpointError(req.endpoint, transportError(ctx, err))
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
		// The status alone is conclusive, even if the body is unreadable.
		return resp.StatusCode, nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return 0, nil, endpointError(req.endpoint, transportError(ctx, err))
	}
	if len(body) > maxBodyBytes {
		return 0, nil, endpointError(req.endpoint, reasonError(ErrUnavailable, "response is too large"))
	}
	return resp.StatusCode, body, nil
}

func transportError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return reasonError(ErrUnavailable, "timeout")
	}
	return reasonError(ErrUnavailable, "transport failure")
}

// classify maps HTTP and in-body provider statuses. Provider messages are
// dropped because they can echo request details.
func (d *Daily) classify(ctx context.Context, req request, status int, body []byte) (*response, error) {
	var resp response
	decodeErr := json.Unmarshal(body, &resp)
	if err := d.providerStatus(ctx, req, status, decodeErr == nil && resp.Status == statusError, resp.Code); err != nil {
		return nil, err
	}
	if decodeErr != nil {
		return nil, reasonError(ErrUnavailable, "malformed response")
	}
	return &resp, nil
}

// providerStatus applies the same credit and access rules to every payload.
func (d *Daily) providerStatus(ctx context.Context, req request, status int, failed bool, bodyCode int) error {
	code := status
	// A conflicting error page must not turn a transient failure or a
	// resource denial into a permanent key rejection.
	if failed && (status == http.StatusOK || bodyCode == http.StatusTooManyRequests) {
		code = bodyCode
	}
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		c := d.cache
		c.mu.Lock()
		if code == http.StatusUnauthorized {
			c.keyRejected = true
		} else {
			c.forbidden[req.resource()] = d.now().Add(forbiddenTTL)
		}
		c.mu.Unlock()
		return rejection(code)
	case code == http.StatusTooManyRequests:
		return d.blockCredits(ctx)
	case code >= http.StatusInternalServerError:
		return reasonError(ErrUnavailable, "provider error")
	case status != http.StatusOK || failed:
		return rejection(code)
	}
	return nil
}

func rejection(code int) error {
	if code >= http.StatusBadRequest && code < http.StatusInternalServerError {
		return reasonError(ErrRejected, http.StatusText(code))
	}
	return reasonError(ErrUnavailable, "unexpected provider status")
}

func (d *Daily) blockCredits(ctx context.Context) error {
	if err := d.budget.BlockCredits(ctx); err != nil {
		return errors.Join(ErrRateLimited, transportError(ctx, err))
	}
	return ErrRateLimited
}
