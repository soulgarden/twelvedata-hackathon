# Alert engine architecture

[Guide](../README.md) · [Previous: Rule behavior](engine-semantics.md) · [Next: Verification](verification.md)

[First alert](#the-first-alert) · [WebSocket](#process-and-ownership) · [Recovery](#input-and-recovery) · [Daily data](#daily-evaluation) · [Credits](#shared-provider-budget) · [L4 and L5](#l4-and-l5-targets)

The walkthrough follows the Go service and PostgreSQL transactions at `d60f2b4`.
See [verification status](../README.md#verification-status) for tested
builds and [L4 and L5 targets](#l4-and-l5-targets) for planned work.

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
5. **Restart after the first 101 commits.** The next `EVAL:` batch loads
   `price=101` from `engine_last_ticks` and `latched=true` from
   `engine_rule_symbols`. Restart never replays the committed firing.
   At another 101 the previous price is already above 100, so the
   crossing is false and no second alert fires. That check
   [saves `latched=false`](../app/engine/repository/queries/save_latches.sql)
   and rearms the rule. A later 99 supplies the predecessor for a fresh
   crossing at 101. See the [transition table](engine-semantics.md#when-an-alert-fires).

The [schema](../app/engine/repository/schema.sql) indexes memberships by
symbol. Each tick visits only its symbol's rules. Each latch records the
whole condition for one rule and symbol. Deletion leaves alerts intact.

## Process and ownership

The [Makefile](../Makefile) builds the Vue app with Node.js 24, npm and
Vite. Go [embeds the output](../web/embed.go) in the engine binary.
[Gin](../app/engine/controller/server.go) serves the app at `/` and static
files under `/assets/` alongside the API. The app uses the same user-scoped
API as other clients. It displays daily field rules, which users create
through the API only.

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

**Both feeds.** `prepare` and [`LiveBatch`](../app/engine/service/live.go)
pass price-only conditions to `applyTick`. They skip the entire rule if
it contains an intraday indicator, even under `any`. The latch stays
unchanged and the tick is stored. Skipping alone never fails `/eval/ticks`.
Unavailable required inputs can still cause `503`. A failed transaction
rolls back the entire batch.

**WebSocket prices.** Intake and evaluation commit separately.

1. The [subscription handler](../app/engine/worker/stream_subscriptions.go)
   applies the [frame checks](engine-semantics.md#websocket-history-and-ticks)
   before queueing prices for confirmed subscriptions. Rejected frames
   trigger warnings and increment counters without reaching the inbox.
2. The [worker](../app/engine/worker/stream.go) uses one in-memory queue
   of 4,096 ticks. When full, it blocks the shared socket reader. One
   writer collects up to 128 ticks per 5 ms batch window and
   [appends batches](../app/engine/repository/queries/append_live.sql)
   in receipt order to `engine_live_ticks`. Each row includes an event ID,
   symbol, price, receipt time, provider minute, gap flag and rule revision.
   Retrying the same IDs after an uncertain commit cannot insert them twice.
   A crash can lose frames still in memory. Upstream replay is not guaranteed.
3. [`ProcessLive`](../app/engine/repository/live.go) locks the
   [oldest pending rows](../app/engine/repository/queries/pending_live.sql)
   in sequence order. It compares each provider minute with the symbol's
   greatest accepted WebSocket minute at that position. Only an earlier
   minute is a correction. Corrections advance the cursor without changing
   the last price, rebuilding candles or evaluating rules. Ordinary prices
   reach `LiveBatch` and `applyTick`.
4. The consumer [marks the rows](../app/engine/repository/queries/save_live.sql)
   ordinary or corrected and saves the cursor, minute, last tick and gap
   flag in `engine_last_ticks`. It commits these changes, rule flags and
   alerts together. Rollback leaves the entire batch pending. The
   [inbox index](../app/engine/repository/live_schema.sql) covers rows
   where `is_correction` is still null.

On restart [the service](../cmd/serve.go) drains pending rows even without
a provider key. With a key it restores subscriptions concurrently. The
first price on a new subscription marks a gap. A correction carries it forward
until the next ordinary tick. The gap itself leaves rule flags intact.
With no proven predecessor, that tick can satisfy a threshold but can
only seed a crossing. Committed injected history retains its predecessor
across a restart. See [how to time recovery](verification.md#reading-the-results)
against the [30-second target](verification.md#acceptance-checklist).

## Daily evaluation

Creation checks the [indicator catalog](../app/engine/service/catalog.go)
locally. The [loader](../app/marketdata/repository/daily.go) fetches
prices and distinct indicator requests outside a transaction. It aligns
outputs by trading date and includes up to one preceding session for
crossings. Live and replay share [`matchDaily`](../app/engine/service/daily.go),
which calls the same `match` as ticks.

**Financial fields.** After finding eligible bars, `loadFields` excludes
`earnings` for instruments identified as ETFs by daily metadata. The
[client](../app/marketdata/repository/fields.go) groups the remaining paths
by endpoint for each symbol. See [F03 and provider behavior](engine-semantics.md#fundamentals-and-earnings).
The client [validates the document](../app/marketdata/repository/field_payload.go)
before [resolving paths](../app/engine/fields.go). A confirmed missing value
makes its comparison false. A failed request blocks the whole observation.

**Live checks.** With a provider key, `RunDaily` polls at startup and waits
one minute after each pass. For each eligible rule and symbol, `catchUp`
loads history. `pendingDaily` checks for overlap with any saved date before
advancing. `dailyChecks` evaluates eligible closes in order, strictly after
the [daily start time](engine-semantics.md#ownership-and-activation).
It uses the saved fields for the exact predecessor and one current snapshot
for all new closes in that pass. [`SaveDaily`](../app/engine/repository/daily.go)
rechecks membership and the cursor under the symbol lock, then commits
the date, latch, [field snapshot](../app/engine/repository/queries/save_daily.sql)
and alerts together. A failed fetch leaves that cursor in place.

**Session limits.** [`calendar.go`](../app/marketdata/repository/calendar.go)
uses provider metadata to decide when a candle is final.

| Instrument or metadata | Live behavior |
| --- | --- |
| Known venue and time zone | Match the MIC, or exchange if the MIC is absent, against the zone's venue list. Wait 15 minutes after the scheduled local close. Only selected US half days have early closes. An exceptional early close can delay evaluation and give the wrong `triggered_at`. |
| Crypto or forex | Use the next local midnight plus two minutes, with UTC as the fallback for an omitted zone. Check for missing calendar days. |
| Valid zone, unknown session | No live close time. Defer the symbol for 15 minutes when the polling window can be cached. |
| Invalid zone, or missing zone without a fallback | Loading fails for live checks and replay. The special unknown-session pause does not apply. |

[`LiveHistory`](../app/marketdata/repository/live.go) caches up to 4,096
symbol windows. A rule already caught up or activated at or after the
latest close can skip REST until the next possible close plus settlement.
The deadline follows the last actual candle. For exchange sessions the
calculation skips weekends only. If no new candle arrives, each subsequent
poll can spend credits again, even on a holiday or during a halt. Symbols
without room in the cache also remain eligible on every pass.

**Replay.** `replay` uses `History` without live polling windows. With a
valid zone but unknown session, it can use a trading date 15 minutes after
the next local midnight. Each symbol starts privately armed. Replay freezes
one current field snapshot for the window and its predecessor. It writes
no live state or alerts. [`closedWindow`](../app/marketdata/repository/parse.go)
rejects an empty provider series. If valid history yields no closed bars,
replay skips the symbol without fetching fields. Detected gaps in required
data fail the whole backtest with `503`. Missing stock or ETF sessions can escape both paths
when the returned dates agree. See [daily coverage and targets](engine-semantics.md#daily-data-and-replay).

## Shared provider budget

The [REST client](../app/marketdata/repository/client.go) reserves one
credit per outgoing call, including retries. The [encoded request target](../app/marketdata/repository/request.go)
groups indicator lines and keys the [cache](../app/marketdata/repository/cache.go).
Identical concurrent requests share a fetch. Price and indicator responses
expire after a minute or sooner if a session becomes final.

Financial documents share the same credit budget. A separate in-memory
cache stores up to 4,096 documents by endpoint and symbol, with a combined
32 MiB limit on key and response bytes. It evicts the oldest insertions
first. The client rechecks all document ages after loading the last endpoint
in case a credit wait pushed an earlier response past 24 hours. Restart
clears this cache while preserving committed field snapshots for crossings.

[`TakeCredit`](../app/engine/repository/credits.go) enforces the
[brief's allowance][data] of 610 credits in **fixed UTC minutes**. The
[query](../app/engine/repository/queries/credits.sql) locks the single
`engine_credits` row before reading the database clock. Restart preserves
spending. The stored minute never moves backwards. Exhaustion or a recorded
`429` blocks new reservations until the next UTC minute. After waiting,
callers must reserve again.

**Target (L7).** See [provider limits and scheduling](engine-semantics.md#shared-provider-budget),
[budget cases](engine-test-matrix.md#budget-and-scheduling) and
[open reset questions](engine-decisions.md#open-questions-and-checks).
The local window does not establish the provider's reset time.

## L4 and L5 targets

See the [brief][levels] and [acceptance checklist](verification.md#acceptance-checklist)
for indicator coverage, accuracy and load criteria. The [synthetic stream
run](verification.md#synthetic-stream-load-l5) covered a short price workload.

**Target (L4).** Buffer real ticks from subscription onward while fetching
finalized history. Process ticks in receipt order and reconcile candles by
symbol, interval and start time. Ignore stale callbacks and keep independent
rules moving. Injected symbols use only their own ticks. Follow
the [warm-up rules](engine-semantics.md#websocket-history-and-ticks),
[candle boundaries](engine-semantics.md#candle-changes-and-crossings)
and [overlap examples](engine-test-matrix.md#warm-up-overlap).
[Candidate calculations](indicator-research.md#candidate-calculations)
and [near-zero comparisons](indicator-research.md#precision-near-zero)
guide validation.

Keep active calculation windows in memory, all candles accumulated during
the hackathon in PostgreSQL and checkpoints on disk. Retain open candles
and calculation state or enough history to reconstruct them. For an older
correction, replay from a trusted point before the change. Rebuild affected
candles, indicators and both previous operands before dependent checks
resume. Preserve current price, position, latches and prior alerts.
See [correction rules](engine-semantics.md#websocket-corrections) and
[repair cases](engine-test-matrix.md#correction-history-and-recovery).

**Target (L5).** Partition work by symbol, index rules in memory and share
calculations. Compare firings with a reference trace. Measure the distribution
and maximum of `detected_at − WebSocket receipt`, including queueing and
recovery. Injected timestamps cannot establish live latency.

### Overload and storage

**Target (L5).** In [load tests](engine-test-matrix.md#credits-load-and-failures),
measure queue depth, oldest pending age, intake and processing rates,
commit latency, memory growth, disk headroom, gaps and reconnects.
Use the results to tune [queue and batch sizes](#input-and-recovery),
checkpoint frequency and history depth in memory and on disk. Warn before
disk fills or latency reaches one second.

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
