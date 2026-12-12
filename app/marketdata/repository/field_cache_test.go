package repository

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

type fieldTransport func(*http.Request) (*http.Response, error)

func (f fieldTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func fieldResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}
}

func TestFieldsFreshnessAndRefresh(t *testing.T) {
	f := newFixture(t, fieldNow)
	start := f.clock.Now()
	requests := map[string]engine.FieldRequest{pathLeft: field(t, surpriseField)}
	f.provider.set("earnings", `{"earnings":[{"date":"2026-07-30","surprise_prc":6.88}]}`)
	readFields(t, f.daily, "AAPL", requests, map[string]float64{pathLeft: 6.88})
	f.provider.setStatus("earnings", 500, `{}`)
	for _, age := range []time.Duration{time.Minute, 24*time.Hour - time.Nanosecond, 24 * time.Hour} {
		f.clock.Set(start.Add(age))
		readFields(t, f.daily, "AAPL", requests, map[string]float64{pathLeft: 6.88})
	}
	f.clock.Set(start.Add(24*time.Hour + time.Nanosecond))
	for range 2 {
		if got, err := f.daily.Fields(t.Context(), "AAPL", requests); got != nil || !errors.Is(err, ErrUnavailable) {
			t.Fatalf("used expired report after refresh failed: %v, %v", got, err)
		}
	}
	f.provider.set("earnings", `{"earnings":[]}`)
	readFields(t, f.daily, "AAPL", requests, map[string]float64{})
	f.provider.set("earnings", `{"earnings":[{"surprise_prc":6.06}]}`)
	f.clock.Set(f.clock.Now().Add(-time.Nanosecond))
	readFields(t, f.daily, "AAPL", requests, map[string]float64{pathLeft: 6.06})
	if got := f.provider.total(); got != 5 {
		t.Fatalf("got %d calls, want initial, two errors, empty and rollback", got)
	}
}

func TestFieldsTimestampAtReceiptAndRecheckWholeSet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := &fakeBudget{}
		transport := fieldTransport(func(r *http.Request) (*http.Response, error) {
			time.Sleep(time.Second)
			return fieldResponse(200, `{"x":1}`), nil
		})
		d := NewDaily("https://fake.invalid", testKey, &http.Client{Transport: transport}, budget)
		defer d.Close()
		requests := map[string]engine.FieldRequest{pathLeft: field(t, "a.x")}
		readFields(t, d, "AAPL", requests, map[string]float64{pathLeft: 1})
		time.Sleep(24 * time.Hour)
		readFields(t, d, "AAPL", requests, map[string]float64{pathLeft: 1})
		if takes, _ := budget.counts(); takes != 1 {
			t.Fatal("measured age from dispatch")
		}
		// a is still valid at the start of this read but expires waiting for b.
		requests[pathRight] = field(t, "b.x")
		got, err := d.Fields(t.Context(), "AAPL", requests)
		if got != nil || !errors.Is(err, ErrUnavailable) {
			t.Fatalf("returned stale snapshot %v, %v", got, err)
		}
		readFields(t, d, "AAPL", requests, map[string]float64{pathLeft: 1, pathRight: 1})
		if takes, _ := budget.counts(); takes != 3 {
			t.Fatalf("got %d calls, expected a, b and a refresh", takes)
		}
	})
}

func TestFieldsCacheBoundsAndSweep(t *testing.T) {
	c := newCache()
	defer c.cancel()
	now := mustTime(t, fieldNow)
	for i := range maxDocuments + 1 {
		c.saveDocument(strconv.Itoa(i), fieldDocument{receivedAt: now.Add(time.Duration(i)), size: 1})
	}
	if _, oldest := c.documents["0"]; oldest || len(c.documents) != maxDocuments || c.documentBytes != maxDocuments {
		t.Fatalf("cache count %d, bytes %d, oldest retained %t", len(c.documents), c.documentBytes, oldest)
	}
	c.sweep(now.Add(24*time.Hour + time.Nanosecond))
	if len(c.documents) != maxDocuments {
		t.Fatal("evicted a report at exactly 24h")
	}
	c.sweep(now.Add(24*time.Hour + time.Minute + time.Nanosecond))
	if len(c.documents) != 0 || c.documentBytes != 0 {
		t.Fatal("expired documents not swept")
	}
	for i := range maxDocumentBytes/maxBodyBytes + 1 {
		c.saveDocument(strconv.Itoa(i), fieldDocument{receivedAt: now.Add(time.Duration(i)), size: maxBodyBytes})
	}
	if _, oldest := c.documents["0"]; oldest || c.documentBytes > maxDocumentBytes {
		t.Fatalf("cache used %d bytes, retained oldest %t", c.documentBytes, oldest)
	}
}

func TestFieldsCoalescingAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := &fakeBudget{}
		release := make(chan struct{})
		transport := fieldTransport(func(r *http.Request) (*http.Response, error) {
			select {
			case <-release:
				return fieldResponse(200, `{"rows":[{"x":1,"y":2}]}`), nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		})
		d := NewDaily("https://fake.invalid", testKey, &http.Client{Transport: transport}, budget)
		defer d.Close()
		first, cancel := context.WithCancel(t.Context())
		defer cancel()
		requests := map[string]engine.FieldRequest{pathLeft: field(t, "e.rows.0.x")}
		done := make(chan error, 1)
		go func() {
			_, err := d.Fields(first, "AAPL", requests)
			done <- err
		}()
		synctest.Wait()
		var users sync.WaitGroup
		for i := range 16 {
			path := strconv.Itoa(i)
			other := map[string]engine.FieldRequest{path: field(t, "e.rows.0.y")}
			users.Go(func() {
				got, err := d.Fields(t.Context(), "AAPL", other)
				if err != nil || len(got) != 1 || got[path] != 2 {
					t.Errorf("caller %d got %v, %v", i, got, err)
				}
			})
		}
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("initiator returned %v", err)
		}
		close(release)
		users.Wait()
		if _, err := d.Fields(first, "AAPL", requests); !errors.Is(err, context.Canceled) {
			t.Fatal("cache ignored cancellation")
		}
		readFields(t, d, "AAPL", requests, map[string]float64{pathLeft: 1})
		d.Close()
		if _, err := d.Fields(t.Context(), "AAPL", requests); !errors.Is(err, context.Canceled) {
			t.Fatal("closed cache returned data")
		}
		if takes, _ := budget.counts(); takes != 1 {
			t.Fatalf("shared document spent %d credits", takes)
		}
	})
}

func TestFieldsCloseWaitsForFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := &blockingBudget{release: make(chan struct{})}
		d := NewDaily("https://fake.invalid", testKey, nil, budget)
		requests := map[string]engine.FieldRequest{pathLeft: field(t, "e.x")}
		done := make(chan error, 1)
		go func() { _, err := d.Fields(t.Context(), "AAPL", requests); done <- err }()
		synctest.Wait()
		closed := make(chan struct{})
		go func() { d.Close(); close(closed) }()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("Close returned before credit cleanup")
		default:
		}
		close(budget.release)
		<-closed
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("caller got %v", err)
		}
	})
}

type minuteBudget struct {
	mu    sync.Mutex
	until time.Time
}

func (b *minuteBudget) TakeCredit(context.Context) (time.Duration, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return time.Until(b.until), nil
}

func (b *minuteBudget) BlockCredits(context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.until = time.Now().Truncate(time.Minute).Add(time.Minute)
	return nil
}

func TestFieldsRateLimitPausesAllRequests(t *testing.T) {
	for _, tc := range []reply{{429, "invalid"}, {200, `{"status":"error","code":429,"message":"` + testKey + `"}`}} {
		synctest.Test(t, func(t *testing.T) {
			time.Sleep(17 * time.Second)
			prices := seriesBody(t, cryptoMeta, earlierDates(t, [][2]string{{"1999-12-31", "100"}}, 5, false))
			var calls []time.Time
			var mu sync.Mutex
			transport := fieldTransport(func(r *http.Request) (*http.Response, error) {
				mu.Lock()
				defer mu.Unlock()
				calls = append(calls, time.Now())
				if len(calls) == 1 {
					return fieldResponse(tc.status, tc.body), nil
				}
				if r.URL.Path == "/time_series" {
					return fieldResponse(200, prices), nil
				}
				return fieldResponse(200, `{"earnings":[{"surprise_prc":6.06}]}`), nil
			})
			d := NewDaily("https://fake.invalid", testKey, &http.Client{Transport: transport}, &minuteBudget{})
			defer d.Close()
			// Give candles a known daily calendar independent of the test clock.
			d.now = func() time.Time { return time.Date(2000, 1, 1, 1, 0, 0, 0, time.UTC) }
			requests := map[string]engine.FieldRequest{pathLeft: field(t, surpriseField)}
			got, err := d.Fields(t.Context(), "AAPL", requests)
			if got != nil || !errors.Is(err, ErrRateLimited) {
				t.Fatalf("429: %v, %v", got, err)
			}
			checkErrorText(t, err, d.baseURL)
			var pending sync.WaitGroup
			pending.Go(func() {
				values, err := d.Fields(t.Context(), "AAPL", requests)
				if err != nil || values[pathLeft] != 6.06 {
					t.Errorf("retry: %v, %v", values, err)
				}
			})
			pending.Go(func() {
				if _, err := d.History(t.Context(), "BTC/USD", 2, nil); err != nil {
					t.Errorf("prices: %v", err)
				}
			})
			synctest.Wait()
			time.Sleep(43*time.Second - time.Nanosecond)
			synctest.Wait()
			mu.Lock()
			count := len(calls)
			mu.Unlock()
			if count != 1 {
				t.Fatalf("dispatched %d calls before reset, want 1", count)
			}
			pending.Wait()
			if len(calls) != 3 || calls[1].Sub(calls[0]) != 43*time.Second || !calls[2].Equal(calls[1]) {
				t.Fatalf("unexpected dispatch times %v", calls)
			}
		})
	}
}

func TestFieldsTimeoutAndRedirect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := &fakeBudget{}
		transport := fieldTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "fake.invalid" {
				t.Error("followed a redirect")
			}
			if r.URL.Path == "/slow" {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			resp := fieldResponse(http.StatusFound, "")
			resp.Header.Set("Location", "https://elsewhere.invalid/?apikey="+testKey)
			return resp, nil
		})
		d := NewDaily("https://fake.invalid", testKey, &http.Client{Transport: transport, Timeout: time.Second}, budget)
		defer d.Close()
		for _, path := range []string{"slow.x", "redirect.x"} {
			got, err := d.Fields(t.Context(), "AAPL", map[string]engine.FieldRequest{pathLeft: field(t, path)})
			if got != nil || !errors.Is(err, ErrUnavailable) {
				t.Fatalf("got %v, %v", got, err)
			}
			checkErrorText(t, err, d.baseURL)
		}
		if takes, _ := budget.counts(); takes != 2 {
			t.Fatal("unexpected retries")
		}
	})
}
