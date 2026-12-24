<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Braces, ChevronLeft, ChevronRight, Copy, List, Table2 } from 'lucide-vue-next'
import { copy } from '../api'
import type { Sample } from './catalog'

const props = withDefaults(
  defineProps<{ rows: Sample[]; columns?: string[]; offset?: number; empty?: string }>(),
  { offset: 0 }
)
const mode = ref<'table' | 'row' | 'json'>('table')
const current = ref(0)
const names = computed(() =>
  props.columns?.length ? props.columns : [...new Set(props.rows.flatMap((r) => Object.keys(r)))]
)
const row = computed(() => props.rows[current.value] || {})
watch(
  () => props.rows,
  () => (current.value = 0)
)
function image(value: unknown) {
  if (
    value &&
    typeof value === 'object' &&
    'type' in value &&
    value.type === 'image' &&
    'mime' in value &&
    'data' in value &&
    typeof value.mime === 'string' &&
    /^image\/(png|jpeg|webp)$/.test(value.mime) &&
    typeof value.data === 'string'
  )
    return 'data:' + value.mime + ';base64,' + value.data
  if (typeof value === 'string' && /^data:image\/(png|jpeg|webp);base64,/.test(value)) return value
  return undefined
}
function stringify(value: unknown) {
  if (typeof value === 'string') return value
  return JSON.stringify(value, (_, item) => (image(item) ? '[图片]' : item), 2) ?? '—'
}
function preview(value: unknown) {
  const str = stringify(value)
  return str.length > 350 ? str.slice(0, 350) + '…' : str
}
function inspect(index: number) {
  current.value = index
  mode.value = 'row'
}
</script>
<template>
  <div class="samples">
    <div class="wrap-row heading">
      <span class="hint push">{{ names.length }} 列 · 当前 {{ rows.length }} 条记录</span>
      <div class="modes">
        <button type="button" :class="{ active: mode === 'table' }" @click="mode = 'table'">
          <Table2 :size="13" />
          表格
        </button>
        <button type="button" :class="{ active: mode === 'row' }" @click="mode = 'row'">
          <List :size="13" />
          单条
        </button>
        <button type="button" :class="{ active: mode === 'json' }" @click="mode = 'json'">
          <Braces :size="13" />
          JSON
        </button>
      </div>
    </div>
    <div v-if="!rows.length" class="note">{{ empty || '没有可预览的记录。' }}</div>
    <div v-else-if="mode === 'table'" class="viewport">
      <table>
        <thead>
          <tr>
            <th>#</th>
            <th v-for="key in names" :key="key" :title="key">{{ key }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(item, i) in rows" :key="i" @click="inspect(i)">
            <td>
              <button type="button" class="link" :aria-label="'查看记录 ' + (i + 1 + offset)">
                {{ i + 1 + offset }}
              </button>
            </td>
            <td v-for="key in names" :key="key">
              <img v-if="image(item[key])" :src="image(item[key])" :alt="key" />
              <span v-else class="compact">{{ preview(item[key]) }}</span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <div v-else>
      <div class="row nav">
        <button type="button" class="icon" aria-label="上一条" :disabled="current <= 0" @click="current--">
          <ChevronLeft :size="15" />
        </button>
        <span class="hint">第 {{ current + 1 + offset }} 条</span>
        <button
          type="button"
          class="icon"
          aria-label="下一条"
          :disabled="current >= rows.length - 1"
          @click="current++"
        >
          <ChevronRight :size="15" />
        </button>
        <span class="push" />
        <button type="button" class="link" @click="copy(JSON.stringify(row, null, 2))">
          <Copy :size="13" />
          复制原始记录
        </button>
      </div>
      <pre v-if="mode === 'json'" class="viewport raw">{{ stringify(row) }}</pre>
      <div v-else class="viewport">
        <div v-for="key in names" :key="key" class="pair">
          <div class="path">{{ key }}</div>
          <img v-if="image(row[key])" :src="image(row[key])" :alt="key" />
          <pre v-else>{{ stringify(row[key]) }}</pre>
        </div>
      </div>
    </div>
  </div>
</template>
<style scoped>
.heading {
  margin-bottom: 10px;
}
.modes {
  background: var(--soft);
  border-radius: 8px;
  padding: 3px;
  display: flex;
  gap: 2px;
}
.modes button {
  padding: 4px 9px;
  border-radius: 6px;
  font-size: 12px;
  color: var(--muted);
}
.modes .active {
  background: var(--surface);
  box-shadow: 0 1px 3px rgb(0 0 0 / 0.09);
  color: var(--text);
}
.viewport {
  overflow: auto;
  max-height: 390px;
  border-radius: 10px;
  border: var(--cat-line);
  background: var(--surface);
}
table {
  border-spacing: 0;
  width: 100%;
  font-size: 13px;
}
thead {
  background: var(--soft);
}
th,
td {
  text-align: left;
  vertical-align: top;
  padding: 10px 13px;
}
th {
  position: sticky;
  top: 0;
  background: var(--soft);
  font-size: 12px;
  font-family: var(--mono);
  font-weight: 500;
  max-width: 240px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
tbody tr {
  cursor: pointer;
}
tbody tr:hover {
  background: var(--hover);
}
td {
  border-top: var(--cat-line);
  max-width: 310px;
}
td:first-child {
  color: var(--muted);
}
td:not(:first-child) {
  min-width: 125px;
}
.compact {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 4;
  line-height: 1.6;
  overflow: hidden;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
td img {
  max-width: 100px;
  max-height: 75px;
  object-fit: contain;
}
.pair {
  display: grid;
  grid-template-columns: minmax(110px, 24%) 1fr;
  gap: 12px;
  padding: 12px;
}
.pair + .pair {
  border-top: var(--cat-line);
}
.pair img {
  max-width: 100%;
  max-height: 290px;
}
pre {
  font-family: inherit;
  white-space: pre-wrap;
  font-size: 13px;
  line-height: 1.7;
  margin: 0;
  overflow-wrap: anywhere;
}
.raw {
  font-family: var(--mono);
  font-size: 12px;
  padding: 14px;
}
.nav {
  margin-bottom: 7px;
}
</style>
