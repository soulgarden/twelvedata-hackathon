package repository

import (
	"context"
	_ "embed"
	"time"
)

const creditsPerMinute = 610

//go:embed queries/credits.sql
var creditsSQL string

// TakeCredit returns zero for one reservation, otherwise the time until the
// next permitted UTC minute, possibly longer than a minute after clock
// rollback. Callers must reserve again after waiting.
func (s *Store) TakeCredit(ctx context.Context) (time.Duration, error) {
	return s.credits(ctx, false)
}

// BlockCredits records a provider 429 for the rest of the current UTC minute.
func (s *Store) BlockCredits(ctx context.Context) error {
	_, err := s.credits(ctx, true)
	return err
}

func (s *Store) credits(ctx context.Context, block bool) (time.Duration, error) {
	var micros int64
	err := s.pool.QueryRow(ctx, creditsSQL, block, creditsPerMinute).Scan(&micros)
	return time.Duration(micros) * time.Microsecond, err
}
