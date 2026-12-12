// Package worker runs the engine's background jobs.
package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/soulgarden/twelvedata-hackathon/app/engine"
	"github.com/soulgarden/twelvedata-hackathon/app/engine/service"
)

const (
	priceEndpoint = "wss://ws.twelvedata.com/v1/quotes/price"
	queueCapacity = 4096
	batchSize     = 128
	batchWindow   = 5 * time.Millisecond
	flushTimeout  = 5 * time.Second
	storeTimeout  = 5 * time.Second
	storageRetry  = 250 * time.Millisecond

	appendRetryMessage   = "live intake failed, retrying the same batch"
	appendFailureMessage = "live intake stopped with unconfirmed ticks"
	processRetryMessage  = "live evaluation failed, retrying the durable inbox"
	countKey             = "count"
)

// StreamStore keeps ordered ingress independent of rule processing.
type StreamStore interface {
	// LiveRevision is an in-memory load on the socket read path.
	LiveRevision() int64
	ActiveRules(context.Context) ([]engine.ScheduledRule, error)
	AppendLive(context.Context, []engine.LiveTick) error
	ProcessLive(context.Context, int, func(engine.LiveTick, *engine.StreamState, func(engine.Alert) error) error) (int, error)
}

type Stream struct {
	store                              StreamStore
	service                            *service.Service
	apiKey, endpoint                   string
	refresh, heartbeat, timeout, retry time.Duration
}

func NewStream(store StreamStore, svc *service.Service, apiKey string) *Stream {
	return NewStreamAt(store, svc, apiKey, priceEndpoint)
}

// NewStreamAt allows integration tests to use a local WebSocket server.
// The endpoint is a trusted process setting, never a rule parameter.
func NewStreamAt(store StreamStore, svc *service.Service, apiKey, endpoint string) *Stream {
	return &Stream{
		store: store, service: svc, apiKey: apiKey, endpoint: endpoint,
		refresh: time.Second, heartbeat: 10 * time.Second, timeout: 25 * time.Second, retry: time.Second,
	}
}

// Run resumes pending inputs immediately, even when live intake is disabled.
// On shutdown, give ticks already accepted by the reader time to reach disk.
// Committed but unevaluated batches are recovered on the next launch.
func (w *Stream) Run(ctx context.Context) error {
	ready := make(chan struct{}, 1)
	var jobs sync.WaitGroup
	jobs.Go(func() { w.consume(ctx, ready) })
	defer jobs.Wait()
	if w.apiKey == "" {
		<-ctx.Done()
		return nil
	}
	flush, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	ticks := make(chan engine.LiveTick, queueCapacity)
	jobs.Go(func() {
		defer close(ticks)
		w.feed(ctx, flush, ticks)
	})
	done := make(chan error, 1)
	jobs.Go(func() { done <- w.appendBatches(flush, ticks, ready) })
	<-ctx.Done()
	timer := time.AfterFunc(flushTimeout, cancel)
	defer timer.Stop()
	return <-done
}

// A single writer retains the original event IDs through ambiguous commits.
// A full queue propagates backpressure all the way to the socket.
func (w *Stream) appendBatches(ctx context.Context, ticks <-chan engine.LiveTick, ready chan<- struct{}) error {
	batch := make([]engine.LiveTick, 0, batchSize)
	for first := range ticks {
		batch = append(batch[:0], first)
		timer := time.NewTimer(batchWindow)
	collect:
		for len(batch) < batchSize {
			select {
			case tick, ok := <-ticks:
				if !ok {
					break collect
				}
				batch = append(batch, tick)
			case <-timer.C:
				break collect
			}
		}
		timer.Stop()
		for {
			attempt, cancel := context.WithTimeout(ctx, storeTimeout)
			err := w.store.AppendLive(attempt, batch)
			cancel()
			// A lost response can hide a committed batch. Let the consumer
			// check the durable inbox even while the writer retries its IDs.
			select {
			case ready <- struct{}{}:
			default:
			}
			if err == nil {
				break
			}
			slog.Warn(appendRetryMessage, countKey, len(batch))
			if !streamWait(ctx, storageRetry) {
				slog.Error(appendFailureMessage, countKey, len(batch)+len(ticks))
				return errors.New(appendFailureMessage)
			}
		}
	}
	return nil
}

func (w *Stream) consume(ctx context.Context, ready <-chan struct{}) {
	for ctx.Err() == nil {
		n, err := w.store.ProcessLive(ctx, batchSize, w.service.LiveBatch(ctx))
		if err != nil {
			if ctx.Err() == nil {
				slog.Warn(processRetryMessage)
				streamWait(ctx, storageRetry)
			}
			continue
		}
		if n < batchSize {
			select {
			case <-ready:
			case <-ctx.Done():
				return
			}
		}
	}
}

func streamWait(ctx context.Context, delay time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(delay):
		return true
	}
}
