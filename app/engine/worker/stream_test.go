package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

const (
	fixtureKey = "fixture +/&"
	btcOK      = `{"event":"subscribe-status","status":"ok","success":[{"symbol":"BTC/USD","exchange":"FOREX"}],"fails":null}`
	above      = `{"left":{"price":{}},"op":"gt","right":{"value":100}}`
	crossing   = `{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}`
)

type observation struct {
	tick  engine.LiveTick
	fired []string
}

// The fake survives worker restarts and models ambiguous writes by accepting
// a batch and reporting a lost response. Only unseen IDs reach the consumer.
type streamMemory struct {
	revision                 atomic.Int64
	mu                       sync.Mutex
	rules                    []engine.ScheduledRule
	pending                  []engine.LiveTick
	seen                     map[string]bool
	states                   map[string]*engine.StreamState
	processed                chan observation
	failAppend               chan struct{}
	loseReceipt, failProcess bool
	retries                  int
}

func newMemory() *streamMemory {
	return &streamMemory{
		rules: []engine.ScheduledRule{
			{Rule: engine.Rule{ID: "one", Symbols: []string{"BTC/USD", "EVAL:A"}, Condition: []byte(above)}},
			{Rule: engine.Rule{ID: "two", Symbols: []string{"BTC/USD"}, Condition: []byte(crossing)}},
		},
		seen: make(map[string]bool), states: make(map[string]*engine.StreamState),
		processed: make(chan observation, 128),
	}
}

func (m *streamMemory) watch(symbols ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rules[0].Symbols = symbols
	m.rules[1].Symbols = symbols
}

func (m *streamMemory) LiveRevision() int64 { return m.revision.Load() }

func (m *streamMemory) ActiveRules(context.Context) ([]engine.ScheduledRule, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.rules), nil
}

func (m *streamMemory) AppendLive(_ context.Context, batch []engine.LiveTick) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failAppend != nil {
		select {
		case m.failAppend <- struct{}{}:
		default:
		}
		return errors.New("storage unavailable before commit")
	}
	for _, tick := range batch {
		if m.seen[tick.ID] {
			m.retries++
		} else {
			m.seen[tick.ID] = true
			m.pending = append(m.pending, tick)
		}
	}
	if m.loseReceipt {
		m.loseReceipt = false
		return errors.New("connection lost after commit")
	}
	return nil
}

func (m *streamMemory) ProcessLive(_ context.Context, limit int, apply func(engine.LiveTick, *engine.StreamState, func(engine.Alert) error) error) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failProcess && len(m.pending) > 0 {
		m.failProcess = false
		return 0, errors.New("temporary transaction failure")
	}
	n := min(limit, len(m.pending))
	for _, tick := range m.pending[:n] {
		state := m.states[tick.Symbol]
		if state == nil {
			state = &engine.StreamState{}
			for _, r := range m.rules {
				state.Rules = append(state.Rules, engine.ActiveRule{Rule: r.Rule, UserID: r.ID})
			}
			m.states[tick.Symbol] = state
		}
		result := observation{tick: tick}
		err := apply(tick, state, func(a engine.Alert) error {
			result.fired = append(result.fired, a.UserID)
			return nil
		})
		if err != nil {
			return 0, err
		}
		m.processed <- result
	}
	m.pending = m.pending[n:]
	return n, nil
}

func streamNext[T any](t *testing.T, queue <-chan T) T {
	t.Helper()
	select {
	case v := <-queue:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("stream timed out")
		var zero T
		return zero
	}
}

func socketServer(t *testing.T, m *streamMemory) (*Stream, <-chan *websocket.Conn) {
	t.Helper()
	incoming := make(chan *websocket.Conn, 8)
	var upgrader websocket.Upgrader
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != fixtureKey {
			t.Error("unexpected WebSocket key")
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		incoming <- conn
	}))
	t.Cleanup(server.Close)
	stream := NewStreamAt(m, service.New(nil), fixtureKey, "ws"+strings.TrimPrefix(server.URL, "http"))
	stream.refresh = 20 * time.Millisecond
	stream.retry = 10 * time.Millisecond
	return stream, incoming
}

func startStream(t *testing.T, w *Stream) func() {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	stop := sync.OnceFunc(func() {
		cancel()
		if err := streamNext(t, done); err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(stop)
	return stop
}

func expectCommand(t *testing.T, c *websocket.Conn, action, symbols string) {
	t.Helper()
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var got command
	if err := c.ReadJSON(&got); err != nil {
		t.Fatal(err)
	}
	if got.Action != action || (symbols != "" && (got.Params == nil || got.Params.Symbols != symbols)) {
		t.Fatalf("unexpected command %s %+v, want %s %s", got.Action, got.Params, action, symbols)
	}
}

func writeFrames(t *testing.T, c *websocket.Conn, frames ...string) {
	t.Helper()
	for _, data := range frames {
		if err := c.WriteMessage(websocket.TextMessage, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
}

func quoteFrame(symbol string, value int) string {
	return fmt.Sprintf(`{"event":"price","symbol":%q,"price":%d,"timestamp":1592249566}`, symbol, value)
}

func verify(t *testing.T, m *streamMemory, symbol string, price float64, gap bool, fired ...string) engine.LiveTick {
	t.Helper()
	o := streamNext(t, m.processed)
	tick := o.tick
	if tick.ID == "" || tick.Symbol != symbol || tick.Price != price || tick.Gap != gap || !slices.Equal(o.fired, fired) {
		t.Fatalf("unexpected event %+v, want %s %v gap=%v firings=%v", o, symbol, price, gap, fired)
	}
	return tick
}

func TestStreamBurstRetriesAndChanges(t *testing.T) {
	m := newMemory()
	m.watch("BTC/USD", "EVAL:X", "eval:LOWER", "EvAl:MIXED", "ETH/USD", "BAD,EVAL:INJECT")
	m.loseReceipt, m.failProcess = true, true
	w, connections := socketServer(t, m)
	startStream(t, w)
	c := streamNext(t, connections)
	defer func() { _ = c.Close() }()
	expectCommand(t, c, "subscribe", "BTC/USD,ETH/USD")
	start := time.Now().UTC().Truncate(time.Microsecond)
	writeFrames(t, c,
		`{"event":"subscribe-status","status":"warning","success":[{"symbol":"BTC/USD"}],"fails":[{"symbol":"ETH/USD"}]}`,
		`{"event":"heartbeat"}`, quoteFrame("ETH/USD", 101), quoteFrame("EVAL:X", 104),
		`{"event":"price","symbol":"BTC/USD","price":101}`,
		`{"event":"price","symbol":"BTC/USD","price":"broken","timestamp":1592249566}`,
		`{"event":"price","symbol":"BTC/USD","price":99,"timestamp":4102444800}`,
		quoteFrame("BTC/USD", 99), quoteFrame("BTC/USD", 101), quoteFrame("BTC/USD", 101), quoteFrame("BTC/USD", 98), quoteFrame("BTC/USD", 105))
	first := verify(t, m, "BTC/USD", 99, true)
	if first.ReceivedAt.Before(start) || !first.Minute.Equal(time.Unix(1592249566, 0).Truncate(time.Minute)) {
		t.Fatalf("receipt and provider time mixed: %+v", first)
	}
	a := verify(t, m, "BTC/USD", 101, false, "one", "two")
	b := verify(t, m, "BTC/USD", 101, false)
	if a.ID == b.ID {
		t.Fatal("equal quotes collapsed")
	}
	verify(t, m, "BTC/USD", 98, false)
	verify(t, m, "BTC/USD", 105, false, "one", "two")
	m.watch("BTC/USD", "EUR/USD")
	expectCommand(t, c, "subscribe", "EUR/USD")
	writeFrames(t, c, `{"event":"subscribe-status","status":"ok","success":[{"symbol":"EUR/USD"}]}`,
		quoteFrame("EUR/USD", 110), quoteFrame("BTC/USD", 108))
	verify(t, m, "EUR/USD", 110, true, "one")
	verify(t, m, "BTC/USD", 108, false)
	// A later batch proves the writer completed the ambiguous retry,
	// even when the consumer saw the first commit before its confirmation.
	m.mu.Lock()
	if m.retries == 0 || len(m.seen) != 7 {
		t.Errorf("lost commit response yielded %d retries, %d distinct inputs", m.retries, len(m.seen))
	}
	m.mu.Unlock()

	m.watch("EUR/USD")
	expectCommand(t, c, "unsubscribe", "BTC/USD")
	// A stale subscribe status cannot complete an unsubscribe.
	writeFrames(t, c, btcOK, quoteFrame("BTC/USD", 99),
		`{"event":"unsubscribe-status","status":"ok","success":[{"symbol":"BTC/USD"}]}`,
		quoteFrame("BTC/USD", 88), quoteFrame("EUR/USD", 109))
	verify(t, m, "BTC/USD", 99, false)
	verify(t, m, "EUR/USD", 109, false)
	m.watch("BTC/USD", "EUR/USD")
	expectCommand(t, c, "subscribe", "BTC/USD")
	writeFrames(t, c, quoteFrame("BTC/USD", 98), btcOK,
		quoteFrame("BTC/USD", 101), quoteFrame("EUR/USD", 111),
		quoteFrame("BTC/USD", 99), quoteFrame("BTC/USD", 102))
	verify(t, m, "BTC/USD", 101, true, "one")
	verify(t, m, "EUR/USD", 111, false)
	verify(t, m, "BTC/USD", 99, false)
	verify(t, m, "BTC/USD", 102, false, "one", "two")
	m.watch()
	expectCommand(t, c, "unsubscribe", "BTC/USD,EUR/USD")
}

// BAR-07: only the WebSocket minute boundary matters. Both the first
// price and a second price in the same minute are ordinary observations.
func TestStreamFirstAndEqualMinute(t *testing.T) {
	m := newMemory()
	m.failAppend = make(chan struct{}, 1)
	w, incoming := socketServer(t, m)
	stop := startStream(t, w)
	c := streamNext(t, incoming)
	defer func() { _ = c.Close() }()
	expectCommand(t, c, "subscribe", "BTC/USD")
	m.revision.Store(17)
	writeFrames(t, c, btcOK, quoteFrame("BTC/USD", 101))
	// Change the revision while the first tick still awaits storage.
	// Retrying must preserve both its receipt snapshot and its position.
	streamNext(t, m.failAppend)
	m.revision.Store(23)
	writeFrames(t, c, quoteFrame("BTC/USD", 99))
	m.mu.Lock()
	m.failAppend = nil
	m.mu.Unlock()
	first := verify(t, m, "BTC/USD", 101, true, "one")
	second := verify(t, m, "BTC/USD", 99, false)
	stop()
	if !first.Minute.Equal(second.Minute) || first.Revision != 17 || second.Revision != 23 {
		t.Fatalf("wrong provider minute or receipt revision: %+v, %+v", first, second)
	}
	state := m.states["BTC/USD"]
	if state.Last.Price != 99 || state.Rules[0].Latched || len(m.processed) != 0 {
		t.Fatalf("second observation did not rearm the threshold: %+v", state)
	}
}

func TestStreamReconnectionAndRestart(t *testing.T) {
	m := newMemory()
	w, connections := socketServer(t, m)
	stop := startStream(t, w)
	dial := func() *websocket.Conn {
		c := streamNext(t, connections)
		expectCommand(t, c, "subscribe", "BTC/USD")
		writeFrames(t, c, btcOK)
		return c
	}
	first := dial()
	writeFrames(t, first, quoteFrame("BTC/USD", 99))
	verify(t, m, "BTC/USD", 99, true)
	_ = first.Close()
	second := dial()
	writeFrames(t, second, quoteFrame("BTC/USD", 101))
	// Gap suppresses the crossing but leaves an armed threshold eligible.
	verify(t, m, "BTC/USD", 101, true, "one")
	stop()
	_ = second.Close()
	startStream(t, w)
	third := dial()
	defer func() { _ = third.Close() }()
	writeFrames(t, third, quoteFrame("BTC/USD", 102), quoteFrame("BTC/USD", 98), quoteFrame("BTC/USD", 105))
	verify(t, m, "BTC/USD", 102, true)
	verify(t, m, "BTC/USD", 98, false)
	verify(t, m, "BTC/USD", 105, false, "one", "two")
}

func TestStreamHeartbeatAndReadTimeout(t *testing.T) {
	w, connections := socketServer(t, newMemory())
	w.heartbeat, w.timeout = 20*time.Millisecond, 200*time.Millisecond
	startStream(t, w)
	silent := streamNext(t, connections)
	defer func() { _ = silent.Close() }()
	expectCommand(t, silent, "subscribe", "BTC/USD")
	writeFrames(t, silent, btcOK)
	expectCommand(t, silent, "heartbeat", "")
	// Stop reading: no further frame or pong can arrive.
	resumed := streamNext(t, connections)
	defer func() { _ = resumed.Close() }()
	expectCommand(t, resumed, "subscribe", "BTC/USD")
}

func TestStreamDrainsInboxWithoutAPIKey(t *testing.T) {
	m := newMemory()
	m.pending = []engine.LiveTick{{ID: "recovered", Symbol: "BTC/USD", Price: 101, ReceivedAt: time.Now().UTC(), Gap: true}}
	w, connections := socketServer(t, m)
	w.apiKey = ""
	stop := startStream(t, w)
	verify(t, m, "BTC/USD", 101, true, "one")
	stop()
	if len(connections) != 0 {
		t.Error("missing key did not disable WebSocket")
	}
}

func TestStreamPartialRetryAndTimeout(t *testing.T) {
	subs := newSubscriptions()
	symbols := []string{"BTC/USD", "EUR/USD"}
	now := time.Now()
	if cmd := subs.nextChange(symbols, now); cmd.Action != "subscribe" || cmd.Params.Symbols != "BTC/USD,EUR/USD" {
		t.Fatalf("first request: %+v", cmd)
	}
	event := quoteEvent{Event: subscribeStatus, Status: "warning", Success: []instrument{{Symbol: "EUR/USD"}}}
	if !subs.acknowledge(event, now) {
		t.Fatal("partial success closed the connection")
	}
	if cmd := subs.nextChange(symbols, now.Add(time.Second)); cmd.Action != "" {
		t.Fatalf("repeated a failed subscription immediately: %+v", cmd)
	}
	retry := now.Add(retrySubscription)
	if cmd := subs.nextChange(symbols, retry); cmd.Action != "subscribe" || cmd.Params.Symbols != "BTC/USD" {
		t.Fatalf("wrong retry: %+v", cmd)
	}
	if subs.expired(retry) || !subs.expired(retry.Add(ackTimeout)) {
		t.Fatal("missing ACK did not expire on schedule")
	}
}

func TestStreamMinuteQuarantine(t *testing.T) {
	at := time.Date(2026, 12, 12, 12, 34, 0, 0, time.UTC)
	subs := newSubscriptions()
	subs.nextChange([]string{"BTC/USD"}, at)
	queue := make(chan engine.LiveTick, 1)
	sendFrame := func(data string, receipt time.Time) {
		t.Helper()
		if !subs.accept(t.Context(), receivedFrame{data: []byte(data), at: receipt}, queue) {
			t.Fatal("unexpected disconnect")
		}
	}
	sendFrame(btcOK, at)
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	bad, future := invalidFrames.Load(), futureFrames.Load()
	frame := func(price, timestamp string) string {
		return fmt.Sprintf(`{"event":"price","symbol":"BTC/USD","price":%s,"timestamp":%s}`, price, timestamp)
	}
	sendFrame(`{"event":"heartbeat","status":"ok"}`, at)
	sendFrame(`{"event":"heartbeat-status","status":"ok"}`, at)
	invalid := []string{
		`{}`, `null`, `{"event":null}`, `{"event":" "}`,
		`{"event":"price","symbol":"BTC/USD","price":99,"price":101,"timestamp":1}`,
		`{"event":"price","symbol":"BTC/USD","price":99,"pr\u0069ce":101,"timestamp":1}`,
		`{"event":"heartbeat","event":"error"}`,
		`{`, `{"event":"price","symbol":"BTC/USD","price":101}`,
		frame("101", "null"), frame("101", "0"), frame("101", "-1"), frame("101", "1.5"),
		frame("101", "9223372036854775808"), frame("null", "1"), frame(`"NaN"`, "1"),
		frame("1e400", "1"), frame("1e-400", "1"),
	}
	for _, raw := range invalid {
		sendFrame(raw, at)
		if len(queue) != 0 {
			t.Fatalf("admitted invalid frame %s", raw)
		}
	}
	next := at.Add(time.Minute)
	// At 12:33:59.999999999 the 12:35 minute is 60 s + 1 ns ahead.
	sendFrame(frame("101", fmt.Sprint(next.Unix())), at.Add(-time.Nanosecond))
	if len(queue) != 0 || subs.active["BTC/USD"].delivered {
		t.Fatal("quarantine consumed the first tick or advanced the inbox")
	}
	for i, stamp := range []time.Time{at, next, next.Add(59 * time.Second)} {
		receipt := at
		if i == 2 {
			// A 59.999 s minute lead passes even when the raw timestamp
			// is almost two minutes ahead of receipt.
			receipt = at.Add(time.Millisecond)
		}
		sendFrame(frame("99", fmt.Sprint(stamp.Unix())), receipt)
		tick := streamNext(t, queue)
		if tick.Gap != (i == 0) || !tick.Minute.Equal(stamp.Truncate(time.Minute)) || !tick.ReceivedAt.Equal(receipt) {
			t.Fatalf("unexpected tick at boundary: %+v", tick)
		}
		if i == 0 {
			sendFrame(frame("101", "9223372036854775807"), at)
			if len(queue) != 0 {
				t.Fatal("extreme timestamp advanced the inbox")
			}
		}
	}
	if invalidFrames.Load()-bad != uint64(len(invalid)) || futureFrames.Load()-future != 2 ||
		strings.Count(logs.String(), "level=WARN") != len(invalid)+2 || strings.Count(logs.String(), futureMinuteMessage) != 2 {
		t.Fatalf("invalid or quarantined frames not reported: %s", logs.String())
	}
}

func TestStreamUnconfirmedIntakeAndRestart(t *testing.T) {
	m := newMemory()
	w, connections := socketServer(t, m)
	ready := make(chan struct{}, 1)
	now := time.Now().UTC().Truncate(time.Microsecond)
	// Stop before the writer can retry. The first batch committed despite
	// the lost response. The second never reached durable storage.
	interrupted := func(prices ...int) {
		t.Helper()
		ticks := make(chan engine.LiveTick, len(prices))
		for _, price := range prices {
			ticks <- engine.LiveTick{ID: fmt.Sprint(price), Symbol: "BTC/USD", Price: float64(price),
				ReceivedAt: now, Minute: now.Truncate(time.Minute)}
		}
		close(ticks)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := w.appendBatches(ctx, ticks, ready); err == nil {
			t.Fatal("shutdown hid unconfirmed intake")
		}
	}
	m.loseReceipt = true
	interrupted(99, 101)
	if len(ready) == 0 {
		t.Fatal("lost response left the inbox asleep")
	}
	m.failAppend = make(chan struct{}, 1)
	interrupted(98)
	m.failAppend = nil
	startStream(t, w)
	verify(t, m, "BTC/USD", 99, false)
	if got := verify(t, m, "BTC/USD", 101, false, "one", "two"); got.ID != "101" || !got.ReceivedAt.Equal(now) {
		t.Fatalf("recovery changed receipt: %+v", got)
	}
	c := streamNext(t, connections)
	defer func() { _ = c.Close() }()
	expectCommand(t, c, "subscribe", "BTC/USD")
	writeFrames(t, c, btcOK, quoteFrame("BTC/USD", 104), quoteFrame("BTC/USD", 98), quoteFrame("BTC/USD", 103))
	verify(t, m, "BTC/USD", 104, true)
	verify(t, m, "BTC/USD", 98, false)
	verify(t, m, "BTC/USD", 103, false, "one", "two")
}

func TestStreamExchangeCrossing(t *testing.T) {
	for _, order := range []string{
		`{"symbol":"ABC","exchange":"X"},{"symbol":"ABC","exchange":"Y"}`,
		`{"symbol":"abc","exchange":"y"},{"symbol":"abc","exchange":"x"}`,
	} {
		m := newMemory()
		m.watch("ABC", "ABC:Y")
		w, incoming := socketServer(t, m)
		stop := startStream(t, w)
		c := streamNext(t, incoming)
		expectCommand(t, c, "subscribe", "ABC,ABC:Y")
		writeFrames(t, c,
			`{"event":"subscribe-status","status":"ok","success":[`+order+`]}`,
			`{"event":"price","symbol":"ABC","exchange":"X","price":99,"timestamp":1}`,
			quoteFrame("ABC", 103),
			`{"event":"price","symbol":"ABC","exchange":"Y","price":101,"timestamp":1}`,
			`{"event":"price","symbol":"ABC","exchange":"Z","price":102,"timestamp":1}`,
			`{"event":"price","symbol":"abc","exchange":"x","price":104,"timestamp":1}`)
		verify(t, m, "ABC", 99, true)
		verify(t, m, "ABC:Y", 101, true, "one")
		verify(t, m, "ABC", 104, false, "one", "two")
		stop()
		_ = c.Close()
	}
}

func TestStreamVenuePartialACK(t *testing.T) {
	const (
		x = `{"symbol":"ABC","exchange":"X"}`
		y = `{"symbol":"ABC","exchange":"Y"}`
	)
	for _, tc := range []struct{ first, missing, second, retry string }{
		{x, `{"symbol":"ABC:Y"}`, y, "ABC:Y"},
		{y, `{"symbol":"ABC"}`, x, "ABC"},
	} {
		now := time.Now()
		subs := newSubscriptions()
		names := []string{"ABC", "ABC:Y"}
		subs.nextChange(names, now)
		queue := make(chan engine.LiveTick, 8)
		send := func(raw string) {
			t.Helper()
			if !subs.accept(t.Context(), receivedFrame{data: []byte(raw), at: now}, queue) {
				t.Fatal("unexpected disconnect")
			}
		}
		bad := invalidFrames.Load()
		send(`{"event":"subscribe-status","status":"ok","success":[{"symbol":"ABC","exchange":"X","exchange":"Y"}]}`)
		if len(subs.pending) != 2 || len(subs.active) != 0 || invalidFrames.Load() != bad+1 {
			t.Fatal("duplicate key affected the pending request or was not counted")
		}
		send(`{"event":"subscribe-status","status":"warning","success":[` + tc.first + `],"fails":[` + tc.missing + `]}`)
		send(`{"event":"price","symbol":"ABC","exchange":"X","price":99,"timestamp":1}`)
		send(`{"event":"price","symbol":"ABC","exchange":"Y","price":101,"timestamp":1}`)
		if len(queue) != 1 {
			t.Fatalf("partial ACK produced %d ticks", len(queue))
		}
		first := <-queue
		if first.Symbol == tc.retry || !first.Gap {
			t.Fatalf("wrong first route: %+v", first)
		}
		now = now.Add(retrySubscription)
		if cmd := subs.nextChange(names, now); cmd.Action != subscribeAction || cmd.Params.Symbols != tc.retry {
			t.Fatalf("wrong retry for %s: %+v", tc.retry, cmd)
		}
		send(`{"event":"subscribe-status","status":"ok","success":[` + tc.second + `]}`)
		send(`{"event":"price","symbol":"ABC","exchange":"X","price":99,"timestamp":1}`)
		send(`{"event":"price","symbol":"ABC","exchange":"Y","price":101,"timestamp":1}`)
		if len(queue) != 2 {
			t.Fatalf("retry produced %d ticks", len(queue))
		}
		for _, name := range names {
			if tick := <-queue; tick.Symbol != name || tick.Gap != (name == tc.retry) {
				t.Fatalf("route or gap changed across retry: %+v", tick)
			}
		}
	}
}

func TestStreamAmbiguousAndMissingVenue(t *testing.T) {
	now := time.Now()
	subs := newSubscriptions()
	names := []string{"ABC", "EUR/USD"}
	subs.nextChange(names, now)
	queue := make(chan engine.LiveTick, 8)
	for _, raw := range []string{
		`{"event":"subscribe-status","status":"ok","success":[{"symbol":"ABC","exchange":"X"},{"symbol":"ABC","exchange":"Y"},{"symbol":"EUR/USD"}]}`,
		`{"event":"price","symbol":"ABC","exchange":"X","price":99,"timestamp":1}`,
		`{"event":"price","symbol":"ABC","exchange":"Y","price":101,"timestamp":1}`,
		quoteFrame("ABC", 102),
		`{"event":"price","symbol":"EUR/USD","exchange":"FOREX","price":99,"timestamp":1}`,
		`{"event":"price","symbol":"EUR/USD","exchange":"OTHER","price":101,"timestamp":1}`,
		quoteFrame("EUR/USD", 98),
	} {
		if !subs.accept(t.Context(), receivedFrame{data: []byte(raw), at: now}, queue) {
			t.Fatal("unexpected disconnect")
		}
	}
	if len(queue) != 2 {
		t.Fatalf("got %d ticks, want only the two unambiguous EUR/USD prices", len(queue))
	}
	first, second := <-queue, <-queue
	if first.Symbol != "EUR/USD" || first.Price != 99 || !first.Gap ||
		second.Symbol != "EUR/USD" || second.Price != 98 || second.Gap {
		t.Fatalf("venue selection or continuity lost: %+v %+v", first, second)
	}
	if cmd := subs.nextChange(names, now.Add(retrySubscription)); cmd.Action != subscribeAction || cmd.Params.Symbols != "ABC" {
		t.Fatalf("ambiguous ACK did not retry ABC: %+v", cmd)
	}
}

func TestStreamBindBareVenue(t *testing.T) {
	const (
		bare = `{"symbol":"ABC"}`
		y    = `{"symbol":"abc","exchange":"y"}`
		ok   = `{"event":"subscribe-status","status":"ok"}`
	)
	for _, tc := range []struct{ name, first, retry, second string }{
		{"bare first", bare, "ABC:Y", y},
		{"venue first", y, "ABC", bare},
		{"both", bare + "," + y, "", ""},
		{"reversed", y + "," + bare, "", ""},
		{"no list", "", "", ""},
	} {
		for _, order := range [][]string{{"X", "Y"}, {"Y", "X"}} {
			t.Run(tc.name+"/"+order[0], func(t *testing.T) {
				now := time.Now()
				subs := newSubscriptions()
				names := []string{"ABC", "ABC:Y"}
				subs.nextChange(names, now)
				queue := make(chan engine.LiveTick, 10)
				send := func(raw string) {
					t.Helper()
					if !subs.accept(t.Context(), receivedFrame{data: []byte(raw), at: now}, queue) {
						t.Fatal("unexpected disconnect")
					}
				}
				if tc.first == "" {
					send(ok)
				} else {
					send(`{"event":"subscribe-status","status":"ok","success":[` + tc.first + `]}`)
				}
				if tc.retry != "" {
					send(quoteFrame(tc.retry, 110))
					if len(queue) != 0 {
						t.Fatalf("routed an unconfirmed price for %s", tc.retry)
					}
					now = now.Add(retrySubscription)
					if cmd := subs.nextChange(names, now); cmd.Action != subscribeAction || cmd.Params.Symbols != tc.retry {
						t.Fatalf("wrong retry: %+v", cmd)
					}
					send(`{"event":"subscribe-status","status":"ok","success":[` + tc.second + `]}`)
				}
				for _, venue := range order {
					send(quoteFrame("ABC:"+venue, 99))
				}
				send(quoteFrame("ABC:Z", 105))
				send(quoteFrame("ABC", 106))
				send(`{"event":"price","symbol":"abc","exchange":"x","price":101,"timestamp":1}`)
				if len(queue) != 3 {
					t.Fatalf("got %d ticks, want X, Y and the next X", len(queue))
				}
				for _, venue := range order {
					want := map[string]string{"X": "ABC", "Y": "ABC:Y"}[venue]
					if tick := <-queue; tick.Symbol != want || tick.Price != 99 || !tick.Gap {
						t.Fatalf("wrong first tick for %s: %+v", venue, tick)
					}
				}
				if tick := <-queue; tick.Symbol != "ABC" || tick.Price != 101 || tick.Gap {
					t.Fatalf("lost bare continuity: %+v", tick)
				}
			})
		}
	}
}

func TestStreamBareRetryExcludesAllExplicitVenues(t *testing.T) {
	now := time.Now()
	subs := newSubscriptions()
	names := []string{"ABC", "ABC:Y", "ABC:Z"}
	subs.nextChange(names, now)
	y, z := instrument{Symbol: "ABC:Y"}, instrument{Symbol: "ABC", Exchange: "Z"}
	subs.acknowledge(quoteEvent{Event: subscribeStatus, Status: "warning", Success: []instrument{y, z}}, now)
	now = now.Add(retrySubscription)
	if cmd := subs.nextChange(names, now); cmd.Action != subscribeAction || cmd.Params.Symbols != "ABC" {
		t.Fatalf("wrong retry: %+v", cmd)
	}
	// The provider repeats the full active list in the retry response.
	subs.acknowledge(quoteEvent{Event: subscribeStatus, Status: statusOK, Success: []instrument{z, {Symbol: "ABC:X"}, y}}, now)
	if sub := subs.active["ABC"]; sub == nil || sub.Exchange != "X" {
		t.Fatalf("failed to bind the only remaining venue: %+v", sub)
	}
}

func TestStreamReservedSymbolAndFieldCase(t *testing.T) {
	now := time.Now()
	subs := newSubscriptions()
	subs.nextChange([]string{"eval"}, now)
	queue := make(chan engine.LiveTick, 16)
	send := func(raw string) {
		t.Helper()
		if !subs.accept(t.Context(), receivedFrame{data: []byte(raw), at: now}, queue) {
			t.Fatal("unexpected disconnect")
		}
	}
	for _, raw := range []string{
		`{"Event":"subscribe-status","status":"ok"}`,
		`{"event":"subscribe-status","Status":"ok"}`,
		`{"event":"subscribe-status","status":"ok","Success":[{"symbol":"eval"}]}`,
		`{"event":"subscribe-status","status":"ok","Fails":[]}`,
		`{"event":"subscribe-status","status":"ok","fails":[{"Symbol":"eval"}]}`,
		`{"event":"subscribe-status","status":"ok","success":[{"Symbol":"eval"}]}`,
		`{"event":"subscribe-status","status":"ok","success":[{"symbol":"eval","Exchange":"A"}]}`,
	} {
		send(raw)
		if len(subs.pending) != 1 || len(subs.active) != 0 {
			t.Fatalf("malformed ACK changed subscriptions: %s", raw)
		}
	}
	send(`{"event":"subscribe-status","status":"ok","success":[{"symbol":"eval","type":"Common Stock"}]}`)
	for _, raw := range []string{
		quoteFrame("eval:A", 101), quoteFrame("EVAL:A", 102), quoteFrame("eVaL:A", 103),
		`{"event":"price","symbol":"eval","timestamp":1,"price":99,"Price":101}`,
		`{"event":"price","symbol":"eval","timestamp":1,"PRICE":101}`,
		`{"event":"price","symbol":"eval","timestamp":1,"Pr\u0069ce":101,"price":99}`,
		`{"event":"price","symbol":"eval","Timestamp":1,"price":101}`,
		`{"event":"price","Symbol":"eval","timestamp":1,"price":101}`,
		`{"event":"price","symbol":"eval","Exchange":"A","timestamp":1,"price":101}`,
	} {
		send(raw)
		if len(queue) != 0 {
			t.Fatalf("malformed tick entered queue: %s", raw)
		}
	}
	send(`{"event":"price","symbol":"eval","exchange":"X","price":99,"timestamp":1,"volume":123,"metadata":{"Price":0}}`)
	if len(queue) != 1 || !(<-queue).Gap {
		t.Fatal("lost the ordinary eval symbol or its first gap")
	}
}
