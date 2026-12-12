# Alert engine architecture

This document describes the target architecture. Record implemented levels
and their verification results in the [project README](../README.md).
See the [HTTP contract](../api/openapi.yaml), [evaluation semantics](engine-semantics.md)
and [test matrix](engine-test-matrix.md) for details.

The first stage targets PostgreSQL rule creation, listing and deletion, alert
listing, and controlled `EVAL:` ticks for conditions using prices and constants.
HTTP defaults to `127.0.0.1:18080`. This stage alone demonstrates no external
data integration or completed competition level.

## Process and ownership

Run one Go process with PostgreSQL via `pgxpool`. Locally, `make run` invokes
`go run . serve`. Keep `main.go` thin. The Cobra command composes dependencies,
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

Inspect both operands throughout the tree at creation. Index active rules by
symbol in memory and share identical indicator calculations. Serialize creation
and deletion with that symbol's input order. Receipt determines membership.
Finish work received before deletion even when processed later. Exclude
subsequent observations.
Persist the activation boundaries and rebuild the index on restart.

## Input and recovery

WebSocket intake is planned. Separate durable intake from per-symbol processing.
Start with batched PostgreSQL inbox writes and measure throughput and latency
under load. Keep hot state in RAM and history and recovery checkpoints on disk.

1. Capture WebSocket receipt time before queueing. Assign a sequence per symbol.
   Append observations to the inbox in batches. Keep evaluation and REST
   requests off the reader. A committed
   append makes an input recoverable. A socket read alone offers no such guarantee.
2. Partition work by symbol. Process each symbol in order, allowing different
   symbols to run concurrently. While warming indicators, retain dependent work
   durably in receipt order. Unaffected rules can proceed. Use finalized REST
   candles only through each observation's evaluation position and merge overlaps
   with the stream once. Only the active connection and subscription generation
   may admit new events. Ignore stale callbacks after reconnect or resubscription
   while retaining work already accepted.
3. Feed WebSocket and injected observations through the same candle, indicator,
   comparison and firing logic. Daily checks and private backtests use the same
   evaluator. Keep previous operand pairs and the whole condition's armed state
   per rule and symbol. Seed a new rule with the preceding pair whenever
   reliable history exists. With continuity, 99 before creation and 101 on
   the next tick fire a price crossing above 100. Creation itself leaves the
   rule armed and produces no historical alert.
4. Commit new alerts, state and processed positions together in PostgreSQL.
   Key firings by rule, symbol and logical event identity. Keep original IDs,
   times and operand snapshots. Publish in-memory changes only after commit.
   Track progress separately for independently advancing consumers. Reclaim
   inputs only through the contiguous committed prefix of every consumer that
   needs them. A pending observation holds that boundary even if later work
   has committed.
5. On restart restore subscriptions promptly, then resume pending work from
   committed positions. Restore open candles, indicator state or equivalent
   history, correction boundaries and previous pairs before dependent checks.
   Target stream recovery within 30 seconds. Mark any unproven continuity as
   a gap. REST can repair closed candles, but cannot recover unseen tick order.
   If a candle open at disconnect closed during the outage, apply its recovered
   close exactly once before replaying buffered ticks. A stale REST response
   must never undo a newer correction.

For daily rules, evaluate a confirmed session close without waiting for the
next daily row. A weekend or holiday can delay that row.

For `POST /eval/ticks`, acquire affected symbols in stable order, validate against
committed timestamps and process the array in order. Equal timestamps remain
distinct. Commit every symbol's results in **one transaction** before returning
`200`. Alerts must be readable immediately. A retry after a lost response may
represent additional ticks. Consider optional `Idempotency-Key` support only
at the end if time remains.

## Overload and storage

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
and resume from PostgreSQL
consumer positions committed with state and alerts. Rotate segments and
delete only those fully covered by every required consumer's contiguous
watermark. Pending work pins segments. Disk pressure still requires
backpressure and may force a reconnect. Local disk loss can lose pending
input. Queue sizes, batch sizes, checkpoint frequency and RAM and disk
history depths remain undecided. No WebSocket intake benchmark has run.
Indicator initialization and correction history need provider comparisons.

## Shared provider budget

Persist one engine-wide allowance of 610 credits per minute across restarts.
Coalesce identical requests, reuse fresh results and charge each outgoing
call, including warm-up and retries. On `429`, wait for the next minute.
A temporary failure preserves affected live state and delays catch-up.
A backtest with incomplete required inputs fails as a whole with `503`.
