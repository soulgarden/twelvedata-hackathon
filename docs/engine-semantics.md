# When an alert fires

A price alert can fire twice during a session and leave no trace in a daily
backtest. The live rule sees every tick. The backtest sees one closing price
per trading day. Both use the same test for a firing.

This specification defines intended behavior. **Contract** refers to the
[organizer brief][brief] at `2e38231`. **Q3–Q6** refer to separate direct
answers from the organizer on 12 December 2026. **Decision** records a
project choice, which may await implementation. **Open** items require
agreement. See the [decision log](engine-decisions.md) for the reasoning
behind project decisions and the research still needed, and the
[test matrix](engine-test-matrix.md) for reproducible examples. The revised
[activation rule](#ownership-and-activation) allows crossings on the first
eligible tick.
Operation names identify the corresponding HTTP requests in [OpenAPI](../api/openapi.yaml).
Only accepted observations can generate alerts. In stream rules, “every
tick” excludes [WebSocket corrections](#websocket-corrections). Choosing a
clock requires no additional mode, JSON property or endpoint.

## Which observations count?

**Decision.** At `createRule`, inspect both operands of every comparison in
the entire tree, including branches that might never affect the result.
Assign one live context to the rule. A constant adopts the surrounding
context. A price can be sampled in either context.

| Inputs anywhere in the tree | Live observation | `backtestRule` |
| --- | --- | --- |
| At least one price, otherwise only prices and constants | Every tick, using that tick's price | Independently replay daily closes |
| `1min`, `5min` or `1h` indicators, alone or together, with optional prices and constants | Every tick, using the latest closed candle strictly before the tick's interval for each timeframe | Return `400` with the intraday input path |
| `1day` indicators, `field` operands or both, with optional prices and constants and no intraday inputs | Each new closed daily candle for that symbol, using its close for price | Replay the same kind of daily observations |

Thus a price crossing a daily SMA is checked once per closed day. Updating a
field alone does not trigger a check. A rule comparing a one-minute SMA with
an hourly EMA can use both because every tick gives a common observation
point. Daily closes cannot reconstruct those intraday inputs. A price-only
rule needs both uses because traders monitor ticks live and can ask how the
rule would have behaved at the close. A backtest never switches the live clock.
[News](#news) has a separate event source.

**Contract.** For a mix of intraday indicators with a `1day` indicator or
a `field`, the organizer permits either documented behavior or `400` with
a reason. This case is subject to manual review and excluded from evals.

**Decision.** Reject that mix with `400`, even under `any`. Report both
conflicting paths, e.g. `condition.all[0].left.field` and
`condition.all[1].right.indicator.interval`. Also reject a tree containing
only constants with `400`. A constant comparison inside a timed tree is valid.

`EVAL:` supports ticks only. Reject daily rules, news and all replay for
those symbols with `400`. If an operation is unsupported for any symbol in a list,
reject the entire request and identify the offending symbol.

### HTTP validation and reads

**Decision.** Accept an empty string as a rule name. Return `400` for empty
groups, duplicate JSON keys at any depth, unexpected fields and invalid or
unrepresentable numbers. Require finite doubles. Missing or unsupported
content types return `415`.

Return `400` for blank symbols, leading or trailing whitespace on symbols,
duplicates in a rule's symbol list and case variants of the `EVAL:` prefix
such as `eval:A`. Require a nonblank, case-sensitive suffix. `EVAL:A` and
`EVAL:a` are distinct. Preserve real instrument spelling and case.

Omitted `days` means 30 closed trading days. Omitted `since` means all retained
alerts. Require a positive integer for `days` and an RFC 3339 instant for
`since`. Return `400` for empty, repeated or invalid values and any query
parameter unknown to that operation. Accept offsets on `since` and tick
timestamps. Normalize to UTC and preserve exact instants for ordering,
filtering and event times, even beyond nine fractional digits. Record
`detected_at` to microsecond precision. A detection at `.123456Z` qualifies
for `since` at `.1234560000Z` in the same second but misses `.1234560001Z`.

For polling, subtract 30 seconds from the greatest server `detected_at`
seen so far, use that instant as `since` and deduplicate by `alert_id`.
Periodically reconcile against retained history. Clock shifts or commits
delayed by more than 30 seconds can put alerts outside the overlap.

**Contract.** The brief allows conditions nested to any depth.

**Current OpenAPI.** At `c2ac058`, both POST operations return `413` for
bodies over 4 MiB. Rule creation returns `400` beyond 9,998 nested JSON
objects and arrays counting the outer object.

**Provisional targets (VAL-11).** Test 1 MiB for rule creation and 16 MiB
for tick batches, with `413` for larger bodies. Test a logical condition
depth of 128 and 10,000 nodes (groups and comparisons), with `400` above
either structural limit. These project limits still need validation.

**Diagnostic.** A body limit alone leaves output size and total work across
rules and symbols unchecked. In compact JSON, a rule with an empty name,
`EVAL:A` and 126 nested `all` groups around an `any` of 9,800 copies of
`price > 0` takes under 0.5 MiB. At price 1 the full paths and numbers in
`values` alone take over 17 MiB.

**Open.** Set budgets for output size, symbol count, operations and
concurrency. Exact limits and any truncation policy remain open.
Never silently truncate `values` or apply only part of a batch.

### Ownership and activation

**Contract.** A rule has a name, symbols and a condition. Return `201`
with `rule_id` on creation. Reject invalid JSON, empty symbol lists,
missing sides, unknown operands or operators and unsupported intervals
with `400`. Every `400` carries `{"error":"..."}` with a reason.
`POST /eval/ticks` must be public without authentication.

**Decision.** Identify the offending field or tick index in errors.
Keep user operations public too, for compatibility with the [runner][runner].
The path's `user_id` needs no registration and provides no proof of identity.
Scope creation, lookup, `listRules`, `deleteRule`, `listAlerts` and replay to
that user. A fresh user gets `200` with `{"rules":[]}`. Return original
definitions with IDs. Deletion returns `204` without a body, removes the
rule from the list and stops future evaluation. Keep its alerts. Delete and
replay return `404` for unknown, deleted or other users' IDs. A replay already
started finishes on its snapshot even after deletion. Keep independent
state per owner, rule and symbol.

Order activation and deletion against observations for each symbol. Use
WebSocket receipt order to determine which rules were active. Preserve work
received during a rule's lifetime even if it runs after deletion. An injected
batch falls wholly before or after a concurrent creation or deletion.
Creation starts armed and emits nothing from history. Process the first
subsequent ordinary tick even if its event time predates the HTTP request.

**Revised decision.** A new stream rule can cross on its first eligible tick.
Reconstruct its own operands at the immediately preceding ordinary tick
from that symbol's market data, even if it had no watchers then. Require a complete
pair and proven continuity. Never copy another rule's state. For example,
accept 99, create `price crosses_above 100`, then accept 101. Fire at 101.
Without a proven predecessor, 101 only seeds the crossing. A preceding
REST close alone cannot establish tick adjacency.

A daily rule starts with the first candle whose actual close
is strictly after creation. A late download of yesterday's close cannot
trigger an alert. If the boundary is uncertain, defer evaluation until it
can be established, then catch up from the first eligible close in order.

## One evaluator for ordinary rules

**Contract.** Nest `all` (AND), `any` (OR) and `left op right` recursively.
Either side can resolve to a number from `value`, `price`, `indicator` or
`field` in the selected context. Compare both sides at the same observation.
Write `L₀, R₀` for the preceding pair and `L, R` for the current pair.

| Operator | True when |
| --- | --- |
| `gt` | L > R |
| `gte` | L ≥ R |
| `lt` | L < R |
| `lte` | L ≤ R |
| `crosses_above` | L₀ ≤ R₀ and L > R |
| `crosses_below` | L₀ ≥ R₀ and L < R |

Equality can start a crossing. Landing on equality never completes one.
For example, `(100,100) → (99,98)` crosses above despite the falling left
value. Comparing both left values against today's right value would miss it.

**Decision.** For each eligible observation, apply this transition once per
rule and symbol.

1. Resolve the inputs needed throughout the tree. Handle temporary fetch
   failures before taking a Boolean decision, as described below.
2. Evaluate against the old pairs. A first threshold can be true immediately.
   A crossing without a usable previous pair is false. Use the preceding
   tick as described under [activation](#ownership-and-activation) or the
   preceding closed day for daily observations.
3. Emit one alert with the firing values exactly when the whole tree is true
   and armed. A true root leaves the rule disarmed. A false root rearms it.
   A change of winning branch under `any` cannot itself produce an alert.
4. Save the root transition and advance both operands for every comparison,
   even where Boolean short-circuiting would skip a branch. Only a complete
   numeric pair can seed a crossing on the next observation.

### Selecting an indicator line

**Contract.** For a multi-line indicator, `indicator.output` selects a
numeric key in the API response's `values` rows. The same selection applies
to daily and intraday indicators on either side of a comparison. Omitting
`output` selects the first declared line of any multi-line indicator.

| Indicator | Valid keys | Default |
| --- | --- | --- |
| `macd` | `macd`, `macd_signal`, `macd_hist` | `macd` |
| `bbands` | `upper_band`, `middle_band`, `lower_band` | `upper_band` |

An unknown key requires `400` with a reason.

**Decision.** Validate at `createRule` without a REST call. Use a versioned
local [catalog](indicator-research.md#catalog-and-output-selection) of 102
daily methods. Stream rules use the six price-based methods below.
Allow only the method's calculation parameters. Check scalar types and
enumerations. Enforce verified bounds and combinations. Return `400`
with the offending path for unknown or unsupported methods, unknown or
invalid parameters and overrides of engine controls such as `symbol`,
`apikey`, `order`, `outputsize` and `dp`. Forward only supplied calculation
parameters from the rule to daily endpoints.

Resolve exact keys and their order from reviewed definitions and verified
exceptions for the chosen parameters. Accept an explicit sole key, e.g.
`maxidx` for `maxindex`. Consume `output` locally. For an invalid selection
include the path, invalid key and valid choices in the reason, for example
`{"error":"condition.right.indicator.output 'signal' is invalid for macd. Use macd, macd_signal or macd_hist."}`

Share calculations for identical inputs. Keep each selected line distinct
in operand history. Otherwise a comparison of MACD
with its own signal could accidentally compare a line with itself. Resolve
defaults by indicator definition, independently of JSON key order.

### Cold indicators, missing fields and outages

**Contract.** A field path that does not exist for a symbol makes its
comparison false. L7 requires the latest trading day's price and fundamentals
at most one day old. Share the 610 credits per minute across the entire engine,
including warm-up and retries. The brief charges one credit per endpoint
call. After `429`, wait until the next minute.

**Decision (RATE-06).** Coalesce identical concurrent requests. Durably
reserve each call's credit before dispatch. Preserve reservations and
the wait after `429` across `SIGKILL`. Respect confirmed provider limits
and reset times within the engine-wide cap. After `429`, pause all calls
on that budget until the next permitted minute window. A clock rollback
never replenishes credits.

Give each waiting class a minimum share. Prioritize repairs, warm-up,
interactive replay, daily checks, field refreshes and news polls in that
order.

**Decision.** Measure field freshness from the last successful fetch. A
snapshot is valid for up to and including 24 hours. A failed refresh never
extends its lifetime.

**Q4.** For real symbols, load initial candles from `/time_series` so
indicators are ready from the first tick. `EVAL:` symbols have no API data.
Until enough candles have closed, every comparison using the unready
indicator is false and cannot trigger an alert.

**Decision (IND-13).** Count closed candles from one, including history
before a daily window. A comparison with a known cold input is false.
Use these first eligible bars when starting from scratch.

| Indicator | First eligible closed bar |
| --- | --- |
| SMA(N), EMA(N), BBANDS(N, SMA) | N |
| ROC(N), RSI(N) | N + 1 |
| MACD(F, S, H) line and signal | S + H − 2 |
| MACD(F, S, H) histogram | S + H − 1 |

The MACD rows apply only to the tested fast, slow and signal periods
`12/26/9`, `3/7/3`, `3/7/2`, `3/7/5` and `5/12/4`. For real symbols,
load enough prior history to warm recursive calculations. The first
eligible bar alone cannot determine a sufficient `outputsize`.

**Diagnostic.** The [historical probes](indicator-research.md#candidate-calculations)
measured first nonzero outputs. The API supplied no readiness flag. A
short response can reflect earlier history. Never infer readiness from
zero alone.

**Decision.** Conditions have only two results, true and false. Cached data
must match the symbol, parameters and applicable time and freshness rules.
Classify each required input before evaluating the rule.

| Evidence | Effect |
| --- | --- |
| Proven insufficient history, a mathematically undefined indicator or a final result outside the finite double range | Only the affected comparison is false. A genuine zero is valid. The first ready pair can satisfy a threshold and seed a future crossing. |
| A valid response establishes a missing path, including an out-of-range index, or the provider unambiguously confirms no data for this symbol, even outside HTTP 200 | Only comparisons using the missing field are false. Combine normally and update the root. Treat null and nonnumeric field values the same way. Parse numeric strings as numbers. |
| Real-symbol warm-up is pending or failed, or a required input is unavailable | Skip evaluation of the affected rule and symbol, even if another branch is true. Preserve its armed state, previous pairs and last evaluated position. Valid shared inputs and unaffected rules continue. |

When evaluating the rule, a cold, missing, undefined or unrepresentable
operand invalidates the comparison's previous pair. If another branch
fires the rule, keep that operand's path with `null` in `values` and
preserve every valid operand. An armed `any(true, cold)` fires.
`all(true, cold)` is false.

In [F03][cases], missing `earnings.earnings.0.surprise_prc` for SPY makes
the comparison `surprise_prc > 0` false throughout. An armed `any` with
that test and a true price branch still fires. A missing pair cannot seed a crossing.

A status code alone cannot establish absence. Treat timeouts, transport
errors, `429`, `5xx` and malformed responses as temporary unavailability.
Surface persistent authentication or configuration errors and stop blind
retries. Do not equate arbitrary `4xx` responses with missing data. If a
required input remains unavailable, fail the whole backtest with `503`.
A partial list or an empty success could hide real firings.

For live daily checks, retry a temporarily blocked date before advancing
that rule and symbol to the next date. For streams, use the
[durable inputs](#websocket-history-and-ticks) to catch up.

A `field` always represents a current value. For each live daily check,
including catch-up, use a current snapshot valid at evaluation time and
at most one day old. It may include a report published after the close.
Historical field values may be impossible to reconstruct. Keep
`triggered_at` at the candle event and `detected_at` at detection.

## Ticks and interval boundaries

**Contract.** Live stream prices come from WebSocket. Use the same candle,
indicator, evaluator and alert pipeline for `submitTicks` (`POST /eval/ticks`).
Only injection supplies prices for `EVAL:` symbols. Never subscribe them to
WebSocket or warm them from REST. The endpoint needs only
`Content-Type: application/json`. Injection alone cannot establish L2.

Build intraday candles from ticks.
Compute `sma`, `ema`, `rsi`, `macd`, `bbands` and `roc` incrementally on closed
candles. Use `roc` for percentage change. L4 requires agreement within 0.5%
on identical candles.

**Decision.** Confirmed provider behavior takes precedence for edge cases
such as a zero ROC base or flat RSI. Intermediate overflow cannot invalidate
a representable result. For example, the mean of two closes of `1e308` is
`1e308`. Never emit a nonfinite value. Use no epsilon in rule comparisons.

**Diagnostic (IND-09).** For nonzero API references, including tiny values,
check `abs(actual − reference) / abs(reference) ≤ 0.005`. For zero, report
absolute error separately against the provider's precision. See the
[precision probes](indicator-research.md#precision-near-zero), IND-18 and IND-19.

### Which time to use

**Decision.** Let each input adapter supply the candle time and the trigger
time. Ordinary ticks then follow one processing path.

| Source | Candle assignment | `triggered_at` on a firing |
| --- | --- | --- |
| WebSocket (**Q6**) | The provider timestamp identifies the minute the price belongs to. | The instant the event arrives at the engine. |
| Injection (**Contract**) | The tick's exact supplied timestamp. | That same timestamp, regardless of wall time. |

**Q6.** Live latency runs from receipt to detection. For a WebSocket price
stamped 12:34:00 and received at 12:34:58.900, set `triggered_at` to
12:34:58.900. Detection at 12:34:59.050 gives **150 ms**. The brief's L5 limit is
`detected_at − receipt < 1 s` on the live stream. The provider minute
and the client's alert read time play no part in this measurement.

**Decision.** Capture receipt before queueing, preserve it through recovery
and include queueing delay in latency. Injected timestamps follow a
controlled clock and cannot measure L5 latency.

### WebSocket history and ticks

**Decision (WS-09).** Skip frames with an invalid price or a missing or
invalid timestamp. On WebSocket only, quarantine a frame if the start of
its provider minute is more than 60 seconds ahead of receipt. A lead of
exactly 60 seconds passes this check. Skipped and quarantined frames leave
the symbol's WebSocket boundary and evaluation state unchanged. Log a
warning and increment a metric for each. Alert operators if quarantines
become widespread.
Ignore proven redeliveries. Equal price and time can still represent
distinct ticks.

**Diagnostic (WS-09).** With a node clock 70 s slow and zero delay, the
lead at second `s` of the minute is `70 − s` seconds. Only frames with `s < 10`
are quarantined.

**Decision (BAR-07).** For each symbol, keep the greatest provider minute
among its accepted ordinary WebSocket ticks. In receipt order, first check
the frame's validity, subscription generation, clock skew and redelivery
status. Ignore frames from obsolete subscription generations. For a frame
that passes these checks, compare its minute `M` with that symbol's
WebSocket boundary immediately before the frame.

| Prior boundary | Classification | Boundary after acceptance |
| --- | --- | --- |
| None | Ordinary tick | `M` |
| Earlier than `M` | Ordinary tick | `M` |
| Equal to `M` | Ordinary tick | Unchanged |
| Later than `M` | [Correction](#websocket-corrections) | Unchanged |

Only an accepted ordinary WebSocket tick can establish or advance this
boundary. REST rows, wall time, quarantined or rejected frames and other
symbols cannot move it. Even if REST has already finalized `M`, evaluate
an ordinary tick for `M` at its WebSocket price just as if REST replied later.

**Why BAR-07 changed.** Using REST finalization to classify frames allowed
request latency to suppress a price alert for an identical stream. For an
armed `price > 100`, start with no WebSocket boundary and run both orders.

| Receipt order | Expected result |
| --- | --- |
| REST finalizes 12:34, then WS `12:34=101`, WS `12:35=99` | Both ticks are ordinary. Fire once at 101 and rearm at 99. |
| WS `12:34=101`, then REST finalizes 12:34, then WS `12:35=99` | Both ticks are ordinary. Fire once at 101 and rearm at 99. |

**Decision (BAR-09).** Subscribe and start buffering WebSocket inputs
before requesting `/time_series`. Record receipt order per symbol before
queueing ticks and corrections. Let independent rules proceed. Each tick sees
only history available at its position, even if a correction arrives
before processing.

For every ordinary tick, determine the interval containing its provider
minute separately for each timeframe. Use only complete, finalized candles
strictly before that interval for indicators. At 12:34, exclude candles
starting at or after 12:34 for `1min`, 12:30 for `5min` and 12:00 for `1h`.
Apply these limits even when REST has already confirmed a later close.
Retain all excluded rows, both confirmed and provisional, with their
evidence for later positions. Require evidence of completeness and finality
before using a row as a close.

If saved calculations already include an excluded or revised candle,
restore a valid checkpoint before the earliest affected interval and
rebuild up to the required boundary, or rebuild from earlier history.
Keep later REST rows intact. Reconcile overlapping observations by symbol,
timeframe and interval start. Apply each close to each indicator once.
A revised close replaces the old contribution. Rebuilding calculations
never reruns past rule evaluations or changes past alerts.

If REST ends with a provisional 12:34 row, follow this table.

| First minute | Treatment of the provisional row |
| --- | --- |
| 12:34 | Build the current candle from WebSocket ticks. Do not count the REST row as a close. |
| 12:35 | With complete history, this tick can confirm the 12:34 close. Apply it once before evaluating the tick. Resolve any missing history first. |
| Earlier than 12:34 | Check overlap and receipt order. Exclude 12:34 and all other future data from earlier evaluations. |
| No tick | Wall time alone cannot close 12:34. |

**Example (BAR-07).** Start with a confirmed `12:33=98` and a finalized
REST row `12:34=99`. The first two WebSocket ticks, `12:34=101` and
`12:35=102`, are both ordinary. At 101, the latest eligible one-minute
close is 98. Given confirmation that 101 is the revised 12:34 close by
the check at 102, the one-minute SMA(2) is `(98 + 101) / 2 = 99.5`.
The original 99 contributes nothing. The tick at 102 starts the next
candle. Its price is available to the rule but excluded from this SMA.

After a disconnect, recover missing closed candles from REST while
dependent evaluations wait. If a bar open at disconnect closed during the
gap, apply its recovered close exactly once. REST dispatch time `t0` alone
cannot prove the freshness of any returned row. A stale snapshot cannot
undo a later correction.
Replay buffered inputs in order. Candle repair restores indicator
history but cannot prove consecutive ticks.

### Candle changes and crossings

**Contract for injection, adopted for live ticks.** The first ordinary tick
in the next interval closes the preceding candle. Update all affected
intervals before checking rules once on that tick. Its price belongs to the
new candle. For example, injected prices 99 at 09:59:58 and 105 at 10:00:02
give a one-minute close of 99, current price 105 and trigger time 10:00:02.

**Q3.** The team chooses how to handle empty intervals. Apply the same
policy to WebSocket and injected ticks.

**Decision.** With known continuity, skip intervals without ticks. Create
no synthetic prices or candles. An empty interval neither advances indicators
nor triggers rule evaluation. When the next ordinary tick starts a later
interval, close the preceding nonempty candle exactly once per affected
timeframe. Silence alone preserves crossing history. A disconnect without
proof of continuity leaves a [gap](#crossing-a-gap). The engine cannot
assume the missing intervals were empty or the two ticks were consecutive.

For example, with ticks at 10:01 and 10:11 and none in between, the second
tick closes the `1min` candle starting at 10:01 and the `5min` candle starting
at 10:00. The `1h` candle stays open. Check each rule once after both updates.

**Q5.** A crossing caused by a new indicator value is true only on the
tick that closes the relevant candle. It expires on the next tick.
For example, consider `all(SMA crosses_above 100, price lt 105)`. A new
tick closes a candle, moving SMA from 99 to 101 while price is 106. The
filter fails. On the next tick price is 104 and SMA stays 101. The filter
passes, but the crossing is now false. Neither tick fires.

A moving price can still cross a fixed indicator between closes. With SMA
unchanged at 101, prices 100 then 102 satisfy `price crosses_above SMA` on
the second tick. Compare to the pair from the preceding tick.

### WebSocket corrections

**Q6.** A WebSocket event for an older minute corrects the close of that
minute's existing closed candle.

Under [BAR-07](#websocket-history-and-ticks), “older” means strictly
earlier than this symbol's WebSocket boundary at the frame's position.
A later ordinary tick cannot retroactively turn a buffered tick into a
correction.

**Decision (COR-17).** For corrections to one minute with comparable
versions, keep the highest version. If none have versions, use receipt order.
Ignore proven repeats. If two closes conflict at the same version, request
REST confirmation. Keep verified history unchanged pending confirmation.

**Decision (COR-06).** Keep active calculation windows in RAM plus an
initial 60 minutes of correction history. Store all candle history
accumulated during the hackathon in PostgreSQL and keep checkpoints on
disk. Use saved history for older corrections. Try REST recovery for a
missing candle. Never construct one from a correction alone.

Recompute open, high, low and close from the original events with the
correction applied. If those events are incomplete, use a confirmed
corrected provider candle if available. As a last resort on an existing
candle, keep the open, replace the close and widen the high or low as
needed to include it. Mark the extrema as approximate and carry that
uncertainty into affected aggregates.

Preserve the current stream price, the last evaluated position, the root's
armed state and all existing alerts with their original `values`. A correction
never runs rule evaluation. A crossing visible only in corrected history
produces no retroactive alert. Never repeat an existing firing.

Price-only rules proceed independently of indicator repair. Before dependent
checks on subsequent ticks in input order, recompute affected candles,
including open or closed `5min` and `1h` candles, then dependent indicators
in closed-candle order. Invalidate or update each affected checkpoint before
reuse, even after a crash.
For each affected comparison, rebuild both operands of its valid previous
pair through that pair's tick, including a proven pre-activation tick.
A correction cannot invent a missing predecessor or bridge a
[gap](#crossing-a-gap) in continuity.

For example, suppose the last pair for `price crosses_above SMA` was
`(100,101)`. A correction revises it to `(100,99)`. If the next ordinary
tick also gives `(100,99)`, there is no crossing. Comparing against
`(100,101)` would create a false alert.

### Injected batches

**Batch contract.** Apply all injected ticks or none. An earlier timestamp
for the same symbol always rejects the entire batch with `400` and a reason.
Return `200 {"accepted":N}` only after evaluating and committing the whole
batch. Its alerts must be immediately readable.

**Decision.** Accept only nonblank `EVAL:` symbols. An empty array succeeds
with `{"accepted":0}`. Accept future timestamps and finite prices including
zero and negative numbers. Serialize validation and processing per symbol
across overlapping batches. Check timestamps against committed history
and earlier entries in the request. Identify the tick index and symbol on
a regression. If the last tick fails, discard all changes for every symbol,
including in-memory candles, sequence positions, rule state and alerts.

Equal timestamps are distinct ticks in processing order,
preserving array order within a batch. For an armed `price > 100`, prices
`101, 99, 102` at the same instant T produce two distinct alerts at T.
Deduplicating by timestamp would lose the second one.

The current HTTP contract has no idempotency key. A repeated creation
creates another rule. Validate each injection as a new batch, even after
a lost response.

**Optional decision (REC-15).** Only at the final stage if time permits,
support `Idempotency-Key` for injection. Scope the key to the HTTP method
and concrete path. Commit the key, request identity and original response
atomically with the batch and retain them for 24 hours. Within that window
an identical retry returns the original response without reprocessing.
A concurrent duplicate waits for the first request. Reuse with a different
payload returns `409` without changes.

## Daily data and replay

**Contract.** Use each symbol's last N closed API daily candles in chronological
order. Align the close and daily indicator series by trading date. Exclude the
open candle. Accept any daily API indicator with its parameters. In the
[public sample][cases], 30 stock and ETF sessions start on 2026-10-30,
while crypto and forex start on 2026-11-12. Both end on 2026-12-11. Derive
dates from the candles so holidays and symbols with different calendars work.

Resolve `field` as endpoint plus dotted response path. Numeric segments index
arrays from zero. For example, `earnings.earnings.0.surprise_prc` reads the
latest report. A field can be compared with another field. Freeze one current
snapshot per symbol and request for the entire replay, including any crossing
context. This introduces look-ahead bias. A report available today can affect
a simulated signal before its publication. Results may change on a later run.

**Decision.** Use case-sensitive field paths with nonempty dotted segments.
Dots always separate segments and have no escape. A digits-only segment
can only index an array. Object keys made only of digits or containing
dots are inaccessible. Require unsigned zero-based decimal indexes
without leading zeros. Invalid syntax returns `400`.

Accept finite numbers within double range. Trim surrounding whitespace from
string values and require JSON decimal number syntax, including optional
exponents. Thus `" 12 "` and `"1e2"` resolve to 12 and 100. In a valid
response, an absent or nonnumeric value, including `"12 USD"`, `"12%"`,
`"NaN"`, `"0x10"` or an out-of-range `"1e400"`, makes only the affected
comparison false. Keep `null` at that operand path and resolve other
fields independently.

**Decision (DAY-11).** Use the venue's session calendar, including daylight
saving changes and early closes. After a short delay past the scheduled
close, check with the provider and retry if confirmation is pending.
Evaluate the confirmed close without waiting for the next daily row.
Live daily `triggered_at` is the actual session close in UTC. Replay keeps
the trading date, even if UTC falls on another date. Accept a proven short
listing history. Incomplete required data, including an unresolved gap in
a series, fails the entire replay with `503`.

**Decision (DAY-13).** Within one response, apply confirmed revisions to
already evaluated dates before evaluating new dates in chronological order.
Update cached history and dependent calculations. Rebuild the previous
live crossing pair at the last evaluated day. Preserve the root's armed
state and prior alerts.
Emit nothing retroactively. New replays use corrected history.

**Diagnostic (DAY-13).** For `all(price crosses_above 100, field > 0)`,
keep the field positive. Start at 98 and revise day one's close from 99
to 101 after evaluation.
Day two at 102 stays silent live. A new replay fires on day one only.

Live and replay use the same source of closed candles and aligned indicators.
Replay starts with private state for each symbol. Use earlier history for
indicator warm-up and the immediately preceding closed day to seed crossing
operands where available. Start the root armed on day one, as if subscribing
at the window boundary. A threshold already satisfied yesterday can fire
today. A crossing needs a real transition.
The [fixture note][candles] supplies crossing context and the [public checks][checks]
deliberately leave first-day policy undecided.

Return only in-window firings. Replay performs no writes to rules, live
evaluation state or alert history. It neither consumes live transitions nor
causes a future live firing to be suppressed.

### Why live alerts and backtests can differ

The same rule with the same initial state, ordered logical events and
resolved input values must produce the same firing keys (rule, symbol and
event position or trading date). Transport metadata, generated IDs and
detection times can differ. These examples show why daily sampling cannot
guarantee the same result as real-time monitoring.

| Condition | Stream | Daily |
| --- | --- | --- |
| `price > 100` | `98, 105, 97, 103, 96` fires at 105 and 103. The dip to 97 rearms the rule. | Prior close 98 and today's close 96 yield no alert. Both rallies disappear. |
| `all(price crosses_above 100, price lt 105)` | `99, 106, 104` never fires. At 106 the upper bound fails. At 104 the crossing has passed. | Prior close 99 and today's close 104 fire today. Both tests hold on the same observation. |

## News

**Contract.** A news rule uses the same rules API and fires once per fresh
item.

**Decision (NEWS-06).** Use only the root condition `{"news":{}}`. Reject
nesting, additional filters and replay with `400`. Earnings follow daily
`field` semantics. A reliable publication time strictly after activation
qualifies even on the first poll. Use it as `triggered_at`. For missing
or unreliable times, set `triggered_at` to the item's `first_seen` time.
The first successful poll per rule and symbol silently establishes the
baseline for these items. A failed poll never sets the baseline (NEWS-04).
Only new ones seen on later polls qualify.

Prefer a stable (source, ID) pair, then a normalized URL stripped of
known tracking parameters, then a hash of source, publication time and
headline. Link a late ID to a reliably matched item without firing again.
Neither a shared headline nor a shared URL overrides conflicting stable IDs.
Persist the baseline, identities, aliases and first observations across restarts.
Emit once per eligible item, rule and symbol without Boolean rearming.
Include available item metadata in `values`.

## Alert identity and recovery

**Contract.** A live alert includes a unique `alert_id`, `rule_id`, `symbol`,
`values` at firing and two UTC RFC 3339 timestamps. `triggered_at` identifies
the triggering event (WebSocket receipt per **Q6**).
`detected_at` records when the engine detected the firing. `listAlerts`
filters inclusively by `detected_at >= since`, oldest detection first.
A delayed tick may therefore appear after the filter boundary even when
its event time is earlier. Replay returns
`symbol`, `values` and the trading date as `triggered_at` in `YYYY-MM-DD`.
Both lists use `{"alerts":[]}` when empty.

L3 requires rules and alerts to survive `SIGKILL` without repeats and live
stream recovery within 30 seconds.

**Decision.** Break ties in `detected_at` by durable write order. For ordinary
live and replay alerts key `values` by operand path in the original condition,
for example `{"condition.left":101,"condition.right":100}`. Keep repeated
indicators distinct, e.g. `condition.all[0].left` and `condition.all[1].left`.

Return UTC instants with a trailing `Z`. Use zero, three or six fractional
digits when exact, preserving finer precision when needed.
Assign a durable per-symbol sequence to ticks. Use the symbol's trading date for daily events so repeated
polls cannot repeat a firing. Commit each event position, rule transition
and any alert as one logical result. Batching and recovery from durable
inputs must guarantee the same atomic outcome. Silent checks
can share a transaction. Injection still requires atomicity across the
entire request.

Restore rules, activation boundaries, original alert IDs and timestamps,
pending work and committed positions for real and injected symbols.
Restore each symbol's committed [BAR-07](#websocket-history-and-ticks)
WebSocket boundary (or its absence) at the corresponding input position,
independently of REST history. Resume pending ticks and corrections in
receipt order using the boundary at each position. Retain confirmed and
provisional rows for later positions. Preserve
rearming, previous pairs, open candles and indicator state or enough data
to reconstruct them. Restore previously ready indicators before evaluating
dependent rules. Restart cannot turn a ready indicator cold.

**Decision (GAP-08).** Start WebSocket intake with batched PostgreSQL
inbox writes. Only if measurements identify a bottleneck there, replace
the inbox with one local segmented journal using group `fsync`. Never
write the same input to both stores. Journal consumers read only the
prefix confirmed by successful `fsync`. PostgreSQL consumer positions
never advance beyond that prefix.
Reclaim only the contiguous prefix committed by every required consumer.
Rotate out only fully covered segments. Pending work pins its inputs even
when later work commits. Bound queues and apply backpressure. Report lost
input as a gap for every affected symbol.

Without evidence of completeness, a missing row between two others proves
neither a quiet minute nor a nontrading day. When required history cannot
be recovered, mark the gap, record metrics and retry with backoff. Retain
accepted inputs, defer affected checks and continue independent work.
Never discard pending work on timeout or mark a blocked daily date complete.
Rebuild indicators from a trustworthy point before resuming dependent
checks in order. A crossing requires proven continuity.

### Crossing a gap

**Decision.** After a known loss or a disconnect without proof of continuity,
treat the ticks on either side as potentially separated by unseen ticks.
Elapsed time alone cannot establish a gap. Keep the WebSocket boundary
across a restart or disconnect. Neither a restored boundary nor repaired
candles prove tick continuity or supply a previous pair across a gap.
Replay recoverable ticks in order. A crossing needs the actual preceding
pair, restored or reconstructed. Without it, the first valid
check returns false for that crossing and seeds a fresh pair. A gap
itself never rearms the root. A disarmed threshold that is still true on
resumption stays silent unless an intervening false result was recovered.

| `price crosses_above 100` | Expected outcome |
| --- | --- |
| `EVAL:` commits 99, the engine restarts after `SIGKILL`, and the next accepted tick is 104 | Fire at 104. The committed sequence proves the two ticks are consecutive. |
| WebSocket delivers 99, disconnects, then resumes at 104 without proof of continuity or recovered ticks | Stay silent and seed 104. A crossing could have occurred earlier during the interruption. |
| The full stream is recovered as 99, 102, 104 | Fire at 102 only, including during ordered catch-up. |

An outage can hide a crossing or a repeat threshold alert. If an unseen
dip made a true threshold false before it became true again, the engine
cannot observe the rearming step. The L3 recovery deadline cannot guarantee
recovery of unseen ticks. Daily candles cannot reconstruct them. Without
stable event or request identities, redelivery after a lost response may
be indistinguishable from another legitimate input. Exactly one alert per
committed firing does not imply idempotence of resubmitted batches.

## Additional acceptance examples

| Test | Expected outcome |
| --- | --- |
| `price > 100` with `99, 101, 102, 98, 105` | Fire at 101 and 105, including after a restart just after 101 or 98. |
| `all(price < 105, price crosses_above 100)` with `99, 106, 104` | Silent. The comparison skipped at 106 must still remember 106. |
| `any(price > 100, price < 110)` with `99, 111` | One firing at 99. The root stays true as the winning branch changes. |
| `crosses_below` on pairs `(5,4), (5,5), (5,6)` | Fire only on the last pair. Equality also satisfies both inclusive thresholds. |
| Submit `EVAL:A` at T, `EVAL:B` at T, then `EVAL:A` before T in one batch | Reject index 2. Neither symbol advances. A corrected batch can immediately reuse T. |

Check each row below twice, on a daily candle and a closed intraday candle.
Use the same symbol, interval and calculation parameters for both operands.
The numbers are synthetic line values.

| Inputs | Omitted `output` | Explicit `output` | Invalid `output` |
| --- | --- | --- | --- |
| MACD 3, signal 2, histogram 1 | 3 | `macd` gives 3, `macd_signal` gives 2 and `macd_hist` gives 1. Default > signal is true. | `signal` returns `400` at creation. |
| Upper 110, middle 100, lower 90 | 110 | `upper_band` gives 110, `middle_band` gives 100 and `lower_band` gives 90. Default > middle is true. | `upper` returns `400` at creation. |

For a fixture check, [D01][cases] expects AAPL to cross above 355 on
2026-11-11, 2026-11-13 and 2026-11-25. [The runner][runner] compares
multiplicities by symbol and date. It does not exercise injection.
Test batch atomicity, immediate reads and restart identity directly.

## Open decisions

See the [remaining questions](engine-test-matrix.md#decisions-to-settle-before-fixing-expected-results).
These details still require agreement.

- **Storage and recovery.** Measure queue and batch sizes, checkpoint
  frequency, raw event retention, recomputation and retry horizons. Define
  recovery when a crash precedes durable receipt, evidence is unavailable
  or versioned and unversioned corrections conflict.
- **Timing.** Specify quarantine duration, handling and escalation thresholds,
  sources of evidence for REST completeness and finality, calendar sources
  and precedence, crypto and forex session boundaries, polling intervals,
  retry schedules and unresolved daily row conflicts.
- **Credits.** Choose the credit window, minimum shares and WebSocket
  charges. Define reset timing without provider evidence.
- **Indicators.** Verify remaining lookbacks, initialization and parameter
  ranges. MACD with H = 1 or F ≥ S remains open. Define how catalog changes
  affect existing rules and how to handle permanent provider errors.
- **API.** Resolve provider aliases for real symbols and validate the
  [provisional limits](#http-validation-and-reads). If keyed retries are
  added, decide payload equivalence and error handling.
- **News.** Specify the tracking parameter list, ambiguous alias matches,
  timestamp reliability checks, retention for items and deduplication
  records, and the exact metadata fields.

[brief]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md
[checks]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/evals/README.md
[cases]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/evals/public_cases.json
[candles]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/evals/public_candles.json
[runner]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/evals/run_evals.py
