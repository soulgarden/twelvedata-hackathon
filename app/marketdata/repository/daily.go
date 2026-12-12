package repository

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const seriesLoadAttempts = 2

var _ engine.DailySource = (*Daily)(nil)

// History returns up to days+1 final daily candles, oldest first, with
// indicator values keyed by operand path. The extra oldest candle seeds
// crossings. Undefined indicator values have no key.
func (d *Daily) History(ctx context.Context, symbol string, days int, indicators map[string]engine.IndicatorRequest) ([]engine.DailyBar, error) {
	return d.history(ctx, symbol, days, indicators, false)
}

func (d *Daily) history(ctx context.Context, symbol string, days int, indicators map[string]engine.IndicatorRequest, live bool) ([]engine.DailyBar, error) {
	if d.budget == nil || d.apiKey == "" {
		return nil, reasonError(ErrRejected, "market data client is not configured")
	}
	p, err := newPlan(symbol, days, indicators)
	if err != nil {
		return nil, err
	}
	// Avoid refetching prices and sibling indicators for a plan that is
	// already known to be unavailable.
	if err := d.checkAccess(p.series); err != nil {
		return nil, err
	}
	for _, call := range p.calls {
		if err := d.checkAccess(call.request); err != nil {
			return nil, err
		}
	}
	series, cal, err := d.loadSeries(ctx, p.series, symbol)
	if err != nil {
		return nil, err
	}
	if live && cal.close == (clock{}) {
		return nil, d.unknownSession(symbol)
	}
	bars, firstDate, err := closedWindow(series.resp, p, cal, d.now())
	if err != nil {
		return nil, endpointError(endpointTimeSeries, err)
	}
	if firstDate != "" {
		if err := d.confirmStart(ctx, symbol, firstDate); err != nil {
			return nil, endpointError(endpointEarliest, err)
		}
	}
	results, err := d.loadIndicators(ctx, p.calls, cal, symbol)
	if err != nil {
		return nil, err
	}
	now := d.now()
	if !allStable(cal, now, series, results) {
		return nil, reasonError(ErrUnavailable, "a session closed during the request")
	}
	out, err := assemble(bars, p.calls, cal, results, now)
	if live && err == nil && len(bars) > 0 {
		last := bars[len(bars)-1]
		d.rememberWindow(symbol, liveWindow{date: last.label, closedAt: cal.closedAt(last.date), until: cal.nextFinal(last.date)})
	}
	return out, err
}

// A short page alone does not establish a short listing history.
func (d *Daily) confirmStart(ctx context.Context, symbol, firstDate string) error {
	req := request{endpoint: endpointEarliest, query: url.Values{
		paramSymbol: {symbol}, paramInterval: {intervalDaily},
	}}
	e, err := d.load(ctx, req, func(time.Time) bool { return true })
	if err != nil {
		return err
	}
	start := e.resp.Datetime
	if start == firstDate {
		return nil
	}
	at, err := time.Parse(time.DateTime, start)
	if err != nil || at.Format(time.DateOnly) != firstDate {
		return reasonError(ErrInconsistent, "cannot confirm the start of daily history")
	}
	return nil
}

func assemble(bars []bar, calls []*indicatorCall, cal calendar, results []entry, now time.Time) ([]engine.DailyBar, error) {
	for i, call := range calls {
		if err := attach(bars, call, results[i].resp, cal, now); err != nil {
			return nil, endpointError(call.endpoint, err)
		}
	}
	out := make([]engine.DailyBar, len(bars))
	for i, b := range bars {
		out[i] = engine.DailyBar{
			InstrumentType: b.instrumentType, Date: b.label, ClosedAt: cal.closedAt(b.date),
			Close: b.close, Values: b.values,
		}
	}
	return out, nil
}

// loadSeries learns the instrument calendar from the series and refetches
// once if a session closed since a cached copy was fetched.
func (d *Daily) loadSeries(ctx context.Context, req request, symbol string) (entry, calendar, error) {
	valid := func(time.Time) bool { return true }
	for range seriesLoadAttempts {
		e, err := d.load(ctx, req, valid)
		if err != nil {
			return entry{}, calendar{}, err
		}
		cal, err := seriesCalendar(e.resp.Meta, symbol)
		if err != nil {
			return entry{}, calendar{}, endpointError(req.endpoint, err)
		}
		if cal.stable(e.fetchedAt, d.now()) {
			return e, cal, nil
		}
		valid = func(t time.Time) bool { return cal.stable(t, d.now()) }
	}
	return entry{}, calendar{}, reasonError(ErrUnavailable, "a session closed during the request")
}

func seriesCalendar(m meta, symbol string) (calendar, error) {
	if err := checkMeta(m, symbol); err != nil {
		return calendar{}, err
	}
	return newCalendar(m)
}

// loadIndicators fetches distinct indicator calls concurrently.
func (d *Daily) loadIndicators(ctx context.Context, calls []*indicatorCall, cal calendar, symbol string) ([]entry, error) {
	inner, cancel := context.WithCancel(ctx)
	defer cancel()
	valid := func(t time.Time) bool { return cal.stable(t, d.now()) }
	results := make([]entry, len(calls))
	errs := make([]error, len(calls))
	var wg sync.WaitGroup
	for i, call := range calls {
		wg.Go(func() {
			results[i], errs[i] = d.loadIndicator(inner, call, valid, cal, symbol)
			if errs[i] != nil {
				cancel()
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, firstCause(errs)
}

func (d *Daily) loadIndicator(ctx context.Context, call *indicatorCall, valid func(time.Time) bool, cal calendar, symbol string) (entry, error) {
	e, err := d.load(ctx, call.request, valid)
	if err != nil {
		return entry{}, err
	}
	if err := checkIndicatorMeta(e.resp.Meta, cal, symbol); err != nil {
		return entry{}, endpointError(call.endpoint, err)
	}
	return e, nil
}

func checkIndicatorMeta(m meta, cal calendar, symbol string) error {
	if err := checkMeta(m, symbol); err != nil {
		return err
	}
	if len(m.Indicator) == 0 || string(m.Indicator) == jsonNull {
		return reasonError(ErrRejected, "endpoint is not a technical indicator")
	}
	if m.ExchangeTimezone != "" && m.ExchangeTimezone != cal.loc.String() {
		return reasonError(ErrInconsistent, "indicator uses another time zone")
	}
	return nil
}

// firstCause prefers the failure that cancelled the other calls.
func firstCause(errs []error) error {
	var fallback error
	for _, err := range errs {
		if err != nil && !errors.Is(err, context.Canceled) {
			return err
		}
		if fallback == nil {
			fallback = err
		}
	}
	return fallback
}

func allStable(cal calendar, now time.Time, series entry, results []entry) bool {
	if !cal.stable(series.fetchedAt, now) {
		return false
	}
	for _, e := range results {
		if !cal.stable(e.fetchedAt, now) {
			return false
		}
	}
	return true
}
