<script setup>
import { inject, ref } from 'vue'
import Operand from './Operand.vue'
import { childPath, comparison, group, operators } from './builder.js'

const props = defineProps({ node: Object, path: String, number: Number })
defineEmits(['remove'])
const { errors, touch, daily } = inject('builder')
const open = ref('')
function toggle(path) {
  open.value = open.value === path ? '' : path
}
function rowPath(index) {
  return childPath(props.path, props.node, index)
}
function remove(index) {
  props.node.children.splice(index, 1)
  open.value = ''
  touch(props.path)
}
</script>

<template>
  <section :class="{ nested: number }" :data-path="path">
    <div class="logic">
      <img v-if="number" src="./assets/builder/Group.svg" alt="" />
      <h2 v-else>Alert when</h2>
      <div class="segments" role="radiogroup" :aria-label="'Match ' + path">
        <label v-for="mode in ['all', 'any']" :key="mode">
          <input v-model="node.mode" type="radio" :name="path" :value="mode"
            :aria-invalid="!!errors[path]" :aria-describedby="errors[path] ? path + '-error' : undefined"
            @change="open = ''" />
          <span>{{ mode.toUpperCase() }}</span>
        </label>
      </div>
      of these are true
      <code>{{ path.replace(/^condition\./, '') }}</code>
      <button v-if="number" class="icon" type="button" :aria-label="'Remove group ' + number" @click="$emit('remove')">
        <img src="./assets/builder/X.svg" alt="" />
      </button>
    </div>
    <div class="rows" :class="{ root: !number }">
      <div v-if="errors[path]" :id="path + '-error'" class="problem">
        <img src="./assets/builder/Alert1.svg" alt="" />{{ errors[path] }}
      </div>
      <small v-if="!node.children.length && !errors[path]">This group is empty. Add a condition to continue.</small>
      <template v-for="(row, i) in node.children" :key="row.id">
        <ConditionGroup v-if="row.children" :node="row" :path="rowPath(i)" :number="i + 1" @remove="remove(i)" />
        <div v-else class="row" :class="{ wide: row.right.kind !== 'value' }" :data-path="rowPath(i)">
          <img class="grip" src="./assets/builder/Grip.svg" alt="" />
          <Operand :side="row.left" :path="rowPath(i) + '.left'" label="Left"
            :open="open === rowPath(i) + '.left'" @toggle="toggle(rowPath(i) + '.left')" />
          <div class="operator" :class="{ crossing: row.op.startsWith('crosses_') }">
            <img v-if="row.op === 'crosses_above'" src="./assets/builder/CrossUp.svg" alt="" />
            <img v-if="row.op === 'crosses_below'" src="./assets/builder/CrossDown.svg" alt="" />
            <select v-model="row.op" :aria-label="'Operator for condition ' + (i + 1)"
              :aria-invalid="!!errors[rowPath(i)]" :aria-describedby="errors[rowPath(i)] ? rowPath(i) + '-error' : undefined">
              <option v-for="(label, op) in operators" :key="op" :value="op">{{ label.replace(/^is /, '') }}</option>
            </select>
          </div>
          <Operand :side="row.right" :path="rowPath(i) + '.right'" label="Right"
            :open="open === rowPath(i) + '.right'" @toggle="toggle(rowPath(i) + '.right')" />
          <button type="button" class="icon delete" :aria-label="'Remove condition ' + (i + 1)" @click="remove(i)">
            <img src="./assets/builder/X.svg" alt="" />
          </button>
          <div v-if="errors[rowPath(i)]" class="problem" :id="rowPath(i) + '-error'">
            <img src="./assets/builder/Alert1.svg" alt="" />{{ errors[rowPath(i)] }}
          </div>
          <small v-if="row.op.startsWith('crosses_') && row.left.kind === 'price' && row.right.kind === 'value' && row.right.value">
            <img src="./assets/builder/Info.svg" alt="" />
            Price moves {{ row.op === 'crosses_above' ? 'above' : 'below' }} {{ row.right.value }}
            from {{ row.op === 'crosses_above' ? 'at or below' : 'at or above' }} it on the previous {{ daily ? 'close' : 'tick' }}.
          </small>
        </div>
      </template>
      <div class="actions">
        <button type="button" @click="node.children.push(comparison())">
          <img src="./assets/builder/Plus2.svg" alt="" />Add condition
        </button>
        <button type="button" @click="node.children.push(group(node.mode === 'all' ? 'any' : 'all'))">
          <img src="./assets/builder/Group1.svg" alt="" />Add group
        </button>
      </div>
    </div>
  </section>
</template>

<style scoped>
section { min-width: 0 }
.nested { background: var(--bg-app); border: 1px solid var(--border-default); padding: 12px 14px; border-radius: 10px }
.logic, .actions, small { display: flex; align-items: center; gap: 10px; flex-wrap: wrap }
.logic { color: var(--text-secondary); margin-bottom: 14px }
.logic code { margin-left: auto }
.rows { display: grid; grid-template-columns: minmax(0, 1fr); gap: 10px; container: rows / inline-size }
.root { padding-left: 14px; border-left: 2px solid var(--accent) }
.row { display: grid; align-items: center; grid-template-columns: 16px minmax(0,1fr) min(30%,176px) min(24%,128px) 28px; gap: 8px }
.row.wide { grid-template-columns: 16px minmax(0,1fr) min(30%,176px) minmax(0,1fr) 28px }
.operator { position: relative; min-width: 0 }
.operator img { position: absolute; left: 10px; top: 10px; pointer-events: none }
.row > small, .row > .problem { grid-column: 2 / -1; order: 2; overflow-wrap: anywhere; flex-wrap: nowrap; gap: 6px }
.actions button { font-size: 12px; min-height: 28px; padding: 4px 10px; gap: 6px; border-radius: 6px }
@container rows (max-width: 530px) {
  .row, .row.wide { grid-template-columns: minmax(0,1fr) 28px }
  .grip { display: none }
  .row > .operator, .row :deep(.operand) { grid-column: 1 }
  .delete { grid-column: 2; grid-row: 1 }
  .row > small, .row > .problem { grid-column: 1 / -1 }
  .nested { padding: 10px 0 10px 8px; border-width: 0 0 0 1px; border-radius: 0 }
}
@container rows (max-width: 280px) {
  .nested { padding-left: 0; border: 0 }
}
</style>
