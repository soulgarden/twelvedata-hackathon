import { ruleContext } from './rules.js'

const operators = {
  gt: ['was above', (a, b) => a > b],
  gte: ['was at or above', (a, b) => a >= b],
  lt: ['was below', (a, b) => a < b],
  lte: ['was at or below', (a, b) => a <= b],
  crosses_above: ['crossed above', (a, b) => a > b],
  crosses_below: ['crossed below', (a, b) => a < b],
}

export function displayValue(value) {
  if (value === null) return 'no value'
  if (value === undefined) return 'not recorded'
  return typeof value === 'object' ? JSON.stringify(value) : String(value)
}

function label(operand) {
  if (operand.price) return 'price'
  if (operand.field) return operand.field
  if (!operand.indicator) return 'value'
  const { name, time_period, output, interval } = operand.indicator
  return [name.toUpperCase(), time_period, output, interval].filter(Boolean).join(' ')
}

function describe(operand, value) {
  if ('value' in operand) return displayValue(value)
  return label(operand) + ' ' + displayValue(value)
}

const failed = node => node.verdict === 'false' || node.verdict === 'no value'

function evaluate(condition, path, values, labels) {
  const group = condition.all ? 'all' : condition.any ? 'any' : null
  if (group) {
    const children = condition[group].map((child, i) =>
      evaluate(child, path + '.' + group + '[' + i + ']', values, labels))
    const all = group === 'all'
    const matched = child => child.verdict === 'true'
    const yes = all ? children.every(matched) : children.some(matched)
    const no = all ? children.some(failed) : children.every(failed)
    return { group, path, children, verdict: yes ? 'true' : no ? 'false' : 'not determinable' }
  }

  const { left, right, op } = condition
  const [phrase, matches] = operators[op]
  const a = values[path + '.left']
  const b = values[path + '.right']
  labels.set(path + '.left', label(left))
  labels.set(path + '.right', label(right))
  const node = {
    path, op, a, b,
    left: 'value' in left ? displayValue(left.value) : label(left),
    right: 'value' in right ? displayValue(right.value) : label(right),
    sentence: [describe(left, a), phrase, describe(right, b)].join(' '),
    verdict: 'not determinable',
  }
  if (a === null || b === null) node.verdict = 'no value'
  else if (!Number.isFinite(a) || !Number.isFinite(b)) node.incomplete = true
  else if (!matches(a, b)) node.verdict = 'false'
  else if (!op.startsWith('crosses_')) node.verdict = 'true'
  return node
}

// A firing proves the root. Propagate that proof only through necessary branches.
function prove(node) {
  if (failed(node) || node.incomplete) return
  if (!node.group) {
    node.implied = node.verdict !== 'true'
    node.verdict = 'true'
    return
  }
  node.verdict = 'true'
  if (node.group === 'all') node.children.forEach(prove)
  else {
    const candidates = node.children.filter(child => !failed(child))
    if (candidates.length === 1) prove(candidates[0])
  }
}

function reason(node) {
  if (node.verdict !== 'true') return ''
  if (!node.group) return node.sentence
  const parts = node.children.map(reason).filter(Boolean)
  if (node.group === 'any') return parts[0] || 'matched at least one branch of the ANY group'
  return parts.length === node.children.length ? parts.join(' and ') : 'matched the ALL group with an incomplete snapshot'
}

export function inspectAlert(alert, rule, deleted = false) {
  const values = alert.values ?? {}
  const labels = new Map()
  const condition = rule?.condition
  const result = {
    alert,
    name: rule ? rule.name?.trim() || 'Untitled rule' : deleted ? 'Rule deleted' : 'Rule not loaded',
  }
  if (condition?.news) {
    result.context = 'News'
    result.source = 'publication or first observation'
    result.summary = values.headline || 'New article'
  } else if (condition) {
    result.tree = evaluate(condition, 'condition', values, labels)
    prove(result.tree)
    result.summary = reason(result.tree) || 'has an incomplete or inconsistent snapshot'
    const isDaily = ruleContext(condition) === 'daily'
    const injected = alert.symbol.startsWith('EVAL:')
    result.context = isDaily ? 'Daily' : 'Stream'
    result.source = isDaily ? 'daily session close' : injected ? 'injected tick timestamp' : 'tick received'
    if (!isDaily && !injected) {
      const ms = Date.parse(alert.detected_at) - Date.parse(alert.triggered_at)
      if (Number.isFinite(ms)) result.gap = (ms >= 0 ? '+' : '') + ms + ' ms'
    }
  }
  result.records = Object.entries(values).map(([path, value]) => ({
    path, label: labels.get(path), value: displayValue(value),
  }))
  return result
}

// API timestamps are UTC. Compare the fractional digits too, including sub-ms ticks.
const orderKey = timestamp => timestamp.slice(0, -1)

export function groupAlerts(alerts) {
  const groups = new Map()
  for (const alert of [...alerts].sort((a, b) => {
    const x = orderKey(a.triggered_at), y = orderKey(b.triggered_at)
    return x === y ? 0 : x > y ? -1 : 1
  })) {
    const date = alert.triggered_at.slice(0, 10)
    if (!groups.has(date)) groups.set(date, [])
    groups.get(date).push(alert)
  }
  return groups
}

export function clock(timestamp) {
  return new Date(timestamp).toISOString().slice(11, 23)
}
