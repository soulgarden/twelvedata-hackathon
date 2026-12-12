# Alert engine architecture

[Guide](../README.md) · [Previous: Rule behavior](engine-semantics.md) · [Next: Verification](verification.md)

[First alert](#the-first-alert) · [WebSocket](#process-and-ownership) · [Recovery](#input-and-recovery) · [Daily data](#daily-evaluation) · [Credits](#shared-provider-budget) · [L4 and L5](#l4-and-l5-targets)

## The first alert

In the [guide's example](../README.md#trigger-a-crossing), the engine sees 99
before anyone creates a rule. The first price the new rule sees is 101.
The crossing works because the last price belongs to the symbol, while the
flag that records a match belongs to one rule on that symbol.

1. **Save 99.** [`SubmitTicks`](../app/engine/controller/server.go) passes
   the tick dated `2026-12-12T15:00:00.120Z` to
   [`Submit`](../app/engine/service/stream.go).
   [`Store.Process`](../app/engine/repository/stream.go) locks the symbol
   and loads its last tick and active rules. Both are empty for this fresh
   `EVAL:` symbol. Even with no rules to visit, `applyTick` sets `Last` and
   appends the observation. The transaction writes the tick to
   `engine_eval_ticks` and [saves 99](../app/engine/repository/queries/save_ticks.sql)
   in `engine_last_ticks`.
2. **Create `price crosses_above 100`.** [`Create`](../app/engine/service/service.go)
   validates the condition. The [store](../app/engine/repository/store.go)
   takes the same symbol lock and [inserts](../app/engine/repository/queries/create_rule.sql)
   the user's definition into `engine_rules` and its membership into
   `engine_rule_symbols`. The new row starts armed (`latched=false`).
   Creation leaves 99 in place and emits nothing.
3. **Evaluate 101.** The next transaction [loads 99](../app/engine/repository/queries/load_ticks.sql)
   and [looks up rules](../app/engine/repository/queries/load_rules.sql)
   by the batch's symbols. `prepare` compiles each distinct condition once
   per batch. For this symbol, `applyTick` gives
   [`match`](../app/engine/service/evaluate.go) the previous and current
   observations. They resolve to `(99, 100)` and `(101, 100)`. Both
   `99 <= 100` and `101 > 100` hold. The flag is false, so `applyTick`
   emits one alert and sets the flag to true.
4. **Read the alert.** The transaction commits the tick, last price, flag
   and `engine_alerts` row before the HTTP response. The
   [user's alert query](../app/engine/repository/queries/list_alerts.sql)
   can read it immediately. The tick supplies
   `triggered_at=2026-12-12T15:00:00.480Z`. The engine records `detected_at`
   when it finds the match. The snapshot is
   `{"condition.left":101,"condition.right":100}`.

The [schema](../app/engine/repository/schema.sql) indexes memberships by
symbol. Each tick visits only its symbol's rules. Each flag records the
whole condition. The [flag update](../app/engine/repository/queries/save_latches.sql)
also saves a change back to false when the rule rearms. Deleting a rule
leaves its alerts intact.

## Process and ownership

One active engine uses one PostgreSQL database. For real symbols,
[`LiveSymbols`](../app/engine/service/live.go) combines subscriptions across
users. A WebSocket price joins the same `applyTick` path at step 3, after
the engine has stored the frame's price and selected the rules that owned
it at receipt.

When a rule with a real symbol is created or deleted, the store publishes
the new revision after commit. The [socket reader](../app/engine/worker/stream_socket.go)
captures that revision and UTC receipt time before decoding or queueing.
The [consumer](../app/engine/repository/live.go) checks the revision on
each input, even within a batch. A rule created while a frame waits cannot
see it. A rule retired while it waits can still fire for that frame.
Receipt time supplies `triggered_at`. The provider minute determines
whether the price corrects an earlier minute.

## Input and recovery

**Injected ticks.** One transaction covers every symbol in a nonempty
batch. [Ordered locks](../app/engine/repository/queries/lock_symbols.sql)
serialize overlapping batches and rule changes. `Submit` checks each
timestamp against the last committed tick and earlier ticks for that symbol
before evaluation. Equal times remain distinct in array order. A regression
returns `400` and leaves every symbol unchanged. A lost response can lead
to repeat input on retry. [Keyed retries](engine-decisions.md#load-and-conditional-choices)
remain optional after planned work.

**WebSocket prices.** Intake and evaluation commit separately.

1. The [subscription handler](../app/engine/worker/stream_subscriptions.go)
   routes prices for confirmed subscriptions. It skips malformed frames
   and quarantines prices whose provider minute starts **more than 60
   seconds** after receipt. Each rejection produces a warning and increments
   a counter without advancing state. Exactly 60 seconds passes. This
   check applies only to WebSocket prices.
2. A single [writer](../app/engine/worker/stream.go)
   [appends batches](../app/engine/repository/queries/append_live.sql)
   in receipt order to `engine_live_ticks`. Each row includes an event ID,
   symbol, price, receipt time, provider minute, gap flag and rule revision.
   Retrying the same IDs after an uncertain commit cannot insert them twice.
   A crash can lose frames still in memory. Upstream replay is not guaranteed.
3. [`ProcessLive`](../app/engine/repository/live.go) locks the
   [oldest pending rows](../app/engine/repository/queries/pending_live.sql)
   in sequence order. A minute earlier than this symbol's greatest accepted
   WebSocket minute marks a correction. The first minute and equal or later
   minutes are ordinary. Other symbols, REST and wall time cannot advance
   this boundary. Corrections advance the cursor without changing the last
   price or evaluating rules. Ordinary prices reach `LiveBatch` and `applyTick`.
4. The consumer [marks the rows](../app/engine/repository/queries/save_live.sql)
   ordinary or corrected and saves the cursor, minute, last tick and gap
   flag in `engine_last_ticks`. It commits these changes, rule flags and
   alerts together. Rollback leaves the entire batch pending. The
   [inbox index](../app/engine/repository/live_schema.sql) covers rows
   where `is_correction` is still null.

On restart the consumer drains pending rows even without a provider key.
With a key the engine restores subscriptions concurrently. The first price
on a new subscription marks a gap. A correction carries the gap forward
until the next ordinary tick. The gap itself leaves rule flags intact.
With no proven predecessor, that tick can satisfy a threshold but can
only seed a crossing. Committed injected history retains its predecessor
across a restart. See [how to time recovery](verification.md#reading-the-results)
against the [30-second target](verification.md#acceptance-checklist).

## Daily evaluation

At creation the engine checks the [daily catalog](../app/engine/service/catalog.go)
locally. The [REST client](../app/marketdata/repository/daily.go) later
fetches prices and distinct indicator requests outside a database transaction.
It aligns closed candles and outputs by trading date and supplies up to one
extra preceding session for crossings. The [daily evaluator](../app/engine/service/daily.go)
uses the same `match` and snapshot code as ticks.

- **Live.** `RunDaily` polls at startup and waits a minute between polls.
  [`LiveHistory`](../app/marketdata/repository/live.go) tracks up to 4096
  symbol windows. If the rule already covers the latest session or started
  at or after its close, it skips REST until the next possible close plus
  the settlement delay. If no new candle appears by then, it retries every
  minute, including on unconfirmed holidays and during trading halts.
  If the exchange's closing time is unknown, the engine leaves the live
  closing price unavailable and retries after 15 minutes without guessing
  a close time.
  `catchUp` visits closes in date order after the [daily start time](engine-semantics.md#ownership-and-activation).
  [`SaveDaily`](../app/engine/repository/daily.go) rechecks membership and
  the saved date under the symbol lock, then commits the date, flag and
  alerts together. A failed fetch leaves that symbol's date in place.
- **Backtest.** Backtests bypass live polling windows.
  `replay` starts each symbol's window with a private false
  flag and returns results without writing live state. When the loader detects
  missing required history, the whole request fails with `503`. See
  [session coverage](engine-semantics.md#daily-data-and-replay) for gaps
  the loader can miss.

## Shared provider budget

The [brief][data] allows 610 credits per minute across the engine.
The [client](../app/marketdata/repository/client.go) reserves one credit
before each outgoing REST call, including retries. The
[cache](../app/marketdata/repository/cache.go) shares identical in-flight
requests and reuses successful responses for up to a minute. A session
close can invalidate them sooner.

The [reservation query](../app/engine/repository/queries/credits.sql)
locks one `engine_credits` row and reads the database clock. It counts
**fixed UTC minutes**. Restart and clock rollback cannot replenish the
budget. Exhaustion or a [recorded 429](../app/engine/repository/credits.go)
blocks new reservations until the next UTC minute. A waiting caller must
reserve again.

The provider's window and reset signals are still
[open questions](engine-decisions.md#open-questions-and-checks).
The [budget cases](engine-test-matrix.md#budget-and-scheduling) cover
stricter confirmed limits, later resets and scheduling across workers.
Future warm-up and repair requests share the same allowance.

## L4 and L5 targets

The [brief][levels] sets the targets for indicators and load. Until L4,
both tick paths skip entire rules containing intraday indicators without
changing their flags. This alone never causes a batch-wide `503` on
`/eval/ticks`. Price-only rules still run and ticks are stored. Unavailable
required data can still cause `503`, and transaction failures roll back
the injected batch.
The engine records WebSocket corrections without rebuilding candles.

**L4 indicators.** Buffer real ticks from subscription onward while fetching
finalized `/time_series` history. Merge in receipt order, excluding current
and future candles at each position. Apply each close once. A late snapshot
must never undo a newer correction. Injected symbols use only their own
ticks. On both feeds the next ordinary tick in a later interval closes the
last populated candle before evaluation. Empty intervals and timers add
nothing. Ignore stale connection and subscription callbacks. Keep independent
rules running during warm-up and repair.

Update SMA, EMA, RSI, MACD, BBANDS and ROC incrementally for `1min`, `5min`
and `1h`. Compare with the API on identical closed candles within 0.5%.
[Historical measurements](indicator-research.md#candidate-calculations)
inform initialization. [Near-zero values](indicator-research.md#precision-near-zero)
and the history needed for recovery still need live comparisons.

For a correction, restore a trusted checkpoint before the change and
recompute affected candles, indicators and both previous operands in
order before dependent checks resume. Preserve current price, evaluation
position, flags and past alerts. Keep open candles and calculation state
or enough data to replay them. See the [overlap examples](engine-test-matrix.md#warm-up-overlap)
and [repair cases](engine-test-matrix.md#correction-history-and-recovery).

**L5 load.** Partition work by symbol, index rules in memory and share
calculations. Keep memory bounded with hundreds of users and thousands
of rules across a broad set of symbols. Compare firings against a reference
trace for missing, extra and duplicate alerts. Measure the distribution and
maximum of `detected_at − WebSocket receipt`, including queueing and recovery.
Each alert must take less than one second. Injected timestamps cannot
establish live latency.

### Overload and storage

The [worker](../app/engine/worker/stream.go) queues up to 4,096 ticks and
collects up to 128 per write with a 5 ms batch window. A full queue slows
the socket reader. These settings are starting points for the
[load tests](engine-test-matrix.md#credits-load-and-failures).

Measure queue depth, oldest pending age, intake and processing rates,
commit latency, memory growth, disk headroom, gaps and reconnects.
Use those measurements to choose queue and batch sizes, checkpoint
frequency and history depth in memory and on disk. Warn before disk
fills or latency reaches one second.
Keep a busy symbol or a REST `429` from blocking the shared reader.
Apply backpressure at capacity. No finite buffer can absorb sustained
overload, and slowing reads cannot pause the provider. Report gaps for
every affected symbol, including the whole connection if the scope is
uncertain. Reconnect and recover available data in order. Never silently
drop ticks.

Track progress per consumer. Reclaim only the contiguous prefix committed
by **every** required consumer. If one commits input 1 and stalls at 2
while another finishes 4, only input 1 is safe to reclaim.

**Conditional fallback.** Only a measured PostgreSQL intake bottleneck
justifies replacing the inbox with one local segmented append-only journal.
Never write an input to both stores. Group appends for `fsync`. Only a
successful flush makes that prefix durable. Neither readers nor PostgreSQL
cursors may pass it. Commit cursors with state and alerts. On restart
resume in order after each consumer's last committed position, using
only valid records from the durable prefix.
Rotate safely and delete only whole segments covered by every consumer's
contiguous committed prefix. One pending input pins its segment. Disk
pressure can still force backpressure and reconnection. Losing the local
disk can lose pending inputs. See [LOAD-13 and LOAD-14](engine-test-matrix.md#credits-load-and-failures).

[Next: Verification](verification.md) · [Verification status](../README.md#verification-status)

[data]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md#data
[levels]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md#levels
