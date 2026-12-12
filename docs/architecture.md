# Alert engine architecture

This document describes the target architecture. Record implemented levels
and their verification results in the project README.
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
Controllers translate HTTP requests and errors. Services own validation,
evaluation and transaction boundaries. Repositories own SQL. Workers handle
feeds, scheduling and retries. Keep network calls outside database transactions.

Inspect both operands throughout the tree at creation. Index active rules by
symbol in memory and share identical indicator calculations. Serialize creation
and deletion with that symbol's input order. A backlog must retain the rule
membership applicable at each receipt, including work pending at deletion.
Persist the activation boundaries and rebuild the index on restart.

## Input and recovery

Separate durable intake from processing and preserve per-symbol order. The
first storage option to benchmark is a PostgreSQL inbox. Its adoption depends
on measured throughput and latency and remains open.

1. Capture WebSocket receipt time before queueing. Assign a sequence per symbol.
   In the proposed benchmark, append observations to the inbox in short
   batches. Keep evaluation and REST requests off the reader. A committed
   append makes an input recoverable. A socket read alone offers no such guarantee.
2. Partition work by symbol. Process each symbol in order, allowing different
   symbols to run concurrently. While warming indicators, retain dependent work
   durably in receipt order. Unaffected rules can proceed. Use finalized REST
   candles only through each observation's evaluation position and merge overlaps
   with the stream once.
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
backpressure at capacity. If the connection cannot keep up, record the gap,
reconnect and recover what the provider can supply. No finite buffer can
absorb a sustained deficit. Never silently discard ticks.

**Unapproved alternative.** If measurements show PostgreSQL intake is the
bottleneck, a local segmented append-only journal could replace the inbox.
Use one durable intake path to avoid independent writes to both stores. Group
appends for `fsync`, recover only valid records and resume from PostgreSQL
consumer positions committed with state and alerts. Rotate segments and
delete only those fully covered by every required consumer's contiguous
watermark. Pending work pins segments. Disk pressure still requires
backpressure and may force a reconnect. Local disk loss can lose pending
input. This journal and specific RAM or disk history depths remain proposals.
Indicator initialization and required correction history still need provider
comparisons.

## Shared provider budget

Persist one engine-wide allowance of 610 credits per minute across restarts.
Coalesce identical requests, reuse fresh results and charge each outgoing
call, including warm-up and retries. On `429`, wait for the next minute.
A temporary failure preserves affected live state and delays catch-up.
A backtest with incomplete required inputs fails as a whole with `503`.
