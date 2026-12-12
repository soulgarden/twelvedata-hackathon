# Alert engine decision log

[Guide](../README.md) · [Rule behavior](engine-semantics.md) · [Open questions and checks](#open-questions-and-checks)

**12 December 2026.** This log records why the project chose its policies
within the [brief][brief] and [organizer answers](engine-test-matrix.md#direct-organizer-answers).
[Rule behavior](engine-semantics.md) defines the effects on state. The
[matrix](engine-test-matrix.md) gives reproducible cases. Implementation
details belong in [Architecture](architecture.md) and run evidence in
[verification status](../README.md#verification-status). When revising a
decision, keep the counterexample that prompted the change and update
the affected expectations and tests.

## Revised decisions

**BAR-07 · [Classifying an older minute](engine-semantics.md#websocket-history-and-ticks).**
Originally, REST finalization could turn an ordinary WebSocket price into a
correction. With no previous WebSocket minute, a 12:34 price of 101 could
fire `price > 100` if it arrived before REST finalized 12:34 and stay
silent if REST won the race. Using only that symbol's accepted WebSocket
minutes removed the dependency on request latency. See both orders in
[BAR-07, BAR-10 and BAR-11](engine-test-matrix.md#websocket-and-candles).

**OWN-03 · [The first eligible tick](engine-semantics.md#ownership-and-activation).**
Always starting with an empty pair missed the [guide's crossing](../README.md#trigger-a-crossing)
from 99 before creation to 101 after it. Separating the symbol's history
from the new rule's armed state allows that firing without inheriting
another rule's decisions. A daily close cannot establish which tick came
immediately before 101. See [OWN-03 and OWN-09](engine-test-matrix.md#ownership-and-activation)
and [INJ-10, INJ-15 and INJ-16](engine-test-matrix.md#injected-ticks-and-transactions).

## Approved policies

### Observations and rule lifetime

- [One clock per rule](engine-semantics.md#which-observations-count) avoids
  combining intraday facts with daily rows that cannot reconstruct them.
  A separate replay lets a trader ask what a price rule would have done
  at the close without changing live sampling.
- [Root rearming](engine-semantics.md#one-evaluator-for-ordinary-rules)
  prevents a duplicate when the winning branch changes. Tracking every
  pair prevents a skipped branch from reviving a stale crossing.
- [Membership at receipt](engine-semantics.md#ownership-and-activation)
  keeps queue delay and recovery from changing who gets an alert. An
  [atomic injection](engine-semantics.md#injected-batches) likewise gives
  a concurrent rule change one unambiguous place in the sequence.

### HTTP and data inputs

- [HTTP-12 and HTTP-13](engine-test-matrix.md#http-contract). Strict queries
  avoid silently broadening a read. Rounding can hide a regression or include
  an earlier detection. A late commit can escape even an overlapping poll,
  which is why [reads](engine-semantics.md#alert-identity-and-recovery)
  also need periodic reconciliation by ID.
- [VAL-08, VAL-11, VAL-13 and VAL-14](engine-test-matrix.md#validation).
  Silent name normalization could merge streams or overwrite a condition.
  A local catalog catches mistakes without spending credits and keeps
  callers from changing the engine's data window.
- [IND-09, IND-13, IND-14 and IND-20](engine-test-matrix.md#indicators).
  JSON order can select the wrong band. A padded zero can look like a real
  signal. These risks motivated [declared line order](engine-semantics.md#selecting-an-indicator-line)
  and readiness based on closed history. Intermediate overflow alone says
  nothing about whether the final value fits.
- [FLD-11](engine-test-matrix.md#fundamentals-and-earnings) and
  [GAP-01–07](engine-test-matrix.md#readiness-and-failed-observations).
  Treating a failed fetch as a [missing value](engine-semantics.md#cold-indicators-missing-fields-and-outages)
  could rearm a rule during an outage. A fixed current field snapshot makes
  one replay consistent at the cost of possible look-ahead bias.

### Stream order and recovery

- [WS-09](engine-test-matrix.md#websocket-and-candles) guards against a
  single future frame turning subsequent good ticks into corrections.
  [BAR-09](engine-test-matrix.md#warm-up-overlap) protects first-tick
  evaluation from missing early inputs or seeing later prices.
- Q3 left [empty intervals](engine-semantics.md#candle-changes-and-crossings)
  to the team. Skipping them on both feeds avoids invented prices. Q5
  prevents a later filter match from reusing an indicator crossing.
- [COR-06 and COR-17](engine-semantics.md#websocket-corrections). One close
  cannot establish a full candle. Keeping uncertainty visible avoids
  inventing extrema. Repairing the previous pair prevents false crossings
  while preserving what users actually saw.
- [GAP-08](engine-semantics.md#crossing-a-gap). Repairing candles can restore
  an indicator without recovering the ticks that would prove a crossing.
  Saving silent transitions matters too. A lost false check can suppress
  the next genuine alert after restart.

### Daily sessions, credits and news

- [DAY-11 and DAY-13](engine-semantics.md#daily-data-and-replay). Waiting
  for a later row delays Friday's alert through the weekend. Applying a
  confirmed revision too late can invent a crossing. If yesterday's 99
  becomes 101, today's 102 never crossed above 100. Using the revised
  pair for future checks leaves earlier live alerts auditable.
- [RATE-06](engine-semantics.md#shared-provider-budget). A crash can hide
  a charged request's response. Reserving first prevents overspending.
  Minimum shares in the scheduling target keep a repair backlog from
  starving daily checks.
- [NEWS-06](engine-semantics.md#news). A Boolean latch would suppress a
  second article. Per-item identity handles repeated pages and late IDs.
  A silent baseline avoids treating an entire undated archive as fresh.

## Load and conditional choices

[Partitioning by symbol](architecture.md#l4-and-l5-targets) limits how
much work a busy symbol can impose on others. The project chose a
[single durable input path](architecture.md#input-and-recovery) because
two stores could disagree after a crash. A [local journal](architecture.md#overload-and-storage)
would add a dependency on the host disk. Its cost is justified only if
measurements show that PostgreSQL intake limits throughput.

**REC-15 is deferred.** Equal-time ticks can be legitimate, so payload
equality alone cannot identify a retry. Only if time remains after planned
work, consider an opt-in `Idempotency-Key` scoped to method and concrete
path. The proposal commits request identity and response with the batch
for 24 hours. Concurrent duplicates wait, identical retries receive the
original result and changed payloads get `409` without changes.
[REC-07 and REC-14–15](engine-test-matrix.md#restart-and-redelivery)
distinguish this proposal from today's independent requests.

## Numbers to validate

The [API](../api/openapi.yaml) defines enforced limits. Test the
[proposed size and depth limits](engine-test-matrix.md#request-bounds)
against snapshot growth and the [in-memory history window](engine-test-matrix.md#correction-history-and-recovery)
against rebuild cost. Evicting a candle from memory never ends the
obligation to repair it.

## Open questions and checks

This register tracks the 20 original questions by matrix ID and the
follow-up cases. Only **COR-17** and **DAY-16** still lack a complete
expected outcome. Keep their [agreed behavior](engine-test-matrix.md#decisions-to-settle-before-fixing-expected-results)
separate from the missing decisions. The other rows identify evidence
needed to refine or validate adopted policies.

| Area and cases | Evidence needed |
| --- | --- |
| [COR-17](engine-test-matrix.md#websocket-candle-corrections) | Mix versioned and unversioned closes, withhold REST confirmation and crash before durable intake. Identify authoritative ordering and replay evidence. Decide when to escalate or stop retrying if confirmation or evidence never arrives. Test across restart without assuming continuity. |
| [DAY-16](engine-test-matrix.md#daily-windows-and-replay) | Reverse conflicting unversioned closes and confirm each candidate separately. Select an authoritative source, precedence and escalation deadline that give the same result regardless of row order. Check that pending live dates and failed replay recover consistently. |
| [HTTP-12, HTTP-13](engine-test-matrix.md#http-contract) | Measure exact comparisons on long fractional inputs and test late commits beyond the 30-second overlap, clock shifts and restart. Use reconciliation cost and observed delay to choose a full-history polling cadence. |
| [VAL-11, VAL-09](engine-test-matrix.md#request-bounds) | Test just below, at and above each proposed limit. The example under 0.5 MiB expands to over 17 MiB of values. Measure output and total bytes, symbol fan-out, operations, long inputs, concurrency and cancellation at deadlines before setting budgets or an explicit overflow policy. Verify real symbol aliases with provider examples. |
| [VAL-08, VAL-14](engine-test-matrix.md#validation), GAP-11 | Remove a parameter used by a stored rule. Restart and retry a batch spanning that rule and another owner. Choose migration, isolation and permanent configuration error recovery that preserve atomicity and prevent blind retries. |
| [IND-09, IND-20](indicator-research.md#precision-near-zero) | Compare incremental, corrected and recovered outputs on identical candles. Measure relative error against 0.5% for every nonzero reference, including tiny values, and absolute error at zero against provider precision. Stress flat RSI, zero-base ROC, intermediate overflow and variance of nearly equal large inputs against a high-precision reference before selecting numerical methods. |
| [IND-13, IND-14](indicator-research.md#defaults-and-exceptions), IND-17, IND-19 | Resolve disputed defaults, parameter bounds, modes and optional or parameter-dependent lines. Check MACD signal period 1 and fast ≥ slow. Compare cold starts and progressively longer histories against [candidate calculations](indicator-research.md#candidate-calculations) to establish lookbacks, initialization and recursive warm-up depth. |
| [FLD-11](engine-test-matrix.md#fundamentals-and-earnings) | Check numeric strings, overflow beside valid fields, dotted keys and numeric object keys in both orders. Verify that only the affected operand is lost. Distinguish provider evidence of absence from an incomplete response. |
| [REC-15, REC-14](engine-test-matrix.md#restart-and-redelivery) | If the optional design proceeds, compare equivalent encodings, changed payloads, concurrent requests, rollback, restart and expiry. Decide payload equivalence, error retention and when failed requests release their keys. |
| [WS-09, WS-11–13](engine-test-matrix.md#websocket-and-candles) | Sweep clock skew across the [frame guard](engine-semantics.md#websocket-history-and-ticks) and mix suspect bursts with good traffic. Measure false quarantines before setting retention, release, reclassification, discard and escalation thresholds. |
| [BAR-09, BAR-07, BAR-11](engine-test-matrix.md#warm-up-overlap), [GAP-08, GAP-13–14](engine-test-matrix.md#readiness-and-failed-observations) | Vary REST arrival, provisional rows and missing history. Establish evidence of coverage, freshness and finality. Withhold repair across restart to choose retry intervals, horizons and handling of permanently missing data. |
| [COR-06, COR-16, COR-19–20](engine-test-matrix.md#correction-history-and-recovery) | Compare older corrections and cold rebuilds with full ordered history. Vary checkpoint cadence, raw event retention and recomputation depth. Use repeated revisions with and without original events to decide when approximate extrema can safely narrow. |
| [LOAD-09–10, LOAD-13–14](engine-test-matrix.md#credits-load-and-failures) | Benchmark PostgreSQL intake under sustained pressure from busy symbols. Use the [overload and storage checks](architecture.md#overload-and-storage) to choose sizes and deadlines. Test a stalled consumer and interrupted flush during rotation if the fallback is needed. |
| [DAY-11, DAY-13, DAY-09, DAY-14–15](engine-test-matrix.md#daily-windows-and-replay) | Cross-check venue calendars and provider confirmations at holidays, early closes, daylight saving changes and forex or crypto rollovers. Choose session boundaries, source precedence, polling delays and retry schedules. Distinguish short listings from missing rows and test revisions without a reliable previous pair. |
| [RATE-06, RATE-07–10](engine-test-matrix.md#credits-load-and-failures) | Compare fixed and rolling credit windows, reset evidence and WebSocket subscription and reconnect charges. Race dispatch across resets with stale or unordered headers, missing metadata and clock jumps. Measure starvation under sustained repair before setting minimum shares and retries. |
| [NEWS-06, NEWS-07–09](engine-test-matrix.md#news-identity-and-time) | Replay edits, ambiguous aliases, tracking keys versus article selectors, unreliable dates and late redelivery across restart. Test an undated baseline item that later gains a reliable time. Use collisions and source coverage to settle eligibility, timestamp trust, sources, polling, retention of items and identities, and metadata fields. |

[Back to Rule behavior](engine-semantics.md) · [Back to the guide](../README.md)

[brief]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md
