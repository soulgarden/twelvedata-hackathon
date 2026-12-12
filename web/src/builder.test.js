import test from 'node:test'
import assert from 'node:assert/strict'
import { addSymbols, comparison, group, inspect, newDraft, readsAs, serverIssue } from './builder.js'

test('crossing starts with a level and keeps the case of injected symbols', () => {
  const draft = newDraft('cross')
  assert.equal(inspect(draft).payload, null)
  draft.symbols = addSymbols([], ' EVAL:demo-A, EVAL:demo-A\nEVAL:demo-a ')
  assert.deepEqual(draft.symbols, ['EVAL:demo-A', 'EVAL:demo-a'])
  draft.symbols.pop()
  assert.equal(readsAs(draft), 'Alert when EVAL:demo-A price crosses above 100')
  assert.deepEqual(inspect(draft).payload, {
    name: draft.name, symbols: ['EVAL:demo-A'],
    condition: { all: [{ left: { price: {} }, op: 'crosses_above', right: { value: 100 } }] },
  })
})

test('BTC template uses a strict threshold, not a crossing', () => {
  const result = inspect(newDraft('btc'))
  assert.deepEqual(result.payload.symbols, ['BTC/USD'])
  assert.deepEqual(result.payload.condition.all[0], { left: { price: {} }, op: 'gt', right: { value: 1000 } })
  assert.equal(result.crossing, false)
  assert.equal(result.daily, false)
})

test('daily RSI template and supported output lines use the API shape', () => {
  const draft = newDraft('rsi')
  assert.deepEqual(inspect(draft).payload.condition.all[0], {
    left: { indicator: { name: 'rsi', interval: '1day', time_period: 14 } }, op: 'lt', right: { value: 30 },
  })
  const side = draft.condition.children[0].left
  for (const period of ['0', '801', '1.00000000000000001', '', '1.5']) {
    side.period = period
    assert.deepEqual(Object.keys(inspect(draft).issues), ['condition.all[0].left'])
  }
  for (const period of ['3.0', '3e0', '300e-2', '0.03e2']) {
    side.period = period
    assert.equal(inspect(draft).payload.condition.all[0].left.indicator.time_period, 3)
  }
  side.method = 'macd'
  side.output = 'macd_signal'
  assert.deepEqual(inspect(draft).payload.condition.all[0].left.indicator,
    { name: 'macd', interval: '1day', output: 'macd_signal' })
})

test('an indicator on either side in any branch rules out injected symbols', () => {
  const draft = newDraft('btc')
  for (const symbol of ['eval:foo', 'EvAl:test', 'EVAL:']) {
    draft.symbols = [symbol]
    assert.ok(inspect(draft).issues.symbols)
  }
  draft.symbols = ['AAPL', 'EVAL:Case']
  const child = group()
  child.children[0].right.kind = 'indicator'
  draft.condition.children.push(child)
  assert.equal(inspect(draft).daily, true)
  assert.deepEqual(Object.keys(inspect(draft).issues), ['symbols'])
})

test('empty group and constant tree are invalid, a constant branch is valid', () => {
  const draft = newDraft('btc')
  const row = draft.condition.children[0]
  Object.assign(row.left, { kind: 'value', value: '0' })
  assert.ok(inspect(draft).issues.condition)
  const nested = group('any', comparison('lte', '-0.25'))
  draft.condition.children.push(nested)
  assert.ok(inspect(draft).payload)
  nested.children.length = 0
  assert.ok(inspect(draft).issues['condition.all[1]'])
})

test('one bad nested value stays local and editing does not lose siblings', () => {
  const draft = newDraft('btc')
  const nested = group()
  draft.condition.children.push(nested)
  const right = nested.children[0].right
  for (const raw of ['', ' ', 'NaN', 'Infinity', '1e500', '1e-500', '0x10', '13abc']) {
    right.value = raw
    assert.deepEqual(Object.keys(inspect(draft).issues), ['condition.all[1].any[0].right'])
  }
  right.value = '0'
  const { payload, paths } = inspect(draft)
  assert.equal(payload.condition.all[1].any[0].right.value, 0)
  assert.equal(payload.condition.all[0].right.value, 1000)
  assert.deepEqual(serverIssue('invalid request: condition.all[1].any[0].right.value: reason: keep this', paths),
    { 'condition.all[1].any[0].right': 'reason: keep this' })
  assert.deepEqual(serverIssue('invalid request: condition.all[1].any[0].op: unknown', paths),
    { 'condition.all[1].any[0]': 'unknown' })
  assert.deepEqual(serverIssue('invalid request: symbols[0]: unsupported', paths), { symbols: 'unsupported' })
  assert.deepEqual(serverIssue('Connection lost', paths), { form: 'Connection lost' })
})
