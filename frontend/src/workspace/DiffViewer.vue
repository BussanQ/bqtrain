<script setup lang="ts">
import { ref, computed } from 'vue'
import { copy } from '../api'
const props = defineProps<{ patch: { diff?: string; binary?: boolean; truncated?: boolean }; ignore: boolean }>()
const emit = defineEmits<{ whitespace: [boolean] }>()
const split = ref(true),
  wrap = ref(true)
type Side = { left?: string; right?: string; a?: number; b?: number; head?: string; changed?: boolean }
const rows = computed(() => {
  const out: Side[] = []
  const deleted: string[] = [],
    added: string[] = []
  let a = 1,
    b = 1,
    inside = false
  function flush() {
    for (let i = 0; i < Math.max(deleted.length, added.length); i++) {
      out.push({
        left: deleted[i],
        right: added[i],
        a: i < deleted.length ? a++ : undefined,
        b: i < added.length ? b++ : undefined,
        changed: true,
      })
    }
    deleted.length = 0
    added.length = 0
  }
  for (const line of (props.patch.diff || '').split('\n')) {
    if (out.length + added.length + deleted.length > 8000) {
      out.push({ head: '并排列数已达上限，可切换到统一视图。' })
      break
    }
    const h = line.match(/^@@ -(\d+)(?:,\d+)? \+(\d+)/)
    if (h) {
      flush()
      a = Number(h[1])
      b = Number(h[2])
      inside = true
      out.push({ head: line })
      continue
    }
    if (line.startsWith('diff --git')) inside = false
    if (!inside && (line.startsWith('--- ') || line.startsWith('+++ '))) {
      out.push({ head: line })
      continue
    }
    if (line.startsWith('+')) {
      added.push(line.slice(1))
      continue
    }
    if (line.startsWith('-')) {
      deleted.push(line.slice(1))
      continue
    }
    flush()
    if (inside && line.startsWith(' ')) out.push({ left: line.slice(1), right: line.slice(1), a: a++, b: b++ })
    else if (line) out.push({ head: line })
  }
  flush()
  return out
})
</script>
<template>
  <div class="stack">
    <div class="tools">
      <button :class="{ secondary: !split }" @click="split = !split">{{ split ? '统一视图' : '并排查看' }}</button>
      <label class="check">
        <input type="checkbox" :checked="ignore" @change="emit('whitespace', !ignore)" />
        忽略空白
      </label>
      <label class="check">
        <input type="checkbox" v-model="wrap" />
        自动换行
      </label>
      <button :disabled="!patch.diff" @click="copy(patch.diff || '')">复制差异</button>
    </div>
    <template v-if="patch.diff">
      <div v-if="split" class="sides" :class="{ wrap }">
        <table>
          <thead>
            <tr>
              <th>原内容</th>
              <th>修改后</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(row, i) in rows" :key="i">
              <td v-if="row.head" colspan="2" class="meta">{{ row.head }}</td>
              <template v-else>
                <td :class="{ removed: row.changed && row.a != null }">
                  <i>{{ row.a }}</i>
                  {{ row.left }}
                </td>
                <td :class="{ added: row.changed && row.b != null }">
                  <i>{{ row.b }}</i>
                  {{ row.right }}
                </td>
              </template>
            </tr>
          </tbody>
        </table>
      </div>
      <pre
        v-else
        class="code"
        :style="{ whiteSpace: wrap ? 'pre-wrap' : 'pre' }"
      ><span v-for="(line,i) of patch.diff.split('\n')" :key="i" :class="{positive:line.startsWith('+'),danger:line.startsWith('-')}">{{line}}<br/></span></pre>
    </template>
    <p v-else>{{ patch.binary ? '二进制文件' : ignore ? '忽略空白后没有差异' : '没有文本变更' }}</p>
    <p class="hint" v-if="patch.truncated">变更过长，仅显示部分内容。</p>
  </div>
</template>
<style scoped>
.sides {
  max-height: 65vh;
  overflow: auto;
  border: 1px solid var(--border);
  border-radius: 8px;
}
table {
  width: 100%;
  border-collapse: collapse;
  white-space: pre;
  font:
    12px/1.55 ui-monospace,
    monospace;
}
.wrap table {
  white-space: pre-wrap;
  table-layout: fixed;
  overflow-wrap: anywhere;
}
th,
.meta {
  color: var(--muted);
  background: var(--soft);
  padding: 6px 9px;
  text-align: left;
}
th {
  position: sticky;
  top: 0;
  z-index: 1;
}
td {
  vertical-align: top;
  border-right: 1px solid var(--border);
  padding-block: 1px;
}
td i {
  display: inline-block;
  width: 4em;
  text-align: right;
  padding: 0 8px 0 2px;
  color: var(--muted);
  user-select: none;
  font-style: normal;
}
.added {
  background: color-mix(in srgb, var(--accent) 13%, transparent);
}
.removed {
  background: color-mix(in srgb, var(--danger) 11%, transparent);
}
</style>
