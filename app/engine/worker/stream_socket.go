package worker

import (
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
)

const (
	keyQuery     = "?apikey="
	dialTimeout  = 5 * time.Second
	writeTimeout = 3 * time.Second
	maxBackoff   = 8 * time.Second
	frameLimit   = 1 << 20

	evalPrefix         = "EVAL:"
	heartbeatAction    = "heartbeat"
	selectRulesMessage = "cannot refresh live subscriptions"
	reconnectMessage   = "price socket interrupted, continuity lost"
	refusedMessage     = "price socket credentials refused, live intake disabled"
	retryKey           = "retry_in"
	symbolsKey         = "symbols"
)

func (w *Stream) symbols(ctx context.Context) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	rules, err := w.store.ActiveRules(ctx)
	if err != nil {
		return nil, err
	}
	names, err := w.service.LiveSymbols(rules)
	if err != nil {
		return nil, err
	}
	// A comma would turn a user-supplied symbol into multiple subscriptions.
	return slices.DeleteFunc(names, func(name string) bool {
		if len(name) >= len(evalPrefix) && strings.EqualFold(name[:len(evalPrefix)], evalPrefix) {
			return true
		}
		if strings.Contains(name, symbolSeparator) || strings.TrimSpace(name) != name || len(name)+1 > maxSymbolsBytes {
			slog.Warn(invalidSymbolMessage)
			return true
		}
		return false
	}), nil
}

// Refresh outside the read loop. An unavailable store must not clear
// successful subscriptions or prevent heartbeat responses.
func (w *Stream) watch(ctx context.Context, updates chan<- []string) {
	ticker := time.NewTicker(w.refresh)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			symbols, err := w.symbols(ctx)
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn(selectRulesMessage)
				}
				continue
			}
			select {
			case updates <- symbols:
			case <-ctx.Done():
				return
			}
		}
	}
}

func (w *Stream) feed(ctx, flush context.Context, ticks chan<- engine.LiveTick) {
	delay := w.retry
	dialer := websocket.Dialer{HandshakeTimeout: dialTimeout}
	for ctx.Err() == nil {
		symbols, err := w.symbols(ctx)
		if err != nil || len(symbols) == 0 {
			if err != nil && ctx.Err() == nil {
				slog.Warn(selectRulesMessage)
			}
			streamWait(ctx, w.refresh)
			continue
		}
		// Neither the URL nor transport/provider errors may appear in logs.
		conn, resp, err := dialer.DialContext(ctx, w.endpoint+keyQuery+url.QueryEscape(w.apiKey), nil)
		if err == nil {
			started := time.Now()
			idle := w.session(ctx, flush, conn, symbols, ticks)
			if idle || time.Since(started) >= w.timeout {
				delay = w.retry
			}
			if idle {
				continue
			}
		} else if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			slog.Error(refusedMessage)
			return
		}
		if ctx.Err() != nil {
			return
		}
		slog.Warn(reconnectMessage, symbolsKey, len(symbols), retryKey, delay)
		streamWait(ctx, delay)
		delay = min(delay*2, maxBackoff)
	}
}

type receivedFrame struct {
	data     []byte
	at       time.Time
	revision int64
}

// Capture the receipt and rule revision before decoding and queueing. Ping
// and pong keep a quiet market distinct from a broken connection.
func (w *Stream) read(ctx context.Context, conn *websocket.Conn, frames chan<- receivedFrame) {
	defer close(frames)
	conn.SetReadLimit(frameLimit)
	setDeadline := func(string) error {
		return conn.SetReadDeadline(time.Now().Add(w.timeout))
	}
	conn.SetPongHandler(setDeadline)
	for ctx.Err() == nil && setDeadline("") == nil {
		_, data, err := conn.ReadMessage()
		at := time.Now().UTC().Truncate(time.Microsecond)
		if err != nil {
			return
		}
		revision := w.store.LiveRevision()
		frames <- receivedFrame{data: data, at: at, revision: revision}
	}
}

// One session owns all subscription changes and socket writes. Join its
// reader before reconnecting so an old connection cannot deliver late ticks.
// Returning true means the last watcher left and no reconnect is needed.
func (w *Stream) session(ctx, flush context.Context, conn *websocket.Conn, symbols []string, ticks chan<- engine.LiveTick) bool {
	ctx, cancel := context.WithCancel(ctx)
	subs := newSubscriptions()
	updates := make(chan []string)
	frames := make(chan receivedFrame)
	var jobs sync.WaitGroup
	jobs.Go(func() { w.read(ctx, conn, frames) })
	jobs.Go(func() { w.watch(ctx, updates) })
	defer func() {
		cancel()
		_ = conn.Close()
		// The reader can have one completed read waiting to hand off.
		// Persist that final price even if cancellation won the select.
		for frame := range frames {
			subs.accept(flush, frame, ticks)
		}
		jobs.Wait()
	}()

	heartbeat := time.NewTicker(w.heartbeat)
	defer heartbeat.Stop()
	if !subs.update(conn, symbols, time.Now()) {
		return false
	}
	for {
		select {
		case <-ctx.Done():
			return false
		case wanted := <-updates:
			if !subs.update(conn, wanted, time.Now()) {
				return false
			}
			if len(wanted) == 0 {
				return true
			}
		case <-heartbeat.C:
			if subs.expired(time.Now()) || !send(conn, command{Action: heartbeatAction}) ||
				conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)) != nil {
				return false
			}
		case frame, ok := <-frames:
			if !ok || !subs.accept(flush, frame, ticks) {
				return false
			}
		}
	}
}

type command struct {
	Action string      `json:"action"`
	Params *parameters `json:"params,omitempty"`
}

type parameters struct {
	Symbols string `json:"symbols"`
}

func send(conn *websocket.Conn, c command) bool {
	return conn.SetWriteDeadline(time.Now().Add(writeTimeout)) == nil && conn.WriteJSON(c) == nil
}

func (s *subscriptions) update(conn *websocket.Conn, symbols []string, now time.Time) bool {
	if s.expired(now) {
		return false
	}
	change := s.nextChange(symbols, now)
	return change.Action == "" || send(conn, change)
}
