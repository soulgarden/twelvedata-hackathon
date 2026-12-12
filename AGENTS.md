# AGENTS.md — Twelve Data alert engine

Build a Go service that delivers one alert per firing, even across a crash.
Work in this repository. Keep the organizer's checkout and fixtures unchanged.

## Before changing code

- Read the [official brief](https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md)
  and [public checks](https://github.com/twelvedata/hackathon-backend/tree/2e3823144cdefe625be24935c35fd06313dd95b6/evals).
  The local reference checkout is `../../twelvedata/hackathon-backend` from this repository root.
  Follow organizer clarifications and the written contract where the public runner is more permissive.
- Follow the [architecture](docs/architecture.md) and approved decisions below.
  Use the [semantics](docs/engine-semantics.md) and [test matrix](docs/engine-test-matrix.md)
  for examples. For new scope, discuss the approach with the user first, draft a
  specification when needed and agree on it before starting work. Proceed directly
  with approved work. Verify each affected invariant and keep previous levels green.
- At least one of L1 or L2 must pass. Each level scores only if it passes in full.
  Ties favor code quality, then latency. Prioritize a working public service early.
- Keep a level-by-level status in the project README as implementation progresses.
  Record what was tested, on which build, and any missing evidence. Distinguish local tests,
  live checks and unverified assumptions. Hidden checks use different inputs.

## Coordination

- The lead sets scope and acceptance criteria, delegates edits, and verifies integrated results.
  Run disjoint work in parallel with clear ownership of files and interfaces.
- Choose the model and reasoning effort for each assignment by complexity and available
  provider limits. Prefer Astra, Opus or Sol for implementation. Gemini and Grok can also
  handle reviews and small tasks.
- Have an independent reviewer check the actual diff, tests or running build for each stage.
  Resolve findings and recheck the result before advancing.
- After independent verification, commit significant approved changes in focused commits
  limited to the approved files. Preserve unrelated work and leave pending drafts unstaged.
  Obtain separate authorization to push.

## Acceptance checklist

| Level | Evidence required to claim support |
| --- | --- |
| L1 Daily | REST prices and any daily API indicator with its parameters, nested `all` / `any`, exact backtest results by symbol and date over the last N closed trading days. |
| L2 Stream | Public HTTPS API and real Twelve Data WebSocket prices. Check every tick. Prove crossings, rearming, user isolation and no duplicates on crypto and forex. REST polling and injected ticks alone cannot prove L2. |
| L3 Restart | Send `SIGKILL` to the test engine and relaunch with the same storage. Rules and alerts survive, no repeats or losses of committed alerts, live stream resumes within 30 seconds. |
| L4 Indicators | Build candles from ticks for `1min`, `5min`, `1h`. Warm live symbols from `/time_series`. Compute `sma`, `ema`, `rsi`, `macd`, `bbands`, `roc` incrementally. Compare each to the API on identical closed candles within 0.5%. |
| L5 Stream load | Hundreds of users, thousands of rules, broad symbol coverage. Each tick visits only its symbol's rules. Demonstrate bounded memory, latency strictly under 1 second from WebSocket receipt at the engine before queueing to `detected_at`, and zero missing, extra or duplicate alerts. |
| L6 Fundamentals | Daily rules resolve arbitrary endpoint paths, array indexes and field-to-field comparisons. Missing data behaves correctly. |
| L7 Daily load | Hundreds of users and thousands of instruments stay within 610 credits/minute engine-wide. Prices reflect the last trading day, fundamentals are at most one day old. Verify behavior on `429`. |
| L8 Earnings and news | Support `/earnings` through `field` and fresh news through the same rules API. Document the news condition. Fire once per matching item per rule and symbol across polling and restarts. |
| L9 UI | Demonstrate a trader creating a rule, reviewing active rules and inspecting fired alerts without writing JSON. |

## Rules and time

- Use one evaluator for live ticks, injected ticks and daily replay. Support recursive
  `all`, `any` and `left op right`. Both sides accept `value`, `price`, `indicator` and `field`
  in their applicable contexts. Percentage change uses `roc`.
- Support `gt`, `gte`, `lt`, `lte`. For `crosses_above` require previous `left <= right`
  and current `left > right`. For `crosses_below` require previous `left >= right`
  and current `left < right`. Track both operands even when another branch short-circuits.
  A first observation can satisfy a threshold. A crossing needs a reliable preceding
  pair. Creation starts armed and must seed that pair when reliable history exists.
  With proven continuity, 99 before creation of a price crossing rule and 101 on
  the next tick fire `crosses_above 100`. Creation itself emits nothing and seeds
  no other latch.
  On the stream, an indicator crossing a fixed level is true only on the tick that closes
  the crossing candle. A price filter that matches on a later tick cannot reuse that crossing.
  Price can cross a held indicator value on any tick.
- Track the **whole condition** per `(rule_id, symbol)`. Emit once on becoming true.
  Rearm only after false. For `price > 100`, prices `99, 101, 102, 98, 105` fire at
  `101` and `105`, including if the engine restarts after `101` or `98`.
- Stream price is the current tick. Indicators use closed candles. Daily price is the
  close of the latest completed `1day` candle. Price-only rules work on ticks and in daily backtests.
  Inspect both sides of every comparison at every depth for dependencies. A `1day` indicator
  or a `field` selects daily evaluation when there are no intraday indicator operands.
  Reject intraday indicators mixed with daily indicators or fields anywhere in a tree
  with `400`. Reject constant-only trees, but allow constant comparisons within a
  data-dependent tree. Reject daily and news rules on `EVAL:` symbols. Backtests reject any
  `EVAL:` symbol, intraday indicator or news condition with `400`.
- Evaluate live daily rules in order from the first actual session close strictly after
  activation. Confirm the market session has closed and use its close instant in UTC.
  Defer uncertain closes. Daily corrections affect future evaluations and fresh replays
  only. Preserve historical alerts.
- At creation, validate against the [local catalog](app/engine/service/catalog.go) of
  102 daily methods without REST calls. Allow only the six L4 methods on streams.
  Check calculation parameter types, enums, verified bounds and combinations.
  Return `400` with the path for unknown or unsupported names, invalid or unknown
  parameters and overrides of engine controls such as `symbol`, `apikey`, `order`,
  `outputsize` and `dp`. Forward only supplied calculation parameters to daily endpoints.
- Resolve `indicator.output` locally by exact key, including a sole line such as
  `maxidx` for `maxindex`. Default to the first applicable catalog line for the
  parameters, independent of JSON key order. For `macd`,
  the lines are `macd` (default), `macd_signal` and `macd_hist`. For `bbands`, the lines
  are `upper_band` (default), `middle_band` and `lower_band`.
- Replay each symbol's closed API candles in chronological order and align series by date.
  Start armed for the first candle in the requested window. Use pre-window data only
  for crossing history and indicator warm-up. Count all closed candles including
  earlier history. SMA(N) first qualifies at N and RSI(N) at N+1. Never infer
  readiness from zero. Keep replay state and alerts isolated
  from live state. The public 30-day window uses US trading days for stocks and ETFs
  and calendar days for crypto and forex. A proven shorter history is valid. Incomplete
  required inputs fail the entire replay with `503`.
- Resolve `field` as endpoint plus path, e.g. `earnings.earnings.0.surprise_prc`.
  Match case exactly, use canonical zero-based array indexes and accept numeric strings
  without units. Treat null and nonnumeric field values as missing. Use a successful
  snapshot at most 24 hours old even when daily evaluation is delayed.
  Backtests apply one current snapshot to the whole window, so field values may include
  information published after the candle date.
- A confirmed missing, unready, undefined or unrepresentable operand makes only
  its comparison false and invalidates that comparison's previous pair. If another
  branch fires under `any`, keep `null` at that operand path in `values` and retain
  all valid numbers, including genuine zeros. A pending or failed required fetch
  blocks the entire rule for that symbol even under `any`. Preserve live state
  and fail the whole backtest with `503` if required data stays unavailable.
- Accept news only as the entire condition `{"news":{}}`. Fire per rule and symbol
  for each distinct item published strictly after activation. For undated items use
  the first successful fetch as a silent baseline. Set `triggered_at` for newly seen
  undated items to their first observation time. Persist identities across restarts.
  Prefer provider ID, then canonical URL, then a hash of source, publication time and
  headline. News has no ordinary condition latch.

## Stream processing

- L1–L3 cover daily data, price streams and restart. Treat intraday indicator
  processing and stream load requirements below as L4/L5 targets.
- Route real and injected ticks through the same candle, indicator, rule and alert pipeline.
  The organizer leaves how to handle empty intervals to the team. The approved project policy
  skips empty intervals for both WebSocket and `EVAL:`. On the first real or injected tick in a
  later interval, close the last populated candle and update its indicators before processing
  the arriving tick. Never synthesize ticks, prices or candles. Wall-clock time alone never
  closes candles, advances indicators or evaluates stream rules.
- Warm up real-stream indicators with finalized `/time_series` candles. Buffer affected
  work from the first tick in receipt order and let unaffected rules proceed. Merge
  REST and WebSocket data once, excluding future candles at each evaluation position.
  `EVAL:` symbols receive ticks exclusively from `/eval/ticks` and have no WebSocket
  subscription or historical warm-up.
- A WebSocket timestamp identifies the price's minute. Capture receipt time at the engine
  before queueing and use it as `triggered_at` when the tick fires. Measure L5 latency from
  that receipt time to `detected_at`.
- On WebSocket only, quarantine a frame when the start of its provider minute is
  strictly later than receipt plus 60 seconds. Exactly 60 seconds passes. Skip
  malformed frames. Warn and count each rejection without advancing the accepted
  minute or evaluation state. Keep future `EVAL:` timestamps valid.
- A valid WebSocket price corrects a close if and only if its provider minute
  precedes the greatest accepted WebSocket minute for that symbol. The first
  valid frame for a symbol and equal minutes are ordinary. Neither REST nor wall
  time advances this boundary. Restore it on restart without assuming continuity.
  Use REST for history and repair. Exclude current and future candles at each
  position, apply each close once and prevent stale responses from undoing newer
  corrections. Order repeated corrections by provider revision when available,
  otherwise by receipt. Deduplicate only proven duplicates.
- The approved project correction policy recomputes affected candles, including affected
  `5min` and `1h` candles, and dependent indicators in data order before further evaluations
  for the symbol. Recover the previous left and right operand pairs for crossings from corrected
  history as of the last evaluated position. Preserve the current stream price, evaluation
  position and the whole condition's armed state. The correction itself triggers
  no rule evaluation, rearming or retroactive alert. Preserve
  existing alerts and their original `values` snapshots. Timestamp regressions in `EVAL:`
  still reject the whole batch with `400`.
- After a disconnect without proven continuity, recover available ticks in order and
  repair missing closed candles via REST. A gap alone never rearms the rule. Without
  a reliable preceding pair, the first valid observation seeds a pair and cannot
  establish a crossing. Quiet periods with known continuity remain ordinary.
- Injected ticks drive time by their input timestamps. Set `triggered_at` to the exact
  timestamp of the input tick that fires the rule. Use real WebSocket receipt times for
  L5 latency evidence.

## Pending research

- Verify indicator formulas, initialization and correction history depth against the
  provider. Establish queue capacities, batch sizes, checkpoint frequency and RAM
  and disk history depths from measurements. Benchmark the PostgreSQL inbox under load.

## HTTP contract

OpenAPI is the source of truth for the Engine API and recursive rule schema. Update the
spec first, regenerate Go bindings, and make manual changes in the handwritten code. Scope
every user operation to the path's `user_id`, including lookup, backtest and delete. Use the
exact JSON envelopes. The Engine API is public and requires no authentication.

| Request | Required behavior |
| --- | --- |
| `POST /users/{user_id}/rules` | Accept `name`, `symbols`, `condition`. Return `201` with `rule_id`. |
| `GET /users/{user_id}/rules` | Return `rules` with IDs and original definitions. A fresh user gets `200 {"rules":[]}`. |
| `DELETE /users/{user_id}/rules/{rule_id}` | Return `204`. Remove the rule from listing and future evaluation. Retain alerts. |
| `GET /users/{user_id}/alerts?since=...` | Filter by `detected_at >= since` or return all if omitted. Order oldest first, breaking ties by insertion order. Return `{"alerts":[]}` if empty. |
| `GET /users/{user_id}/rules/{rule_id}/backtest?days=30` | Default to 30 days. Return `alerts` with `symbol`, candle date `triggered_at` as `YYYY-MM-DD`, and `values`. |
| `POST /eval/ticks` | Accept `{"ticks":[...]}` with `symbol`, `price`, `timestamp`. Return `200 {"accepted":N}` only after commit and immediate read visibility. |

- Return `404` for unknown, deleted or other users' rules on delete and backtest.
  Key each firing's `values` by operand path.
- For each user, poll with `since` set to the greatest server `detected_at` seen
  so far minus 30 seconds. Deduplicate by `alert_id` and periodically reconcile
  all retained alerts without `since` to catch late commits and clock shifts.
- Live alerts include unique `alert_id`, `rule_id`, `symbol`, `triggered_at`, `detected_at`
  and `values` at firing. `detected_at` records when the engine detected the firing. For daily
  evaluation, `triggered_at` is the candle's time. For stream evaluation, use the rules above.
  Use UTC RFC 3339 with a trailing `Z`. Format ordinary alert timestamps
  with three or six fractional digits when they represent the exact value,
  for compatibility with the runner on older Python versions. Preserve full input precision
  for ordering and event timestamps. Record any runner parse limitation for higher precision.
- Return `400` for malformed JSON, empty symbols, missing operands, unknown operators or
  operands, unsupported intervals and unknown indicator outputs. Every `400` returns
  `{"error":"..."}` with an actionable reason. Identify the offending field or tick index.
- Deploy `POST /eval/ticks` without authentication. The organizer sends only
  `Content-Type: application/json`. Keep the Twelve Data API key server-side.
- Inject only `EVAL:` symbols. Accept finite prices including zero and negatives,
  future timestamps and empty batches (`{"accepted":0}`). Process equal timestamps
  as distinct events in array order. Defer optional `Idempotency-Key` support until
  all planned work is complete and only consider it if time remains.
- Serialize validation and processing per symbol across concurrent injected batches. Reject the
  whole batch with `400` if a timestamp precedes the previous tick for that symbol. Process all
  ticks in order per symbol and commit the whole batch before responding with success. A rejected
  batch leaves durable and in-memory state unchanged even if its final tick fails and it spans
  multiple symbols.

## Implementation and review

- Follow the organizer's Go conventions. Use `app/<domain>/{controller,service,repository,worker}`
  where needed, a thin `main.go`, Cobra run modes, `gin.New()` with explicit middleware,
  `log/slog`, and standard `testing` without testify or mock generators. Prefer the standard library.
- Use `kin-openapi` in controllers to validate request envelopes against the
  embedded contract. Use `go-playground/validator/v10` for domain parameters.
  Keep custom checks for rule semantics and report the offending field path.
- Define named string constants near their use in production code. Keep transport
  concerns in controllers, domain logic in services and persistence in repositories.
  Store SQL in separate `.sql` files in the repository package and embed them with
  `//go:embed`.
- Keep operand resolution, comparisons and data sources independently extensible. Adding one
  operator should not require edits across transports, storage and evaluation loops.
  Introduce abstractions only for behavior used today.
- Run one Go process via `make run` (`go run . serve`). Generate strict Gin handlers
  and types from OpenAPI 3.0.3 with `oapi-codegen`. Track `api/openapi.yaml`,
  `api/oapi-codegen.yaml`, `go.mod` and `go.sum`. Leave the generated
  `app/engine/controller/api/api.gen.go` ignored and never edit it manually.
- Run one active engine per PostgreSQL database via `pgxpool`. Publish a new
  active rule version only on successful creation or deletion commit. Capture
  it when reading each WebSocket frame and preserve it through recovery.
  This versioning work is in progress. For L5, index rules by symbol in RAM,
  share calculations and keep history and checkpoints on disk.
- Append WebSocket inputs to the PostgreSQL inbox in batches before evaluation.
  Resume committed pending inputs in order on restart. A socket read alone does
  not guarantee recovery. Only if intake proves to be the bottleneck, replace the inbox
  with one local segmented journal using group `fsync`. Never dual-write inputs.
  Rotate safely according to [consumer progress](docs/architecture.md#l4-and-l5-targets).
  Apply backpressure and report gaps for all affected symbols.
- Commit alerts, processing cursors and state together in PostgreSQL. Include rearming, previous values,
  timestamps, open candles and indicator state or equivalent replay data for both live and
  `EVAL:` symbols. Recover from durable state after `kill -9`. Restore live subscriptions
  promptly without waiting for bulk warm-up. Document any upstream replay limitations.
- Persist one 610-credit/minute budget across all users, workers, warm-ups and retries. The brief charges
  one credit per endpoint call, including fundamentals and analyst data. Cache by request
  parameters and coalesce concurrent identical requests. On `429`, wait until the next minute.
- Keep credentials out of code, logs, URLs in error messages, test artifacts and Git.
  Use runtime secrets and synthetic test values. Never commit transcripts or local eval state.

## Verification and handoff

Run all validators through the Makefile from this repository root. Use `make check`
for aggregate offline validation. The Go checks require empty output from
`gofmt -l .`, passing `CGO_ENABLED=1 go test -race ./...`, and passing
`golangci-lint run ./...` with default settings. Tests and lint run in both Go
modules. Make targets including `run`, `build`, `test`, `lint` and `check` generate
bindings as needed. On a fresh clone run `make generate` before direct Go commands.

Start Compose with `make db-up` and run `make check-local` while PostgreSQL is
running. It builds the engine, runs offline checks and tests PostgreSQL in
temporary schemas. Its smoke test restarts only its own child process. This
covers injected ticks and a subset of the organizer checks. Live stream
recovery still requires the separate public run below.

Set `BASE_URL` to the running test engine URL without credentials, a query or a
fragment. `EVAL_DIR` defaults to the neighboring organizer checkout's `evals`
directory. Set it to the `evals` directory of a separate checkout if needed.
For each new public run, create a fresh, empty, absolute `STATE_DIR` outside
both checkouts.

For the full sequence in one interactive session, run
`make check-full BASE_URL="$BASE_URL" STATE_DIR="$(mktemp -d)"`. Pass `EVAL_DIR`
if you use a separate organizer checkout. After the offline and full public
checks pass and stream state is saved, the target prompts you to send `SIGKILL`
to the authorized test engine and relaunch it with the same storage and URL.
Type `restarted` after relaunch to run the restart check.

For separate invocations, start with the following commands. Use `make check-all`
with the same arguments in place of `make eval` to include offline checks before
the full original public run.

```sh
EVAL_DIR="${EVAL_DIR:-../../twelvedata/hackathon-backend/evals}"
STATE_DIR="$(mktemp -d)"
make eval BASE_URL="$BASE_URL" EVAL_DIR="$EVAL_DIR" STATE_DIR="$STATE_DIR"
```

Confirm that the stream checks passed and that `$STATE_DIR/state.json` exists.
With authorization, send `SIGKILL` to the test engine and relaunch it with the
same storage. Carry forward the original `BASE_URL`, `EVAL_DIR` and `STATE_DIR`
across agent shell invocations and run the restart check immediately.

```sh
make eval-restart BASE_URL="$BASE_URL" EVAL_DIR="$EVAL_DIR" STATE_DIR="$STATE_DIR"
```

- Check the public HTTPS URL from outside the deployment and check clock skew when
  measuring latency. The runner creates real rules. After verification, delete only the
  rules created by your test runs.
- L1's estimate requires reachability, validation, CRUD and daily checks. L2's estimate
  requires reachability, validation, CRUD and stream.
  Validation includes creating a daily RSI rule (V07) and a stream crossing rule (V08).
  Inspect each run's section results and exit status. A full L1 and L2 score can coexist
  with failing fundamentals. The runner scores restart separately, and its score covers L1–L3.
- Check `valid_until` and `valid_note` in `public_cases.json` before comparing live results.
  Use `public_candles.json` to reproduce fixture expectations in offline tests.
- Add direct tests for `POST /eval/ticks` with only `Content-Type: application/json`
  and no credentials. Cover success, actionable `400` errors for malformed JSON,
  invalid ticks and timestamp regressions, whole-batch rollback across symbols, exact
  triggering input timestamps, immediate reads and restart. The public runner skips this
  endpoint. Time recovery independently because the runner waits 30 seconds before creating
  its new stream rule.
  The restart check compares alert counts. Verify that pre-restart alert IDs and timestamps
  survive the restart.
- Use controlled stream sequences to verify first-tick live warm-up, no `EVAL:` warm-up,
  and cold comparisons under `any`. For both sources, advance a test clock across interval
  boundaries without ticks and check that candles, indicators and evaluations stay unchanged.
  Then send a tick whose timestamp skips several intervals. Check that it closes the last
  populated candle and updates indicators before normal processing, with no synthetic candles.
  Cover `1min`, `5min` and `1h`.
- Test an indicator crossing with a price filter that matches only on later ticks, and a price
  crossing a held indicator between candle closes. Use a WebSocket tick with distinct minute
  and receipt times to check candle assignment and `triggered_at`.
- Advance the test clock and accept a newer provider minute for another symbol. Verify that a
  tick from the previous wall-clock minute follows normal processing if its own symbol has
  yet to accept a later provider minute.
- Correct an existing closed WebSocket minute with distinct provider and receipt times.
  Compare affected candles and indicators to replay of the corrected data. Check that the next
  real tick uses corrected previous crossing pairs and the armed state from before the correction.
  Compare current price, armed state and full persisted alerts including `values` immediately
  before and after the correction. Verify that correction processing stays within documented
  queue and history bounds during a long stream.
- Test transient data failures and loading for state preservation, and delayed daily evaluation
  for current fields.
- Under load record the workload, WebSocket receipt-to-detection distribution and maximum,
  queue depth, memory growth, credit use and alert discrepancies. Include queueing time in
  the L5 measurement.

## Submission

- **12 December 2026, 19:12** — deliver the public HTTPS URL, repository and README covering
  startup, verified levels, rule lookup, duplicate prevention and credit usage. Keep the
  service reachable during the day and after submission. **19:45** — live restart demo,
  no slides. The brief leaves the time zone unspecified.
- **By 19:12**, separately upload the zipped `ai-transcripts/` folder with tool-prefixed
  filenames. Preserve every task session, including delegated reviews and work in both
  checkouts. Export before closing tools that discard history. Remove only secrets and
  personal messages. Keep the archive outside Git. Confirm the upload location with the
  organizer since the [transcript instructions](https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/ai-transcripts-export.md)
  still show a placeholder.
