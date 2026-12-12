# When an alert fires

A price alert can fire twice during a session and leave no trace in a daily
backtest. The live rule sees every tick. The backtest sees one closing price
per trading day. Both use the same test for a firing.

This specification defines intended behavior. **Contract** refers to the
[organizer brief][brief] at `2e38231`. **Q3–Q6** refer to separate direct
answers from the organizer on 12 December 2026. **Decision** records a
project choice. **Open** items require agreement.
Operation names identify the corresponding HTTP requests in the API draft.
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
| `1min`, `5min` or `1h` indicators, alone or together, with optional prices and constants | Every tick, using each interval's latest closed candle for its indicators | Return `400` with the intraday input path |
| `1day` indicators, `field` operands or both, with optional prices and constants and no intraday inputs | Each new closed daily candle for that symbol, using its close for price | Replay the same kind of daily observations |

Thus a price crossing a daily SMA is checked once per closed day. Updating a
field alone does not trigger a check. A rule comparing a one-minute SMA with
an hourly EMA can use both because every tick gives a common observation
point. Daily closes cannot reconstruct those intraday inputs. A price-only
rule needs both uses because traders monitor ticks live and can ask how the
rule would have behaved at the close. A backtest never switches the live clock.

**Contract.** For a mix of intraday indicators with a `1day` indicator or
a `field`, the organizer permits either documented behavior or `400` with
a reason. This case is subject to manual review and excluded from evals.

**Open proposal.** Reject such a mix with `400`, even under `any`. Report
both conflicting paths, e.g. `condition.all[0].left.field` and
`condition.all[1].right.indicator.interval`. Silently picking a clock could
miss ticks or repeatedly test a daily input.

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
definitions with IDs. Deletion removes the rule from the list and stops
future evaluation. Keep independent state per owner, rule and symbol.

Order activation and deletion against observations for each symbol. Creation
starts armed and emits nothing from history. Process the first subsequent
tick even if its event time predates the HTTP request, especially on
`EVAL:` symbols. A daily rule starts with the first candle whose actual close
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
   A crossing without a usable previous pair is false. A stream rule gets
   its first tick pair from its first observation. Daily history can supply
   the preceding pair before the first eligible close.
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

**Decision.** Validate at `createRule`. Include the path, invalid key and
valid choices in the reason, for example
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

**Q4.** For real symbols, load initial candles from `/time_series` so
indicators are ready from the first tick. `EVAL:` symbols have no API data.
Until enough candles have closed, every comparison using the unready
indicator is false and cannot trigger an alert.

**Decision.** Conditions have only two results, true and false. Cached data
must match the symbol, parameters and applicable time and freshness rules.
Classify each required input before evaluating the rule.

| Evidence | Effect |
| --- | --- |
| Known history is too short for an indicator, e.g. from the start of an `EVAL:` feed or after a successful history load | The comparison is false during initial warm-up. Never substitute zero. `any(true, cold)` can fire immediately. `all(true, cold)` is false. The first ready pair can satisfy a threshold and seed a future crossing. |
| A valid response establishes a missing path, including an out-of-range index, or the provider unambiguously confirms no data for this symbol, even outside HTTP 200 | Only comparisons using the missing field are false. Combine normally and update the root. Treat null and nonnumeric field values the same way. Parse numeric strings as numbers. |
| Real-symbol warm-up is pending or failed, or a required input is unavailable | Skip evaluation of the affected rule and symbol, even if another branch is true. Preserve its armed state, previous pairs and last evaluated position. Valid shared inputs and unaffected rules continue. |

In [F03][cases], missing `earnings.earnings.0.surprise_prc` for SPY makes
the comparison `surprise_prc > 0` false throughout. An armed `any` with
that test and a true price branch still fires. A missing pair cannot seed a crossing.

A status code alone cannot establish absence. Treat timeouts, transport
errors, `429`, `5xx` and malformed responses as temporary unavailability.
Surface persistent authentication or configuration errors and stop blind
retries. Do not equate arbitrary `4xx` responses with missing data. If a
required input remains unavailable, fail the whole backtest. A partial list
or an empty success could hide real firings.

For live daily checks, retry a temporarily blocked date before advancing
that rule and symbol to the next date. For streams, bound the buffer of
pending ticks. Report any overflow that loses observations as a gap. Catch
up in order. For prices, closes and indicators use only data through the
event being evaluated. A delayed warm-up must exclude later candles.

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

**Decision.** For each WebSocket symbol, “older” means strictly earlier
than the greatest provider minute accepted for that symbol. A correction
never moves this boundary backward. A tick at the boundary remains
ordinary even if the engine clock has advanced. Receipt time does not
determine whether an event is a correction.

Preserve the current stream price, the last evaluated position, the root's
armed state and all existing alerts with their original `values`. A correction
never runs rule evaluation. A crossing visible only in corrected history
produces no retroactive alert. Never repeat an existing firing.

Before evaluating ordinary ticks that follow a correction in the symbol's
input order, recompute affected candles, including open or closed `5min`
and `1h` candles, and then dependent indicators in closed-candle order.
For each affected comparison with a valid previous pair, rebuild both
operands from corrected history through the rule's last evaluated tick
for that symbol. A correction cannot create a missing pair or bridge
a [gap](#crossing-a-gap) in continuity.

For example, suppose the last pair for `price crosses_above SMA` was
`(100,101)`. A correction revises it to `(100,99)`. If the next ordinary
tick also gives `(100,99)`, there is no crossing. Comparing against
`(100,101)` would create a false alert.

### Injected batches

**Batch contract.** Apply all injected ticks or none. An earlier timestamp
for the same symbol always rejects the entire batch with `400` and a reason.
Return `200 {"accepted":N}` only after evaluating and committing the whole
batch. Its alerts must be immediately readable.

**Decision.** Serialize validation and processing of overlapping batches
per symbol. Check timestamps against committed history and earlier entries
in the request. Identify the tick index and symbol on a regression. If
the last tick fails, discard all changes for every symbol, including
in-memory candles, sequence positions, rule state and alerts.

Equal timestamps are distinct ticks in processing order,
preserving array order within a batch. For an armed `price > 100`, prices
`101, 99, 102` at the same instant T produce two distinct alerts at T.
Deduplicating by timestamp would lose the second one.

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

**Decision.** Live daily checks and replay use the same source of closed
daily candles and aligned indicator values. Replay starts with private state
for each symbol. Use earlier history for indicator warm-up and the immediately
preceding closed day to seed crossing operands where available. Start the
root armed on day one, as if subscribing at the window boundary. A threshold
already satisfied yesterday can fire today. A crossing needs a real transition.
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

## Alert identity and recovery

**Contract.** A live alert includes a unique `alert_id`, `rule_id`, `symbol`,
`values` at firing and two UTC RFC 3339 timestamps. `triggered_at` identifies
the tick or candle event (WebSocket receipt per **Q6**).
`detected_at` records when the engine detected the firing. `listAlerts`
filters inclusively by `detected_at >= since`, oldest detection first.
A delayed tick may therefore appear after the filter boundary even when
its event time is earlier. Replay returns
`symbol`, `values` and the trading date as `triggered_at` in `YYYY-MM-DD`.
Both lists use `{"alerts":[]}` when empty.

L3 requires rules and alerts to survive `SIGKILL` without repeats and live
stream recovery within 30 seconds.

**Decision.** Preserve exact event precision. Assign a durable per-symbol
sequence to ticks. Use the symbol's trading date for daily events so repeated
polls cannot repeat a firing. Commit each event position, rule transition
and any alert as one logical result. Batching or recovery from a per-symbol
journal is valid if it guarantees the same atomic outcome. Silent checks
can share a transaction. Injection still requires atomicity across the
entire request.

Restore rules, activation boundaries, original alert IDs and timestamps,
pending work and committed positions for real and injected symbols. Restore
the greatest provider minute accepted for each WebSocket symbol. Preserve
rearming, previous pairs, open candles and indicator state or enough data
to reconstruct them. Restore previously ready indicators before evaluating
dependent rules. Restart cannot turn a ready indicator cold.

### Crossing a gap

**Decision.** After a known loss or a disconnect without proof of continuity,
treat the ticks on either side as potentially separated by unseen ticks.
Elapsed time alone cannot establish a gap.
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
| Submit A at T, B at T, then A before T in one batch | Reject index 2. Neither symbol advances. A corrected batch can immediately reuse T. |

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

## Open decisions and draft proposals

- **Time and gaps.** Agree on exact daily close timestamps, session boundaries,
  polling times, missing source timestamps and incomplete history. Each
  injected tick requires a timestamp.
- **Open proposal for delayed evaluation.** Journal ordinary ticks and
  corrections together in receipt order per WebSocket symbol. During
  catch-up, read the snapshot at each tick's position. A tick queued before
  a correction sees the earlier history even if its worker runs later.
  The correction updates history for subsequent ticks and has no firing
  position of its own.
- **Open proposal for warm-up.** Consider both the greatest accepted
  WebSocket minute and the closed minutes already finalized from REST.
  Treat a first frame for a minute finalized before its arrival as a
  correction without closing the candle twice. If ticks are already buffered,
  stop warm-up before the earliest buffered minute even if REST returns
  later candles.
- **Open proposal for stream gaps.** After a loss of continuity, recover
  missing closed candles from `/time_series` while affected rules wait for
  their indicators. REST candles alone cannot prove tick adjacency.
- **Correction limits.** Decide how much history to retain and recompute,
  how to recover pending corrections after a crash, and how to order
  repeated revisions and identify redeliveries. Define behavior for a
  missing target, including an evicted or previously empty minute. Decide
  how changing the close affects the candle's high and low.
- **WebSocket timestamps.** Decide how to detect and handle invalid or
  implausibly far-future timestamps before advancing the symbol's greatest
  accepted minute.
- **Indicator initialization.** Agree on lookback, warm-up, first valid value
  and initialization for each of `sma`, `ema`, `rsi`, `macd`, `bbands` and `roc`.
- **Indicator outputs.** Decide where to obtain valid keys and declared
  line order for arbitrary daily indicators. Decide whether to accept the
  sole valid key explicitly for a single-line indicator. An unknown
  `output` always requires `400` with a reason.
- **Scope.** Decide on constant-only trees, explicit daily plus intraday
  dependencies, daily rules and replay on `EVAL:` symbols, and whether
  to restrict injection exclusively to `EVAL:` symbols. Any related
  configuration flags remain open.
- **API details.** Proposed defaults include 30 days and all detections
  when `since` is absent. Confirm status codes for successful deletion,
  inaccessible rules and unavailable replay data, alert retention after
  deletion, empty batches and groups, duplicate symbols, accepted UTC offsets,
  and the exact keys in alert `values`.
- **News.** L8 requires fresh news via the same rules API, once per item.
  Deduplicate by item, rule and symbol across polling and restart, independently
  of ordinary Boolean transitions. A top-level `news` condition, its replay
  policy, initial freshness boundary, item identity and handling of missing
  publication times remain proposals. Earnings already follow daily `field`
  semantics.

[brief]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md
[checks]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/evals/README.md
[cases]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/evals/public_cases.json
[candles]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/evals/public_candles.json
[runner]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/evals/run_evals.py
