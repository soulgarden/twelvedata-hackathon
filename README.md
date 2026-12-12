# Twelve Data alert engine

Start here → [Rule behavior](docs/engine-semantics.md) → [Architecture](docs/architecture.md) → [Verification](docs/verification.md) → [Deployment](docs/deployment.md)

Use the [HTTP API](api/openapi.yaml) to create rules for each user, backtest
daily closes and read alerts. Combine comparisons and crossings with nested
`all` and `any`. The engine evaluates price rules on WebSocket or injected
ticks and daily indicators on completed sessions. Price-only rules also
support daily backtests. Backtests accept integer `days` from 1 to 4996
(default 30). Invalid values return `400` with a reason.

An accepted rule may use [unsupported features](#verification-status).
`/eval/ticks` stores ticks and evaluates price-only rules. It skips each
entire rule containing an intraday indicator and preserves its latch.

## Run locally

Use Go 1.26+, GNU Make and Docker Compose v2. From the repository root,
start without provider access.

```sh
unset TWELVEDATA_API_KEY
make db-up
make run
```

PostgreSQL 17 listens on `127.0.0.1:55432`. One Go process initializes its
schema and serves `http://127.0.0.1:18080` without authentication. You can
manage rules, inject `EVAL:` prices and read alerts. The engine can also
drain previously committed WebSocket inputs.

Daily backtests need REST data. To enable REST and WebSocket feeds, stop
the engine, have your secret manager supply `TWELVEDATA_API_KEY` in the
environment and restart with `make run`. A blank key fails startup. Keep
credentials and secret file paths off the command line and out of logs and Git.

Stop the engine with Ctrl+C. `make db-down` stops PostgreSQL and keeps its
volume. See [local settings and build options](docs/verification.md#prerequisites)
for port overrides and the standalone binary.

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

**If `POST /users/{user_id}/rules` returns `503`**, the rule may already
have [committed](docs/engine-semantics.md#ownership-and-activation).
Check `GET /users/{user_id}/rules` for the same user before retrying.
A blind retry can create a duplicate rule.

## How the engine works

- **Which rules see a tick?** An [indexed query](app/engine/repository/queries/load_rules.sql)
  loads rules for the symbols in the batch. Each tick checks only its symbol's
  rules. Users share one WebSocket subscription per real symbol. Each frame
  keeps the rule revision active at receipt.
- **What prevents duplicate alerts?** For each rule and symbol, the whole
  condition fires once when it becomes true and rearms only after false.
  PostgreSQL commits alerts, state and progress together. Recovery resumes
  pending inputs from the committed inbox. Frames lost before commit may be
  unrecoverable. Retrying an injection after a lost response can repeat input.
- **How are credits spent?** Each outgoing REST call, including retries,
  reserves one of 610 credits per UTC minute in PostgreSQL. Identical
  concurrent requests share a fetch. Successful responses stay cached for
  up to a minute. Exhaustion or a provider `429` blocks new reservations
  until the next minute.

## Verify

Run `make check` for offline checks. With local PostgreSQL running,
`make check-local` also tests the crossing above across restarts.
[Verification](docs/verification.md) explains how to test with simulated
or real feeds and how to check a public deployment.

## Verification status

**These results apply only to `adc9bc3`.** Later builds changed intraday
rule handling, backtest limits, daily polling, evaluation, REST requests
and field handling. [Repeat both checks](docs/verification.md#local-checks)
on the build you intend to report.

On 12 December 2026, the organizer's `run_evals.py` passed validation **8/8**
and CRUD **5/5** twice on isolated local HTTP and PostgreSQL instances.
One run used simulated feeds and the other used live Twelve Data REST and
WebSocket feeds. On that build, the corresponding Make targets are
`make check-levels` and `make check-live-levels`. Detection latency across
three live alerts was **12 ms median** and **13 ms maximum**. Neither run
tested load or public HTTPS.

| Level | Local evidence and limits for that build |
| --- | --- |
| L1 Daily | **13/13** with fixtures and **13/13** with live REST. |
| L2 Stream | **9/9** with simulated prices and **9/9** with live WebSocket prices. |
| L3 Restart | **3/3** in each run after `SIGKILL` and recovery on the same storage. |
| L4 Stream indicators | Intraday indicator execution unavailable. |
| L5 Stream load | Memory and latency under load unverified. |
| L6 Fundamentals | No field evaluation. |
| L7 Daily load | Throughput and freshness at scale unverified. |
| L8 Earnings and news | No earnings or news delivery. |
| L9 UI | HTTP API only. |

In the live L3 run, an independent observer saw the restored ETH/USD
subscription receive a tick **1.885 s** after `SIGKILL`. PostgreSQL marked
it processed **1.936 s** after the kill. All 20 rules and three alerts for
the test user remained unchanged.

An independent calculation over 272 live BTC/USD, ETH/USD and EUR/USD
ticks matched **21/21** alerts, including a repeat firing after ETH/USD
rearmed.

## Next

Continue to [Rule behavior](docs/engine-semantics.md) to see when the same
rule can fire again.
