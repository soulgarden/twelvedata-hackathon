# Alert engine architecture

The L1–L3 implementation covers daily REST evaluation and replay, price-only
WebSocket and injected ticks, and PostgreSQL recovery. HTTP defaults to
`127.0.0.1:18080`. See the [README](../README.md) for verification results,
the [HTTP contract](../api/openapi.yaml), [semantics](engine-semantics.md)
and [test matrix](engine-test-matrix.md) for intended behavior.

## Process and ownership

Run one active Go process per PostgreSQL database via `pgxpool`. Locally, `make run` builds
a temporary binary without provider credentials and starts it with `serve`.
Keep `main.go` thin. The Cobra command composes dependencies,
starts HTTP and workers, and coordinates shutdown. Use `gin.New()` with explicit
middleware and `log/slog`. Never log credentials or provider request URLs.

Add packages under `app/<domain>` as needed. Generate strict Gin bindings and
types from OpenAPI 3.0.3 with `oapi-codegen` in `app/engine/controller/api`.
Make generates ignored Go bindings from the tracked contract and generator
configuration. On a fresh clone run `make generate` before direct Go commands.
Controllers check request envelopes with `kin-openapi` and map errors to HTTP.
Services use `go-playground/validator/v10` for domain parameters and custom
checks for rule semantics. Repositories embed separate `.sql` files with
`//go:embed`. Workers handle feeds, scheduling and retries. Keep network
calls outside database transactions.

**Rule versioning.** The [store](../app/engine/repository/store.go) publishes
a new live rule revision after creation or deletion commits. The
[socket reader](../app/engine/worker/stream_socket.go) captures that revision
when it reads a frame. The inbox persists it with the input so processing
and recovery use the same rule set. Deletion preserves earlier work. New rules see only
later frames.

## Daily evaluation

Validate indicators on either side against the [catalog](../app/engine/service/catalog.go)
at creation without a REST call. The 102 daily methods define allowed calculation
parameters and ordered lines. Resolve `output` locally, including an explicit
sole line. Keep server controls separate from supplied calculation parameters.

Align closed candles and indicator rows by trading date. Count pre-window
history toward readiness. SMA(N) needs N closes and RSI(N) needs N+1.
A genuine zero is valid. A confirmed missing, unready, undefined or
unrepresentable input makes only its comparison false and breaks its crossing
history. Keep its path as `null` in a firing snapshot. A required source
failure blocks the rule and symbol even under `any`. Preserve live state
and fail incomplete replays with `503`. Evaluate a confirmed session close
without waiting for the next daily row.

## Input and recovery

1. Capture WebSocket receipt time before queueing. Quarantine frames whose
   provider minute starts more than 60 seconds after receipt. Warn and count
   each without advancing any market or rule state. Exactly 60 seconds is
   allowed. This check never applies to injected ticks.
2. A single writer batches inputs into the PostgreSQL inbox in receipt order,
   reusing event IDs on retries. Inputs become durable at commit. A crash
   can lose frames still in memory.
3. A consumer reads a contiguous pending prefix. A valid WebSocket price is
   a correction if and only if its minute precedes that symbol's greatest
   accepted WebSocket minute. With no prior minute or on equality, process
   an ordinary tick. REST and wall time never move this boundary. Record corrections
   without evaluating price rules. Ordinary ticks share the injected price
   evaluator. Commit processed positions, the minute boundary, last price,
   gap status, latches and alerts together.
4. On restart drain pending inputs even without a provider key. With a key,
   restore subscriptions concurrently. Restore the WebSocket boundary without
   assuming continuity. If continuity is uncertain, preserve latches and seed a new
   crossing pair on the first ordinary tick. Target recovery within 30 seconds.

For `POST /eval/ticks`, acquire affected symbols in stable order, validate against
committed timestamps and process the array in order. Equal timestamps remain
distinct. Commit every symbol's results in **one transaction** before returning
`200`. Alerts must be readable immediately. A retry after a lost response may
represent additional ticks. Consider optional `Idempotency-Key` support only
at the end if time remains.

## L4 and L5 targets

For L4, warm and repair candle history from REST. Merge it with buffered
WebSocket inputs in receipt order. Exclude current and future candles at each
position. Apply each finalized close once. A snapshot requested at t0 and
received at t2 cannot undo a newer correction at t1. Recompute affected
candles, indicators and previous pairs before dependent checks. Restore
their state or replay history before resuming. Keep independent rules running.
Ignore stale connection and subscription callbacks. Retain accepted inputs.

For L5, index rules by symbol in RAM, share calculations and partition work
by symbol. Track progress per consumer. Reclaim only the contiguous prefix
committed by every required consumer. Pending work pins its inputs.

### Overload and storage

Bound in-memory queues and batches. Measure queue depth, oldest pending age,
intake and processing rates, commit latency, disk headroom, gaps, reconnects
and WebSocket receipt-to-detection latency including queueing. Alert before
the backlog exhausts disk or latency exceeds the one-second target. Apply
backpressure at capacity. Slowing intake cannot pause the provider. Keep a
busy symbol or a REST `429` from blocking the shared WebSocket reader.
If continuity is lost, mark a gap for every affected symbol, including all
subscriptions on a lost connection when the scope is uncertain. Reconnect
and recover what the provider can supply. No finite buffer can absorb a
sustained deficit. Never silently discard ticks.

**Fallback.** Only if measurements identify PostgreSQL intake as the
bottleneck, replace the inbox with one local segmented append-only journal.
Never write an input to both stores. Group appends for `fsync` and treat
them as durable only after it succeeds. Recover valid records from the journal
and resume from PostgreSQL consumer positions committed with state and
alerts. Rotate segments and
delete only those fully covered by every required consumer's contiguous
watermark. Pending work pins segments. Disk pressure still requires
backpressure and may force a reconnect. Local disk loss can lose pending
input. Tune queue and batch sizes, checkpoint frequency and history depth
from measurements. Intake throughput under load remains unverified.
Indicator initialization and correction history need provider comparisons.

## Shared provider budget

Persist one engine-wide allowance of 610 credits per minute across restarts.
Coalesce identical requests, reuse fresh results and charge each outgoing
call, including warm-up and retries. On `429`, wait for the next minute.
