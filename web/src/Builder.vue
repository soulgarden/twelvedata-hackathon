<script setup>
import { computed, nextTick, provide, ref, watch } from 'vue'
import ConditionGroup from './ConditionGroup.vue'
import { addSymbols, inspect, newDraft, readsAs, serverIssue, templates } from './builder.js'
import { readsAs as savedDescription } from './rules.js'

const props = defineProps({
  templateId: { type: String, default: 'cross' },
  saving: Boolean,
  error: { type: String, default: '' },
})
const emit = defineEmits(['save', 'cancel'])
const form = ref()
const symbol = ref('')
const draft = ref(newDraft(props.templateId))
const selected = ref(props.templateId)
const touched = ref(new Set())
const submitted = ref(false)
const remote = ref({})
const copyMessage = ref('')

function loadTemplate(key) {
  selected.value = key
  draft.value = newDraft(key)
  symbol.value = ''
  touched.value.clear()
  submitted.value = false
  remote.value = {}
}
watch(() => props.templateId, loadTemplate)

const current = computed(() => ({ ...draft.value, symbols: addSymbols(draft.value.symbols, symbol.value) }))
const check = computed(() => inspect(current.value))
const description = computed(() => check.value.payload ? savedDescription(check.value.payload) : readsAs(current.value))
const errors = computed(() => {
  const local = Object.entries(check.value.issues).filter(([path]) => submitted.value || touched.value.has(path))
  return { ...Object.fromEntries(local), ...remote.value }
})
const count = computed(() => Object.keys(errors.value).length)
const daily = computed(() => check.value.daily)
const timing = computed(() => {
  if (daily.value) return 'Checked after each session close that follows the save. Price means the daily close.'
  if (check.value.crossing && check.value.comparisons > 1) return 'Crossings need a previous tick. Thresholds can match on the first tick after you save.'
  if (check.value.crossing) return 'A crossing needs a known previous tick. Without one, the first tick only sets the starting point.'
  return 'Fires on the first matching tick after you save, even if the price is already past the level.'
})

function touch(path) {
  touched.value.add(path)
}
provide('builder', { errors, daily, touch })

function commitSymbols() {
  if (symbol.value) {
    draft.value.symbols = current.value.symbols
    symbol.value = ''
  }
  touch('symbols')
}

function focusIssue(path) {
  nextTick(() => {
    const target = form.value?.querySelector('[data-path="' + path + '"]')
    const control = target?.querySelector('[aria-invalid="true"]:is(input,select,button)') || target
    control?.focus()
  })
}

watch(current, () => {
  copyMessage.value = ''
  if (!remote.value.form && Object.keys(remote.value).length) remote.value = {}
}, { deep: true })

watch(() => props.error, message => {
  remote.value = message ? serverIssue(message, check.value.paths) : {}
  if (message) focusIssue(Object.keys(remote.value)[0])
}, { immediate: true })

function submit() {
  if (props.saving) return
  commitSymbols()
  submitted.value = true
  if (!check.value.payload) return focusIssue(Object.keys(check.value.issues)[0])
  emit('save', check.value.payload)
}

async function copy() {
  try {
    await navigator.clipboard.writeText(JSON.stringify(check.value.payload, null, 2))
    copyMessage.value = 'Copied JSON'
  } catch {
    copyMessage.value = 'Clipboard unavailable. Select the JSON below.'
  }
}
</script>

<template>
  <form ref="form" class="builder" novalidate @submit.prevent="submit">
    <nav aria-label="Breadcrumb">
      <button type="button" class="plain" :disabled="saving" @click="emit('cancel')">Rules</button>
      <img src="./assets/builder/ChevronRight.svg" alt="" /> New rule
    </nav>
    <header>
      <div>
        <h1>New rule</h1>
        <p>Describe the event once. The engine checks it for each symbol and alerts every time it becomes true.</p>
      </div>
      <div class="buttons">
        <button type="button" class="plain" :disabled="saving" @click="emit('cancel')">Cancel</button>
        <button type="submit" class="create" :disabled="saving">
          <img src="./assets/builder/Check.svg" alt="" />{{ saving ? 'Creating…' : 'Create rule' }}
        </button>
      </div>
    </header>
    <div v-if="errors.form" data-path="form" tabindex="-1" role="alert" class="warning">{{ errors.form }}</div>
    <div class="layout">
      <fieldset class="panel" :disabled="saving">
        <div class="basics">
          <div class="examples" role="group" aria-label="Rule templates">
            <button type="button" v-for="(label, key) in templates" :key="key"
              :aria-pressed="selected === key" @click="loadTemplate(key)">{{ label }}</button>
          </div>
          <div class="field" data-path="name">
            <label for="rule-name">Name</label>
            <input id="rule-name" v-model="draft.name" placeholder="Untitled rule"
              :aria-invalid="!!errors.name" :aria-describedby="errors.name ? 'name-error' : undefined" />
            <small v-if="errors.name" id="name-error" class="problem">{{ errors.name }}</small>
          </div>
          <div class="field" data-path="symbols">
            <label for="symbol">Symbols</label>
            <div class="symbols" :class="{ invalid: errors.symbols }">
              <button v-for="(item, i) in draft.symbols" :key="item" type="button" :aria-label="'Remove ' + item"
                @click="draft.symbols.splice(i, 1); touch('symbols')">
                {{ item }}<img src="./assets/builder/Remove.svg" alt="" />
              </button>
              <label for="symbol">
                <img src="./assets/builder/Search.svg" alt="" />
                <input id="symbol" v-model="symbol" autocomplete="off" spellcheck="false"
                  placeholder="Add symbol — EUR/USD, AAPL, EVAL:demo" :aria-invalid="!!errors.symbols"
                  :aria-describedby="errors.symbols ? 'symbol-hint symbol-error' : 'symbol-hint'"
                  @keydown.enter.prevent="commitSymbols" @keydown.,.prevent="commitSymbols" @blur="commitSymbols" />
              </label>
            </div>
            <small v-if="errors.symbols" id="symbol-error" class="problem">{{ errors.symbols }}</small>
            <small id="symbol-hint">Press Enter to add a symbol. Symbols aren't checked; a misspelled one never alerts.</small>
          </div>
        </div>
        <div class="conditions" @focusout="touch('condition'); if (daily) touch('symbols')">
          <ConditionGroup :node="draft.condition" path="condition" />
        </div>
      </fieldset>
      <aside>
        <div v-if="count && !errors.form" class="warning" role="alert">
          <h2><img src="./assets/builder/Alert.svg" alt="" />{{ count }} {{ count === 1 ? 'issue' : 'issues' }} to fix</h2>
          <button type="button" v-for="(message, path) in errors" :key="path" @click="focusIssue(path)">
            <span>{{ message }}<code>{{ path }}</code></span> <b>Go to</b>
          </button>
        </div>
        <div v-else-if="!errors.form" class="status" :class="{ ready: check.payload }">
          <img v-if="check.payload" src="./assets/builder/Check1.svg" alt="" />
          <img v-else src="./assets/builder/Info.svg" alt="" />
          <div>
            {{ saving ? 'Creating rule…' : check.payload ? 'Ready to create' : Object.values(check.issues)[0] }}
            <small>{{ daily ? 'Daily' : 'Stream' }} rule · {{ current.symbols.length }} symbol{{ current.symbols.length === 1 ? '' : 's' }}
              · {{ check.comparisons }} comparison{{ check.comparisons === 1 ? '' : 's' }} in {{ check.groups }} group{{ check.groups === 1 ? '' : 's' }}</small>
          </div>
        </div>
        <section class="panel explanation">
          <h2>How it runs</h2>
          <div class="detail">
            <span><img v-if="daily" src="./assets/builder/Daily.svg" alt="" /><img v-else src="./assets/builder/Stream.svg" alt="" /></span>
            <div>{{ daily ? 'Checked at each daily close' : 'Checked on every tick' }}<small>{{ timing }}</small></div>
          </div>
          <div class="detail">
            <span><img src="./assets/builder/Bell1.svg" alt="" /></span>
            <div>One alert per firing<small>Alerts when the whole condition becomes true, then waits until it turns false before it can fire again.</small></div>
          </div>
          <div class="detail">
            <span><img src="./assets/builder/Clock1.svg" alt="" /></span>
            <div>Exact time and values<small>Each alert stores the trigger time, the detection time and each operand’s value.</small></div>
          </div>
        </section>
        <section class="panel preview">
          <h2>Reads as</h2>
          <p>{{ description }}</p>
        </section>
        <section class="panel api">
          <div>
            <h2><img src="./assets/builder/Code.svg" alt="" />API request</h2>
            <button type="button" class="plain" :disabled="!check.payload" @click="copy">
              <img src="./assets/builder/Copy.svg" alt="" />Copy JSON
            </button>
          </div>
          <small v-if="copyMessage" role="status">{{ copyMessage }}</small>
          <details v-if="check.payload">
            <summary>POST /users/{user_id}/rules</summary>
            <pre>{{ JSON.stringify(check.payload, null, 2) }}</pre>
          </details>
          <small v-else>Complete the rule to preview its JSON.</small>
        </section>
      </aside>
    </div>
  </form>
</template>

<style scoped>
.builder { --input-line: var(--border-input,#5b6883); display: grid; grid-template-columns: minmax(0,1fr); gap: 20px; font-size: 13px; line-height: 18px; color: var(--text-primary); container: builder / inline-size }
:where(.builder) :deep(button), nav, header, .buttons, .examples, .symbols, .symbols label, .status, .detail, .api > div, .builder :deep(h2) { display: flex; gap: 8px; align-items: center }
:where(.builder) :deep(button) { font: inherit; font-weight: 500; justify-content: center; cursor: pointer; color: var(--text-primary); background: var(--bg-raised); border: 1px solid var(--border-default); padding: 0 14px; min-height: 36px; border-radius: 8px }
.builder :deep(button:enabled:hover) { background: var(--bg-hover) }
.builder :deep(button:disabled) { opacity: .6; cursor: default }
.builder :deep(button.icon), .builder button.plain { min-height: 28px; padding: 0; min-width: 28px; color: var(--text-secondary); background: transparent; border: 0 }
.builder button.create { background: var(--accent); color: var(--text-inverse,#0b0e13); border-color: transparent }
.builder button.create:enabled:hover { background: color-mix(in srgb,var(--accent),white 14%) }
header, .api > div { justify-content: space-between; gap: 12px; flex-wrap: wrap }
header > div:first-child { flex: 1 1 340px }
.buttons { gap: 20px }
h1, .builder :deep(h2), p, fieldset { margin: 0 }
h1 { font-size: 24px; line-height: 32px; letter-spacing: -.01em; font-weight: 600; margin-bottom: 4px }
.builder :deep(h2) { font-size: 15px; line-height: 20px; font-weight: 600; color: var(--text-primary) }
header p, .field label { color: var(--text-secondary) }
.layout { display: grid; grid-template-columns: minmax(0,1fr) min(33%,360px); gap: 24px; align-items: start }
.panel, .status, .warning { background: var(--bg-surface); border: 1px solid var(--border-default); border-radius: 12px; min-width: 0; padding: 16px; overflow-wrap: anywhere }
fieldset.panel { padding: 0 }
.basics, .conditions { padding: 20px 24px }
.basics, .field, aside, .explanation { display: grid; grid-template-columns: minmax(0,1fr); gap: 16px }
.conditions { border-top: 1px solid var(--border-default) }
.examples, .symbols { flex-wrap: wrap; gap: 6px }
.examples button, .symbols button { min-height: 28px; padding: 3px 9px; font-size: 12px; border-radius: 6px; max-width: 100%; overflow-wrap: anywhere }
.examples button[aria-pressed=true] { color: var(--accent); background: var(--accent-soft); border-color: var(--accent) }
.field { gap: 6px }
.field label { font-size: 12px; font-weight: 500 }
.builder :deep(input:not([type=radio])), .builder :deep(select), .symbols { font: inherit; min-width: 0; width: 100%; min-height: 36px; padding: 0 12px; border: 1px solid var(--input-line); border-radius: 8px; color: var(--text-primary); background-color: var(--bg-input) }
.builder :deep(select) { appearance: none; background: var(--bg-raised) url('./assets/builder/Chevron.svg') no-repeat right 8px center; padding-right: 28px; cursor: pointer; text-overflow: ellipsis }
.builder :deep(.crossing select), .builder :deep(.method select) { padding-left: 34px }
.builder :deep(input::placeholder) { color: var(--text-muted) }
.builder :deep(input[aria-invalid=true]), .symbols.invalid, .builder :deep(select[aria-invalid=true]) { border-color: var(--down) }
.builder :deep(.operand input:not([type=radio])), .builder .symbols input:not([type=radio]) { min-height: 28px; border: 0; padding: 0; outline: none; background: transparent }
.builder :deep(.operand input:not([type=radio])) { padding-left: 10px; font-family: var(--mono) }
.symbols { padding: 5px 6px }
.symbols label { flex: 1 1 200px; min-width: 0; padding-left: 4px; font: inherit }
.symbols button { min-height: 24px; font-family: var(--mono); padding: 2px 8px }
.symbols:focus-within, .builder :deep(:focus-visible) { outline: 2px solid var(--accent); outline-offset: 2px }
.builder :deep(.segments) { display: flex; flex-wrap: wrap; padding: 3px; border: 1px solid var(--border-default); background: var(--bg-input); border-radius: 8px; gap: 2px }
.builder :deep(.segments label) { cursor: pointer; position: relative }
.builder :deep(.segments input) { position: absolute; width: 1px; height: 1px; opacity: 0 }
.builder :deep(.segments span) { display: block; color: var(--text-secondary); font-size: 12px; padding: 3px 10px; border-radius: 6px; border: 1px solid transparent }
.builder :deep(.segments input:checked + span) { color: var(--text-primary); background: var(--bg-hover); border-color: var(--border-strong) }
.builder :deep(.segments input:focus-visible + span) { outline: 2px solid var(--accent) }
.builder :deep(.segments input:disabled + span) { opacity: .65; cursor: not-allowed }
.builder :deep(code), .builder :deep(small) { font-size: 12px; line-height: 16px; color: var(--text-secondary); font-weight: 400 }
.builder :deep(code), pre, summary { font-family: var(--mono); overflow-wrap: anywhere; color: var(--text-muted) }
.builder :deep(.problem) { color: var(--down); display: flex; gap: 6px; align-items: center; overflow-wrap: anywhere; font-size: 12px }
.builder :deep(img) { flex-shrink: 0 }
.status, .detail { align-items: flex-start; gap: 10px }
.status { padding: 10px 12px; border-radius: 8px }
.status.ready { border-color: var(--up); background: var(--up-soft,#0e2a20) }
aside small, .warning code { display: block; margin-top: 2px }
.warning { background: var(--down-soft,#30171a); border-color: var(--down) }
.warning button { width: 100%; text-align: left; justify-content: space-between; padding: 9px 12px; margin-top: 10px; background: var(--bg-surface) }
.warning button span { min-width: 0 }
.warning b { white-space: nowrap; color: var(--accent); font-weight: 500 }
.detail > span { display: grid; place-items: center; background: var(--bg-raised); border-radius: 8px; width: 28px; height: 28px; flex: none }
.preview h2, .api h2 { font-size: 11px; line-height: 14px; letter-spacing: .06em; text-transform: uppercase; color: var(--text-muted) }
.preview p { font-size: 14px; line-height: 20px; margin-top: 8px }
summary, pre { margin-top: 8px; font-size: 12px; color: var(--text-secondary); cursor: pointer }
pre { white-space: pre-wrap; cursor: text }
@container builder (max-width: 900px) { .layout { grid-template-columns: minmax(0,1fr); gap: 16px } }
@container builder (max-width: 600px) { .basics, .conditions { padding: 14px } }
</style>
