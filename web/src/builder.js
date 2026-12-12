export const templates = {
  cross: 'Price crosses above a level',
  btc: 'BTC/USD above 1000',
  rsi: 'Daily RSI 14 below 30',
}

export const operators = {
  crosses_above: 'crosses above', crosses_below: 'crosses below',
  gt: 'is above', gte: 'is at or above', lt: 'is below', lte: 'is at or below',
}

export const indicators = {
  rsi: {}, sma: {}, ema: {}, roc: {},
  bbands: { lines: ['upper_band', 'middle_band', 'lower_band'] },
  macd: { lines: ['macd', 'macd_signal', 'macd_hist'] },
}

let nextId = 0

function operand(kind, value = '') {
  return { kind, value, method: 'rsi', period: '14', output: '' }
}

export function comparison(op = 'gt', level = '') {
  return { id: ++nextId, left: operand('price'), op, right: operand('value', level) }
}

export function group(mode = 'any', row = comparison()) {
  return { id: ++nextId, mode, children: [row] }
}

export function newDraft(template = 'cross') {
  const row = template === 'btc' ? comparison('gt', '1000')
    : template === 'rsi' ? comparison('lt', '30') : comparison('crosses_above', '100')
  if (template === 'rsi') row.left.kind = 'indicator'
  return {
    name: templates[template],
    symbols: template === 'btc' ? ['BTC/USD'] : template === 'rsi' ? ['AAPL'] : [],
    condition: group('all', row),
  }
}

export function addSymbols(symbols, text) {
  return [...new Set([...symbols, ...text.split(/[,\r\n]/).map(s => s.trim()).filter(Boolean)])]
}

export function childPath(path, group, index) {
  return path + '.' + group.mode + '[' + index + ']'
}

export function indicatorLabel(side) {
  const line = side.output || indicators[side.method].lines?.[0]
  return [side.method.toUpperCase(), side.method === 'macd' ? '' : side.period || '?',
    line && line !== side.method ? line.replaceAll('_', ' ') : ''].filter(Boolean).join(' ')
}

// Keep partial numeric input as text until the entire draft can be submitted.
function numeric(text) {
  const s = String(text).trim()
  if (!/^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(s)) return NaN
  const n = Number(s)
  if (n === 0 && /[1-9]/.test(s.split(/e/i)[0])) return NaN
  return n
}

// Check the decimal itself, since parsing can round 3.00000000000000001 to 3.
function validPeriod(raw, n) {
  if (!Number.isInteger(n) || n < 1 || n > 800) return false
  const [mantissa, exponent = '0'] = String(raw).trim().split(/e/i)
  const decimals = (mantissa.split('.')[1] || '').length - Number(exponent)
  return decimals <= 0 || !/[1-9]/.test(mantissa.replace('.', '').slice(-decimals))
}

export function inspect(draft) {
  const errors = {}
  const paths = ['name', 'symbols']
  let daily = false, price = false, crossing = false, comparisons = 0, groups = 0

  function encode(side, path) {
    paths.push(path)
    if (side.kind === 'price') {
      price = true
      return { price: {} }
    }
    if (side.kind === 'value') {
      const value = numeric(side.value)
      if (!Number.isFinite(value)) errors[path] = 'Enter a finite number.'
      return { value }
    }
    daily = true
    const indicator = { name: side.method, interval: '1day' }
    if (side.method !== 'macd') {
      const n = numeric(side.period)
      if (!validPeriod(side.period, n)) {
        errors[path] = 'Enter a whole period from 1 to 800.'
      }
      indicator.time_period = n
    }
    const lines = indicators[side.method].lines
    if (lines) indicator.output = side.output || lines[0]
    return { indicator }
  }

  function visit(node, path) {
    paths.push(path)
    if (node.children) {
      groups++
      if (!node.children.length) errors[path] = 'Add a condition to this group.'
      return { [node.mode]: node.children.map((child, i) => visit(child, childPath(path, node, i))) }
    }
    comparisons++
    crossing ||= node.op.startsWith('crosses_')
    return { left: encode(node.left, path + '.left'), op: node.op, right: encode(node.right, path + '.right') }
  }

  const condition = visit(draft.condition, 'condition')
  if (comparisons && !daily && !price && !errors.condition) {
    errors.condition = 'Include a price or indicator so the engine knows when to check this rule.'
  }
  const symbols = [...draft.symbols]
  let symbolError = ''
  if (!symbols.length) symbolError = 'Add at least one symbol.'
  else if (symbols.some(s => /^eval:/i.test(s) && !/^EVAL:\s*\S/.test(s))) {
    symbolError = 'Use uppercase EVAL: followed by a symbol.'
  } else if (daily && symbols.some(s => s.startsWith('EVAL:'))) {
    symbolError = 'EVAL: symbols only support tick rules. Remove them or use price without indicators.'
  }
  const issues = symbolError ? { symbols: symbolError, ...errors } : errors
  const payload = Object.keys(issues).length ? null : { name: draft.name, symbols, condition }
  return { payload, issues, paths, daily, crossing, comparisons, groups }
}

export function serverIssue(message, paths) {
  const match = /^invalid request:\s*([^:]+):\s*([\s\S]+)$/.exec(message)
  if (!match) return { form: message }
  const path = match[1]
  const target = paths.filter(key => path === key || path.startsWith(key + '.') || path.startsWith(key + '['))
    .sort((a, b) => b.length - a.length)[0]
  return target ? { [target]: match[2] } : { form: message }
}

export function readsAs(draft) {
  function describe(side) {
    if (side.kind === 'price') return 'price'
    if (side.kind === 'indicator') return 'daily ' + indicatorLabel(side)
    return Number.isFinite(numeric(side.value)) ? side.value.trim() : '…'
  }
  function phrase(node, nested = false) {
    if (!node.children) return [describe(node.left), operators[node.op], describe(node.right)].join(' ')
    const text = node.children.map(child => phrase(child, true)).join(node.mode === 'all' ? ' and ' : ' or ')
    return nested && node.children.length > 1 ? '(' + text + ')' : text || '…'
  }
  const subject = draft.symbols.length > 1 ? 'any of ' + draft.symbols.join(', ') + ' —' : draft.symbols[0] || '…'
  return 'Alert when ' + subject + ' ' + phrase(draft.condition)
}
