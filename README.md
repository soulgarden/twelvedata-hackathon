# Twelve Data alert engine

Run a local Go API to create, list and delete rules, inject `EVAL:` prices and
read alerts from PostgreSQL. Only price and constant expressions execute today.
See the [OpenAPI contract](api/openapi.yaml), [evaluation semantics](docs/engine-semantics.md)
and [target architecture](docs/architecture.md) for the wider design.

## Run locally

Use Go 1.26+, Make and Docker Compose v2. Run both commands from the repository root.

```sh
make db-up
make run
```

Compose starts PostgreSQL 17 on `127.0.0.1:55432`. The service initializes its
schema and listens on `http://127.0.0.1:18080`. It has no authentication.
Keep the development database and API on loopback. No provider key is needed.

Set `POSTGRES_PORT` for both commands to change the database port. `make run`
runs `go run . serve` and supplies local defaults for `DATABASE_URL` and
`HTTP_ADDR`. Override either in the environment. `make build` produces
`bin/engine`. Running `bin/engine serve` directly requires `DATABASE_URL`.
Use `make db-status` to inspect PostgreSQL. Stop the API with Ctrl+C and run
`make db-down` to stop Compose. The named database volume survives shutdown.

Make generates the ignored Go API bindings as needed for `run`, `build`, `test`,
`lint` and `check`. The inputs are the tracked [contract](api/openapi.yaml),
[generator config](api/oapi-codegen.yaml) and Go module files. On a fresh
clone run `make generate` before invoking Go commands directly.

## Container and Kubernetes

`make image` builds `twelvedata-hackathon:local` for Linux amd64.
`make helm-template` prints the planned release in namespace `example`.
See [Run locally with Docker](docs/deployment.md).
The public URL `hackathon.soulgarden.pro` is unverified.

## Trigger a crossing

Use curl and Python 3 in another terminal. Each run uses a fresh user and symbol because
injected prices are shared across users and persist even without a rule.

```sh
base=http://127.0.0.1:18080
id=$(python3 -c 'import uuid; print(uuid.uuid4())')
user="demo-$id"
symbol="EVAL:$id"

curl -fsS "$base/eval/ticks" -H 'Content-Type: application/json' -d @- <<EOF
{"ticks":[{"symbol":"$symbol","price":99,"timestamp":"2026-12-12T15:00:00.120Z"}]}
EOF
curl -fsS "$base/users/$user/rules" -H 'Content-Type: application/json' -d @- <<EOF
{"name":"Above 100","symbols":["$symbol"],"condition":{"left":{"price":{}},"op":"crosses_above","right":{"value":100}}}
EOF
curl -fsS "$base/eval/ticks" -H 'Content-Type: application/json' -d @- <<EOF
{"ticks":[{"symbol":"$symbol","price":101,"timestamp":"2026-12-12T15:00:00.480Z"}]}
EOF
curl -fsS "$base/users/$user/alerts"
```

Each injection returns `{"accepted":1}`. Creation returns a `rule_id` and
emits nothing. The last response contains one alert triggered at
`2026-12-12T15:00:00.480Z`. The saved price of 99 supplies the preceding value.

## Current behavior and limits

- Send UTF-8 JSON with `Content-Type: application/json`. POST bodies over 4 MiB
  return `413`. Use exact case for JSON keys and known indicator parameters.
  The engine reserves provider request controls such as `symbol`, `exchange`,
  `outputsize`, dates, format and credentials regardless of case.
- Rule creation accepts up to 9,998 nested JSON objects and arrays, counting
  the outer object. Deeper requests return `400`. This leaves room for the
  response object and `rules` array when listing rules within the 10,000-level
  limit of Go's `encoding/json`.
- The engine checks indicator parameter bounds and integer requirements
  before rounding to `float64`. For an integer period, `3.0` and `3e0` are
  valid. The fractional value `3.00000000000000001` returns `400`.
- Create, delete and injection acquire PostgreSQL transaction advisory locks
  for affected symbols in sorted lock-key order. An indexed lookup in
  `engine_rule_symbols` loads only rules matching the batch's symbols.
  Each tick checks its symbol's rules, including nested `all` and `any`.
- A rule fires once when its whole condition becomes true for a symbol and
  rearms on false. The batch saves tick history, last prices, rule states
  and alerts in one transaction. Alert writes use `COPY` in groups of up to
  256 rows. Success follows commit. Equal timestamps remain distinct in input
  order. A timestamp regression rejects the entire batch with `400`. Retrying
  a request after a lost response can repeat input.
- Deletion retains alerts. Injected history has no automatic cleanup. Omit
  `since` to list all alerts or supply an inclusive lower bound on `detected_at`.
  Poll with overlapping windows and deduplicate by `alert_id` because concurrent
  transactions can commit out of detection order.
- Validation and storage cover more rules than execution. If any matching
  rule requires an indicator, the entire injected batch returns `503` without
  applying ticks. Eligible backtests return `503` until daily data is available.
  Backtests of `EVAL:`, intraday or news rules return `400`.

## Verify

Checks also require a C compiler for the race detector, `golangci-lint`,
Python 3.8+, Helm, Mike Farah's `yq` v4 and the organizer's [public checks](https://github.com/twelvedata/hackathon-backend/tree/2e3823144cdefe625be24935c35fd06313dd95b6/evals).
`EVAL_DIR` defaults to `../../twelvedata/hackathon-backend/evals`. Export it
if your organizer checkout lives elsewhere.

| Command | Scope |
| --- | --- |
| `make generate` | Regenerate strict Gin bindings and types after editing OpenAPI. |
| `make check-helm` | Run strict Helm lint and test rendered manifests locally. |
| `make check` | Check Go modules, contract and fixtures, generated code, formatting, race tests, lint and Helm without a running database, engine or cluster. |
| `make check-local` | After `make db-up`, build the binary, run `check`, then PostgreSQL integration tests and a [restart smoke test](smoke_test.go) in temporary schemas. |

Keep Compose running during `make check-local`. The target uses the Compose
database by default and accepts a local `TEST_DATABASE_URL` on `127.0.0.1`.
The smoke test starts its own process on a free port.
It runs the organizer's reachability, validation and CRUD sections, then
sends `SIGKILL` twice to that child across restarts. It checks the crossing
across the first restart and the saved rule, unchanged alert and absence of
a duplicate at 102 across the second. It then verifies graceful shutdown via
`SIGTERM`.

**Local result before Helm.** `make check-local` passed from a clean Git archive
of `9f7998e` with Go 1.27.3 on darwin/arm64. Static checks covered 29 public
cases. The organizer subset passed 14/14 (reachability 1/1, validation 8/8,
CRUD 5/5). Both `SIGKILL` restarts, `SIGTERM` shutdown and race tests passed.
Lint reported no issues.

`make check-full` targets a separately running test service. It creates real
rules and runs the full public suite, including daily and live stream checks.
Set `BASE_URL` to the test URL and `STATE_DIR` to a fresh absolute directory
outside both checkouts. After a successful run it prompts for a manual
restart with the same storage and URL before checking recovery. The current
local build lacks the required data feeds.

## Competition status

No completed level is claimed. This build makes no Twelve Data calls and
spends no credits. The shared 610-credit/minute budget remains planned.

The [WebSocket plan](docs/architecture.md#overload-and-storage) separates
durable intake from per-symbol processing. Benchmark batched PostgreSQL inbox
writes first. Replace the inbox with a single local segmented journal only
if measurements show intake is the bottleneck. Keep hot state in RAM and
history and checkpoints on disk. Intake and load testing are still pending.

| Level | Current scope and missing evidence |
| --- | --- |
| L1 Daily | Rule validation only. No REST candles, daily evaluation or replay. |
| L2 Stream | Injected price rules only. No live WebSocket or public HTTPS verification. |
| L3 Restart | Local injected-tick restart test only. Live recovery within 30 seconds unverified. |
| L4 Indicators | Parameter checks only. No candles, warm-up or indicator computation. |
| L5 Stream load | Indexed symbol lookup. No live load or latency measurements. |
| L6 Fundamentals | Field syntax only. No provider data or evaluation. |
| L7 Daily load | No daily scheduling, credit accounting or retry handling. |
| L8 Earnings and news | Rule validation only. No polling or delivery. |
| L9 UI | HTTP API only. |
