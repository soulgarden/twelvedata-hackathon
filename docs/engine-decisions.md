# Alert engine decision log

**12 Dec 2026** · [Semantics](engine-semantics.md) · [OpenAPI](../api/openapi.yaml) · [Matrix](engine-test-matrix.md) · [Architecture](architecture.md) · [Indicator research](indicator-research.md)

These decisions describe intended behavior. The [organizer answers](engine-test-matrix.md#direct-organizer-answers)
explain Q3–Q6. The project chose the policies below within that contract.
A matrix row alone never proves a test ran. Check [run evidence](engine-test-matrix.md#acceptance-evidence)
for the exact build and inputs.
When changing a decision, keep the counterexample that prompted the change
and update the affected expectations and tests.

## Revised decisions

**BAR-07 · [Only WebSocket advances the boundary](engine-semantics.md#websocket-history-and-ticks).**
Letting REST finalization classify a WebSocket (WS) frame let a fast response
suppress a real price alert. Start armed with `price > 100` and no prior WS minute.

| Receipt order | Expected result |
| --- | --- |
| REST finalizes 12:34 → WS 12:34=101 → WS 12:35=99 | Fire once at 101, rearm at 99 |
| WS 12:34=101 → REST finalizes 12:34 → WS 12:35=99 | Fire once at 101, rearm at 99 |

Classify each eligible frame in receipt order against the greatest previously
accepted WS minute **for that symbol**. Only a strictly earlier minute is a
correction. First and equal minutes are ordinary. REST, wall time and other
symbols cannot move this boundary. Restore it at the committed position
before draining pending frames. See [WS-06, BAR-07, BAR-10 and BAR-11](engine-test-matrix.md#websocket-and-candles).

**OWN-03 · [A crossing can fire on the first eligible tick](engine-semantics.md#ownership-and-activation).**
Always starting with an empty pair missed `99 → create price crosses_above 100 → 101`.
Fire at 101 when continuity is proven. Reconstruct both operands at the
preceding ordinary tick from market history, even without earlier watchers.
Creation starts armed, emits nothing and inherits no other rule's state.
Without that pair, 101 only seeds the crossing. A REST close alone cannot
prove tick adjacency. See [OWN-03 and OWN-09](engine-test-matrix.md#ownership-and-activation)
and [INJ-10, INJ-15 and INJ-16](engine-test-matrix.md#injected-ticks-and-transactions).

## Approved policies

### Observations and rule lifetime

| Cases | Decision and reason |
| --- | --- |
| [CTX-01–05](engine-test-matrix.md#clock-selection) | [Select one clock](engine-semantics.md#which-observations-count) from both sides of every branch. Prices alone and intraday indicators use ticks. A daily indicator or field selects closed days. Daily replay of prices can miss an entire intraday rally. Return `400` for intraday replay, mixed daily and intraday inputs (name both paths), or constant-only trees. Constants inside timed trees are valid. |
| [OP-01–11](engine-test-matrix.md#ordinary-conditions) | [Fire on the root transition](engine-semantics.md#one-evaluator-for-ordinary-rules) once per rule and symbol. Only false rearms. Switching winners under `any` can leave the root true. Advance both operands even on skipped branches. `(100,100) → (99,98)` crosses above despite a falling left side. Equality can start a crossing, never finish one. |
| [OWN-01–09](engine-test-matrix.md#ownership-and-activation) | Public user paths scope every operation without proving identity. Isolate state by owner, rule and symbol. Publish [membership changes](architecture.md#process-and-ownership) at commit and retain the version at WS receipt through recovery. Earlier work can fire after deletion. Keep prior alerts and finish a started replay on its snapshot. New delete or replay requests for foreign, unknown or deleted IDs get `404`. |
| [INJ-01–16](engine-test-matrix.md#injected-ticks-and-transactions) | [Injection](engine-semantics.md#injected-batches) shares stream processing. `EVAL:` uses only injected history, including ticks without watchers. No WS, REST warm-up, daily rules, news or replay. Reject an incompatible symbol list in full. Accept empty batches, finite zero or negative prices and future times. For `price > 100` at equal times `101,99,102` can fire twice in array order. |
| [INJ-04–05, INJ-11–14](engine-test-matrix.md#injected-ticks-and-transactions) | Serialize validation and processing per symbol. A batch falls wholly before or after a racing creation or deletion. Check each timestamp against committed and earlier batch ticks. A final regression gives `400` with index and symbol, rolling back memory and storage across all symbols. Return `200` only after full commit and immediate alert visibility. Reconcile uncertain commits before continuing. |

### HTTP and data inputs

| Cases | Decision and reason |
| --- | --- |
| [HTTP-12](engine-test-matrix.md#http-contract) | [Reject unknown, empty, repeated or invalid query parameters](engine-semantics.md#http-validation-and-reads) with `400`. Omit `since` for all alerts or `days` for 30 days. Accept offsets and emit UTC RFC 3339 with `Z`. Use zero, three or six fractional digits when exact. Keep exact event and filter instants even beyond nine decimals. A microsecond detection at `.123456Z` meets `since=.1234560000Z` but misses `.1234560001Z`. |
| [HTTP-13](engine-test-matrix.md#http-contract) | [Order detections](engine-semantics.md#alert-identity-and-recovery) oldest first, breaking ties by durable write order. Poll inclusively from the user's greatest server `detected_at` minus 30 s. Deduplicate by `alert_id` and periodically read all retained alerts. A commit 31 s behind the newest detection can escape the overlap. |
| [VAL-11, VAL-13](engine-test-matrix.md#validation) | Reject blank, padded or duplicate symbols and incorrect casing of `EVAL:`. Keep nonblank suffixes case-sensitive and preserve real symbol spelling. Reject duplicate decoded JSON names even under escapes. Silent normalization can merge distinct streams or change a rule. |
| [VAL-08, VAL-14](engine-test-matrix.md#validation) | Validate locally at creation against the versioned [catalog](indicator-research.md#catalog-and-output-selection) of 102 daily methods and six price-based stream methods. Check types, enums, verified ranges and combinations before rounding. Reject unsupported names, parameters and request controls with `400` and a path. Forward only supplied daily calculation parameters so callers cannot change the data window. |
| [IND-08, IND-12, IND-14](engine-test-matrix.md#indicators) | Resolve [output](engine-semantics.md#selecting-an-indicator-line) locally by exact name, even `maxidx` for `maxindex`. Default to the first applicable declared line, e.g. `macd` or `upper_band`. VWAP lines depend on parameters. JSON order can select the wrong band. Share calculations but retain separate line histories. Reject unknown outputs with the path and valid choices. |
| [IND-13](engine-test-matrix.md#indicators) | Count closed bars including earlier history. SMA, EMA and SMA-based bands qualify at N, RSI and ROC at N+1. Only for the [measured MACD settings](indicator-research.md#candidate-calculations), use slow + signal − 2 for line and signal, one later for histogram. A short response can include prior smoothing. A padded zero cannot establish readiness. |
| [IND-09, IND-20](engine-test-matrix.md#indicators) | Preserve true zero. A [confirmed missing, cold, undefined or unrepresentable result](engine-semantics.md#cold-indicators-missing-fields-and-outages) makes its comparison false and clears that pair. An armed `any(true,cold)` fires with `null` at the cold path and every valid operand intact. Intermediate overflow cannot invalidate the mean of two `1e308` closes. |
| [GAP-01–12](engine-test-matrix.md#readiness-and-failed-observations) | A timeout or ambiguous error proves no absence. Pending or failed required input blocks the whole affected check even under `any`. Preserve position, root and pairs, retry in order and continue independent work. Incomplete required data fails the entire replay with `503`. Otherwise an outage could rearm a rule or hide a firing. |
| [FLD-11, FLD-05–10](engine-test-matrix.md#fundamentals-and-earnings) | Read [fields and earnings](engine-semantics.md#daily-data-and-replay) by case-sensitive dotted path with canonical zero-based array indexes. Accept finite numbers and trimmed JSON decimal strings including exponents. Units and null mean missing. Use a snapshot at most 24 h from successful fetch even during catch-up. Freeze one per symbol for replay including prior context. A later report can change an earlier simulated signal. |

### Stream order and recovery

| Cases | Decision and reason |
| --- | --- |
| [WS-07, WS-09, WS-11](engine-test-matrix.md#websocket-and-candles) | [WS minute assigns the candle](engine-semantics.md#which-time-to-use). Receipt before queueing sets `triggered_at`. Injection uses the exact input time for both. Skip malformed WS frames. Quarantine a frame if its minute starts more than 60 s ahead of receipt. Exactly 60 s passes. Warn and count each rejection without advancing state. One future frame could otherwise turn good ticks into corrections. |
| [BAR-09](engine-test-matrix.md#warm-up-overlap) | Subscribe and buffer before requesting `/time_series` for real symbols. Replay in receipt order. Use only finalized complete candles strictly before each tick's interval per timeframe. Retain excluded rows for later positions. Rebuild from before any overlap if necessary. Count each close once. A late REST response must neither leak future prices nor undo a newer correction. |
| [BAR-01–08](engine-test-matrix.md#websocket-and-candles), [IND-15–16](engine-test-matrix.md#indicators) | For `1min`, `5min` and `1h` with continuity, [skip empty intervals](engine-semantics.md#candle-changes-and-crossings) on both feeds. The next ordinary tick closes the last populated bars and updates indicators before one rule check. Timers create no observations. An indicator crossing expires after that tick, even if a filter passes later. Price can cross a held line between closes. |
| [COR-06](engine-test-matrix.md#correction-history-and-recovery) | [Repair](engine-semantics.md#websocket-corrections) from original events, then confirmed provider OHLC if events are incomplete. For an existing candle only, last resort is to preserve open, replace close, widen extrema as needed and propagate uncertainty. A close alone cannot establish a missing bar. Try REST repair. |
| [COR-03–16, COR-17, COR-18](engine-test-matrix.md#websocket-candle-corrections) | Highest comparable revision wins. Use receipt order when all are unversioned. Ignore only proven duplicates. Hold verified history on equal-version conflicts pending REST confirmation. Rebuild affected bars including `5min` and `1h`, checkpoints, indicators and both prior operands at their original position before dependent checks. A stale pair can invent a crossing. Preserve current price, position, root and alerts including `values`. No evaluation on correction. |
| [GAP-08](engine-test-matrix.md#readiness-and-failed-observations), [REC-10–13](engine-test-matrix.md#restart-and-redelivery) | [A gap](engine-semantics.md#crossing-a-gap) never rearms. Record it, retain accepted work and retry repair with backoff. Replay recovered ticks in order. The restored WS boundary and repaired candles cannot prove adjacency. Without proof, seed the next pair silently for crossings. Committed injection can preserve adjacency through restart. |
| [REC-01–09](engine-test-matrix.md#restart-and-redelivery) | Commit positions, transitions and alerts together, including silent state changes. Restore IDs, times, pending inputs, open candles and ready calculations or their replay data. Resume subscriptions alongside recovery. Measure L3's 30 s from relaunch independently. A socket read alone gives no durability guarantee. |

### Daily sessions, credits and news

| Cases | Decision and reason |
| --- | --- |
| [DAY-01–10, DAY-11, DAY-12](engine-test-matrix.md#daily-windows-and-replay) | [Live daily checks](engine-semantics.md#daily-data-and-replay) start at the first actual session close strictly after creation. Account for DST and early closes. Confirm after a short delay, defer uncertainty and catch up in order without waiting for another row. Use UTC close time live and trading date in replay. They can fall on different dates. |
| [DAY-13, DAY-04–05](engine-test-matrix.md#daily-windows-and-replay) | Apply confirmed revisions before new dates. Refresh the last pair without changing the root or old alerts. Revising 99 to 101 before 102 prevents a false live crossing above 100. A fresh replay can fire on the revised day. Align by trading date per symbol, start privately armed and use earlier history only for warm-up and the preceding pair. |
| [RATE-01–05, RATE-06](engine-test-matrix.md#credits-load-and-failures) | [Share 610 credits per minute](architecture.md#shared-provider-budget). Coalesce identical requests and reserve one credit durably before every endpoint call including warm-up and retries. Respect tighter confirmed limits. On `429` pause the entire budget until the next permitted minute window. Neither restart nor clock rollback refunds an unanswered call. |
| [Scheduling](engine-test-matrix.md#budget-and-scheduling) | Guarantee a minimum share to each waiting class to prevent starvation. Then prioritize repairs, warm-up, interactive replay, daily checks, field refreshes and news in that order. |
| [NEWS-01–05, NEWS-06, NEWS-07](engine-test-matrix.md#news) | Accept only [root `{"news":{}}`](engine-semantics.md#news) for real symbols. No replay or Boolean latch. Fire once per item, rule and symbol with available metadata in `values`. Reliable publication strictly after activation qualifies even on the first poll and supplies event time. For unreliable or absent dates, silently baseline on first success and use `first_seen` for new items thereafter. |
| [NEWS-05–07](engine-test-matrix.md#news-identity-and-time) | Persist baseline, first observations, identities and aliases across restarts. Prefer source plus ID, then URL stripped of known tracking parameters, then a hash of source, publication time and headline. Link a reliably matched late ID once. Shared URLs or headlines cannot merge conflicting stable IDs. |

## Load and conditional choices

- **L5** · [LOAD-01–12](engine-test-matrix.md#credits-load-and-failures).
  Index by symbol and share calculations. Require bounded memory, no missing,
  extra or duplicate firings and live `detected_at − receipt < 1 s` including
  queueing and recovery. Injection cannot prove live latency. Under
  [overload](architecture.md#overload-and-storage), bound queues, apply
  backpressure and keep independent work moving. A slow reader cannot
  pause the provider. Report gaps for every affected symbol, including
  the whole lost connection if scope is uncertain.
- **Conditional fallback** · [GAP-08, COR-07, LOAD-10](engine-test-matrix.md#correction-history-and-recovery).
  Start with a batched [PostgreSQL inbox](architecture.md#input-and-recovery).
  Only a measured intake bottleneck justifies replacing it with one local
  segmented journal. Never dual-write inputs. Consume only the prefix confirmed
  by successful group `fsync`. PostgreSQL cursors cannot pass it. Reclaim only
  whole segments covered by every required consumer's contiguous committed
  prefix. A single stalled input pins its segment. Local disk loss can lose pending work.
- **Optional final stage** · [REC-15, REC-14, REC-07](engine-test-matrix.md#restart-and-redelivery).
  Each POST currently stands alone. Retrying after a lost response can
  duplicate legitimate equal-time ticks. Only if time remains after
  planned work, consider [idempotent injection](engine-semantics.md#injected-batches) scoped by
  method, concrete path and `Idempotency-Key`. Commit identity and response
  with the batch for 24 h. Concurrent duplicates wait, identical retries
  receive the original result and changed payloads get `409`.

## Numbers to validate

- **VAL-11** · [Request bounds](engine-test-matrix.md#request-bounds).
  OpenAPI at `c2ac058` specifies 4 MiB per POST and 9,998 nested JSON
  containers on creation. Trial values are 1 MiB per rule, 16 MiB per batch,
  logical depth 128 and 10,000 nodes. The brief allows arbitrary nesting.
  Exercise each boundary and measure total work across symbols and concurrent
  batches. Repeating 126 group prefixes across 9,800 leaves expands a request
  under 0.5 MiB to about 17 MiB of operand paths and values. Never silently
  truncate snapshots or accept partial batches.
- **COR-06** · Keep active windows in RAM, hackathon candle history in
  PostgreSQL and checkpoints on disk. Start with 60 extra minutes in RAM.
  This is a tuning value. Older corrections still require repair.
- **IND-09** · [Parity diagnostic](indicator-research.md#precision-near-zero).
  Check relative error ≤ 0.5% for every nonzero reference on identical
  candles. For zero report absolute error against provider precision.
  Rounding moved a near-zero MACD miss to another bar. Keep exact rule
  comparisons without an epsilon.

## Open questions and checks

These probes cover the [unresolved details](engine-semantics.md#open-decisions)
and the [remaining questions in the matrix](engine-test-matrix.md#decisions-to-settle-before-fixing-expected-results).

| Cases | What would settle the question |
| --- | --- |
| [HTTP-12, VAL-11](engine-test-matrix.md#request-bounds), REC-15 | Measure output bytes, symbol fan-out, precision cost, concurrency and cancellation at request deadlines before setting budgets. Verify real symbol aliases with provider examples. If retry support proceeds, test equivalent encodings, changed payloads, failures and expiry before specifying identity and error handling. |
| [VAL-08, VAL-14](engine-test-matrix.md#validation) | Remove a parameter used by a stored rule. Restart and retry a batch spanning that rule and another owner. Choose migration and isolation behavior that preserves atomicity. Exercise permanent configuration errors without blind retries. |
| [IND-09, IND-13, IND-14, IND-20](engine-test-matrix.md#indicators) | Compare incremental and recovered results with matching provider candles. Verify [disputed defaults, bounds and modes](indicator-research.md#defaults-and-exceptions), optional lines, MACD signal period 1 and fast ≥ slow, recursive warm-up depth, flat RSI and zero-base ROC. Stress unstable variance on nearly equal large inputs and intermediate overflow with representable means. |
| [WS-09, WS-12, WS-13, BAR-09](engine-test-matrix.md#websocket-and-candles) | Sweep clock skew around 60 s and burst suspect frames alongside good traffic. Measure false quarantines before defining retention, disposition and escalation. Vary REST arrival and missing rows to establish evidence for completeness and finality. |
| [COR-17, COR-19, COR-20](engine-test-matrix.md#websocket-candle-corrections), [GAP-13, GAP-14](engine-test-matrix.md#readiness-and-failed-observations) | Mix versioned and unversioned corrections, withhold confirmation and crash before durable intake. Determine which evidence permits recovery, how long to retry and how to handle permanent gaps without inventing continuity. |
| [DAY-11, DAY-13, DAY-14–16](engine-test-matrix.md#daily-windows-and-replay) | Cross-check venue calendars and provider rows at holidays, early closes and forex or crypto rollovers. Distinguish proven short listing history or a market closure from a missing row. Resolve conflicting revisions, absent prior pairs, polling delays and source precedence. |
| [RATE-06, RATE-07–10](engine-test-matrix.md#credits-load-and-failures) | Observe actual credit windows, reset evidence and WS subscription and reconnect charges. Race dispatch across resets with missing metadata and clock skew. Measure starvation under sustained repair before assigning shares. |
| [LOAD-13, LOAD-14](engine-test-matrix.md#credits-load-and-failures), COR-06 | Measure active calculation windows on busy symbols, older corrections, cold rebuilds, queue age, memory, disk and recovery time. Vary batches, checkpoints and raw history retention. If testing the fallback, stall or fail `fsync` across a deadline and restart during rotation. Verify durable prefixes before choosing sizes or timeouts. |
| [NEWS-06, NEWS-08, NEWS-09](engine-test-matrix.md#news) | Replay edits, ambiguous aliases, tracking versus article selectors, unreliable times and late redelivery across restart. Use those collisions and source coverage to settle identity rules, timestamp trust, polling, retention and metadata. |
