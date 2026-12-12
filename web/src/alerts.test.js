import test from 'node:test'
import assert from 'node:assert/strict'
import { clock, groupAlerts, inspectAlert } from './alerts.js'

const leaf = (op, left = { price: {} }) => ({ left, op, right: { value: 100 } })
const cross = leaf('crosses_above')
const alert = {
  alert_id: 'a', rule_id: 'r', symbol: 'EVAL:demo',
  triggered_at: '2026-12-12T15:04:12.480Z', detected_at: '2026-12-12T15:04:12.512Z',
}
function pair(path, a, b = 100) {
  return { [path + '.left']: a, [path + '.right']: b }
}
function inspect(condition, values, symbol = alert.symbol) {
  return inspectAlert({ ...alert, values, symbol }, { rule_id: 'r', name: '', condition })
}

test('demo crossing through ALL is implied and has no processing gap', () => {
  const row = inspect({ all: [cross] }, pair('condition.all[0]', 101))
  assert.equal(row.summary, 'price 101 crossed above 100')
  assert.equal(row.tree.children[0].implied, true)
  assert.equal(row.name, 'Untitled rule')
  assert.equal(row.source, 'injected tick timestamp')
  assert.equal(row.gap, undefined)
})

test('only the possible nested branch is forced, including crossings inside ALL', () => {
  const row = inspect({ any: [leaf('lt'), { all: [cross, leaf('gte')] }, cross] }, {
    ...pair('condition.any[0]', null),
    ...pair('condition.any[1].all[0]', 101),
    ...pair('condition.any[1].all[1]', 100),
    ...pair('condition.any[2]', 100),
  })
  const [missing, group, wrong] = row.tree.children
  assert.equal(missing.verdict, 'no value')
  assert.equal(group.verdict, 'true')
  assert.ok(group.children[0].implied)
  assert.equal(wrong.verdict, 'false')
  assert.equal(row.records[0].value, 'no value')
})

test('a possible crossing in ANY is not proven when another branch may hold', () => {
  const condition = { any: [cross, leaf('crosses_below')] }
  const values = { ...pair('condition.any[0]', 101), ...pair('condition.any[1]', 99) }
  const { tree } = inspect(condition, values)
  assert.equal(tree.verdict, 'true')
  assert.deepEqual(tree.children.map(c => c.verdict), ['not determinable', 'not determinable'])
  const known = inspect({ any: [cross, leaf('lt')] }, values)
  assert.equal(known.tree.children[0].verdict, 'not determinable')
  assert.equal(known.summary, 'price 99 was below 100')
})

test('an absent path is not a recorded null or evidence for the other branch', () => {
  const { tree } = inspect({ any: [cross, leaf('lte')] }, pair('condition.any[0]', 110))
  assert.equal(tree.children[0].verdict, 'not determinable')
  assert.ok(tree.children[1].incomplete)
})

test('only real streams expose processing time, keeping zero and decimals intact', () => {
  const row = inspect(leaf('gt'), pair('condition', 64210.500000001, 0), 'BTC/USD')
  assert.equal(row.source, 'tick received')
  assert.equal(row.gap, '+32 ms')
  assert.equal(row.summary, 'price 64210.500000001 was above 0')
  assert.deepEqual(row.records.map(r => r.value), ['64210.500000001', '0'])
  for (const left of [{ field: 'statistics.x' }, { indicator: { name: 'rsi', interval: '1day', time_period: 14 } }]) {
    const daily = inspect({ all: [leaf('lte', left)] }, pair('condition.all[0]', 0, 0), 'IBM')
    assert.equal(daily.source, 'daily session close')
    assert.equal(daily.tree.children[0].verdict, 'true')
    assert.equal(daily.gap, undefined)
  }
})

test('missing definitions show the recorded values without inferring context', () => {
  const a = { ...alert, values: pair('condition', null) }
  assert.equal(inspectAlert(a).name, 'Rule not loaded')
  const row = inspectAlert(a, undefined, true)
  assert.equal(row.name, 'Rule deleted')
  assert.equal(row.tree, undefined)
  assert.equal(row.source, undefined)
  assert.equal(row.records[0].value, 'no value')
})

test('UTC groups are newest first including sub-millisecond ticks, without mutating input', () => {
  const alerts = Object.freeze(['11T23:59:59Z', '12T00:00:00Z', '12T00:00:00.000001Z']
    .map(t => ({ triggered_at: '2026-12-' + t })))
  const days = groupAlerts(alerts)
  assert.deepEqual([...days.keys()], ['2026-12-12', '2026-12-11'])
  assert.deepEqual(days.get('2026-12-12'), [alerts[2], alerts[1]])
  assert.equal(clock(alerts[1].triggered_at), '00:00:00.000')
})
