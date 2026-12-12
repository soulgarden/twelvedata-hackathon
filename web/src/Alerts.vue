<script setup>
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { Bell, CheckCheck, Plus } from 'lucide-vue-next'
import AlertTree from './AlertTree.vue'
import { clock, groupAlerts, inspectAlert } from './alerts.js'
import streamDot from './assets/alerts/stream.svg'
import dailyDot from './assets/rules/daily.svg'
import newsDot from './assets/alerts/news.svg'

const props = defineProps({
  rules: Array, alerts: Array, newIds: Set, selectedId: String,
  rulesReady: Boolean, alertsReady: Boolean, missingConfirmed: Set,
})
const emit = defineEmits(['select', 'seen', 'create'])
const dots = { Stream: streamDot, Daily: dailyDot, News: newsDot }
const dateFormat = new Intl.DateTimeFormat('en-US', {
  timeZone: 'UTC', weekday: 'short', month: 'short', day: 'numeric', year: 'numeric',
})
const days = computed(() => {
  const definitions = new Map(props.rules.map(rule => [rule.rule_id, rule]))
  return Array.from(groupAlerts(props.alerts), ([date, alerts]) => ({
    date, title: dateFormat.format(new Date(date)),
    count: alerts.filter(a => props.newIds.has(a.alert_id)).length,
    rows: alerts.map(a => inspectAlert(a, definitions.get(a.rule_id),
      props.rulesReady && props.missingConfirmed.has(a.rule_id))),
  }))
})
const selected = computed(() => {
  if (!props.selectedId) return
  for (const day of days.value) {
    const row = day.rows.find(row => row.alert.alert_id === props.selectedId)
    if (row) return row
  }
})
const panel = ref()
const rows = new Map()
function escape(event) {
  if (event.key === 'Escape' && selected.value && !document.querySelector('dialog[open]')) emit('select', '')
}
onMounted(() => {
  document.addEventListener('keydown', escape)
  panel.value?.focus()
})
onUnmounted(() => document.removeEventListener('keydown', escape))
watch(() => selected.value?.alert.alert_id, (id, previous) => {
  if (id) panel.value?.focus()
  else rows.get(previous)?.focus()
}, { flush: 'post' })
</script>

<template>
  <div class="alerts">
    <header>
      <div>
        <h1>Alerts</h1>
        <p>Every firing, its timing and the values behind it. Alerts stay here after a rule is deleted.</p>
      </div>
      <button v-if="newIds.size" class="action" @click="emit('seen')">
        <CheckCheck :size="16" /> Mark all seen
      </button>
    </header>

    <div v-if="!alertsReady" class="card empty">Waiting for alerts…</div>
    <div v-else-if="!alerts.length" class="card empty">
      <Bell :size="26" />
      <h2>No alerts yet</h2>
      <p>When a rule fires, you’ll see what happened here.</p>
      <button v-if="rulesReady && !rules.length" class="action" @click="emit('create', 'cross')">
        <Plus :size="16" /> New rule
      </button>
    </div>

    <div v-else class="layout" :class="{ inspecting: selected }">
      <div class="list card">
        <div class="columns grid label">
          <span>Triggered (UTC)</span><span>Symbol</span><span>What happened</span><span>Detected</span>
        </div>
        <section v-for="day in days" :key="day.date">
          <h2 class="day">
            <time :datetime="day.date">{{ day.title }}</time>
            <span>{{ day.rows.length }} {{ day.rows.length === 1 ? 'alert' : 'alerts' }}
              <b v-if="day.count"> · {{ day.count }} new</b>
            </span>
          </h2>
          <button v-for="row in day.rows" :key="row.alert.alert_id"
            :ref="el => el ? rows.set(row.alert.alert_id, el) : rows.delete(row.alert.alert_id)"
            class="row grid" :aria-current="row === selected ? 'true' : undefined"
            @click="emit('select', row.alert.alert_id)">
            <time :datetime="row.alert.triggered_at">{{ clock(row.alert.triggered_at) }}</time>
            <span class="symbol">{{ row.alert.symbol }}</span>
            <span class="detail">
              <span v-if="row.context" class="summary">{{ row.summary }}</span>
              <span v-else class="summary mono">
                <span v-for="record in row.records.slice(0, 2)" :key="record.path">{{ record.path }} {{ record.value }} </span>
              </span>
              <span class="tags">
                <span v-if="newIds.has(row.alert.alert_id)" class="tag new">New</span>
                <span v-if="row.context" class="tag" :class="row.context">
                  <img v-if="dots[row.context]" :src="dots[row.context]" alt="">{{ row.context }}
                </span>
                <span v-else class="tag">{{ row.name }}</span>
                {{ row.context ? row.name : row.alert.rule_id }}
              </span>
            </span>
            <span class="gap mono">{{ row.gap || '—' }}</span>
          </button>
        </section>
      </div>

      <aside v-if="selected" ref="panel" class="card panel" aria-label="Alert inspector" tabindex="-1">
        <div class="intro">
          <div class="title">
            <img src="./assets/alerts/bell.svg" alt="">
            <h2>{{ selected.alert.symbol }}</h2>
            <span v-if="selected.context" class="tag" :class="selected.context">
              <img v-if="dots[selected.context]" :src="dots[selected.context]" alt="">
              {{ selected.context === 'Stream' ? 'Every tick' : selected.context === 'Daily' ? 'Daily close' : selected.context }}
            </span>
            <button aria-label="Close inspector" @click="emit('select', '')">
              <img src="./assets/alerts/close.svg" alt="">
            </button>
          </div>
          <div class="meta"><b>{{ selected.name }}</b><span class="mono">{{ selected.context ? selected.alert.alert_id : selected.alert.rule_id }}</span></div>
          <div v-if="selected.context" class="times">
            <div v-for="key in ['triggered_at', 'detected_at']" :key="key">
              <span class="label">{{ key === 'triggered_at' ? 'Triggered' : 'Detected' }}</span>
              <time :datetime="selected.alert[key]">
                <strong>{{ clock(selected.alert[key]) }}</strong>
                {{ selected.alert[key].slice(0, 10) }} UTC
              </time>
              <span v-if="key === 'triggered_at'">{{ selected.source }}</span>
              <span v-else-if="selected.gap">{{ selected.gap }} engine time</span>
            </div>
          </div>
          <p v-if="selected.gap">The list refreshes every 5 seconds while visible.</p>
        </div>
        <section v-if="selected.tree" class="why">
          <h3>Why it fired</h3>
          <p class="sentence">{{ selected.alert.symbol }} {{ selected.summary }}.</p>
          <AlertTree :node="selected.tree" />
          <p class="note"><img src="./assets/alerts/info.svg" alt="">Can fire again for {{ selected.alert.symbol }} only after this condition turns false.</p>
        </section>
        <section class="values">
          <h3>Recorded values</h3>
          <dl v-if="selected.records.length">
            <div v-for="record in selected.records" :key="record.path">
              <dt><span v-if="record.label">{{ record.label }}</span>{{ record.path }}</dt>
              <dd>{{ record.value }}</dd>
            </div>
          </dl>
          <p v-else>No values recorded.</p>
        </section>
      </aside>
    </div>
  </div>
</template>

<style scoped>
.alerts { container-type: inline-size; overflow-wrap: anywhere }
header, .day, .meta, .title, .tags, .action, .tag, .note { display: flex; align-items: center; gap: 8px }
header, .day, .meta { justify-content: space-between }
header { margin-bottom: 20px; flex-wrap: wrap }
header p { color: var(--text-secondary); margin-top: 4px }
.action { border-radius: 8px; border: 1px solid var(--border-default); padding: 8px 14px; background: var(--bg-raised); flex: none }
.layout { display: grid; align-items: start; gap: 24px; grid-template-columns: minmax(0, 1fr) }
.inspecting { grid-template-columns: minmax(0, 1fr) 420px }
.card { border-radius: 12px; background: var(--bg-surface); border: 1px solid var(--border-default) }
.empty { display: grid; justify-items: center; gap: 12px; padding: 64px 16px; text-align: center; color: var(--text-secondary) }
.empty h2 { color: var(--text-primary) }
.list { container-type: inline-size; overflow: hidden; border-color: var(--border-subtle) }
.grid { display: grid; grid-template-columns: 112px minmax(76px, 14%) minmax(0, 1fr) 66px; padding: 12px 16px; gap: 14px }
.columns { padding-block: 10px }
.label { color: var(--text-muted); font: inherit; font-size: 11px; font-weight: 600; line-height: 14px; text-transform: uppercase; letter-spacing: .06em }
.day, .row, .panel section { border-top: 1px solid var(--border-subtle) }
.day { padding: 8px 16px; font-size: 12px; font-weight: 500; line-height: 16px; color: var(--text-secondary); background: var(--bg-app) }
b { color: var(--accent); font-weight: 500 }
.row { width: 100%; text-align: left; font-weight: 400; outline-offset: -2px }
.row:hover, .action:hover, .title button:hover { background: var(--bg-hover) }
.row[aria-current] { background: var(--bg-selected); box-shadow: inset 2px 0 var(--accent) }
.row time, .symbol { font-family: var(--mono) }
.symbol { font-weight: 500 }
.mono, dl { font: 12px/16px var(--mono) }
.gap, .tags, .meta .mono, dt { color: var(--text-secondary) }
.summary { display: -webkit-box; -webkit-line-clamp: 2; -webkit-box-orient: vertical; overflow: hidden }
.tags { flex-wrap: wrap; margin-top: 4px; font-size: 12px; line-height: 16px }
.tag { flex: none; gap: 6px; border-radius: 6px; padding: 3px 8px; font: 500 12px/16px 'Geist Variable', sans-serif; background: var(--neutral-soft) }
.new { color: var(--accent); background: var(--accent-soft) }
.Stream { color: var(--stream); background: var(--stream-soft) }
.News { color: var(--news); background: var(--news-soft) }
.Daily { color: var(--daily); background: var(--daily-soft) }
.panel { position: sticky; top: 16px; max-height: calc(100dvh - 32px); overflow: auto; container-type: inline-size; scroll-margin: 16px }
.panel section, .intro { padding: 16px 20px; display: grid; gap: 12px; grid-template-columns: minmax(0, 1fr) }
.intro { gap: 8px }
.title { gap: 10px }
.title h2 { font-size: 18px; line-height: 24px; min-width: 0 }
.title button { display: grid; place-items: center; margin-left: auto; flex: none; width: 30px; height: 30px; border-radius: 6px }
.meta { flex-wrap: wrap }
.times { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(145px, 100%), 1fr)); gap: 10px; margin-top: 8px }
.times div, .sentence, .note { border-radius: 8px; padding: 10px 12px; background: var(--bg-raised) }
.times div, .intro p { color: var(--text-secondary); font-size: 12px; line-height: 16px }
.times time { display: block }
.times strong { display: block; margin: 4px 0; color: var(--text-primary); font: 500 14px/20px var(--mono) }
.note { align-items: start; border: 1px solid var(--accent); background: var(--accent-soft) }
dl { margin: 0; border: 1px solid var(--border-subtle); border-radius: 8px; overflow: hidden }
dl div { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; padding: 7px 12px }
dl div:nth-child(even) { background: var(--bg-input) }
dt span { display: block; color: var(--text-primary) }
dd { margin-left: auto; text-align: right }
@container (max-width: 900px) {
  .inspecting { grid-template-columns: minmax(0, 1fr) }
  .inspecting .list { display: none }
  .panel { position: static; max-height: none }
}
@container (max-width: 590px) {
  .columns { display: none }
  .row { grid-template-columns: auto 1fr auto; gap: 6px 12px }
  .detail { grid-row: 2; grid-column: 1 / -1 }
  .gap { grid-column: 3; grid-row: 1 }
}
@container (max-width: 340px) {
  .panel section, .intro { padding: 14px }
  .title { flex-wrap: wrap }
  .row { grid-template-columns: 1fr auto }
  .symbol { grid-column: 1 / -1; grid-row: 2 }
  .detail { grid-row: 3 }
  .gap { grid-column: 2 }
}
</style>
