<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Layers3 } from 'lucide-vue-next'
import { label } from '../words'
import { fmt, size } from './metrics'
import { layerNames, timing, type Layer, type Offload } from './offload'
const props = defineProps<{ report: Offload }>()
const selected = ref(''),
  cursor = ref<number>()
const groups = computed(
  () =>
    props.report.ranks?.flatMap((row) =>
      row.groups.map((group, i) => ({ id: row.rank + '-' + i, row, group, i }))
    ) || []
)
const current = computed(() => groups.value.find((g) => g.id === selected.value) || groups.value[0])
const group = computed(() => current.value?.group)
const speeds = computed(() => (group.value ? timing(group.value) : {}))
const layers = computed(() => group.value?.positions || [])
const focus = computed(
  () =>
    cursor.value ??
    Math.max(
      0,
      layers.value.findIndex((l) => l.index === group.value?.current)
    )
)
const counts = computed(() => {
  const totals = new Map<Layer['state'], number>()
  for (const layer of layers.value) totals.set(layer.state, (totals.get(layer.state) || 0) + 1)
  return [...totals]
})
watch(
  [() => current.value?.id, () => props.report.job_id, () => layers.value.length],
  () => (cursor.value = undefined)
)
const ms = (v?: number) => (v == null ? '—' : fmt(v, 2) + ' ms')
const description = (l: Layer) =>
  label('层') +
  ' ' +
  l.index +
  ' · ' +
  label(layerNames[l.state]) +
  ' · ' +
  (l.device == null ? label('设备未知') : 'GPU ' + l.device)
</script>
<template>
  <section v-if="group && current" class="panel ft-column offload">
    <div class="ft-split">
      <h3 class="ft-caption">
        <Layers3 :size="17" />
        层卸载状态
      </h3>
      <select
        v-if="groups.length > 1"
        aria-label="卸载进程与层组"
        :value="current.id"
        @change="selected = ($event.target as HTMLSelectElement).value"
      >
        <option v-for="g in groups" :key="g.id" :value="g.id">Rank {{ g.row.rank }} · 层组 {{ g.i + 1 }}</option>
      </select>
      <span class="ft-note">
        第 {{ fmt(current.row.step) }} 步 · {{ layers.length }} / {{ fmt(group.total_layers) }} 层
      </span>
    </div>
    <div class="legend ft-wrap">
      <span v-for="[key, n] in counts" :key="key">
        <i :class="key" />
        {{ label(layerNames[key]) }} {{ n }}
      </span>
    </div>
    <div class="strips" aria-hidden="true">
      <i
        v-for="(l, i) in layers"
        :key="l.index"
        :title="description(l)"
        :class="[l.state, { selected: i === focus, active: l.index === group.current }]"
        @pointerenter="cursor = i"
        @click="cursor = i"
      />
    </div>
    <div class="ft-wrap">
      <input
        v-if="layers.length > 1"
        type="range"
        min="0"
        :max="layers.length - 1"
        :value="focus"
        aria-label="查看卸载层"
        :aria-valuetext="layers[focus] ? description(layers[focus]) : ''"
        @input="cursor = Number(($event.target as HTMLInputElement).value)"
      />
      <span v-if="layers[focus]">{{ description(layers[focus]) }}</span>
      <button type="button" v-if="group.current != null" class="ft-link" @click="cursor = undefined">
        跟随运行层
      </button>
    </div>
    <div class="readings">
      <div>
        <small>等待复制占比</small>
        <b>{{ speeds.stall == null ? '—' : fmt(speeds.stall * 100, 2) + '%' }}</b>
      </div>
      <div>
        <small>平均复制</small>
        <b>{{ ms(speeds.copy) }}</b>
      </div>
      <div>
        <small>每层计算</small>
        <b>{{ ms(speeds.compute) }}</b>
      </div>
      <div>
        <small>预取深度</small>
        <b>
          {{ fmt(group.prefetch_depth) }}
          <span v-if="group.auto_depth">{{ label(group.depth_settled ? '已稳定' : '调节中') }}</span>
        </b>
      </div>
      <div>
        <small>显存缓冲池</small>
        <b>{{ size(group.pool_bytes) }}</b>
      </div>
      <div>
        <small>已固定内存</small>
        <b>{{ size(group.pinned_bytes) }}</b>
      </div>
      <div>
        <small>系统内存</small>
        <b>{{ size(group.ram_bytes ?? group.host_bytes) }}</b>
      </div>
      <div>
        <small>复制数据量</small>
        <b>{{ size(group.window.copy_bytes) }}</b>
      </div>
      <template v-if="group.disk_bytes">
        <div>
          <small>磁盘卸载量</small>
          <b>{{ size(group.disk_bytes) }}</b>
        </div>
        <div>
          <small>磁盘读取量</small>
          <b>{{ size(group.window.disk_read_bytes) }}</b>
        </div>
        <div>
          <small>磁盘等待</small>
          <b>{{ ms(group.window.disk_wait_ms) }}</b>
        </div>
      </template>
    </div>
    <p class="ft-note">按卸载层的顺序显示最近一次采样位置。等待占比按等待与计算的合计时间计算。</p>
  </section>
</template>
<style scoped>
.offload {
  font-size: 12px;
}
.legend span {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  color: var(--muted);
}
.legend i,
.strips i {
  display: block;
  width: 9px;
  height: 9px;
  border-radius: 3px;
  background: var(--muted);
}
.strips {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(8px, 1fr));
  gap: 3px;
  align-items: center;
  max-height: 125px;
  overflow: auto;
  padding: 3px;
}
.strips i {
  width: 100%;
  height: 21px;
  cursor: crosshair;
}
.strips i.selected {
  outline: 2px solid var(--text);
  outline-offset: 1px;
}
.strips i.active {
  border-bottom: 3px solid var(--text);
}
.offload .gpu {
  background: var(--accent);
}
.offload .host {
  background: #658ebc;
}
.offload .disk {
  background: #8668bf;
}
.offload .copying {
  background: #d58921;
}
.offload .reading {
  background: #bc679f;
}
.offload .held {
  background: #b57152;
}
input[type='range'] {
  width: clamp(95px, 27%, 180px);
  padding: 0;
  accent-color: var(--accent);
}
.readings {
  display: grid;
  gap: 13px 8px;
  grid-template-columns: repeat(auto-fit, minmax(105px, 1fr));
}
.readings small {
  display: block;
  color: var(--muted);
  font-size: 11px;
  margin-bottom: 5px;
}
.readings b {
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}
</style>
