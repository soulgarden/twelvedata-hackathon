// Package repository reads daily candles and technical indicators from the
// Twelve Data REST API.
package repository

import (
	"errors"
	"fmt"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

// Errors never include URLs, credentials, provider messages or response data.
var (
	// ErrInvalidRequest reports caller input that is never sent to the provider.
	ErrInvalidRequest = errors.New("invalid market data request")
	// ErrRejected reports a provider refusal such as an unknown symbol,
	// an unsupported indicator or invalid credentials. Blind retries will not help.
	ErrRejected = errors.New("market data request rejected by the provider")
	// ErrUnavailable reports a transient failure. Retry later.
	ErrUnavailable = fmt.Errorf("%w: market data temporarily unavailable", engine.ErrUnavailable)
	// ErrRateLimited reports a provider 429. It also matches ErrUnavailable.
	ErrRateLimited = fmt.Errorf("%w: credit limit reached", ErrUnavailable)
	// ErrInconsistent reports a response that failed integrity checks.
	ErrInconsistent = fmt.Errorf("%w: inconsistent market data", ErrUnavailable)
)

const (
	endpointErrorFormat = "twelve data /%s: %w"
	reasonErrorFormat   = "%w: %s"
)

func endpointError(endpoint string, err error) error {
	return fmt.Errorf(endpointErrorFormat, endpoint, err)
}

func reasonError(kind error, reason string) error {
	return fmt.Errorf(reasonErrorFormat, kind, reason)
}
