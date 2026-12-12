package worker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-json-experiment/json/jsontext"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/internal/jsonnumber"
)

const (
	subscribeAction   = "subscribe"
	unsubscribeAction = "unsubscribe"
	subscribeStatus   = "subscribe-status"
	unsubscribeStatus = "unsubscribe-status"
	priceEvent        = "price"
	errorEvent        = "error"
	statusOK          = "ok"
	symbolSeparator   = ","
	exchangeSeparator = ":"
	ackTimeout        = 8 * time.Second
	retrySubscription = 10 * time.Second
	maxSymbolsBytes   = 150_000 // Worst-case JSON escaping expands each byte sixfold.
	maxMinuteLead     = 60 * time.Second

	futureMinuteMessage  = "quarantined future price socket minute"
	rejectedMessage      = "ignored invalid price socket frame"
	invalidSymbolMessage = "cannot represent symbol in price subscription"
	partialMessage       = "unconfirmed price subscriptions, retrying"
	confirmedMessage     = "price subscriptions confirmed"
	saturatedMessage     = "live intake queue full, slowing socket reads"
	intakeLostMessage    = "live intake stopped before tick was persisted"
	firstTickMessage     = "first price received on subscription"
	eventKey             = "event_id"
	receivedKey          = "received_at"
	minuteKey            = "provider_minute"
)

// Process-wide counters survive reconnects. Each warning carries the current
// total for its reason, without logging raw frames or provider errors.
var (
	invalidFrames atomic.Uint64
	futureFrames  atomic.Uint64
)

type instrument struct {
	Symbol   string `json:"symbol"`
	Exchange string `json:"exchange"`
}

type quoteEvent struct {
	instrument
	Event     string            `json:"event"`
	Status    string            `json:"status"`
	Success   []instrument      `json:"success"`
	Fails     []json.RawMessage `json:"fails"`
	Timestamp json.Number       `json:"timestamp"`
	Price     json.Number       `json:"price"`
}

// jsontext checks UTF-8 and duplicate decoded names, including in skipped
// metadata. Reject aliases before encoding/json can fold them into known
// fields. Only success and fails have nested instrument names.
func validFrameNames(data []byte) bool {
	d := jsontext.NewDecoder(bytes.NewReader(data))
	for {
		token, err := d.ReadToken()
		if err != nil {
			return false
		}
		if d.StackDepth() == 0 {
			return true
		}
		kind, n := d.StackIndex(d.StackDepth())
		if kind != '{' || n%2 == 0 {
			continue
		}
		name := token.String()
		fields := []string{"symbol", "exchange"}
		if d.StackDepth() == 1 {
			fields = []string{"symbol", "exchange", "event", "status", "success", "fails", "timestamp", "price"}
		}
		for _, field := range fields {
			if name != field && strings.EqualFold(name, field) {
				return false
			}
		}
		if (d.StackDepth() != 1 || name != "success" && name != "fails") && d.SkipValue() != nil {
			return false
		}
	}
}

type subscription struct {
	instrument
	name      string
	delivered bool
}

type subscriptions struct {
	active   map[string]*subscription
	routes   map[string][]*subscription
	explicit map[instrument]bool
	retry    map[string]time.Time
	action   string
	pending  []string
	sent     time.Time
}

func newSubscriptions() *subscriptions {
	return &subscriptions{
		active:   make(map[string]*subscription),
		explicit: make(map[instrument]bool),
		retry:    make(map[string]time.Time),
	}
}

func (s *subscriptions) expired(now time.Time) bool {
	return len(s.pending) > 0 && now.Sub(s.sent) >= ackTimeout
}

// Only one command can be outstanding because status frames have no request
// IDs. Send at most one change per refresh, below the 100/minute limit.
func (s *subscriptions) nextChange(symbols []string, now time.Time) command {
	if len(s.pending) > 0 {
		return command{}
	}
	// Reserve requested venues even while their ACK or retry is outstanding.
	clear(s.explicit)
	for _, name := range symbols {
		if strings.Contains(name, exchangeSeparator) {
			s.explicit[instrument{Symbol: name}.normalized()] = true
		}
	}
	for name := range s.retry {
		if _, found := slices.BinarySearch(symbols, name); !found {
			delete(s.retry, name)
		}
	}
	action := unsubscribeAction
	var names []string
	for name := range s.active {
		if _, found := slices.BinarySearch(symbols, name); !found {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		action = subscribeAction
		for _, name := range symbols {
			if _, ok := s.active[name]; !ok && !now.Before(s.retry[name]) {
				names = append(names, name)
			}
		}
	} else {
		slices.Sort(names)
	}
	// Reserve room for JSON overhead and escaping under the provider's 1 MB cap.
	size := 0
	for _, name := range names {
		size += len(name) + 1
		if size > maxSymbolsBytes {
			break
		}
		s.pending = append(s.pending, name)
	}
	if len(s.pending) == 0 {
		return command{}
	}
	s.action, s.sent = action, now
	return command{Action: action, Params: &parameters{Symbols: strings.Join(s.pending, symbolSeparator)}}
}

// The provider can return the venue separately or as a symbol suffix.
func (i instrument) normalized() instrument {
	raw := strings.ToUpper(i.Symbol)
	if strings.HasPrefix(raw, evalPrefix) {
		return instrument{}
	}
	symbol, suffix, qualified := strings.Cut(raw, exchangeSeparator)
	exchange := strings.ToUpper(i.Exchange)
	if qualified {
		if suffix == "" || (exchange != "" && exchange != suffix) {
			return instrument{}
		}
		exchange = suffix
	}
	return instrument{Symbol: symbol, Exchange: exchange}
}

// Reserve exact venue matches first. A bare name can use only a unique
// remaining instrument, independent of ACK order. In particular a partial
// success for ABC:Y alone must not also confirm ABC.
func (s *subscriptions) confirmations(event quoteEvent) map[string]instrument {
	confirmed := make(map[string]instrument)
	venues := make(map[instrument]bool)
	for _, ticker := range event.Success {
		if key := ticker.normalized(); key.Symbol != "" {
			venues[key] = true
		}
	}
	all := event.Status == statusOK && len(event.Success) == 0 && len(event.Fails) == 0
	for _, name := range s.pending {
		key := instrument{Symbol: name}.normalized()
		if key.Symbol != "" && (all || key.Exchange != "" && venues[key]) {
			confirmed[strings.ToUpper(name)] = key
		}
	}
	remaining := make(map[string][]instrument)
	for key := range venues {
		if !s.explicit[key] {
			remaining[key.Symbol] = append(remaining[key.Symbol], key)
		}
	}
	for symbol, candidates := range remaining {
		if len(candidates) == 1 {
			confirmed[symbol] = candidates[0]
		}
	}
	return confirmed
}

func (s *subscriptions) acknowledge(event quoteEvent, now time.Time) bool {
	if len(s.pending) == 0 {
		return true
	}
	if s.action == unsubscribeAction {
		if event.Event != unsubscribeStatus {
			return true
		}
		if event.Status != statusOK || len(event.Fails) > 0 {
			return false
		}
		for _, name := range s.pending {
			delete(s.active, name)
		}
	} else {
		if event.Event != subscribeStatus {
			return true
		}
		confirmed := s.confirmations(event)
		failed := 0
		for _, name := range s.pending {
			if ticker, ok := confirmed[strings.ToUpper(name)]; ok {
				s.active[name] = &subscription{instrument: ticker, name: name}
				delete(s.retry, name)
			} else {
				s.retry[name] = now.Add(retrySubscription)
				failed++
			}
		}
		if failed > 0 {
			slog.Warn(partialMessage, countKey, failed)
		}
	}
	s.pending = nil
	s.routes = make(map[string][]*subscription)
	for _, sub := range s.active {
		s.routes[sub.Symbol] = append(s.routes[sub.Symbol], sub)
	}
	slog.Info(confirmedMessage, countKey, len(s.active))
	return true
}

// A venue-less price is safe only for a lone bare subscription. Otherwise
// pin the bare route to the first non-reserved venue for this connection.
// Active routes still own their venues until an unsubscribe is acknowledged.
func (s *subscriptions) matches(sub *subscription, key instrument, routes []*subscription) bool {
	if key.Exchange == "" {
		return len(routes) == 1 && !strings.Contains(sub.name, exchangeSeparator)
	}
	if sub.Exchange != "" {
		return sub.Exchange == key.Exchange
	}
	if s.explicit[key] || slices.ContainsFunc(routes, func(other *subscription) bool {
		return other.Exchange == key.Exchange && strings.Contains(other.name, exchangeSeparator)
	}) {
		return false
	}
	sub.Exchange = key.Exchange
	return true
}

func (s *subscriptions) accept(ctx context.Context, frame receivedFrame, ticks chan<- engine.LiveTick) bool {
	var event quoteEvent
	if !validFrameNames(frame.data) || json.Unmarshal(frame.data, &event) != nil || strings.TrimSpace(event.Event) == "" {
		slog.Warn(rejectedMessage, countKey, invalidFrames.Add(1))
		return true
	}
	at := frame.at
	switch event.Event {
	case subscribeStatus, unsubscribeStatus:
		return s.acknowledge(event, at)
	case errorEvent:
		return false
	case priceEvent:
		// Only confirmed subscriptions on this connection can feed the inbox.
	default:
		return true
	}
	timestamp, err := event.Timestamp.Int64()
	price, valid := jsonnumber.Float64(event.Price.String())
	key := event.normalized()
	if err != nil || timestamp <= 0 || !valid || strings.TrimSpace(key.Symbol) == "" {
		slog.Warn(rejectedMessage, countKey, invalidFrames.Add(1))
		return true
	}
	// Compare the start of the provider minute, never the raw tick or
	// dequeue time. Stay in Unix seconds until even extreme inputs are safe
	// to convert. Quarantined frames cannot advance the durable high-water.
	minuteStart := timestamp - timestamp%60
	if minuteStart > at.Add(maxMinuteLead).Unix() {
		slog.Warn(futureMinuteMessage, countKey, futureFrames.Add(1), receivedKey, at, minuteKey, minuteStart)
		return true
	}
	minute := time.Unix(minuteStart, 0).UTC()
	routes := s.routes[key.Symbol]
	for _, sub := range routes {
		if !s.matches(sub, key, routes) {
			continue
		}
		tick := engine.LiveTick{
			ID: rand.Text(), Symbol: sub.name, Price: price, Minute: minute,
			ReceivedAt: at, Revision: frame.revision, Gap: !sub.delivered,
		}
		select {
		case ticks <- tick:
		default:
			slog.Warn(saturatedMessage, countKey, len(ticks))
			select {
			case ticks <- tick:
			case <-ctx.Done():
				slog.Error(intakeLostMessage)
				return false
			}
		}
		if tick.Gap {
			slog.Info(firstTickMessage, eventKey, tick.ID, receivedKey, at, minuteKey, minute)
		}
		sub.delivered = true
	}
	return true
}
