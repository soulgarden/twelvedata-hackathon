# Twelve Data alert engine

Create per-user rules, backtest daily closes and read alerts through the
[HTTP API](api/openapi.yaml). Rules combine comparisons and crossings with
nested `all` and `any`. One Go process uses one PostgreSQL database.

## Run locally

Use Go 1.26+, GNU Make and Docker Compose v2. From the repository root, start
without provider access by leaving `TWELVEDATA_API_KEY` **unset**.

```sh
unset TWELVEDATA_API_KEY
make db-up
make run
```

PostgreSQL 17 listens on `127.0.0.1:55432`. The engine initializes its schema
and serves `http://127.0.0.1:18080` without authentication. Offline, you can
manage rules, inject `EVAL:` prices and read alerts. The engine can still
drain previously committed WebSocket inputs. Daily backtests need REST data.

To enable daily REST requests and WebSocket subscriptions, have your secret
manager supply `TWELVEDATA_API_KEY` in the engine environment and restart
with `make run`. An explicitly empty or blank value fails startup. Keep the
key and any secret file path out of command lines, logs and the repository.
Make rejects command-line assignments for both credential variables.
It builds a temporary executable and passes the key only to the engine.

Override `POSTGRES_PORT` for both commands or set `DATABASE_URL` and
`HTTP_ADDR` for the engine. Stop with Ctrl+C and `make db-down` to retain
the database volume. `make build` produces `bin/engine`. Running
`bin/engine serve` requires `DATABASE_URL`. Make generates Go bindings as
needed. Run `make generate` before direct Go commands on a fresh clone.
See [Run locally with Docker](docs/deployment.md).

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

## Evaluation and recovery

- **Price streams.** Users share a WebSocket subscription per real symbol.
  `EVAL:` symbols receive injected ticks only. An indexed
  [lookup](app/engine/repository/queries/load_rules.sql) loads rules for the
  batch's symbols. Each tick checks only its symbol's rules. WebSocket inputs
  carry the rule revision active at receipt.
- **Daily data.** Rules with daily indicators run on completed sessions.
  Backtests replay closed candles in date order with independent state, also
  for price-only rules. Missing required data returns `503` for the whole
  backtest. Backtests reject `EVAL:`, intraday indicators and news with `400`.
- **Duplicate prevention.** Each rule and symbol fires once when the whole
  condition becomes true and rearms only on false. PostgreSQL commits alerts,
  state and processing progress together. Restart resumes pending inputs from
  the committed WebSocket inbox. Frames lost before commit may be unrecoverable.
  After a gap, the first price seeds crossing history without rearming on the gap.
- **Injected batches.** Success follows commit. Equal timestamps are distinct
  events in input order. A timestamp regression rejects the entire batch with
  `400`. Retrying after a lost response can repeat input. An injected batch
  requiring intraday indicators returns `503`.
- **Alert reads.** Deletion retains alerts. The `since` filter includes its
  lower bound on `detected_at`. Overlap polls and deduplicate by `alert_id`
  because transactions can commit out of detection order.
- **REST credits.** Each outgoing request, including retries, reserves one
  credit from a shared PostgreSQL budget of 610 per UTC minute. Identical
  concurrent requests share a fetch. Successful responses are cached for up
  to a minute. Exhaustion or a provider `429` blocks new reservations until
  the next minute. Failed daily work keeps its place for the next poll.

See [evaluation semantics](docs/engine-semantics.md) for details.

## Verify

Checks use a C compiler for the race detector, `golangci-lint`, Python 3.8+,
Helm, Mike Farah's `yq` v4 and the organizer's [public checks](https://github.com/twelvedata/hackathon-backend/tree/2e3823144cdefe625be24935c35fd06313dd95b6/evals).
Override `EVAL_DIR` if they are outside `../../twelvedata/hackathon-backend/evals`.
For all targets below except `make check`, first run `make db-up` or supply
a local `TEST_DATABASE_URL` on `127.0.0.1`. Tests start their own engines.

| Command | Coverage |
| --- | --- |
| `make check` | Modules, OpenAPI, fixtures, generated code, formatting, race tests, lint and Helm. No running database or provider required. |
| `make check-local` | Builds the engine, runs `check`, then PostgreSQL integration tests and an injected-tick restart smoke test in temporary schemas. |
| `make check-levels` | Runs `check-local`, then the original organizer runner against loopback REST and WebSocket fakes, including a `SIGKILL` restart. |
| `make check-live-levels` | Starts a local engine with real Twelve Data feeds. Runs validation, CRUD, daily, stream and restart checks. Spends provider credits. |

The live harness accepts either `TWELVEDATA_API_KEY` or `TWELVEDATA_API_KEY_FILE`
in the environment. The latter must point to a private file outside the
repository. Only the harness reads the file and passes the key to its engine.
Build tools, offline tests and Python checks receive neither variable. Use `LIVE_ONLY=daily` to
skip stream and restart, or `LIVE_ONLY=stream` for stream and restart only.

## Verification status

On 12 December 2026, the original `run_evals.py` passed validation **8/8**
and CRUD **5/5** in both local runs on a working tree based on `43473bf`
with uncommitted L1–L3 changes. Both used local HTTP and PostgreSQL.
`make check-levels` used loopback REST and WebSocket fakes.
`make check-live-levels` used real Twelve Data REST and WebSocket feeds.
The small live run recorded **9 ms median** and **11 ms maximum** detection
latency. Neither run tested load or public HTTPS.

| Level | Local evidence and limits |
| --- | --- |
| L1 Daily | **13/13** with fixtures and **13/13** with live REST. |
| L2 Stream | **9/9** with simulated prices and **9/9** with live WebSocket prices. |
| L3 Restart | **3/3** in each run after `SIGKILL` and recovery on the same storage. The runner waits before testing a new rule, so the exact recovery time remains unverified. |
| L4 Stream indicators | Intraday indicator execution unavailable. |
| L5 Stream load | Memory and latency under load unverified. |
| L6 Fundamentals | No field evaluation. |
| L7 Daily load | Credit controls implemented. Throughput and freshness at scale unverified. |
| L8 Earnings and news | No earnings or news delivery. |
| L9 UI | HTTP API only. |
