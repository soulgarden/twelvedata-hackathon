<script setup>
import { Minus } from 'lucide-vue-next'
import { operators } from './builder.js'
import { displayValue } from './alerts.js'

defineProps({ node: Object, depth: { type: Number, default: 0 } })
</script>

<template>
  <div class="branch" :class="{ nested: depth > 0 && depth <= 4 }">
    <div class="line" :class="{ matched: node.verdict === 'true' }">
      <span class="icon" aria-hidden="true">
        <img v-if="node.verdict === 'true'" src="./assets/alerts/check.svg" alt="">
        <img v-else-if="node.verdict === 'false'" src="./assets/alerts/false.svg" alt="">
        <Minus v-else-if="node.verdict === 'no value'" :size="12" />
        <span v-else>?</span>
      </span>
      <div class="body">
        <div v-if="node.group">
          <strong>{{ node.group.toUpperCase() }}</strong> of {{ node.children.length }} — {{ node.verdict }}
        </div>
        <template v-else>
          <div class="claim">
            <span>{{ node.left }} {{ operators[node.op] }} {{ node.right }}</span>
            <code v-if="!node.incomplete && node.verdict !== 'no value'">{{ displayValue(node.a) }} {{ node.a > node.b ? '>' : node.a < node.b ? '&lt;' : '=' }} {{ displayValue(node.b) }}</code>
          </div>
          <div class="verdict">
            <template v-if="node.implied">true, implied by the alert</template>
            <template v-else-if="node.incomplete">not determinable: incomplete snapshot</template>
            <template v-else-if="node.verdict === 'not determinable'">not determinable: previous value not recorded</template>
            <template v-else-if="node.verdict === 'no value'">no value · treated as false</template>
            <template v-else>{{ node.verdict }}</template>
          </div>
        </template>
      </div>
    </div>
    <AlertTree v-for="child in node.children" :key="child.path" :node="child" :depth="depth + 1" />
  </div>
</template>

<style scoped>
.branch { display: grid; gap: 12px; min-width: 0; grid-template-columns: minmax(0, 1fr); }
.nested { margin-left: clamp(8px, 4cqi, 20px); }
.line { display: flex; gap: 10px; align-items: flex-start; color: var(--text-secondary); }
.icon {
  width: 20px; height: 20px; flex: none; display: grid; place-items: center;
  border-radius: 50%; background: var(--bg-hover); color: var(--fired); font-size: 12px;
}
.body { min-width: 0; flex: 1; }
strong { color: var(--accent); }
.claim { display: flex; align-items: start; flex-wrap: wrap; gap: 4px 8px; color: var(--text-primary); }
.claim span { flex: 1 1 145px; }
.claim span::first-letter { text-transform: uppercase; }
code { padding: 2px 8px; background: var(--bg-hover); color: var(--text-secondary); border-radius: 6px; font: 12px/18px var(--mono); }
.matched .icon, .matched code { color: var(--up); background: var(--up-soft); }
.verdict { font-size: 12px; line-height: 16px; margin-top: 3px; }
</style>
