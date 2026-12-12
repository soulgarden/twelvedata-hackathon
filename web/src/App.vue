<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref, shallowRef } from 'vue'
import Rules from './Rules.vue'
import Builder from './Builder.vue'
import Alerts from './Alerts.vue'
import { ruleContext } from './rules.js'
import { createSession, initialUser, rememberUser, validUser } from './api.js'
import activeRulesIcon from './assets/shell/rules-active.svg'
import rulesIcon from './assets/shell/rules.svg'
import firedIcon from './assets/shell/fired.svg'
import quietIcon from './assets/shell/quiet.svg'

const page = ref('rules')
const selectedId = ref('')
const templateId = ref('')
const highlightId = ref('')
const saving = ref(false)
const saveError = ref('')
const message = ref('')
const live = ref('')
const showAll = ref(false)
const userDialog = ref()
const userInput = ref()
const nextUser = ref('')
const schemaDialog = ref()
const main = ref()
const deleting = new Set()
let pollTimer, toastTimer

function announce(text) {
  live.value = ''
  nextTick(() => { live.value = text })
}

function toast(text) {
  clearTimeout(toastTimer)
  message.value = text
  announce(text)
  toastTimer = setTimeout(() => { message.value = '' }, 7000)
}

const session = shallowRef(createSession(initialUser(), announce))
const data = computed(() => session.value.state)
const apiPath = computed(() => '/users/' + encodeURIComponent(data.value.user))
const stale = computed(() => {
  const d = data.value
  const failed = ['rules', 'alerts'].filter(kind => d[kind + 'Failed'])
  if (!failed.length) return ''
  const times = failed.map(kind => d[kind + 'At']).sort()
  return "Can't reach the engine." + (times[0] ? ' Showing data from ' + times[0].slice(11, 19) + ' UTC' : '')
})

const today = computed(() => {
  const date = data.value.alertsAt.slice(0, 10)
  return data.value.alerts.filter(alert => alert.triggered_at.slice(0, 10) === date)
})
const symbols = computed(() => {
  const counts = new Map()
  for (const rule of data.value.rules) {
    if (ruleContext(rule.condition) === 'inactive') continue
    for (const symbol of new Set(rule.symbols)) counts.set(symbol, (counts.get(symbol) || 0) + 1)
  }
  const fired = new Set(today.value.map(alert => alert.symbol))
  return Array.from(counts, ([symbol, count]) => ({ symbol, count, fired: fired.has(symbol) }))
    .sort((a, b) => Number(b.fired) - Number(a.fired))
})

function route() {
  const [, view, id] = location.hash.match(/^#\/?(rules|alerts|new)(?:\/(.*))?$/) || []
  const changed = page.value !== view
  page.value = view || 'rules'
  selectedId.value = ''
  if (view === 'alerts' && id) {
    try { selectedId.value = decodeURIComponent(id) } catch { /* Invalid bookmark. */ }
    if (data.value.newIds.has(selectedId.value)) {
      const remaining = new Set(data.value.newIds)
      remaining.delete(selectedId.value)
      data.value.newIds = remaining
    }
  }
  if (view === 'new') {
    const template = ['btc', 'rsi'].includes(id) ? id : 'cross'
    if (templateId.value !== template) saveError.value = ''
    templateId.value = template
  }
  document.title = ({ alerts: 'Alerts', new: 'New rule', rules: 'Rules' })[page.value] + ' · Alert Engine'
  if (changed && !selectedId.value) nextTick(() => {
    window.scrollTo(0, 0)
    main.value?.focus({ preventScroll: true })
  })
}

function navigate(hash) {
  location.hash = hash
  route()
}

function create(template = 'cross') {
  navigate('#/new/' + template)
}

function inspect(id) {
  navigate(id ? '#/alerts/' + encodeURIComponent(id) : '#/alerts')
}

function cancel() {
  templateId.value = ''
  saveError.value = ''
  navigate('#/rules')
}

async function save(payload) {
  if (saving.value) return
  const current = session.value
  saving.value = true
  saveError.value = ''
  try {
    const id = await current.create(payload)
    if (session.value !== current) return
    highlightId.value = id
    cancel()
    toast('Rule created · ' + id)
  } catch (error) {
    if (session.value === current) saveError.value = error.message
  } finally {
    if (session.value === current) saving.value = false
  }
}

async function remove(rule) {
  if (deleting.has(rule.rule_id)) return
  const current = session.value
  deleting.add(rule.rule_id)
  try {
    const result = await current.remove(rule.rule_id)
    if (session.value === current) toast(result)
  } catch (error) {
    if (session.value === current) toast('Could not confirm deletion. ' + error.message)
  } finally {
    if (session.value === current) deleting.delete(rule.rule_id)
  }
}

function openSwitch() {
  nextUser.value = data.value.user
  userDialog.value.showModal()
  nextTick(() => userInput.value.select())
}

function switchUser() {
  const id = nextUser.value.trim()
  if (!validUser(id)) return
  userDialog.value.close()
  if (id === data.value.user) return
  session.value.close()
  session.value = createSession(id, announce)
  rememberUser(id)
  deleting.clear()
  highlightId.value = message.value = live.value = ''
  showAll.value = saving.value = false
  cancel()
  refresh()
}

function refresh() {
  session.value.refresh()
}

onMounted(() => {
  route()
  refresh()
  pollTimer = setInterval(refresh, 5000)
  window.addEventListener('hashchange', route)
  window.addEventListener('focus', refresh)
  document.addEventListener('visibilitychange', refresh)
})
onUnmounted(() => {
  session.value.close()
  clearInterval(pollTimer)
  clearTimeout(toastTimer)
  window.removeEventListener('hashchange', route)
  window.removeEventListener('focus', refresh)
  document.removeEventListener('visibilitychange', refresh)
})
</script>

<template>
  <a class="shell-skip" href="#content" @click.prevent="main.focus()">Skip to content</a>
  <aside class="shell-side">
    <div class="shell-brand">
      <span><img src="./assets/shell/pulse.svg" alt=""></span>
      <div><strong>Alert Engine</strong>Twelve Data market data</div>
    </div>
    <button class="shell-primary" @click="create(templateId || 'cross')">
      <img src="./assets/shell/plus.svg" alt="">New rule
    </button>
    <nav aria-label="Main">
      <a href="#/rules" :aria-current="page === 'rules' ? 'page' : null">
        <img :src="page === 'rules' ? activeRulesIcon : rulesIcon" alt="">Rules
        <span aria-hidden="true">{{ data.rulesAt ? data.rules.length : '–' }}</span>
      </a>
      <a href="#/alerts" :aria-current="page === 'alerts' ? 'page' : null">
        <img src="./assets/shell/alerts.svg" alt="">Alerts
        <span aria-hidden="true" title="Alerts today">{{ data.alertsAt ? today.length : '–' }}</span>
      </a>
      <button @click="schemaDialog.showModal()"><img src="./assets/shell/schema.svg" alt="">API &amp; schema</button>
    </nav>
    <section class="shell-symbols" aria-label="Symbols">
      <div><strong>Symbols</strong><span>{{ data.rulesAt ? symbols.length : '–' }}</span></div>
      <div v-for="item in showAll ? symbols : symbols.slice(0, 8)" :key="item.symbol">
        <img :src="item.fired ? firedIcon : quietIcon" :alt="item.fired ? 'Alerted today' : ''">
        <span :title="item.symbol">{{ item.symbol }}</span>
        {{ item.count }} {{ item.count === 1 ? 'rule' : 'rules' }}
      </div>
      <button v-if="symbols.length > 8" :aria-expanded="showAll" @click="showAll = !showAll">
        {{ showAll ? 'Show less' : 'Show all ' + symbols.length }}
      </button>
    </section>
    <div class="shell-user">
      <strong>User ID</strong>
      <div><code :title="data.user">{{ data.user }}</code><button @click="openSwitch">Switch</button></div>
      <p>No sign-in. Anyone who knows this ID can open its rules and alerts.</p>
    </div>
    <div class="shell-footer"><img src="./assets/shell/clock.svg" alt="">All times in UTC</div>
  </aside>

  <main id="content" ref="main" :key="data.user" tabindex="-1">
    <div v-if="stale" class="shell-stale" role="alert">
      <span>{{ stale }}</span><button @click="refresh">Retry now</button>
    </div>
    <Rules v-if="page === 'rules'" :rules="data.rules" :alerts="data.alerts" :new-ids="data.newIds"
      :rules-ready="!!data.rulesAt" :alerts-ready="!!data.alertsAt" :updated-at="data.alertsAt"
      :missing-confirmed="data.missingConfirmed" :highlight-id="highlightId"
      @create="create" @inspect="inspect" @remove="remove" @alerts="inspect()" />
    <Alerts v-if="page === 'alerts'" :rules="data.rules" :alerts="data.alerts" :new-ids="data.newIds"
      :rules-ready="!!data.rulesAt" :alerts-ready="!!data.alertsAt" :selected-id="selectedId"
      :missing-confirmed="data.missingConfirmed" @select="inspect" @seen="data.newIds = new Set()" @create="create" />
    <div v-if="templateId" :hidden="page !== 'new'">
      <Builder :key="templateId" :template-id="templateId" :saving="saving" :error="saveError"
        @save="save" @cancel="cancel" />
    </div>
  </main>

  <dialog ref="userDialog" class="shell-dialog" aria-labelledby="switch-title">
    <form @submit.prevent="switchUser">
      <h2 id="switch-title">Switch user</h2>
      <label for="user-id">User ID</label>
      <input id="user-id" ref="userInput" v-model="nextUser" required autofocus autocomplete="off"
        :aria-invalid="!validUser(nextUser.trim())" aria-describedby="id-hint">
      <p id="id-hint">Use a nonempty ID without slashes. Switching clears any unsaved draft.</p>
      <div><button type="button" @click="userDialog.close()">Cancel</button>
        <button class="shell-primary" :disabled="!validUser(nextUser.trim())">Switch</button></div>
    </form>
  </dialog>
  <dialog ref="schemaDialog" class="shell-dialog" aria-labelledby="schema-title">
    <h2 id="schema-title">API &amp; schema</h2>
    <p>Open the JSON for this user in a new tab.</p>
    <a v-for="kind in ['rules', 'alerts']" :key="kind" :href="apiPath + '/' + kind" target="_blank" rel="noopener">
      GET {{ apiPath }}/{{ kind }}
    </a>
    <p>POST a rule as JSON to the rules endpoint. Each request creates a separate rule.</p>
    <pre>{
  "name": "Above 100",
  "symbols": ["EVAL:demo"],
  "condition": {
    "left": {"price": {}},
    "op": "gt",
    "right": {"value": 100}
  }
}</pre>
    <button @click="schemaDialog.close()">Close</button>
  </dialog>
  <div class="shell-live" aria-live="polite" aria-atomic="true">{{ live }}</div>
  <button v-if="message" class="shell-toast" aria-label="Dismiss notification" @click="message = ''">{{ message }}</button>
</template>
