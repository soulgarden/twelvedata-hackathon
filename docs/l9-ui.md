# L9 trader UI

## Approved scope

The user approved three Vue 3 screens based on the
Figma design
on 12 December 2026. They cover *Rules* with latest alerts, *New rule*
with inline errors and *Alerts* with an inspector.

- Build with Vite. Go embeds the built assets with `//go:embed` and serves
  them from the same origin as the API.
- Generate a random user ID on first visit.
- Show rules the engine cannot evaluate as read-only with a *Not evaluated* tag.

Items marked **Proposal** still need sign-off.

## Engine behavior

| Rule kind | Live evaluation | UI |
| --- | --- | --- |
| Price and constants on real symbols | Every WebSocket tick | Create, list, inspect |
| Price and constants on `EVAL:` symbols | Ticks sent to `POST /eval/ticks` | Create, list, inspect |
| `1day` indicators, optional price | Each session close after creation | Create, list, inspect |
| `field` (L6), optionally with other daily inputs | Each session close after creation | Create via API only, list and inspect as daily |
| `1min`/`5min`/`1h` indicators, news | Accepted, never evaluated | Read-only, *Not evaluated* |

Facts the UI depends on:

- No sign-in; the `user_id` path segment scopes everything. No `PUT`, so a
  definition always matches its alerts. Identical rules are allowed.
  `GET /rules` has no armed state, creation time or price.
- Alerts are never deleted. `values` keys are operand paths such as
  `condition.all[1].left`; a missing or unready operand is `null`. The
  previous pair of a crossing is not recorded.
- `triggered_at` is the WebSocket receipt instant, the injected tick
  timestamp for `EVAL:`, or the session close for daily rules.
  `detected_at` records when the engine detected the firing. The database
  transaction may commit later.
- A semantic `400` reads `invalid request: <path>: <reason>`.

## Design source

| Frame | Role | Priority |
| --- | --- | --- |
| 00 Cover | Demo path, principles | Reference |
| 01 Rules overview | Rules and latest alerts | P0 |
| 02 New rule builder | Create a rule | P0 |
| 03 Inline errors | Fix a rule | P0 |
| 04 Alerts and inspector | Why it fired | P0 |
| 05 Backtest | Daily replay | Later |
| 06 States | Empty, error, confirm, success | P0 subset |
| Components, App sidebar | Tokens, controls, shell | P0 |

Dark theme, Geist and Geist Mono. Tokens `bg/*`, `border/*`, `text/*`,
`accent/*`, `signal/{up,down,fired}` and `context/{stream,daily,news}` with
`-soft` fills become CSS custom properties with the Figma names.

Deviations: mockup rules and templates with intraday indicators, fields,
earnings, P/E or news are not creatable. Symbol search becomes free-text
chips, since there is no symbol endpoint. Errors show the engine's wording.
*+41 ms* appears only on real-symbol stream alerts.

## P0 1: Compact rule builder (frames 02, 03)

- **Ready template.** *New rule* opens with *Price crosses above a level*
  filled in; the trader types a symbol and a level. **Proposal:** two more
  templates, *BTC/USD above 1000* (`gt`) and *Daily RSI 14 below 30*.
- **Symbols.** Free-text chips without duplicates. Hint: *"Symbols aren't
  checked; a misspelled one never alerts."*
- **Condition.** The root is an *ALL* / *ANY* segment. *Add condition* and
  *Add group* work at any depth. Operands are *Value*, *Price* or
  *Indicator* (`1day`). The disabled *Field* option reads *"Available via
  the API only."* Intraday intervals are disabled because the engine does
  not evaluate them.
- **Reads as.** A live sentence such as *"Alert when EVAL:demo-… price
  crosses above 100"*, then a line for the operator:
  - Threshold: *"Fires on the first matching tick after you save, even if
    the price is already past the level, and again only after the
    condition turns false."*
  - Crossing: *"Fires when the price crosses the level from a known previous
    tick. Without a reliable previous tick, the first tick only sets the
    starting point."*
  - Daily: *"Checked after each session close that follows the save. Price
    means the daily close."*
- **Inline errors.** Local checks on blur and submit: missing value,
  non-finite number, empty group, constants only, `EVAL:` in a daily rule.
  A server `400` shows its reason verbatim under the row whose path matches
  by longest prefix, else in a form-level callout. Focus moves to the first
  error; inputs keep their values.
- **Create.** Disabled while pending. On `201`, return to the overview with
  the rule highlighted and a toast with its `rule_id`.
- **Unknown outcome.** A `503`, timeout or lost response does not prove the
  rule is absent. Keep the draft, refresh the list and say *"The engine may
  have saved this rule. Check the list before creating it again."* Never
  retry automatically. A matching rule in the list proves nothing either.

## P0 2: Rules and latest alerts (frame 01)

- **Stat cards.** *Active rules* and *Symbols watched* count executable
  rules only and note *Not evaluated* ones apart. *Alerts today* uses UTC
  `triggered_at`; *Last daily alert* (final mockup) comes from alerts.
- **Rule row.** Name (*Untitled rule* if empty), context tag, *Reads as*,
  symbol chips with an amber dot when alerted today, last alert and
  *Delete*. Rows never claim *armed*.
- **Latest alerts.** Recent alerts with *New* badges and *Updated HH:MM:SS
  UTC*.
- **Delete.** Confirm with name and symbols; past alerts stay. `404` reads
  *"Already deleted"* and refreshes.
- **User ID.** The sidebar shows the ID and *Switch*. On first visit, append
  six random hex characters to `trader-` and keep the ID in `localStorage`
  when available.

**Refresh (Proposal, small demo users).** While the tab is visible, fetch
rules and all alerts every 5 s, one request per kind in flight. Drop
responses for another user or older than the last applied one. Merge
alerts by `alert_id`. Pause when hidden; refresh on focus. Honest states:

- *Stale* is not *empty*. After a failed refresh keep the data, show
  *"Can't reach the engine. Showing data from HH:MM:SS UTC"* and *Retry
  now*. The empty state needs a successful empty response.
- Both *Latest alerts* and *Alerts* show *Rule not loaded* for an absent
  definition. Switch to *Rule deleted* only if a successful rules request
  started after the alert was first seen also omits that rule.
- *New* marks alerts first seen after the initial load. Opening the list
  does not clear it; opening that alert or *Mark all seen* does
  (**Proposal**).

## P0 3: Alert inspector (frame 04)

The list is newest first, grouped by UTC date. Click or Enter opens the
inspector beside it, or full page on narrow screens.

- **Why it fired.** One sentence first: *"EVAL:demo-… price 101 crossed
  above 100"* or *"BTC/USD price 64210.5 was above 1000"*.
- **Times.** *Triggered* with its source (*tick received*, *injected tick
  timestamp*, *daily session close*) and *Detected*, UTC with milliseconds.
  Only real-symbol stream alerts show the gap: engine processing time, to
  which the UI adds its refresh interval.
- **Condition tree.** Each comparison and group shows an icon and a word:
  *true*, *false*, *no value* or *not determinable*.
  1. Thresholds compare the recorded pair. `null` on either side is *no
     value*, which the engine treats as false.
  2. A crossing with its current pair on the wrong side is *false*.
     Otherwise its previous pair is unknown: *true, implied by the alert*
     when the logic forces it, else *not determinable: previous value not
     recorded*.
  3. The alert proves the root true. Every child of a true *ALL* is true;
     under a true *ANY*, the only child that is not false is true.
- **Recorded values.** Each path with its label and value exactly as
  returned, in Geist Mono, never rounded. `null` reads *no value*. Without
  a definition, show only these values and the rule status.

## Simple design and accessibility

Target WCAG 2.1 AA. One accent color; context colors only tag.

- **Contrast fixes** on `bg/app`, `bg/surface`, `bg/raised`, `bg/input`,
  `bg/hover`: `text/muted` `#647086` (3.2–3.9:1) becomes `#808ca3`
  (≥ 4.7:1). Input borders use about `#5b6883` (≥ 3.3:1 on `bg/input`)
  instead of `border/default` or `border/strong` (under 2:1). Primary button
  labels use `text/inverse` (6.9:1), not `text/primary` (2.4:1).
- **Keyboard and forms.** *ALL*/*ANY* and operand type are radio groups.
  Dialogs trap and return focus; Esc closes the inspector. Every control
  has a label, such as *Remove condition 2*. Errors use `aria-invalid` and
  `aria-describedby`.
- **Announcements.** A polite live region says *"2 new alerts"* and reports
  create or delete results, never each refresh.
- Tags and verdicts carry words, not only color. `<time datetime>`,
  `lang="en"`, 200% zoom, 768 px width and reduced motion work.

## Acceptance criteria

1. A rule built from the template on a fresh `EVAL:demo-<uuid>` symbol
   appears in the list with the builder's *Reads as* sentence.
2. Ticks 99, 101, 102 produce exactly one alert, triggered at 101. Its
   inspector shows the sentence, both times, the values and *true, implied
   by the alert*.
3. A nested *ALL*/*ANY* rule with one bad row marks only that row; fixing
   it creates the rule without re-entering the others.
4. A stubbed `503` or dropped response on create keeps the draft, refreshes
   the list and sends exactly one `POST`.
5. A failed refresh keeps old data marked stale; the empty state appears
   only after a successful load.
6. Switching users during a slow response never shows the old user's data.
7. *Active rules* includes daily field rules and excludes *Not evaluated*
   rules. Both alert lists show *Rule not loaded* until a later request
   confirms the rule is missing, then *Rule deleted*.
8. axe-core reports no serious issues on the P0 screens.

**Proposal:** `node --test` for pure modules, Playwright against a local
engine with route stubs. [Trader journeys](engine-test-matrix.md#trader-journeys)
UX-01 to UX-04 stay open until these pass; UX-01 also needs L4.

## Demo script

**Main: a crossing on `EVAL:demo-<uuid>`.** Deterministic, no credits. Use
the [README recipe](../README.md#trigger-a-crossing) with
`symbol="EVAL:demo-$id"`, but skip its curl that creates the rule.

1. In the UI, *Switch* to `demo-$id`. *New rule*, keep the template, enter
   the symbol and 100, point at *Reads as*, *Create rule* once.
2. Inject 99: nothing. Inject 101: one alert with *New*. Inject 102 with a
   later timestamp: still one alert, since the price never fell back.
3. Open the alert: sentence, injected tick timestamp, detection time and
   *true, implied by the alert*.

**Live: BTC/USD above 1000.** The ready `gt` template; EUR/USD also works,
including on Saturday. It fires on the first matching tick. Don't promise
how fast the alert appears.

**Restart (with L3).** After `kill -9` and restart, no alert appears twice.
A fast restart can finish between refreshes, so the banner may not show.

## Later

- Backtest: firing dates only (no prices in the API), default 30 days, the
  API's full 1–4996 range.
- Full daily indicator catalog and *Other indicator…*.
- Alert filters, search, sorting, per-symbol detail and richer stats.
- *Copy JSON*, *Copy curl* and *Duplicate & edit*.
- Incremental sync with `since` and a 30 s overlap for large users.
- Definitions of rules deleted during the session.
