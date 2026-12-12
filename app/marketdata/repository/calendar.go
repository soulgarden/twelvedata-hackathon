package repository

import (
	"slices"
	"strings"
	"time"

	// Embed the zone database so session closes follow DST in minimal images.
	_ "time/tzdata"
)

const (
	typeCrypto       = "Digital Currency"
	typeForex        = "Physical Currency"
	zoneNewYork      = "America/New_York"
	usEarlyCloseHour = 13

	// A calendar-day candle closes at the next local midnight.
	midnightHour = 24

	// Settling delays let closing auctions and late prints reach the candle.
	sessionSettle  = 15 * time.Minute
	calendarSettle = 2 * time.Minute
)

type clock struct{ hour, minute int }

// A time zone alone cannot identify a session. Prefer the venue MIC over
// the exchange name when both are supplied.
var sessionCloses = map[string]struct {
	close  clock
	venues []string
}{
	zoneNewYork:        {clock{16, 0}, []string{"XNYS", "XNAS", "XNGS", "XNMS", "XNCM", "ARCX", "XASE", "NYSE", "NASDAQ"}},
	"America/Toronto":  {clock{16, 0}, []string{"XTSE", "TSX"}},
	"Europe/London":    {clock{16, 30}, []string{"XLON", "LSE"}},
	"Europe/Berlin":    {clock{17, 30}, []string{"XETR", "XETRA"}},
	"Europe/Paris":     {clock{17, 30}, []string{"XPAR"}},
	"Europe/Amsterdam": {clock{17, 30}, []string{"XAMS"}},
	"Asia/Tokyo":       {clock{15, 30}, []string{"XTKS", "XJPX", "JPX"}},
	"Asia/Hong_Kong":   {clock{16, 0}, []string{"XHKG", "HKEX"}},
}

// calendar decides when a daily candle of one instrument is final.
type calendar struct {
	loc        *time.Location
	close      clock
	settle     time.Duration
	continuous bool
	usEquities bool
}

func newCalendar(m meta) (calendar, error) {
	zone := m.ExchangeTimezone
	continuous := strings.EqualFold(m.Type, typeCrypto) || strings.EqualFold(m.Type, typeForex)
	if zone == "" && continuous {
		zone = time.UTC.String()
	}
	if zone == "" {
		return calendar{}, reasonError(ErrInconsistent, "missing exchange time zone")
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return calendar{}, reasonError(ErrInconsistent, "unknown exchange time zone")
	}
	if continuous {
		return calendar{loc: loc, close: clock{midnightHour, 0}, settle: calendarSettle, continuous: true}, nil
	}
	venue := m.MIC
	if venue == "" {
		venue = m.Exchange
	}
	cal := calendar{loc: loc, settle: sessionSettle}
	if session, ok := sessionCloses[zone]; ok && slices.Contains(session.venues, venue) {
		cal.close = session.close
		cal.usEquities = zone == zoneNewYork
	}
	return cal, nil
}

// Regular US equity half days. The provider supplies the actual trading
// dates, so this never creates a candle on an observed holiday.
func usHalfDay(date time.Time) bool {
	switch date.Month() {
	case time.July:
		return date.Day() == 3 && date.Weekday() >= time.Monday && date.Weekday() <= time.Thursday
	case time.November:
		// Friday after the fourth Thursday.
		return date.Weekday() == time.Friday && date.Day() >= 23 && date.Day() <= 29
	case time.December:
		return date.Day() == 24 && date.Weekday() >= time.Monday && date.Weekday() <= time.Thursday
	}
	return false
}

// closedAt returns zero when live evaluation has no reliable close instant.
func (c calendar) closedAt(date time.Time) time.Time {
	closing := c.close
	if closing == (clock{}) {
		return time.Time{}
	}
	if c.usEquities && usHalfDay(date) {
		closing = clock{usEarlyCloseHour, 0}
	}
	return time.Date(date.Year(), date.Month(), date.Day(), closing.hour, closing.minute, 0, 0, c.loc).UTC()
}

func (c calendar) finalAt(date time.Time) time.Time {
	closed := c.closedAt(date)
	if closed.IsZero() {
		// After the entire local date has elapsed we can replay by date.
		// This boundary is never an alert timestamp.
		closed = date.AddDate(0, 0, 1)
	}
	return closed.Add(c.settle)
}

func (c calendar) isClosed(date, now time.Time) bool {
	return !now.Before(c.finalAt(date))
}

func (c calendar) today(now time.Time) time.Time {
	local := now.In(c.loc)
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, c.loc)
}

// stable reports whether no candle became final in (fetchedAt, now], so
// data fetched at fetchedAt has the same closed candles as at now.
func (c calendar) stable(fetchedAt, now time.Time) bool {
	day := c.today(fetchedAt)
	for offset := -1; offset <= 1; offset++ {
		final := c.finalAt(day.AddDate(0, 0, offset))
		if final.After(fetchedAt) {
			return final.After(now)
		}
	}
	return false
}
