# Twelve Data alert engine

Start here → [Rule behavior](docs/engine-semantics.md) → [Architecture](docs/architecture.md) → [Verification](docs/verification.md) → [Deployment](docs/deployment.md)

Expected public URL: <https://hackathon.soulgarden.pro/>. Public DNS and
external HTTPS access still need verification.

Open the embedded Vue app at [localhost:18080](http://127.0.0.1:18080/)
to create price and daily indicator rules, review active rules and inspect
alerts. The [HTTP API](api/openapi.yaml) also creates daily rules with
[financial fields](docs/engine-semantics.md#fundamentals-and-earnings)
and backtests daily closes. Supply an integer `days` from 1 to 4996
(default 30). Invalid values return `400` with a reason.
Combine comparisons and crossings with nested `all` and `any`.

Both tick feeds evaluate price-only rules. They store ticks but skip any
rule containing an intraday indicator and preserve its latch.
See [verification status](#verification-status) for limits.

## Run locally

Use Go 1.26+, Node.js 24 with npm, GNU Make and Docker Compose v2.
From the repository root, start without provider access.

```sh
unset TWELVEDATA_API_KEY
make db-up
make run
```

PostgreSQL 17 listens on `127.0.0.1:55432`. One Go process initializes its
schema and serves `http://127.0.0.1:18080` without authentication. You can
manage rules, inject `EVAL:` prices and read alerts. The engine can also
drain previously committed WebSocket inputs.

Daily checks and backtests need REST data. To enable REST and WebSocket feeds, stop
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
  concurrent requests share a fetch. Price and indicator responses last
  up to a minute and financial documents up to 24 hours. Exhaustion or
  a provider `429` blocks new reservations until the next minute.

## Verify

Run `make check` for offline checks. With local PostgreSQL running,
`make check-local` also tests the crossing above across restarts.
[Verification](docs/verification.md) explains how to test with simulated
or real feeds and how to check a public deployment.

## Verification status

On 12 December 2026, a clean archive of `d60f2b4` with Vue passed **39/39**
organizer checks and **3/3** after restart with PostgreSQL and simulated
feeds. All **21/21** UI tests passed. Private smoke checks on the deployed
build covered live feeds, an injected crossing, the UI and HTTPS at the origin.

The full live-feed results below (**39/39** and **3/3** after `SIGKILL`)
come from an earlier local build, before the empty replay window fix and
final UI changes. See [results by build](docs/verification.md#local-results).

| Level | Implementation and local evidence |
| --- | --- |
| L1 Daily | 13/13 with live REST. [Session gaps](docs/engine-semantics.md#daily-data-and-replay) can affect replay. |
| L2 Stream | 9/9 with live WebSocket prices over a local API. |
| L3 Restart | 3/3 on the same storage. All 42 baseline alerts survived. |
| L4 Stream indicators | Accepted but skipped on both feeds. |
| L5 Stream load | [Short synthetic run](docs/verification.md#synthetic-stream-load-l5) matched 16,000 alerts. Long-term memory bounds unverified. |
| L6 Fundamentals | Daily evaluation and replay implemented. F01–F03 passed. Create `field` rules via API only. |
| L7 Daily load | [Synthetic tests](docs/verification.md#synthetic-daily-load-l7) covered 2,000 instruments with a simulated clock. |
| L8 Earnings and news | Daily earnings fields work. Fresh news delivery is missing. |
| L9 UI | Embedded Vue app at `/`. [Trader workflow](docs/l9-ui.md#demo-script) passed locally in desktop and mobile Chromium before the last timestamp change. |

## Next

Continue to [Rule behavior](docs/engine-semantics.md) to see when the same
rule can fire again.
