<script setup>
import { computed, inject } from 'vue'
import { indicatorLabel, indicators } from './builder.js'

const props = defineProps({ side: Object, path: String, label: String, open: Boolean })
const emit = defineEmits(['toggle'])
const { errors, daily, touch } = inject('builder')
const error = computed(() => errors.value[props.path])
const lines = computed(() => indicators[props.side.method].lines)
const errorId = computed(() => props.path + '-error')
const invalid = computed(() => ({
  'aria-invalid': Boolean(error.value),
  'aria-describedby': error.value ? errorId.value : undefined,
}))
</script>

<template>
  <div class="operand" :class="{ invalid: error, active: open }" :data-path="path">
    <input v-if="side.kind === 'value'" v-model="side.value" :aria-label="label + ' value'"
      inputmode="decimal" placeholder="Number" v-bind="invalid" @blur="touch(path)" />
    <button type="button" class="picker" :aria-label="'Edit ' + label + ' operand'"
      :aria-expanded="open" :aria-controls="open ? path + '-editor' : undefined"
      v-bind="side.kind === 'value' ? {} : invalid" @click="emit('toggle')">
      <template v-if="side.kind === 'price'">
        <img v-if="daily" src="./assets/builder/Daily.svg" alt="" />
        <img v-else src="./assets/builder/Stream.svg" alt="" />
        <span>Price · {{ daily ? 'daily close' : 'last tick' }}</span>
      </template>
      <template v-else-if="side.kind === 'indicator'">
        <img src="./assets/builder/Pulse1.svg" alt="" />
        <span>{{ indicatorLabel(side) }} · 1day</span>
      </template>
      <img class="arrow" src="./assets/builder/Chevron.svg" alt="" />
    </button>
  </div>
  <div v-if="open" :id="path + '-editor'" class="editor" @keydown.esc.stop="emit('toggle')">
    <div class="editor-line">
      <strong>{{ label }} side</strong>
      <div class="segments" role="radiogroup" :aria-label="label + ' operand type'">
        <label v-for="kind in ['value', 'price', 'indicator', 'field']" :key="kind"
          :title="kind === 'field' ? 'Available via the API only.' : undefined">
          <input v-model="side.kind" type="radio" :name="path" :value="kind" :disabled="kind === 'field'" />
          <span>{{ kind }}</span>
        </label>
      </div>
      <code>{{ path }}</code>
      <button type="button" class="icon" aria-label="Close operand editor" @click="emit('toggle')">
        <img src="./assets/builder/X.svg" alt="" />
      </button>
    </div>
    <template v-if="side.kind === 'indicator'">
      <div class="params">
        <label>Indicator
          <span class="method">
            <img src="./assets/builder/Pulse2.svg" alt="" />
            <select v-model="side.method" @change="side.output = ''">
              <option v-for="(_, key) in indicators" :key="key" :value="key">{{ key.toUpperCase() }}</option>
            </select>
          </span>
        </label>
        <label v-if="side.method !== 'macd'">Period
          <input v-model="side.period" inputmode="numeric" placeholder="1–800"
            v-bind="invalid" @blur="touch(path)" />
        </label>
        <label v-if="lines">Line
          <select :value="side.output || lines[0]" @change="side.output = $event.target.value">
            <option v-for="line in lines" :key="line">{{ line }}</option>
          </select>
        </label>
        <label>Candle interval
          <select value="1day">
            <option disabled>1min</option><option disabled>5min</option><option disabled>1h</option>
            <option>1day</option>
          </select>
        </label>
      </div>
      <small>Calculated on closed daily candles. Price in this rule means the daily close.</small>
    </template>
    <small>Field is available via the API only. The engine does not evaluate intraday indicators.</small>
  </div>
  <div v-if="error" class="problem" :id="errorId">
    <img src="./assets/builder/Alert1.svg" alt="" />
    <span>{{ error }} <code>{{ path }}{{ side.kind === 'value' ? '.value' : '' }}</code></span>
  </div>
</template>

<style scoped>
.operand, .picker, .editor-line, .params { display: flex; align-items: center; min-width: 0 }
.operand { background: var(--bg-raised); border: 1px solid var(--input-line); border-radius: 8px; height: 36px }
.operand:has(input) { background: var(--bg-input) }
.operand input { border: 0; height: 32px; padding: 0 0 0 11px; font-family: var(--mono) }
.operand.invalid { border-color: var(--down) }
.operand.active, .operand:focus-within { outline: 1px solid var(--accent) }
.picker { padding: 0 10px; height: 100%; gap: 7px; flex: 1 0 auto; border: 0; background: transparent }
.picker:has(span) { flex-shrink: 1 }
.picker span { overflow: hidden; white-space: nowrap; text-overflow: ellipsis }
.picker img { flex: none }
.arrow { margin-left: auto }
.editor { grid-column: 2 / -1; order: 1; background: var(--bg-raised); border: 1px solid var(--accent); border-radius: 10px; padding: 16px; display: grid; gap: 12px; min-width: 0 }
.editor-line, .params { gap: 10px; flex-wrap: wrap }
.editor-line strong { color: var(--text-secondary); font-size: 11px; letter-spacing: .06em; text-transform: uppercase }
.editor-line code { margin-left: auto }
.segments span { text-transform: capitalize }
.params label { display: grid; gap: 5px; font-size: 12px; color: var(--text-secondary); flex: 1 1 100px; min-width: 0 }
.method { position: relative }
.method img { position: absolute; top: 10px; left: 10px; pointer-events: none }
.problem { grid-column: 2 / -1; order: 2 }
@container rows (max-width: 530px) {
  .editor, .problem { grid-column: 1 / -1; grid-row: auto }
  .editor { padding: 10px }
}
</style>
