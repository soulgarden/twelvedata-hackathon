# When an alert fires

[Guide](../README.md) · [Previous: Quick start](../README.md#trigger-a-crossing) · [Next: Architecture](architecture.md)

[Observations](#which-observations-count) · [Evaluation](#one-evaluator-for-ordinary-rules) · [Streams](#ticks-and-interval-boundaries) · [Daily replay](#daily-data-and-replay) · [News](#news) · [Recovery](#alert-identity-and-recovery)

**Current implementation** describes the source at `d60f2b4`. See
[verification status](../README.md#verification-status) for tested builds.
**Target** marks intended behavior by level. **Open** marks unsettled
questions or hypotheses.

In the [quick start](../README.md#trigger-a-crossing), the engine saves a price
of 99 for an `EVAL:` symbol before anyone creates a rule. When you create
`price crosses_above 100`, the engine can reconstruct the previous pair
`(99, 100)` because the injected ticks form a continuous sequence. The rule
starts **armed**, ready to emit one alert. Creation itself emits nothing.

The first 101 fires because 99 was at or below 100 and 101 is above it.
Now send `101 → 99 → 101` for the same symbol.

| Observation | Previous pair | Did the price cross above 100? | Alert and state after the check |
| --- | --- | --- | --- |
| First 101 | (99, 100) | Yes | Alert 1, disarmed |
| Another 101 | (101, 100) | No, it was already above | No alert, armed again |
| 99 | (101, 100) | No, it fell below | No alert, still armed |
| 101 | (99, 100) | Yes | Alert 2, disarmed |

The previous pair tells you whether a crossing happened. The armed state
tells you whether the **whole condition** may fire. Here the second 101
already rearms the rule because the crossing is false. With `price > 100`
the condition stays true at that tick and only 99 rearms it. Both rules
produce two alerts. A restart between committed ticks changes neither result.

**Current implementation.** Price streams, daily REST indicators and
[financial fields](#fundamentals-and-earnings), backtests, restart recovery
and a shared REST budget are in place. Both feeds [skip intraday indicator
rules](#injected-batches). Fresh news delivery remains an L8 target.
See [local results](verification.md#local-results) for load test limits.

**Sources.** The [brief][brief] includes the organizer's written clarification
on indicator lines and mixed clocks. Q3–Q6 refer to the
[organizer's clarifications](engine-test-matrix.md#direct-organizer-answers).
This chapter also specifies the project's choices where the contract leaves
room. The [decision log](engine-decisions.md) explains why. Research models
and trial settings are hypotheses until adopted. The [API](../api/openapi.yaml)
defines request and response formats, validation and limits.

## Which observations count?

**Current implementation.** At creation the engine chooses one live clock
by inspecting both sides of every comparison, even in a branch that could
be skipped.
Constants adopt the surrounding clock. Each observation supplies the price
and all other inputs for that symbol at the same position.

| Inputs anywhere in the ordinary condition | Live check | Backtest |
| --- | --- | --- |
| Prices and optional constants | Every ordinary tick at its price | Replay daily closes |
| One or more `1min`, `5min` or `1h` indicators, optionally with prices and constants | Skipped today. **L4 target** is every ordinary tick using the latest eligible closed candle per interval | Reject with `400` at the intraday input |
| A `1day` indicator or a `field`, optionally with other daily inputs, prices and constants | Each new completed daily candle at its close | Replay daily closes with aligned inputs |

Two intraday intervals can share a tick. A price against a daily SMA uses
one observation per closed day. Updating a field alone cannot fire a rule.
The brief leaves mixed clocks to the project. Daily rows cannot reconstruct
intraday observations, so mixing intraday indicators with daily indicators
or fields returns `400` with both paths, even under `any`. A constant-only
tree has no clock and also fails. A constant comparison inside a timed tree
is valid. [News](#news) has its own events.

An `EVAL:` symbol accepts only [injected ticks](#injected-batches). Daily
rules, news and all backtests on it fail with `400`. One incompatible symbol
rejects the entire request and the error identifies that symbol.
See [CTX-01–05](engine-test-matrix.md#clock-selection).

### Ownership and activation

The public API scopes every operation, including lookup and replay, to
the path's `user_id`. It requires no registration or authentication, so a
user ID proves no identity. Users share market history. Each owner, rule
and symbol has independent evaluation state.

- **Target (L2, S).** Stream creation and deletion take effect at commit.
  A frame belongs to the rules active at receipt, even if processed after deletion
  or restart. An injected batch falls entirely on one side of a concurrent
  change. The first ordinary tick after activation counts even if its event
  timestamp predates the request.
- A new rule always starts armed. Seed only its crossing history, using
  both operands at the immediately preceding ordinary tick if the pair
  is reliable and continuity is proven. This applies even without previous
  watchers. Never inherit another rule's state. A REST close alone cannot
  prove consecutive ticks. Without a predecessor, the first valid pair
  seeds a crossing and a threshold can fire immediately.
- **Target (L1, S).** The first eligible session closes strictly
  after the rule commits. A late download cannot make an earlier close
  eligible. See [OWN-08](engine-test-matrix.md#ownership-and-activation).
- Listing returns active rules with their original definitions and IDs.
  Deletion stops future observations and preserves alerts. A running replay
  finishes on its snapshot. New delete or replay requests for unknown,
  deleted or foreign IDs return `404`.

**Current implementation.** For rules with real symbols,
[Store.Create](../app/engine/repository/store.go) commits with `created_at`
still NULL. [Daily checks](../app/engine/service/daily.go) require a close
strictly after the saved boundary. The engine uses its host clock in UTC,
rounded up to a microsecond. Clock skew can shift eligibility.

- **Confirmed commit.** The engine samples the time after acknowledgment
  and writes it separately. A failed write still gives `201`. The process
  retains that sample for retry. A close between commit and sampling can
  already be lost.
- **Lost commit acknowledgment.** Even without a crash, PostgreSQL may have
  committed while the [controller](../app/engine/controller/server.go)
  returns `503`. The store tries to reconcile the revision and keeps the
  original error. With no known start, `retryStarts` checks the revision
  again and samples the clock after reconciliation. A committed rule can
  miss closes through that later boundary.
- **Crash before the write persists.** In-memory samples are lost. At startup
  `Migrate` fills remaining NULLs conservatively with recovery time. It
  preserves saved boundaries. Intervening closes can be skipped.

With a provider key, daily polls and WebSocket subscription refreshes call
[ActiveRules](../app/engine/repository/live.go), which retries pending starts.
While `created_at` is NULL, the owner's list includes the rule but the
[active set](../app/engine/repository/queries/active_rules.sql) excludes it.
Daily checks for that rule and new WebSocket subscriptions it needs must
wait. On an existing shared subscription, a price rule can still process
frames whose [receipt revision](../app/engine/repository/live.go) includes it.
Without a key, neither refresh runs.

See [OWN-03 and OWN-09](engine-test-matrix.md#ownership-and-activation)
for the first tick and queued work, and [INJ-15–16](engine-test-matrix.md#injected-ticks-and-transactions)
for pre-activation history across restart and rollback.

### HTTP validation and reads

Validate the whole request before accepting any part. A validation failure
installs no rule, subscription or pending work. Each `400` explains what
to fix and identifies the field path or tick index when applicable.
Supply one instrument per symbol entry. Batch symbols are invalid.
Keep symbol spelling and case intact. `EVAL:A` and `EVAL:a` are independent.
After a [creation `503`](#ownership-and-activation), check
`GET /users/{user_id}/rules` before retrying. Creation is not idempotent.
Two identical rules with distinct IDs can each emit an alert for the same
event. See the [API](../api/openapi.yaml),
[validation cases](engine-test-matrix.md#validation) and
[alert read order](#alert-identity-and-recovery).

## One evaluator for ordinary rules

**Current implementation.** The engine accepts nested `all` (AND), `any`
(OR) and `left op right` as specified in the brief.
Either side may be a `value`, `price`, `indicator` or `field` in its applicable
context. Supported stream checks, live daily checks and replay use the
same transition. See [execution limits](#which-observations-count).

| Operator | Test on the previous pair (L₀, R₀) and current pair (L, R) |
| --- | --- |
| `gt`, `gte` | L > R, L ≥ R respectively |
| `lt`, `lte` | L < R, L ≤ R respectively |
| `crosses_above` | L₀ ≤ R₀ and L > R |
| `crosses_below` | L₀ ≥ R₀ and L < R |

Equality can start a crossing. Landing on equality never completes one.
For example, `(100, 100) → (99, 98)` crosses above even though the left
value fell. Comparing both left values against today's right value would
miss the crossing. Use exact comparisons without an epsilon.

1. Resolve inputs throughout the tree. A [blocked observation](#cold-indicators-missing-fields-and-outages)
   leaves the entire rule and symbol at its previous position.
2. Compare against the saved pairs. Thresholds need only current values.
   A crossing with no reliable previous pair is false.
3. Emit exactly one alert if the root is true and armed. True leaves the
   root disarmed. Only false rearms it. Switching the winning branch of
   `any` while the root stays true produces no second alert.
4. Save the root transition and update both operands of every comparison,
   even where Boolean short-circuiting would skip a branch. Only a complete
   pair can supply the next crossing.

[OP-01–11](engine-test-matrix.md#ordinary-conditions) exercise both directions,
moving operands, nested filters and rearming.

### Selecting an indicator line

The brief allows any daily API indicator with its calculation parameters.
The project validates both sides locally at creation against a versioned
[catalog of 102 daily methods](../app/engine/service/catalog.go), without
a REST call. Stream validation accepts only `sma`, `ema`, `rsi`, `macd`, `bbands` and
`roc` on price data. Use `roc` for percentage change.

Check method-specific scalar types, enums, verified bounds and combinations
before rounding. Unknown or unsupported names, unknown or invalid parameters
and overrides of engine controls such as `symbol`, `apikey`, `order`,
`outputsize` and `dp` return `400` with the offending path. Forward only
supplied calculation parameters from the rule to daily endpoints.

Resolve `indicator.output` locally by exact key, including a sole line such
as `maxidx` for `maxindex`. Omission selects the first applicable declared
line for those parameters, independent of JSON key order. Unknown outputs
return `400` with the path, invalid key and allowed choices.

| Indicator | Default | Other lines |
| --- | --- | --- |
| `macd` | `macd` | `macd_signal`, `macd_hist` |
| `bbands` | `upper_band` | `middle_band`, `lower_band` |

Identical inputs can share a calculation. Keep separate histories for
selected lines so MACD can cross its own signal. See the
[catalog research](indicator-research.md#catalog-and-output-selection)
and [line selection cases](engine-test-matrix.md#indicators).

### Cold indicators, missing fields and outages

**Target (L4).** Q4 requires warm-up for real streams. An injected indicator
starts cold. Count closed candles from one, including history before a
replay window. A short response can reflect longer history. Zero alone
says nothing about readiness.

| Calculation starting from scratch | First eligible closed candle |
| --- | --- |
| SMA(N), EMA(N), SMA-based BBANDS(N) | N |
| ROC(N), RSI(N) | N + 1 |
| MACD(fast, slow, signal) line and signal | slow + signal − 2 |
| MACD histogram | slow + signal − 1 |

The MACD rule applies only to the five period combinations listed in
[candidate calculations](indicator-research.md#candidate-calculations).
For other methods or unverified combinations the [daily client](../app/marketdata/repository/request.go)
uses defined provider values as delivered. These boundaries do not establish
how much history recursive calculations need for warm-up. Follow confirmed
provider behavior for flat RSI and a zero ROC base. Preserve a representable result even if an intermediate
operation would overflow. The mean of two closes of `1e308` is `1e308`.
Never store or emit infinities or NaN.

**Target (L1, L4, L6).** Classify every required input before evaluating
the root. See [daily coverage](#daily-data-and-replay) for gaps the current
loader can detect.

| Evidence | Effect on this rule and symbol |
| --- | --- |
| Complete, applicable data, including a genuine zero | Compare normally. A cache entry must match the request, symbol, time and freshness requirements. |
| Proven short history, a confirmed missing field, an undefined result or a final result outside finite double range | Make only the affected comparison false and invalidate its previous pair. Evaluate the root normally. The next valid pair can satisfy a threshold and seed a future crossing. |
| Required data still loading, failed fetch or uncertain coverage | Defer the whole check, even under a decisive sibling. Preserve the root, previous pairs and last evaluated position. Continue independent work. |

For an armed `any(true, cold)`, the valid branch fires. Keep `null` at the
cold operand's path in `values` and preserve every valid number.
`all(true, cold)` is false. In contrast, a timeout on the same input
leaves both rules pending. Retry live observations in order, including
blocked daily dates. Unavailable required data fails the **entire**
backtest with `503`, even if other symbols have results.

A valid payload or explicit provider confirmation can establish absence,
including a clear no-data response outside HTTP 200. Status alone cannot.
Treat transport failures, malformed responses, `429` and `5xx` as temporary
unavailability. Surface persistent authentication or configuration errors
and stop blind retries. See [GAP-01–14](engine-test-matrix.md#readiness-and-failed-observations).

## Ticks and interval boundaries

**Current implementation.** Real symbols receive WebSocket prices.
`EVAL:` symbols receive injected ticks exclusively, with no WebSocket
subscription or REST warm-up. Both feeds evaluate price rules by symbol.

**Target (L4).** Both feeds must also share candle and indicator processing.

### Which time to use

| Source | Candle assignment | `triggered_at` on a firing |
| --- | --- | --- |
| WebSocket (Q6) | Minute identified by the provider timestamp | Receipt at the engine before queueing |
| Injection (brief) | Exact input timestamp | That same instant, even in the future |

Preserve receipt through recovery. For L5, measure from real WebSocket
receipt to `detected_at`, including queueing and catch-up. The target is
strictly under one second with bounded memory and no missing, extra or
duplicate alerts at market scale. An injected clock cannot demonstrate
live latency. See [WS-07](engine-test-matrix.md#websocket-and-candles)
and the [load scenarios](engine-test-matrix.md#credits-load-and-failures).

### WebSocket history and ticks

**Current implementation.** Process frames in receipt order per symbol.
Ignore obsolete subscription generations and proven redeliveries.
Identical prices and times alone cannot prove duplication. Skip frames
with an invalid price or a missing or invalid timestamp. Quarantine a frame if its provider minute starts **more than
60 seconds** after receipt. Exactly 60 seconds passes. Warn and count each
malformed or quarantined frame. These frames leave market and evaluation
state unchanged. This guard applies only to WebSocket input.

For each remaining frame, compare its minute with the greatest previously
accepted WebSocket minute **for that symbol** at that position (BAR-07).

- The first minute, an equal minute and a later minute all give ordinary
  ticks. The first sets the boundary. A later one advances it.
- A strictly earlier minute is a [correction](#websocket-corrections).
  It leaves the boundary unchanged.

REST finality, wall time and activity on other symbols cannot move this
boundary. Even a finalized REST row for that minute cannot suppress a
WebSocket price check. See [WS-06–13 and BAR-07](engine-test-matrix.md#websocket-and-candles)
and the [reason for the change](engine-decisions.md#revised-decisions).

**Target (L5).** Alert operators on a surge of rejected frames.
**Open.** The surge threshold is undecided.

**Target (L4).** Subscribe and buffer from the first tick
before requesting closed `/time_series` candles for real symbols (Q4).
Keep dependent work in receipt order while independent rules proceed.
An earlier queued tick cannot see a later correction.

For each tick and timeframe, use only complete, finalized candles strictly
before its current interval. At 12:34 exclude candles starting at or after
12:34 for `1min`, 12:30 for `5min` and 12:00 for `1h`. Keep confirmed and
provisional rows with their evidence for later positions. A tick in a
later interval can confirm a provisional close given complete coverage.
A tick in the same interval contributes to the open candle.

Reconcile overlaps by symbol, timeframe and interval start. Apply each
close once. A revision replaces its earlier contribution. If calculations
already include a future or revised row, rebuild from a trusted point
before the earliest affected interval up to the required boundary. Keep
later rows available. Request time alone cannot establish REST freshness.
A stale response cannot undo a newer correction. See
[BAR-09](engine-test-matrix.md#warm-up-overlap) and
[COR-11 and COR-18](engine-test-matrix.md#websocket-candle-corrections).

### Candle changes and crossings

**Target (L4).** Q3 leaves empty intervals to the team. With proven
continuity, both feeds skip them. No timer closes candles, creates prices,
advances indicators or runs stream rules. The first ordinary tick in a
later interval closes the last populated candle once per affected timeframe. Update all affected
indicators before checking each rule once. The arriving price starts the
new candle.

For example, after silence from 10:01 to 10:11, the 10:11 tick closes the
one-minute candle starting at 10:01 and the five-minute candle starting at
10:00. The hourly candle stays open. Silence preserves the previous pair.
A [gap](#crossing-a-gap) needs separate treatment.

L4 requires incremental calculations on closed candles within 0.5% of
the API on identical candles. See [precision near zero](indicator-research.md#precision-near-zero).
Under Q5 a crossing caused by a new indicator value lasts for the closing
tick only. In `all(SMA crosses_above 100, price lt 105)`, an SMA move from
99 to 101 at price 106 fails the filter. At the next tick, price 104 passes
the filter but the SMA crossing has expired. Neither fires. Conversely,
price can cross a held SMA of 101 between closes by moving from 100 to 102.
See [IND-15–16](engine-test-matrix.md#indicators).

### WebSocket corrections

**Current implementation.** The engine [records corrections](architecture.md#input-and-recovery)
and skips rule evaluation on them.

**Target (L4).** [Repair candles and indicators](architecture.md#l4-and-l5-targets)
before dependent checks.

Q6 treats an older price as a correction to the close of its minute.
The project uses the [per-symbol boundary](#websocket-history-and-ticks)
to decide which minutes are older. A correction never evaluates a rule,
rearms it or creates a retroactive alert. It preserves current stream price,
last evaluated position, root state and every prior alert with its original
`values`.

1. Keep the highest comparable provider revision. If all revisions lack
   versions, use receipt order. Ignore proven duplicates. For conflicting
   closes at the same version, request REST confirmation and preserve
   verified history through timeout and restart until confirmed.
2. Recompute open, high, low and close from the corrected events. With
   incomplete events prefer a confirmed provider candle. For an existing
   candle only, the last resort is to keep the open, replace the close and
   widen the extrema as needed. Mark both extrema approximate and propagate
   uncertainty to aggregates. Request missing bars from REST. A corrected
   close alone cannot create a candle.
3. Before the next dependent check, rebuild affected minutes, open or closed
   `5min` and `1h` candles and dependent indicators in closed-candle order.
   Ignore stale checkpoints even after restart. Older corrections still
   require repair. Price-only rules can proceed independently.
4. Reconstruct both operands of each affected previous pair as of its
   original tick, including a proven pre-activation tick. A correction
   cannot supply a missing predecessor or bridge a gap.

Suppose a correction changes the last `(price, SMA)` pair from `(100, 101)`
to `(100, 99)`. If the next pair is also `(100, 99)`, the price has stayed
above the SMA. Using the old pair would invent a crossing. See the
[correction cases](engine-test-matrix.md#websocket-candle-corrections)
and [repair examples](engine-test-matrix.md#correction-history-and-recovery).

### Injected batches

**Current implementation.** An intraday indicator rule no longer causes
`/eval/ticks` to return `503`. Both feeds skip that entire rule, even under
`any`, preserve its latch, store ticks and evaluate other price-only rules.
[Indicator execution](#candle-changes-and-crossings) remains an L4 target.

The public [injection API](../api/openapi.yaml) requires no credentials.
An empty batch succeeds without changes. Accept finite prices including
zero and negatives. Equal timestamps represent distinct observations in
array order. Even at one instant, `101, 99, 102` can fire `price > 100`
twice.

Serialize validation and processing per symbol across overlapping batches.
Compare each timestamp with committed history and earlier entries for
that symbol. Any regression returns `400` with the tick index and symbol.
Even a failure on the last tick leaves **every** symbol's memory and durable
state unchanged, including positions, pairs, armed state and alerts.
Success follows evaluation and commit of the entire batch. Alerts are
immediately readable. **Target (L3, L4).** Extend rollback checks to candles
and indicator state. Reconcile an uncertain commit before continuing.

A lost response can hide a successful commit. Each retry is a new request
subject to the same ordering checks. There is no current idempotency key.
See [INJ-01–16](engine-test-matrix.md#injected-ticks-and-transactions)
and the [optional retry design](engine-decisions.md#load-and-conditional-choices).

## Daily data and replay

**Brief (L1).** A [trading day][daily-brief] for a symbol is a day with
a closed daily candle from the API. Stocks follow US trading days. Crypto
and forex use every calendar day. The brief prescribes no `503` for an
absent row or a presumed holiday.

**Current implementation.** The [loader](../app/marketdata/repository/parse.go)
checks dates differently by [instrument](../app/marketdata/repository/calendar.go).

- **Stocks and ETFs.** Replay `price crosses_above 100` over the last two
  closes, Monday 99 and Wednesday 102. Wednesday fires. That fits a Tuesday
  holiday. It can also hide a missing session in price-only replay or when
  all requested series omit Tuesday. With a positive daily SMA filter,
  [live catch-up](../app/engine/service/daily.go) can commit Wednesday too.
  If Tuesday 101 arrives later, a fresh replay fires Tuesday only, using
  Monday as context. Live skips dates through its Wednesday cursor and
  keeps the original alert. Price-only live rules run on ticks.
- **Mismatched dates.** If a closed Tuesday indicator row is in the window
  but its price is absent, `indexIndicator` rejects the mismatch. If the
  price is present but a required indicator row is missing after warm-up,
  `attach` rejects the gap. In either case catch-up stops for that rule and
  symbol without advancing its cursor. The entire backtest returns `503`.
  With Monday committed, restoring Tuesday's price of 101 and its indicator
  before processing Wednesday yields only Tuesday on both paths.
- **Crypto and forex.** `closedWindow` checks consecutive calendar dates back
  from the latest settled midnight, including required crossing context
  and warm-up. A missing day can block every replay and live poll that
  checks it. Fresh REST calls consume credits. Repair or a window that no
  longer includes the gap can unblock replay. A stalled live cursor can
  keep the gap in scope.

**L1 risk.** A silent omission can shift a firing. Rejecting a window the
grader accepts can fail a whole case. [DAY-15](engine-test-matrix.md#daily-windows-and-replay)
tests both outcomes.

**Target (L1, project decision S).** If required data is missing or closes
conflict, hold that date and all later dates for the affected rule and
symbol. Return `503` for the entire replay until the issue is resolved.
A confirmed holiday needs no candle.

**Open.** Which sources can confirm a missing session or resolve conflicting
closes?

**Target (L1, live sessions).** Use the venue's calendar, including daylight saving
changes and early closes. Check with the provider shortly after the
scheduled close. Defer uncertainty and retry. Once confirmed, evaluate
without waiting for another daily row. Catch up in order from the first
eligible close. Repeated polls cannot fire again for that date. Keep the
last trading day's price through closures. Live `triggered_at` is the
actual session close in UTC. Replay uses the trading date, which can fall
on a different day.

**Current implementation (backtests).** `days` defaults to 30. Supply an
integer from 1 to 4996 inclusive or receive `400` with a reason. For each symbol, replay that
many closed API candles from oldest to newest. Align daily indicator
rows and prices by trading date. Exclude open candles.
Confirm a short history against the provider's earliest date.

Start each symbol privately armed at the window boundary. Earlier data
serves only to warm indicators and supply both crossing operands from the
immediately preceding closed day when reliable. A threshold already true
yesterday can fire on day one. A crossing needs a transition. Return only
in-window firings. Replay leaves rules, live positions, pairs, armed state
and alert history untouched.

**Target (L1, revisions).** Apply confirmed changes to evaluated dates
before new dates in the same response, regardless of row order. Refresh history, dependent
calculations and the previous pair at the last evaluated day. Preserve
the live root and historical alerts. Never fire retroactively. A fresh
replay uses corrected history.

### Fundamentals and earnings

**Current implementation (L6).** Create `field` rules through the API.
The UI lists them as daily rules. Both live daily checks and replay can
compare a field with another field, a daily indicator, a close or a constant.

A [field path](../app/engine/fields.go) starts with the endpoint, followed
by case-sensitive dotted keys and zero-based array indexes. For example,
`{"field":"earnings.earnings.0.surprise_prc"}` reads the latest report from
`/earnings`. Segments must be nonempty. Indexes have no signs or leading
zeros. Dots have no escape and numeric segments cannot address object keys.
Invalid paths and account or batch endpoints return `400`. For `statistics`,
a missing top-level key also resolves inside the provider's `statistics`
wrapper. An explicit top-level null takes precedence.

Finite numbers and trimmed strings in JSON number syntax work, including
`" 12 "` and `"1e2"`. In a valid document an absent path, out-of-range index,
null, units such as `"12 USD"`, nonnumeric data or overflow makes only that
comparison false. A genuine zero remains usable. A matching explicit
no-reports response can confirm absence. A timeout, malformed document
or ambiguous error defers the live check or fails the whole replay with
`503`, even under `any`. See [missing inputs](#cold-indicators-missing-fields-and-outages).

**ETFs and F03.** Twelve Data can return numeric earnings for SPY.
The [brief][brief] treats ETF earnings as missing and F03 expects no alerts
for SPY. When daily series metadata identifies an ETF, the engine skips
`/earnings` and treats all its fields as missing, regardless of symbol.
Other endpoints and sibling comparisons remain eligible.

**Snapshots.** Each document can be up to 24 hours old, inclusive, from
receipt. Failed refreshes never extend its lifetime. Live catch-up uses
one current snapshot per rule and symbol for all pending closes. A field
crossing needs the snapshot saved at the previous evaluated close. A
pre-activation candle alone cannot supply it. Even an empty snapshot
replaces the old one when the cursor advances.

Replay freezes one current snapshot per symbol across all days, including
crossing context. This introduces look-ahead bias. Today's report can
change a simulated signal from before publication. A valid window with
no closed bars needs no field request and produces no alerts. See
[FLD-01–11](engine-test-matrix.md#fundamentals-and-earnings).

### Why live alerts and backtests can differ

Given the same starting state, ordered observations and resolved inputs,
the evaluator produces the same firing positions per rule and symbol.
Generated IDs and detection times can differ. The observations themselves
can also differ. A rally above 100 and a retreat below it before the close
can trigger a live alert and disappear from daily data. Conversely, a
crossing and a price filter can coincide at daily resolution even when
they occur on different ticks. See [live versus replay](engine-test-matrix.md#live-versus-replay).

## News

**Current implementation.** The API validates news rules. Delivery is unavailable.

**Target (L8).** The brief requires one alert per fresh item through the same rules API.
The project accepts only the entire condition `{"news":{}}` for real
symbols. Nesting, filters and replay return `400`. Earnings use
[daily fields](#fundamentals-and-earnings).

- A reliable publication time strictly after activation qualifies even on
  the first poll and supplies `triggered_at`.
- For missing or unreliable times, the first successful poll per rule and
  symbol silently establishes a baseline. A failed poll cannot establish
  one. New items on later polls use their first observation time.
- Prefer a stable source and ID pair, then a canonical URL stripped of
  known tracking parameters, then a hash of source, publication time and
  headline. Link a reliably matched late ID without firing again. A shared
  URL or headline cannot merge distinct stable IDs.

Persist baseline, identities, aliases and first observations across restart.
Emit once per eligible item, rule and symbol, with available metadata in
`values`. News needs no Boolean rearming. See [NEWS-01–09](engine-test-matrix.md#news)
and [identity cases](engine-test-matrix.md#news-identity-and-time).

## Alert identity and recovery

**Current implementation.** Within each rule and symbol, identify an
observation by its tick position or trading date. [News identity](#news)
is an L8 target. Equal timestamps can have distinct positions. Commit
progress, rule state and any alert together, including silent state changes.
A firing retains its unique `alert_id`, rule, symbol, event time, detection
time and snapshot across restart. In ordinary live
and replay alerts, key `values` by each operand's path in the original
condition, such as `condition.all[0].left`. Preserve repeated operands
separately. Never silently truncate a snapshot.

**Reads.** `triggered_at` identifies the event time. `detected_at` records when
the engine detected the firing. List all retained alerts unless filtered by
`detected_at >= since`. Sort by oldest detection first and break ties by
durable insertion order. Compare instants exactly, including fractions
beyond nine digits on event and filter inputs. Detections have microsecond
precision. See [HTTP-04–13](engine-test-matrix.md#http-contract).

For each user, poll from the greatest server detection seen so far minus
30 seconds and deduplicate by `alert_id`. Periodically read all retained
alerts without `since`. Late commits and clock shifts can escape the overlap.

**Target (L3).** Recover the live stream within 30 seconds of
relaunch after `SIGKILL` on the same storage. Restore subscriptions promptly
alongside pending work. For real and injected symbols, restore rules,
saved [activation boundaries](#ownership-and-activation), committed positions,
pairs and root state.

**Target (L4).** Restore open candles and indicator state or equivalent
replay data. A ready indicator stays ready. Delay dependent checks until
restoration succeeds.

**Current implementation.** Resume durable WebSocket inputs and corrections
in receipt order with the original rule membership and each symbol's boundary at that position,
including an absent boundary. A socket read alone cannot guarantee
recovery. See [input and recovery](architecture.md#input-and-recovery)
and [restart scenarios](engine-test-matrix.md#restart-and-redelivery).

### Crossing a gap

**Current implementation.** A disconnect can hide ticks. A marked gap
discards the previous price for crossings and preserves the root latch.

**Target (L3, L4).** Keep the WebSocket boundary across a gap. Treat ticks
on either side as potentially nonconsecutive. Report gaps for every affected
symbol, including all subscriptions on a lost connection if the scope is
uncertain. Retain accepted work, count failures and retry repairs with
backoff. Never drop pending checks on timeout. See [overload and storage](architecture.md#overload-and-storage).

Recover available ticks in order and repair missing closed candles via
REST. Apply each recovered close once, including a bar open at disconnect.
Rebuild dependent indicators from trusted history before resuming. Neither repaired candles
nor a restored boundary prove tick adjacency. Without a reliable predecessor
the first valid check makes the crossing false and seeds a fresh pair.

A gap itself never rearms a rule. A disarmed threshold still true on
resumption stays silent unless a false check was recovered. In the
opening example, committed injection preserves continuity from 99 to 101
through restart. A disconnected WebSocket with the same two prices and
no continuity evidence cannot establish that crossing. An unseen dip
or rally may be unrecoverable. See [GAP-05 and GAP-08](engine-test-matrix.md#readiness-and-failed-observations).

### Shared provider budget

**Current implementation.** The brief allows 610 credits per minute across
the engine. PostgreSQL reserves one credit before each outgoing REST call,
including retries and financial document requests. The engine coalesces
identical concurrent requests and reuses fresh results. Exhaustion or a
recorded `429` blocks new reservations
until the next UTC minute. Restart, an unanswered call or clock rollback
cannot refund spent capacity.

**Target (L7).** Apply the shared budget to stream warm-up and news
as well. Honor tighter confirmed provider limits and reset
times. A stale response cannot increase the allowance. Give each waiting
class a minimum share.
Then prioritize repairs, warm-up, interactive replay, daily checks, field
refreshes and news polls in that order. See [budget and scheduling](engine-test-matrix.md#budget-and-scheduling)
and the [current implementation](architecture.md#shared-provider-budget).

**Open.** Verify the provider's window and reset signals, WebSocket charges
and the minimum shares needed to prevent starvation.

## Additional acceptance examples

The [test matrix](engine-test-matrix.md) connects the [public cases](engine-test-matrix.md#public-crosswalk)
to specific inputs and expected alerts. The public runner skips injection.
Check [batch rollback and immediate reads](engine-test-matrix.md#injected-ticks-and-transactions)
and [restart identity](engine-test-matrix.md#restart-and-redelivery) directly.

## Open decisions

The [decision log](engine-decisions.md#open-questions-and-checks) lists
unresolved cases, proposed measurements and the evidence needed to decide them.

[Next: Architecture](architecture.md) follows the same 99 → create → 101
sequence through rule lookup, commit and recovery. It explains how the
first 101 can survive a crash without producing a second alert.

[daily-brief]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md#data
[brief]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md
