<script setup>
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import { ArrowUpRight, Bitcoin, ChartNoAxesCombined, TrendingUp } from 'lucide-vue-next'
import { templates } from './builder.js'
import { overview, alertSummary } from './rules.js'
import streamDot from './assets/rules/stream.svg'
import dailyDot from './assets/rules/daily.svg'
import neutralDot from './assets/rules/neutral.svg'

const props = defineProps({
  rules: Array, alerts: Array, newIds: Set, rulesReady: Boolean, alertsReady: Boolean,
  updatedAt: String, highlightId: String, missingConfirmed: Set,
})
const emit = defineEmits(['create', 'inspect', 'remove', 'alerts'])
const contexts = {
  stream: { label: 'Every tick', dot: streamDot },
  daily: { label: 'Daily close', dot: dailyDot },
  inactive: { label: 'Not evaluated', dot: neutralDot },
}
const examples = [
  { id: 'cross', icon: TrendingUp, hint: 'Choose a symbol and a price level.', context: 'stream' },
  { id: 'btc', icon: Bitcoin, hint: 'Watch Bitcoin from the first tick.', context: 'stream' },
  { id: 'rsi', icon: ChartNoAxesCombined, hint: 'Check AAPL for oversold conditions.', context: 'daily' },
]

const day = computed(() => (props.updatedAt || new Date().toISOString()).slice(0, 10))
const data = computed(() => overview(props.rules, props.alerts, day.value))
const firstVisit = computed(() => props.rulesReady && !props.rules.length)
const dateFormat = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric', timeZone: 'UTC' })
const clock = iso => iso.slice(11, 19)
const when = iso => iso.startsWith(day.value) ? clock(iso) : dateFormat.format(new Date(iso))
const selected = shallowRef(null)
const dialog = ref(null)
const list = ref(null)
const highlighted = computed(() => data.value.byId.has(props.highlightId) ? props.highlightId : null)

watch([highlighted, list], ([id, element]) => {
  if (id) element?.querySelector('.highlight')?.scrollIntoView({ block: 'nearest' })
}, { flush: 'post' })

async function askDelete(row) {
  selected.value = row
  await nextTick()
  dialog.value?.showModal()
}

function confirmDelete() {
  const rule = selected.value.rule
  dialog.value.close()
  emit('remove', rule)
}
</script>

<template>
  <div class="rules-view">
    <header class="heading">
      <div>
        <h1>Rules</h1>
        <p>Each symbol alerts when the full condition becomes true. It must turn false before it can alert again.</p>
      </div>
      <button class="primary" @click="emit('create', 'cross')">
        <img src="./assets/rules/plus.svg" alt="">New rule
      </button>
    </header>

    <section v-if="rulesReady && rules.length" class="stats" aria-label="Overview">
      <div>
        <h2>Active rules</h2>
        <strong>{{ data.active }}</strong>
        <p>{{ data.stream }} stream · {{ data.daily }} daily<span v-if="data.inactive"> · {{ data.inactive }} not evaluated</span></p>
      </div>
      <div>
        <h2>Symbols watched</h2>
        <strong>{{ data.symbols }}</strong>
        <p>Across active rules</p>
      </div>
      <div>
        <h2>Alerts today</h2>
        <strong>{{ alertsReady ? data.today : '—' }}</strong>
        <p v-if="data.lastToday">{{ data.lastToday.symbol }} at <time :datetime="data.lastToday.triggered_at">{{ clock(data.lastToday.triggered_at) }} UTC</time></p>
        <p v-else>Since 00:00 UTC</p>
      </div>
      <div>
        <h2>Last daily alert</h2>
        <strong><time v-if="data.lastDaily" :datetime="data.lastDaily.triggered_at">{{ dateFormat.format(new Date(data.lastDaily.triggered_at)) }}</time><template v-else>—</template></strong>
        <p v-if="data.lastDaily">{{ data.lastDaily.symbol }} · Daily close</p>
        <p v-else>After each session close</p>
      </div>
    </section>

    <div class="panels" :class="{ single: firstVisit && alertsReady && !alerts.length }">
      <section v-if="!rulesReady" class="panel waiting" aria-busy="true">Waiting for rules…</section>
      <section v-else-if="firstVisit" class="welcome panel" aria-labelledby="first-title">
        <div class="medallion"><img src="./assets/rules/bell.svg" alt=""></div>
        <div>
          <h2 id="first-title">Create your first alert</h2>
          <p>Start with a template and adjust the symbol or threshold.<br>Monitoring starts when you save the rule.</p>
        </div>
        <div class="templates">
          <button v-for="example in examples" :key="example.id" @click="emit('create', example.id)">
            <span class="icons"><component :is="example.icon" :size="22" /><ArrowUpRight :size="16" /></span>
            <b>{{ templates[example.id] }}</b>
            <span class="hint">{{ example.hint }}</span>
            <span class="tag" :class="example.context">
              <img :src="contexts[example.context].dot" alt="">{{ contexts[example.context].label }}
            </span>
          </button>
        </div>
      </section>

      <section v-else ref="list" class="panel rule-list" aria-label="Rules list">
        <div class="panel-head">
          <h2>All rules <span>{{ rules.length }}</span></h2>
          <span>Latest alert first</span>
        </div>
        <div class="columns labels" aria-hidden="true">
          <span>Rule and condition</span><span>Symbols</span><span>Last alert</span>
        </div>
        <article v-for="row in data.rows" :key="row.rule.rule_id" class="columns" :class="{ highlight: row.rule.rule_id === highlighted }">
          <div class="definition">
            <h3>{{ row.name }}
              <span class="tag" :class="row.context"><img :src="contexts[row.context].dot" alt="">{{ contexts[row.context].label }}</span>
            </h3>
            <p>{{ row.description }}</p>
          </div>
          <div class="symbols">
            <span v-for="symbol in row.rule.symbols" :key="symbol" class="chip">
              <img v-if="row.fired.has(symbol)" src="./assets/rules/fired.svg" alt="Alerted today">{{ symbol }}
            </span>
          </div>
          <button v-if="row.last" class="last" :aria-label="'Inspect latest alert for ' + row.last.symbol" @click="emit('inspect', row.last.alert_id)">
            <time :datetime="row.last.triggered_at" :title="row.last.triggered_at">{{ when(row.last.triggered_at) }}</time>
            <span>{{ row.last.symbol }}</span>
          </button>
          <span v-else class="quiet">{{ alertsReady ? 'No alerts yet' : '—' }}</span>
          <button v-if="row.context !== 'inactive'" class="delete" :aria-label="'Delete ' + row.name" title="Delete rule" @click="askDelete(row)">
            <img src="./assets/rules/delete.svg" alt="">
          </button>
        </article>
        <footer><img src="./assets/rules/fired.svg" alt="">Alerted today · All times in UTC</footer>
      </section>

      <section v-if="!firstVisit || !alertsReady || alerts.length" class="panel latest" aria-labelledby="latest-title">
        <div class="panel-head">
          <div>
            <h2 id="latest-title">Latest alerts</h2>
            <p v-if="alertsReady && updatedAt">Updated <time :datetime="updatedAt">{{ clock(updatedAt) }} UTC</time></p>
          </div>
          <span v-if="newIds.size" class="new">{{ newIds.size }} new</span>
        </div>
        <p v-if="!alertsReady" class="waiting" aria-busy="true">Waiting for alerts…</p>
        <div v-else-if="!alerts.length" class="waiting">
          <img src="./assets/rules/bell.svg" alt="">
          <h3>No alerts yet</h3>
          <p>Alerts appear here when a rule fires.</p>
        </div>
        <button v-for="alert in data.recent" :key="alert.alert_id" class="event"
          :class="data.byId.get(alert.rule_id)?.context" @click="emit('inspect', alert.alert_id)">
          <time :datetime="alert.triggered_at" :title="alert.triggered_at">{{ when(alert.triggered_at) }}</time>
          <span class="details">
            <span class="ticker">{{ alert.symbol }} <span v-if="newIds.has(alert.alert_id)" class="new">New</span></span>
            <span>{{ alertSummary(alert, data.byId.get(alert.rule_id)?.rule,
              rulesReady && missingConfirmed.has(alert.rule_id)) }}</span>
            <span class="source">{{ data.byId.get(alert.rule_id)?.name ?? alert.rule_id }}</span>
          </span>
        </button>
        <button class="history" @click="emit('alerts')">Open alert history<img src="./assets/rules/history.svg" alt=""></button>
      </section>
    </div>

    <dialog ref="dialog" aria-labelledby="delete-title" aria-describedby="delete-copy" @close="selected = null">
      <div v-if="selected" class="confirmation">
        <div class="medallion"><img src="./assets/rules/trash.svg" alt=""></div>
        <h2 id="delete-title">Delete “{{ selected.name }}”?</h2>
        <p>Checks stop right away for these symbols.</p>
        <div class="symbols"><span v-for="symbol in selected.rule.symbols" :key="symbol" class="chip">{{ symbol }}</span></div>
        <p id="delete-copy"><template v-if="selected.count">{{ selected.count }} past {{ selected.count === 1 ? 'alert stays' : 'alerts stay' }} in your history.</template><template v-else>Past alerts stay in your history.</template> This can’t be undone.</p>
        <div class="actions">
          <button autofocus @click="dialog.close()">Cancel</button>
          <button class="danger" @click="confirmDelete"><img src="./assets/rules/confirm.svg" alt="">Delete rule</button>
        </div>
      </div>
    </dialog>
  </div>
</template>

<style scoped>
.rules-view {
  display: grid;
  gap: 24px;
  grid-template-columns: minmax(0, 1fr);
  container-type: inline-size;
  font-size: 13px;
  line-height: 1.4;
  overflow-wrap: anywhere;
}
h1, h2, h3, p { margin: 0; }
h1, .welcome h2 { font-size: 24px; font-weight: 600; line-height: 32px; letter-spacing: -.01em; }
h2 { font-size: 15px; font-weight: 600; }
h3 { font-size: 14px; font-weight: 500; }
p, .hint, .panel-head > span { color: var(--text-secondary); }
button {
  background: transparent;
  border: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  cursor: pointer;
  padding: 0;
  text-align: left;
  font: inherit;
  color: inherit;
}
button:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px; }
img { flex: none; }
.heading, .panel-head, .icons, .actions {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
}
.heading p { margin-top: 4px; max-width: 70ch; }
.primary, .actions button { padding: 9px 14px; border-radius: 8px; font-weight: 500; }
.primary { background: var(--accent); color: var(--bg-app); flex: none; }
.primary:hover { filter: brightness(1.09); }
.primary:focus-visible { outline-offset: 3px; }
.stats, .templates, .panels { display: grid; gap: 16px; }
.stats { grid-template-columns: repeat(4, minmax(0, 1fr)); }
.panel, .stats > div {
  background: var(--bg-surface);
  border: 1px solid var(--border-default);
  border-radius: 12px;
}
.stats > div { padding: 14px 16px; }
.stats h2, .labels {
  font-size: 11px;
  font-weight: 600;
  color: var(--text-muted);
  text-transform: uppercase;
  letter-spacing: .06em;
}
.stats strong { display: block; font: 500 24px/32px var(--mono); margin: 6px 0; }
.stats p, .panel-head p, .panel-head > span, .source, .quiet, footer { font-size: 12px; }
.panels { align-items: start; grid-template-columns: minmax(0, 1fr) clamp(272px, 30%, 320px); gap: 24px; }
.panels.single { grid-template-columns: minmax(0, 1fr); }
.panel { overflow: hidden; min-width: 0; }
.panel-head { padding: 16px; }
.panel-head h2 span { color: var(--text-secondary); margin-left: 6px; font: 12px var(--mono); }
.panel-head p { margin-top: 3px; }
.welcome {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  justify-items: center;
  text-align: center;
  gap: 20px;
  padding: 48px 24px;
  background: radial-gradient(ellipse 52% 72% at 50% 0%, color-mix(in srgb, var(--accent-soft) 65%, transparent), transparent), var(--bg-app);
  container-type: inline-size;
}
.single .welcome { padding-block: clamp(48px, 10vh, 108px); }
.medallion {
  display: grid;
  place-items: center;
  width: 52px;
  height: 52px;
  border-radius: 50%;
  background: var(--accent-soft);
}
.welcome p { margin-top: 6px; font-size: 14px; line-height: 20px; }
.templates { width: min(100%, 800px); grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 12px; margin-top: 6px; }
.templates button {
  flex-direction: column;
  align-items: flex-start;
  justify-content: flex-start;
  padding: 18px;
  border: 1px solid var(--border-default);
  background: var(--bg-surface);
  border-radius: 10px;
}
.templates button:hover, .templates button:focus-visible { border-color: var(--accent); background: var(--bg-hover); }
.icons { width: 100%; color: var(--accent); margin-bottom: 8px; }
.icons svg:last-child { color: var(--text-secondary); }
.templates b { font-size: 14px; font-weight: 550; }
.hint { padding-bottom: 10px; }
.templates .tag { margin-top: auto; }
.columns {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 23% 16% 32px;
  align-items: start;
  gap: 14px;
  padding: 14px 16px;
  border-top: 1px solid var(--border-default);
}
.labels { padding-block: 8px; background: var(--bg-app); }
.highlight { background: var(--bg-selected); box-shadow: inset 3px 0 var(--accent); }
.definition h3, .symbols, .ticker { display: flex; align-items: center; flex-wrap: wrap; gap: 6px; }
.definition p { margin-top: 6px; }
.tag, .chip, .new {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  border-radius: 6px;
  padding: 3px 8px;
  font-size: 12px;
  line-height: 16px;
  font-weight: 500;
}
.tag { color: var(--tone); background: var(--soft); }
.stream { --tone: var(--stream); --soft: var(--stream-soft); }
.daily { --tone: var(--daily); --soft: var(--daily-soft); }
.inactive { --tone: var(--text-secondary); --soft: var(--neutral-soft); }
.chip { background: var(--bg-raised); border: 1px solid var(--border-default); font-family: var(--mono); max-width: 100%; }
.new { color: var(--accent); background: var(--accent-soft); }
.last { flex-direction: column; align-items: start; gap: 3px; border-radius: 4px; }
.last time, .ticker { font: 500 13px/18px var(--mono); }
.last span { color: var(--text-secondary); font-size: 12px; }
.last:hover { color: var(--accent); }
.delete { width: 32px; height: 32px; border-radius: 7px; border: 1px solid var(--border-default); }
.delete:hover, .event:hover, .history:hover, .actions button:hover { background: var(--bg-hover); }
footer, .history { display: flex; align-items: center; gap: 7px; padding: 12px 16px; border-top: 1px solid var(--border-default); }
footer, .source, .quiet { color: var(--text-secondary); }
.history { color: var(--accent); width: 100%; justify-content: start; }
.event {
  display: grid;
  grid-template-columns: 64px minmax(0, 1fr);
  width: 100%;
  align-items: start;
  border-top: 1px solid var(--border-default);
  padding: 12px 14px;
  box-shadow: inset 3px 0 var(--tone, var(--border-strong));
  font-size: 12px;
}
.event time { font: 12px/20px var(--mono); color: var(--text-secondary); }
.details, .waiting { display: grid; gap: 4px; }
.waiting { padding: 36px 16px; text-align: center; justify-items: center; color: var(--text-secondary); }
.waiting h3 { margin-top: 8px; color: var(--text-primary); }
dialog {
  width: min(360px, calc(100% - 32px));
  background: var(--bg-surface);
  color: var(--text-primary);
  padding: 20px;
  border: 1px solid var(--border-strong);
  border-radius: 14px;
  margin: auto;
}
dialog::backdrop { background: rgb(0 0 0 / 65%); }
.confirmation { display: grid; gap: 14px; }
.confirmation h2 { font-size: 18px; }
.actions { justify-content: end; gap: 8px; flex-wrap: wrap; }
.confirmation .medallion, .danger { background: color-mix(in srgb, var(--down) 12%, var(--bg-app)); }
.confirmation .medallion { width: 40px; height: 40px; }
.actions .danger { color: var(--down); border: 1px solid var(--down); }
@container (max-width: 920px) {
  .panels { grid-template-columns: minmax(0, 1fr); }
  .stats { gap: 10px; }
}
@container (max-width: 700px) {
  .stats { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .templates { grid-template-columns: minmax(0, 1fr); }
  .templates button { padding: 14px; gap: 5px; }
  .icons { margin-bottom: 4px; }
  .hint { padding-bottom: 4px; }
  .welcome { padding: 28px 16px; }
  .labels { display: none; }
  article.columns { grid-template-columns: minmax(0, 1fr) auto; gap: 10px; }
  .definition, .symbols, .quiet, .last { grid-column: 1; }
  .last { flex-direction: row; gap: 8px; }
  .delete { grid-column: 2; grid-row: 1; }
}
@container (max-width: 440px) {
  .heading { flex-wrap: wrap; }
  .stats > div { padding: 10px; }
  .stats strong { font-size: 20px; }
}
</style>
