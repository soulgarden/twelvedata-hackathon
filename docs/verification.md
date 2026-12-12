# Verification

[Guide](../README.md) · [Previous: Architecture](architecture.md) · [Next: Deployment](deployment.md)

[Prerequisites](#prerequisites) · [Local checks](#local-checks) · [Local results](#local-results) · [Public checks and restart](#public-checks-and-restart) · [Reading the results](#reading-the-results) · [Independent checks](#independent-checks) · [Acceptance checklist](#acceptance-checklist) · [Submission](#submission)

Use the [README status table](../README.md#verification-status) for past
results. This chapter explains how to collect evidence for a specific build.
The [test matrix](engine-test-matrix.md) gives scenarios and distinguishes
the brief, organizer answers, fixtures, API contract, project decisions,
suggested tests and open questions.

## Prerequisites

Run [Makefile](../Makefile) targets from the repository root. Start with
Go 1.26+, Node.js 24 with npm and GNU Make. For the offline suite,
install a C compiler for the race detector, `golangci-lint`, Python 3.8+,
Helm and Mike Farah's `yq` v4.
The [organizer's checks](https://github.com/twelvedata/hackathon-backend/tree/2e3823144cdefe625be24935c35fd06313dd95b6/evals)
use the Python standard library. Leave the runner and fixtures unchanged.
`EVAL_DIR` defaults to `../../twelvedata/hackathon-backend/evals`. To use
a different checkout, set it to that checkout's `evals` directory.

- **UI.** `make web-ci` installs locked dependencies with `npm ci`.
  `make web-build` and `make web-test` each depend on it. The first builds
  Vue with Vite and the second runs the Node tests. Populate the npm cache
  before working offline. Both `make run` and `make build` build the UI
  before Go embeds it. The running engine needs no Node process.
- **Build.** `make build` produces `bin/engine`. Set `DATABASE_URL` before
  running `bin/engine serve`. `make run` builds a temporary executable and
  supplies local defaults for `DATABASE_URL` and `HTTP_ADDR`. Both accept
  overrides from the environment. Make generates Go bindings as needed.
  On a fresh clone run `make generate web-build` before direct Go commands.
- **Database.** Use Docker Compose v2 for `make db-up`, `make db-status`
  and `make db-down`. If you change `POSTGRES_PORT`, use the same value
  for Compose, the engine and checks. Alternatively, supply an isolated local
  `TEST_DATABASE_URL` for the checks below. The combined targets require a
  PostgreSQL URL with a user, `127.0.0.1`, port and database. The only allowed
  query is `?sslmode=disable`. Tests use temporary schemas.
- **Provider access.** Only use real feeds with authorization. They spend
  credits. For [manual startup](../README.md#run-locally), supply
  `TWELVEDATA_API_KEY` through the engine environment. Leave it unset for
  offline work. The live test harness accepts either that variable or
  `TWELVEDATA_API_KEY_FILE` pointing to a private file outside the repository.
  Only the harness reads the file and passes the key to its engine. Make
  rejects command-line assignments for both variables. Build tools, offline
  tests and Python checks receive neither. Keep secrets and secret file paths
  out of commands, logs, test artifacts and Git.

## Local checks

For every target below except `make check`, first run `make db-up` or
supply a local `TEST_DATABASE_URL`. Tests start their own engines and send
`SIGKILL` only to their own test processes. No public URL is needed.

| Command | What it checks |
| --- | --- |
| `make check` | Offline checks without a running database or provider. Builds and tests the UI. Verifies modules, OpenAPI, organizer fixtures, generated code, formatting, race tests, lint and Helm. |
| `make check-local` | With PostgreSQL running, builds the binary, runs `check`, then integration tests, organizer validation and CRUD, and an injected crossing across two restarts. |
| `make check-levels` | Runs `check-local` first, then the original runner against loopback REST and WebSocket fakes. Checks subscriptions, rearming and restart on the same storage. |
| `make check-live-levels` | Builds a local engine with real Twelve Data feeds. See the [Makefile](../Makefile) for the default `LIVE_ONLY` sections. Stream includes restart. This target runs separately from `check-local`. |
| `make check-live-levels LIVE_ONLY=daily` | Runs the daily section only. Skips stream and restart. |
| `make check-live-levels LIVE_ONLY=fundamentals` | Runs F01–F03 and checks the empty F03 response directly. Skips stream and restart. |
| `make check-live-levels LIVE_ONLY=stream` | Runs the stream section and restart. All three single-section shortcuts omit validation and CRUD. |

The offline Go checks require empty output from `gofmt -l .`. In both Go
modules, `CGO_ENABLED=1 go test -race ./...` and `golangci-lint run ./...`
with default settings must pass. Use `make check-fmt`, `make test` and
`make lint` to repeat these checks individually.

The [local smoke test](../smoke_test.go) exercises the crossing from
[Trigger a crossing](../README.md#trigger-a-crossing), part of **OWN-03**.
It saves 99, creates the rule and checks that creation emits nothing.
After a restart, 101 must produce one alert with the exact input time.
A second restart must preserve that alert unchanged. See the
[test matrix](engine-test-matrix.md) for the threshold, WebSocket and
missing-history variants.

The [fake provider](../market_smoke_test.go) uses `public_candles.json`,
adds synthetic daily history for warm-up and scripts WebSocket prices.
The [live harness](../live_smoke_test.go) also uses local HTTP. Both default
to validation, CRUD, daily, fundamentals and stream, followed by restart.
For the pinned fixtures, default runs drop daily at 00:00 UTC on 13 December
2026 and fundamentals at 00:00 UTC on 14 December. Explicit requests for
an expired section fail. Check the sections actually run.

When fundamentals run, the harness requires F01–F03 and repeats F03 under
a separate user to require HTTP `200` with `{"alerts":[]}`. The fake can
return a positive earnings surprise for SPY. Its daily metadata identifies
an ETF, so the engine [skips that earnings request](engine-semantics.md#fundamentals-and-earnings).
For the embedded UI, follow the [demo script](l9-ui.md#demo-script) and
[acceptance criteria](l9-ui.md#acceptance-criteria) separately.

## Local results

**Clean archive of `d60f2b4` with Vue, 12 December 2026.** With PostgreSQL
and simulated REST and WebSocket feeds, `make check-levels` passed **39/39**
organizer checks and **3/3** after restart. `npm test` passed **21/21**.

**L9 browser checks.** Desktop and mobile Chromium passed the local workflow
with Go and PostgreSQL. Creating a rule and sending 99 → 101 → 102 produced
one alert. The alert inspector, user switching and rule deletion also passed.
This run preceded the final change to show both timestamps for deleted rules.

**Go coverage on `a495751`.** With the race detector enabled, unit tests
and local fakes covered 66.51% of module statements. Adding PostgreSQL
integration and smoke tests raised coverage to 78.53%. For handwritten Go
the figures were 77.21% and 91.88%, respectively.

**Earlier candidate with live REST and WebSocket, 12 December 2026.**
The engine ran locally over HTTP with PostgreSQL. Engine SHA-256
`ac3be650027590948f22f4021d4a43a94d4171c4745cca2775ce93807598693f`
includes the ETF fix and predates the empty replay window fix and final UI
build. The organizer's runner passed **39/39** checks including reachability
1/1, validation 8/8, CRUD 5/5, daily 13/13, fundamentals 3/3 (F01–F03)
and stream 9/9. Detection latency was 320 ms median and 321 ms maximum.
After `SIGKILL` and relaunch on the same storage, restart passed **3/3**.
Measured from the kill, the engine received a BTC/USD tick at 430.847 ms
and the observer saw it marked processed at 529.036 ms. All 42 baseline
alerts across all users survived. These timings measure recovery separately
from stream detection latency.

**Earlier build `adc9bc3`.** Two isolated runs used simulated feeds and
live feeds respectively. Each passed validation 8/8, CRUD 5/5, daily 13/13,
stream 9/9 and restart 3/3. Neither tested load. The live run measured
12 ms median and 13 ms maximum detection latency across three alerts.
After `SIGKILL`, an independent observer saw the restored ETH/USD
subscription receive a tick at 1.885 s and PostgreSQL mark it processed
at 1.936 s. All 20 rules and three alerts for the test user remained
unchanged. An independent calculation over 272 live BTC/USD, ETH/USD
and EUR/USD ticks matched 21/21 alerts, including a repeat firing after
ETH/USD rearmed. Later changes affected intraday rule handling, backtest
limits, daily polling, evaluation, REST requests and fields.

### Synthetic stream load (L5)

A separate working copy based on `fc5fd78` used a loopback WebSocket and
PostgreSQL. For 200 users, 2,000 price rules and 200 symbols, the engine
processed all 6,400 ticks in order. The sender ran for 15.956 s at a
nominal 400 ticks/s.
All 16,000 expected alerts matched by user, rule, symbol and receipt time.
There were no missing, extra or duplicate alerts or duplicate IDs.
Receipt-to-detection latency including queueing was 11.859 ms median,
23.303 ms p95 and 62.521 ms maximum. The queue drained. Sampled engine
RSS rose from 31,232 to 32,416 KiB during the feed. Sampling can miss peaks.
This short run does not establish sustained memory bounds, full-market
coverage, per-tick evaluation counts or live provider performance.

### Synthetic daily load (L7)

A separate source snapshot taken around 14:59 UTC used a loopback REST
provider, PostgreSQL and a virtual clock for polling and credit windows.
Each scenario covered 200 users sharing 2,000 instruments and produced
exactly 4,000 distinct user/symbol alerts with the expected Friday close,
field and session time. No UTC minute exceeded 610 calls.

- With adjacent owners, 4,050 calls across seven UTC minute buckets advanced all
  cursors in 5 min 50 s of simulated time. The next two polls spent no credits.
- With separated owners, a `429` paused dispatch until the next UTC minute.
  One request returned `503`. Two pairs were still pending after the first pass. The next
  pass completed them, for 6,003 calls in 10 min 50 s. Owner order affects one-minute cache reuse.
- At 250 ms per response, each daily pass took 16 min 40 s. After a
  25-hour jump all fields refreshed and cursors advanced to Friday.
  A separate two-request wall-clock test with the unmodified budget
  waited 27.913 s after a `429` until the next UTC minute.

The load tests drove polling directly with backdated activation and a
modified SQL clock. Durations exclude real database and network overhead.
They measure document age since receipt, leaving report age at the source,
live throughput and contention with API traffic, streams and backtests
unverified.

## Public checks and restart

The expected public URL is <https://hackathon.soulgarden.pro/>. Over a
private connection, smoke checks on deployed `d60f2b4` verified live AAPL
earnings via REST, BTC prices via WebSocket, an injected `EVAL:` crossing,
the UI and its assets. The origin passed TLS verification and returned
HTTP `200`. Public DNS and external HTTPS access remain unverified.

Use only an approved public HTTPS test engine with real feeds. The runner
creates rules and can spend credits. Confirm reachability from outside the
deployment and check clock skew. Set `BASE_URL` to the exact approved HTTPS
URL without credentials, query or fragment. Make also accepts HTTP, so check
the scheme yourself. Keep provider credentials on the server.

Run Make from the repository root. For each run, create a private, empty
`STATE_DIR` outside both checkouts and Git. Use an absolute path, never a
symlink. Keep the same `BASE_URL`, `EVAL_DIR` and `STATE_DIR` through restart.
Unset both provider variables in every operator shell.

```sh
unset TWELVEDATA_API_KEY TWELVEDATA_API_KEY_FILE
EVAL_DIR=../../twelvedata/hackathon-backend/evals
STATE_DIR="$(mktemp -d /tmp/engine-eval.XXXXXXXX)"
```

Choose one path below. **Stop on any failure**, even if the runner prints
restart instructions. It can save `state.json` before reporting a failure.
Make publishes `base-url` only on success. Never rename `base-url.pending`
or reuse a failed run's directory.

### One interactive session

```sh
make check-full BASE_URL="$BASE_URL" EVAL_DIR="$EVAL_DIR" STATE_DIR="$STATE_DIR"
```

This runs offline checks and the full public suite. At the Make prompt,
follow the [restart procedure](#restart-and-cleanup) below.

### Separate commands

For the full public suite, run the following command. Use `make check-all`
with the same arguments to include offline checks first.

```sh
make eval BASE_URL="$BASE_URL" EVAL_DIR="$EVAL_DIR" STATE_DIR="$STATE_DIR"
```

### Public L2/L3 only

Use the full suite first. Historically, `fc5fd78` returned `503` for field
backtests and stopped before the restart check. Current builds evaluate fields.

To check L2/L3 separately with authorization, repeat the
[setup](#public-checks-and-restart) with a fresh `STATE_DIR`. This one-time
GNU Make override keeps the URL and directory checks and lets `make eval`
append `--save-state`. It skips daily and fundamentals.

```sh
make eval BASE_URL="$BASE_URL" EVAL_DIR="$EVAL_DIR" STATE_DIR="$STATE_DIR" \
  'runner=python3 "$$EVAL_DIR/run_evals.py" --cases "$$EVAL_DIR/public_cases.json" --url "$$BASE_URL" --only validation,crud,stream'
```

### Restart and cleanup

Proceed only if `make eval` exits zero or `make check-full` prompts for restart.
Confirm reachability, validation, CRUD and stream passed. Check that
`$STATE_DIR/state.json` is nonempty and `$STATE_DIR/base-url` matches
`BASE_URL` exactly. Keep the rules in place.

With restart authorization, send `SIGKILL` (`kill -9`) only to the test
engine and relaunch the same build on the same storage and URL. Immediately
type `restarted` at the interactive prompt or, for either separate run,
use the original settings without the override. Make rechecks the URL and
state and passes `--after-restart` to the runner.

```sh
make eval-restart BASE_URL="$BASE_URL" EVAL_DIR="$EVAL_DIR" STATE_DIR="$STATE_DIR"
```

After verification or a failed attempt, list rules for that run's test
user and delete only IDs confirmed to belong to that run. The saved
`user` identifies the account, but `state.json` lists only stream rules.
Also check for validation, backtest and post-restart rules.

## Reading the results

- Inspect the exit status and each section. The runner estimates L1 from
  reachability, validation, CRUD and daily. L2 needs reachability, validation,
  CRUD and stream. Validation includes a daily RSI rule (V07) and a stream
  crossing rule (V08). Fundamentals can fail even with full L1 and L2 points.
  L3 uses reachability and restart in a separate run. The runner estimates
  only L1–L3. Hidden checks vary symbols, operators and nesting.
- Read `valid_until` and `valid_note` in `public_cases.json` before comparing
  live daily results. The runner warns about stale dates. Reproduce historical
  expectations offline with `public_candles.json`. Compare each case by symbol,
  date and multiplicity.
- R01 checks for saved rule IDs. R02 compares counts. R03 waits 30 seconds
  before creating a new rule. Check old alerts independently, including IDs,
  timestamps and `values`. Time recovery on an existing subscription. Record
  kill, relaunch, first new ordinary tick and processing commit separately.
  The live harness checks for a commit within 30 seconds of `SIGKILL`.
- The runner skips injection and does not prove a positive crossing or
  performance under load. S-ORDER tolerates up to 0.5 seconds of negative
  skew. Check ordering and exact instants independently. If an older Python
  parser rejects fractional seconds, record that limitation and preserve
  the full input precision.

## Independent checks

Use controlled clocks, isolated storage and synthetic identities. Record
the build, case, inputs in order, expected and actual firings and the first
difference. Have an independent reviewer check each stage and recheck fixes.

- **HTTP and recovery.** Send `POST /eval/ticks` with only
  `Content-Type: application/json` and no credentials. Check immediate reads,
  exact event times and recovery. Require actionable `400` errors for malformed
  JSON, invalid ticks and timestamp regressions. A failure on the final tick
  must leave every symbol unchanged in memory and storage.
- **Stream clocks.** Use a WebSocket price whose provider minute differs
  from its receipt time. Check the candle against the provider minute and
  `triggered_at` against receipt before queueing.
  Advance the clock and another symbol's minute. An older wall-clock minute
  is still ordinary until that symbol has accepted a later minute.
- **Indicator targets.** Check live warm-up from the first tick, no `EVAL:`
  warm-up and cold comparisons under `any`. On both feeds, advance the clock
  without ticks across `1min`, `5min` and `1h` boundaries. Nothing should
  advance. A tick after several empty intervals closes the last populated
  candle and updates indicators before evaluation. Expect no synthetic
  candles. A price filter that matches later cannot reuse a past indicator
  crossing. Price can cross a held line between closes.
- **Correction targets.** Correct an existing closed WebSocket minute.
  Compare affected candles and indicators to corrected replay. Check the
  previous operands used on the next tick. Compare current price, armed
  state and complete alerts before and after the correction. Exercise queue
  and history bounds during a long stream.
- **Daily data.** Check state preservation during loading and transient
  failures. For field support, check freshness during delayed evaluation.
- **Load.** Record users, symbols, rules, rates, queue depth, memory growth,
  credit spend, latency distribution and maximum, and missed, extra or
  duplicate alerts against an independent trace. Include queueing in latency.
  Benchmark PostgreSQL intake. Measure batch sizes, queue capacity, checkpoint
  frequency and history depth in memory and on disk. Verify formula defaults,
  initialization and correction depth against matching provider data using
  the [indicator research](indicator-research.md).

## Acceptance checklist

These are criteria for claiming a level. At least one of L1 or L2 must pass.
Each level scores only in full. Code quality breaks ties, followed by latency.

| Level | Evidence required |
| --- | --- |
| L1 Daily | REST prices and arbitrary daily API indicators with parameters, nested `all` and `any`, and exact backtest results per symbol and date over the last N closed trading days. |
| L2 Stream | Public HTTPS and real Twelve Data WebSocket prices on crypto and forex. Check every tick, crossings, rearming, user isolation and no duplicates. REST polling and injection alone cannot prove L2. |
| L3 Restart | `SIGKILL` and relaunch on the same storage. Rules and committed alerts survive without loss or repeats. Live streaming resumes within 30 seconds. |
| L4 Indicators | Build `1min`, `5min` and `1h` candles from ticks. Warm real symbols from `/time_series`. Compute `sma`, `ema`, `rsi`, `macd`, `bbands` and `roc` incrementally. Match the API within 0.5% on identical closed candles. |
| L5 Stream load | Hundreds of users, thousands of rules and broad symbol coverage. Check only rules for the tick's symbol. Show bounded memory and zero missing, extra or duplicate alerts. From WebSocket receipt before queueing to `detected_at`, latency stays strictly under one second. |
| L6 Fundamentals | Daily rules resolve arbitrary endpoint paths, array indexes and field-to-field comparisons. A confirmed missing field makes its comparison false. |
| L7 Daily load | Hundreds of users and thousands of instruments share 610 credits per minute. Prices reflect the last trading day and fundamentals are at most one day old. A `429` pauses requests until the next minute. |
| L8 Earnings and news | Support `/earnings` through `field` and document a fresh news condition in the same rules API. Fire once per matching item, rule and symbol across polls and restarts. |
| L9 UI | Show a trader creating a rule, reviewing active rules and inspecting fired alerts without writing JSON. |

## Submission

The [brief](https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md#submission)
specifies **12 December 2026** and leaves the time zone unspecified. This
is a solo Go submission. AI assistance is allowed.

- **By 19:12** deliver the public HTTPS URL, repository and README with
  startup, verified levels, rule lookup, duplicate prevention and credit use.
  Keep the service reachable during the day and after submission.
- **Also by 19:12** upload the zipped `ai-transcripts/` folder separately.
  Confirm the destination with the organizer. The
  [export instructions](https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/ai-transcripts-export.md)
  still contain a placeholder.
- **At 19:45** demonstrate a live restart without slides.

Export every task session before closing tools that discard history. Include
both checkouts and all delegated work and reviews. Select only hackathon
sessions, including child sessions. Use the tool's raw export or copy the
full conversation to Markdown if export is unavailable. Prefix filenames
with the tool name. Replace secrets with `REDACTED` and remove personal
messages. Preserve everything else, including mistakes and dead ends.
Keep the files and archive outside Git. Use the approved private upload
destination and avoid public share links.

Continue to [Run locally with Docker](deployment.md).
