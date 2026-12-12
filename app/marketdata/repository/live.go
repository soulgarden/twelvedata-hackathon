package repository

import (
	"context"
	"log/slog"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	maxLiveWindows      = 4096
	unknownSessionRetry = 15 * time.Minute
)

// A window retains no prices or indicators. An empty date denotes a temporary
// pause for an unidentified session, never a successful evaluation.
type liveWindow struct {
	date            string
	closedAt, until time.Time
}

// LiveHistory returns no work between sessions. A failed save, a rule that
// still needs the latest close, or a lagging cursor must always fall through.
func (d *Daily) LiveHistory(ctx context.Context, symbol string, days int, indicators map[string]engine.IndicatorRequest, createdAt time.Time, cursor string) ([]engine.DailyBar, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.cache.mu.Lock()
	window := d.cache.live[symbol]
	d.cache.mu.Unlock()
	if d.now().Before(window.until) && (window.date == "" || cursor == window.date || !createdAt.Before(window.closedAt)) {
		return nil, nil
	}
	return d.history(ctx, symbol, days, indicators, true)
}

// Anchor the deadline to the last actual candle, never the request time.
// A missing weekday may still be awaiting publication, even on a holiday.
func (c calendar) nextFinal(date time.Time) time.Time {
	next := date.AddDate(0, 0, 1)
	for !c.continuous && (next.Weekday() == time.Saturday || next.Weekday() == time.Sunday) {
		next = next.AddDate(0, 0, 1)
	}
	return c.finalAt(next)
}

func (d *Daily) rememberWindow(symbol string, window liveWindow) {
	c := d.cache
	c.mu.Lock()
	defer c.mu.Unlock()
	// Expired windows are swept with the response cache. When full, keep
	// polling uncached symbols rather than delaying possible work.
	if _, ok := c.live[symbol]; ok || len(c.live) < maxLiveWindows {
		c.live[symbol] = window
	}
}

func (d *Daily) unknownSession(symbol string) error {
	d.rememberWindow(symbol, liveWindow{until: d.now().Add(unknownSessionRetry)})
	slog.Warn("live daily evaluation deferred for unknown exchange session", "retry_after", unknownSessionRetry)
	return reasonError(ErrUnavailable, "unknown exchange session")
}
