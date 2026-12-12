import test from 'node:test'
import assert from 'node:assert/strict'
import { inspect, newDraft, readsAs as preview } from './builder.js'
import { alertSummary, overview, readsAs, ruleContext } from './rules.js'

const day = '2026-12-12'
const crossing = { left: { price: {} }, op: 'crosses_above', right: { value: 100 } }
const field = { ...crossing, right: { field: 'statistics.valuations_metrics.trailing_pe' } }
const indicator = interval => ({ ...crossing, left: { indicator: { name: 'rsi', interval, time_period: 14 } } })
const rule = (rule_id, condition, symbols = ['A']) => ({ rule_id, name: '', symbols, condition })
const alert = (rule_id, triggered_at, detected_at = triggered_at) => ({
  alert_id: rule_id + triggered_at, rule_id, symbol: 'A', triggered_at, detected_at, values: {},
})

test('all starter rules read like the builder after the API round trip', () => {
  for (const id of ['cross', 'btc', 'rsi']) {
    const draft = newDraft(id)
    if (id === 'cross') draft.symbols = ['EVAL:demo']
    assert.equal(readsAs(inspect(draft).payload), preview(draft))
  }
})

test('nested groups preserve grouping, zero and case-sensitive symbols', () => {
  const condition = { all: [crossing, { any: [{ ...crossing, op: 'gte', right: { value: 0 } }, indicator('1day')] }] }
  assert.equal(readsAs(rule('r', condition, ['A', 'a'])),
    'Alert when any of A, a — price crosses above 100 and (price is at or above 0 or daily RSI 14 crosses above 100)')
  assert.equal(ruleContext(condition), 'daily')
})

test('all intraday intervals disable the entire tree, even inside ANY', () => {
  for (const interval of ['1min', '5min', '1h']) {
    assert.equal(ruleContext({ any: [crossing, { all: [indicator(interval)] }] }), 'inactive')
  }
})

test('only executable rules contribute symbols, including L6 fields', () => {
  const data = overview([
    rule('p', crossing, ['A', 'a']), rule('d', field, ['A', 'B']),
    rule('n', { news: {} }, ['C']), rule('i', indicator('5min'), ['D']),
  ], [], day)
  assert.deepEqual([data.active, data.symbols, data.daily, data.stream, data.inactive], [2, 3, 1, 1, 2])
  assert.equal(data.rows[0].name, 'Untitled rule')
  assert.match(data.byId.get('d').description, /statistics\.valuations_metrics\.trailing_pe/)
  assert.equal(data.lastDaily, null)
})

test('UTC counts and dots use trigger time per rule, recent feed uses detection time', () => {
  const delayed = alert('d', '2026-12-11T23:59:59Z', day + 'T09:00:00Z')
  const current = alert('p', day + 'T00:00:00Z')
  const orphan = alert('gone', day + 'T00:00:00.000001Z')
  const input = Object.freeze([current, orphan, delayed])
  const data = overview([rule('d', field), rule('p', crossing)], input, day)
  assert.deepEqual(data.recent, [delayed, orphan, current])
  assert.equal(data.today, 2)
  assert.equal(data.lastToday, orphan)
  assert.equal(data.lastDaily, delayed)
  assert.equal(data.rows[0].last, current)
  assert.deepEqual([...data.byId.get('p').fired], ['A'])
  assert.equal(data.byId.get('d').fired.size, 0)
})

test('latest alerts show deletion only after a later rules request confirms the rule is missing', () => {
  const orphan = alert('gone', day + 'T09:00:00Z')
  assert.equal(alertSummary(orphan, undefined, false), 'Rule not loaded')
  assert.equal(alertSummary(orphan, undefined, true), 'Rule deleted')
  assert.equal(alertSummary(orphan, rule('gone', crossing), true), 'Condition met')
})

test('detection ties show the latest write first, without changing input order', () => {
  const input = Array.from({ length: 10 }, (_, i) => alert(String(i), day + 'T10:00:00Z'))
  const data = overview([], input, day)
  assert.equal(data.recent.length, 7)
  assert.equal(data.recent[0].rule_id, '9')
  assert.equal(data.today, 10)
  assert.equal(input[0].rule_id, '0')
})

test('the alert summary uses recorded values without guessing which ANY branch fired', () => {
  const event = { values: { 'condition.all[0].left': 101.0000001, 'condition.all[0].right': 100 } }
  assert.equal(alertSummary(event, rule('p', { all: [crossing] })), 'price 101.0000001 crossed above 100')
  assert.equal(alertSummary(event, rule('p', { any: [crossing, field] })), 'Condition met')
})
