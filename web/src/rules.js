import { operators } from './builder.js'

export function ruleContext(condition) {
  if (condition.news) return 'inactive'
  const children = condition.all ?? condition.any
  const contexts = children ? children.map(ruleContext) : [condition.left, condition.right].map(operand => {
    if (operand.indicator) return operand.indicator.interval === '1day' ? 'daily' : 'inactive'
    return operand.field ? 'daily' : 'stream'
  })
  if (contexts.includes('inactive')) return 'inactive'
  return contexts.includes('daily') ? 'daily' : 'stream'
}

function operandText(operand) {
  if (operand.price) return 'price'
  if (operand.field) return operand.field
  if ('value' in operand) return String(operand.value)
  const { name, time_period, interval, output, ...parameters } = operand.indicator
  const label = [name.toUpperCase(), time_period].filter(v => v != null).join(' ')
  const extra = Object.entries(parameters).map(([key, value]) => `${key}=${value}`)
  const line = output && output !== name ? ' ' + output.replaceAll('_', ' ') : ''
  const period = interval === '1day' ? 'daily' : interval
  return [period + ' ' + label + line, ...extra].join(' · ')
}

function expression(condition, nested = false) {
  const children = condition.all ?? condition.any
  if (!children) return `${operandText(condition.left)} ${operators[condition.op]} ${operandText(condition.right)}`
  const text = children.map(child => expression(child, true)).join(condition.all ? ' and ' : ' or ')
  return nested && children.length > 1 ? `(${text})` : text
}

export function readsAs(rule) {
  const subject = rule.symbols.length === 1 ? rule.symbols[0] : 'any of ' + rule.symbols.join(', ') + ' —'
  if (rule.condition.news) return 'Alert when a new article is published about a watched symbol'
  return `Alert when ${subject} ${expression(rule.condition)}`
}

// Alert times are UTC with variable fractional precision. A Date would drop sub-millisecond digits.
function compareTime(a, b) {
  const left = a.slice(0, -1)
  const right = b.slice(0, -1)
  return left < right ? -1 : left > right ? 1 : 0
}

export function overview(rules, alerts, day) {
  const rows = rules.map(rule => ({
    rule, name: rule.name.trim() || 'Untitled rule', context: ruleContext(rule.condition),
    description: readsAs(rule), fired: new Set(), last: null, count: 0,
  }))
  const byId = new Map(rows.map(row => [row.rule.rule_id, row]))
  const active = rows.filter(row => row.context !== 'inactive')
  const symbols = new Set(active.flatMap(row => row.rule.symbols))
  const stream = active.filter(row => row.context === 'stream').length
  const recent = [...alerts].reverse().sort((a, b) => compareTime(b.detected_at, a.detected_at))
  let today = 0
  let lastToday = null
  let lastDaily = null
  for (const alert of recent) {
    const row = byId.get(alert.rule_id)
    if (alert.triggered_at.startsWith(day)) {
      today++
      row?.fired.add(alert.symbol)
      if (!lastToday || compareTime(alert.triggered_at, lastToday.triggered_at) > 0) lastToday = alert
    }
    if (!row) continue
    row.count++
    if (!row.last || compareTime(alert.triggered_at, row.last.triggered_at) > 0) row.last = alert
    if (row.context === 'daily' && (!lastDaily || compareTime(alert.triggered_at, lastDaily.triggered_at) > 0)) {
      lastDaily = alert
    }
  }
  rows.sort((a, b) => compareTime(b.last?.triggered_at ?? '', a.last?.triggered_at ?? ''))
  return {
    rows, byId, active: active.length, stream, daily: active.length - stream,
    inactive: rows.length - active.length, symbols: symbols.size, today, lastToday, lastDaily,
    recent: recent.slice(0, 7),
  }
}

// Only describe a comparison as the trigger when it is the entire rule.
export function alertSummary(alert, rule, missingConfirmed = false) {
  if (!rule) return missingConfirmed ? 'Rule deleted' : 'Rule not loaded'
  let node = rule.condition
  let path = 'condition'
  while (node.all || node.any) {
    const key = node.all ? 'all' : 'any'
    if (node[key].length !== 1) return 'Condition met'
    node = node[key][0]
    path += `.${key}[0]`
  }
  if (node.news) return 'New article'
  const left = alert.values[path + '.left']
  const right = alert.values[path + '.right']
  if (left == null || right == null) return 'Condition met'
  const label = 'value' in node.left ? '' : operandText(node.left) + ' '
  const verb = operators[node.op].replace('crosses', 'crossed').replace('is ', 'was ')
  return `${label}${left} ${verb} ${right}`
}
