import { shallowReactive } from 'vue'

const userKey = 'alert-engine.userId'
export const uncertainCreate = 'The engine may have saved this rule. Check the list before creating it again.'

export function validUser(id) {
  return typeof id === 'string' && !!id.trim() && id !== '.' && id !== '..' && !/[\/\\\x00-\x1f]/.test(id)
}

export function rememberUser(id) {
  try {
    localStorage.setItem(userKey, id)
  } catch {
    // Browsers can disable storage. Keep the ID for this tab.
  }
}

export function initialUser() {
  try {
    const saved = localStorage.getItem(userKey)
    if (validUser(saved)) return saved
  } catch {
    // Use a fresh ID without persistent storage.
  }
  const bytes = crypto.getRandomValues(new Uint8Array(3))
  const id = 'trader-' + Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
  rememberUser(id)
  return id
}

async function request(path, signal, method = 'GET', body) {
  const response = await fetch(path, {
    method, cache: 'no-store', redirect: 'error',
    signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
    ...(body && { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }),
  })
  if (!response.ok) {
    const message = await response.text()
    let reason
    try { reason = JSON.parse(message).error } catch { reason = message }
    throw Object.assign(new Error(reason || 'Request failed (' + response.status + ')'), { status: response.status })
  }
  if (response.status === 204) return
  const result = await response.json()
  if (method === 'POST' && (response.status !== 201 || !result.rule_id)) throw new Error(uncertainCreate)
  return result
}

// Each session owns all in-flight requests and state, including seen flags.
export function createSession(user, announce) {
  const base = '/users/' + encodeURIComponent(user) + '/'
  const lifetime = new AbortController()
  const pending = new Map()
  const byId = new Map()
  const state = shallowReactive({
    user, rules: [], alerts: [], rulesAt: '', alertsAt: '',
    rulesFailed: false, alertsFailed: false, newIds: new Set(), missingConfirmed: new Set(),
  })

  function receiveAlerts(items) {
    const added = new Set()
    for (const item of items) {
      if (state.alertsAt && !byId.has(item.alert_id)) added.add(item.alert_id)
      byId.set(item.alert_id, item)
    }
    state.alerts = Array.from(byId.values())
    if (added.size) {
      state.newIds = new Set([...state.newIds, ...added])
      announce(added.size + (added.size === 1 ? ' new alert' : ' new alerts'))
    }
  }

  async function load(kind) {
    if (pending.has(kind) || lifetime.signal.aborted || document.hidden) return
    const controller = new AbortController()
    pending.set(kind, controller)
    // Only a request started after an alert was seen can confirm a missing rule.
    const candidates = kind === 'rules' ? new Set(state.alerts.map(a => a.rule_id)) : null
    try {
      const data = await request(base + kind, controller.signal)
      if (controller.signal.aborted) return
      if (!Array.isArray(data[kind])) throw new Error('Invalid list response')
      if (kind === 'rules') {
        state.rules = data.rules
        for (const rule of state.rules) candidates.delete(rule.rule_id)
        state.missingConfirmed = candidates
      } else {
        receiveAlerts(data.alerts)
      }
      state[kind + 'At'] = new Date().toISOString()
      state[kind + 'Failed'] = false
    } catch {
      if (!controller.signal.aborted) state[kind + 'Failed'] = true
    } finally {
      if (pending.get(kind) === controller) pending.delete(kind)
    }
  }

  function refresh() {
    return Promise.all([load('rules'), load('alerts')])
  }

  function reloadRules() {
    pending.get('rules')?.abort()
    pending.delete('rules')
    return load('rules')
  }

  return {
    state, refresh,
    async create(payload) {
      try {
        const result = await request(base + 'rules', lifetime.signal, 'POST', payload)
        reloadRules()
        return result.rule_id
      } catch (error) {
        if (error.status >= 400 && error.status < 500) throw error
        reloadRules()
        throw new Error(uncertainCreate)
      }
    },
    async remove(id) {
      try {
        await request(base + 'rules/' + encodeURIComponent(id), lifetime.signal, 'DELETE')
        return 'Rule deleted. Past alerts are still available.'
      } catch (error) {
        if (error.status === 404) return 'Already deleted'
        throw error
      } finally {
        reloadRules()
      }
    },
    close() {
      lifetime.abort()
      for (const controller of pending.values()) controller.abort()
    },
  }
}
