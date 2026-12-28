<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useFloatingBounds } from './floatingBounds'
import { restricted } from '../web'
import { Activity, ChevronDown, ChevronUp, GripHorizontal, Power, Settings2, X } from 'lucide-vue-next'
import { api, nativeOwner, confirmAction, engine, navigate, route, notify } from '../api'
import { live } from '../preferences'
import { display as d } from '../display'
import { temperature } from '../formatting'
import { label } from '../language'
import { bytes, useAction } from './common'
import { gpuMemory, gpuReadings, processShare, residentKey, type ResidentRow } from './monitorMath'

const { perform, busy } = useAction()
const box = ref<HTMLElement>()
const auto = ref(false)
const details = computed(() => live.details)
const system = computed(() => live.system)
const resident = computed<ResidentRow[]>(() => details.value?.models || [])
const available = computed(() => nativeOwner() && !restricted.value && !!engine.value?.base)
const geometry = useFloatingBounds(box)
const loading = computed(() => details.value?.loading_model)
const other = computed(() => details.value?.other_models_in_use === true)
const keys = computed(() =>
  resident.value.map(residentKey).concat(other.value ? ['other'] : [], loading.value ? ['pending'] : [])
)
const hidden = ref<Set<string>>()
const showModels = computed(() => d.modelCard && !hidden.value && keys.value.length > 0)
function dismissCards() {
  hidden.value = new Set(keys.value)
  notify('下次加载模型时会重新显示。', 'info')
}
watch(keys, (now) => {
  if (!hidden.value) return
  if (now.some((id) => !hidden.value?.has(id))) hidden.value = undefined
  else hidden.value = new Set(now)
})
watch(
  () => d.modelCard,
  () => {
    hidden.value = undefined
  }
)
const needed = computed(() => available.value && (d.floating || d.autoOpen || d.modelCard))
const showStats = computed(() => d.floating || (d.autoOpen && auto.value))
const visible = computed(() => needed.value && (showStats.value || showModels.value))
const slices = computed(() => {
  const mem = system.value?.memory
  return processShare(
    (mem?.total_gb || 0) * 1024 ** 3,
    (mem?.used_gb || 0) * 1024 ** 3,
    details.value?.process?.processes || [],
    resident.value,
    d.models
  )
})
const percent = (n?: number) => (n == null || !Number.isFinite(n) ? '—' : Math.round(n) + '%')
let latest = 0
watch(
  () => system.value?.last_api_at,
  (ts: number) => {
    if (!ts || ts <= latest) return
    if (d.autoOpen && available.value && (latest || system.value.sampled_at - ts < 15000)) auto.value = true
    latest = ts
  },
  { immediate: true }
)
watch(
  () => d.autoOpen,
  (on) => {
    if (!on) auto.value = false
  }
)
watch(
  () => engine.value?.base,
  () => {
    live.details = null
    latest = 0
    auto.value = false
    hidden.value = undefined
    reading = 0
  }
)
let reading = 0,
  sequence = 0
const stale = ref(false)
const gpus = computed(() => gpuReadings(system.value, stale.value || live.failed))
async function refresh(force = false) {
  if (!needed.value || (!force && (reading || document.hidden || route.page === 'monitor'))) return
  const base = engine.value?.base
  const current = (reading = ++sequence)
  try {
    const [sample, liveData] = await Promise.all([
      d.floating || d.autoOpen ? api('/api/system') : undefined,
      showStats.value || d.modelCard || force ? api('/api/system/live') : undefined,
    ])
    if (current !== reading || base !== engine.value?.base || !needed.value) return
    if (sample) {
      live.system = sample
      live.failed = false
    }
    if (liveData) live.details = liveData
    stale.value = false
    return liveData as { models: ResidentRow[] } | undefined
  } catch {
    if (current === reading) {
      stale.value = true
      if (showStats.value) live.failed = true
    }
  } finally {
    if (current === reading) reading = 0
  }
}
watch(
  [needed, () => d.refresh, () => route.page, showStats, () => d.modelCard],
  ([on], _, clear) => {
    if (!on || route.page === 'monitor') return
    void refresh()
    const timer = window.setInterval(() => void refresh(), d.refresh * 1000)
    clear(() => {
      clearInterval(timer)
      reading = 0
      stale.value = false
    })
  },
  { immediate: true }
)

const stopping = ref('')
function unload(model: ResidentRow) {
  perform(async () => {
    if (!(await confirmAction(label('卸载模型') + ' ' + model.name + '？'))) return
    const identity = residentKey(model)
    stopping.value = identity
    try {
      const current = resident.value.find((m) => residentKey(m) === identity)
      if (!current) {
        notify('模型已被卸载或替换。', 'info')
        return
      }
      if (current.stopping || current.active) {
        notify('模型正在使用或卸载，请稍后重试。', 'info')
        return
      }
      try {
        await api('/api/inference/unload', {
          model_path: model.id,
          expected_pid: model.pid,
          expected_instance: model.instance || undefined,
        })
      } catch (e) {
        await refresh(true)
        throw e
      }
      const checked = await refresh(true)
      if (!checked?.models) {
        notify('已请求卸载，暂时无法确认结果。', 'info')
        return
      }
      if (checked.models.some((m) => m.id === model.id && m.quant === model.quant)) {
        notify('模型仍在内存中，请检查是否有新的加载请求。', 'info')
      } else notify(label('已卸载模型') + ' · ' + model.name)
    } finally {
      stopping.value = ''
    }
  })
}
function chat(m: ResidentRow) {
  const params: Record<string, string> = { model: m.chat_id || m.id }
  if (m.quant && !m.chat_id) params.gguf_variant = m.quant
  if (m.model_format === 'adapter') params.is_lora = '1'
  navigate('chat', params)
}
function close() {
  if (showStats.value) {
    auto.value = false
    d.floating = false
  } else dismissCards()
}
</script>
<template>
  <aside
    ref="box"
    class="floating-monitor"
    v-if="visible"
    aria-label="悬浮资源监控"
    :style="geometry.style.value"
    @pointermove="geometry.move"
    @pointerup="geometry.end"
    @pointercancel="geometry.end"
    @lostpointercapture="geometry.end"
  >
    <div class="contents">
      <header
        @pointerdown="geometry.down($event)"
        @dblclick="!($event.target as HTMLElement).closest('button') && geometry.reset()"
      >
        <GripHorizontal :size="14" />
        <b
          tabindex="0"
          role="group"
          aria-label="移动悬浮监控"
          title="拖动或使用方向键移动，双击或按 Home 键复位"
          @keydown="geometry.key($event)"
        >
          {{ showStats ? '资源监控' : '已加载模型' }}
          <span v-if="showModels && resident.length">· {{ resident.length }}</span>
        </b>
        <button title="打开系统监控" @click="navigate('monitor')"><Activity :size="14" /></button>
        <button title="悬浮设置" @click="navigate('settings', { tab: 'general', section: 'monitor' })">
          <Settings2 :size="14" />
        </button>
        <button :title="d.collapsed ? '展开监控' : '折叠监控'" @click="d.collapsed = !d.collapsed">
          <component :is="d.collapsed ? ChevronUp : ChevronDown" :size="14" />
        </button>
        <button title="关闭悬浮面板" @click="close"><X :size="14" /></button>
      </header>
      <template v-if="!d.collapsed">
        <span class="warning" v-if="stale">暂时无法更新读数</span>
        <div v-if="system && showStats" class="stats">
          <div class="summary">
            <span>
              CPU
              <b>{{ percent(system.cpu?.usage_percent) }}</b>
            </span>
            <span>
              RAM
              <b>{{ percent(system.memory?.percent_used) }}</b>
            </span>
            <span v-if="gpus.length">
              GPU
              <b>{{ percent(gpus[0].utilization) }}</b>
            </span>
          </div>
          <template v-if="d.processes && slices.length">
            <div class="mem" title="按进程常驻内存近似划分，可能包含共享页">
              <span
                v-for="(p, i) in slices"
                :key="i"
                :class="p.kind"
                :style="{ width: p.percent + '%' }"
                :title="(p.kind === 'model' ? p.name : label(p.name)) + ' · ' + bytes(p.size)"
              ></span>
            </div>
            <div class="breakdown" v-for="(p, i) in slices" :key="i">
              <i :class="p.kind" />
              <span class="truncate">{{ p.kind === 'model' ? p.name : label(p.name) }}</span>
              <span>{{ bytes(p.size) }}</span>
            </div>
          </template>
          <div v-if="system.memory?.swap_total_gb" class="breakdown">
            <span>交换空间</span>
            {{ system.memory.swap_used_gb }} / {{ system.memory.swap_total_gb }} GiB
          </div>
          <template v-if="d.detailed">
            <div class="device" v-for="g in gpus" :key="g.index">
              <div class="breakdown">
                <span class="truncate">{{ gpus.length > 1 ? 'GPU ' + g.index + ' · ' : '' }}{{ g.name }}</span>
                {{ percent(g.utilization) }}
              </div>
              <small v-if="g.shared">统一内存 · 全机 GPU 在用 {{ gpuMemory(g.used) }}</small>
              <small v-else>显存 {{ gpuMemory(g.used) }} / {{ gpuMemory(g.total) }}</small>
              <small v-if="g.temperature != null">{{ temperature(g.temperature) }}</small>
              <small v-if="g.power != null">{{ g.power.toFixed(1) }} W</small>
            </div>
          </template>
        </div>
        <div class="model-list" v-if="showModels">
          <div v-if="showStats" class="summary">
            <b>已加载模型</b>
            <button title="隐藏到下次加载" @click="dismissCards"><X :size="14" /></button>
          </div>
          <div v-if="loading" class="loading">
            <b>正在加载</b>
            <span class="truncate">{{ loading.name }}</span>
            <span>{{ percent(loading.fraction * 100) }}</span>
          </div>
          <div v-for="m in resident" :key="residentKey(m)" class="resident">
            <button
              class="target"
              :disabled="m.stopping || stopping === residentKey(m)"
              title="打开模型对话"
              @click="chat(m)"
            >
              <b class="truncate" :title="m.name">{{ m.name }}</b>
              <small>
                {{ m.engine }}
                <template v-if="m.quant">· {{ m.quant }}</template>
                <template v-if="m.estimated">· 预计 {{ bytes(m.estimated) }}</template>
                · {{ m.stopping || stopping === residentKey(m) ? '正在卸载' : m.active ? '使用中' : '空闲' }}
              </small>
              <small v-if="m.api_loaded">· API</small>
            </button>
            <button
              title="卸载模型"
              :aria-label="label('卸载模型') + ' ' + m.name"
              :disabled="busy || !!m.active || m.stopping || !m.pid"
              @click="unload(m)"
            >
              <Power :size="15" />
            </button>
          </div>
          <small v-if="other" class="private-model">其他账户的模型正在占用内存。</small>
        </div>
      </template>
    </div>
    <template v-if="!d.collapsed">
      <span
        v-for="edge in ['n', 'w', 's', 'e', 'nw', 'ne', 'sw', 'se']"
        :key="edge"
        :class="['size-edge', edge]"
        :tabindex="edge === 'se' ? 0 : undefined"
        :role="edge === 'se' ? 'group' : undefined"
        :aria-label="edge === 'se' ? label('调整悬浮监控大小') : undefined"
        title="拖动调整大小，双击恢复"
        @pointerdown="geometry.down($event, edge)"
        @dblclick="geometry.reset"
        @keydown="geometry.key($event, edge)"
      ></span>
    </template>
  </aside>
</template>
<style scoped>
.floating-monitor {
  position: fixed;
  width: min(290px, calc(100vw - 16px));
  max-height: calc(100dvh - 16px);
  max-width: calc(100vw - 16px);
  display: flex;
  flex-direction: column;
  z-index: 18;
  border: 1px solid var(--border-strong);
  border-radius: 14px;
  background: var(--surface);
  box-shadow: var(--shadow);
  font-size: 12px;
  line-height: 1.55;
  font-variant-numeric: tabular-nums;
}
header,
.summary,
.breakdown,
.resident {
  display: flex;
  align-items: center;
  gap: 7px;
}
header {
  position: sticky;
  top: 0;
  background: var(--surface);
  cursor: move;
  touch-action: none;
  padding: 6px 10px;
  gap: 3px;
}
header b,
.resident > div,
.breakdown span:first-of-type {
  margin-right: auto;
  min-width: 0;
}
header b {
  margin-left: 4px;
}
button {
  padding: 6px;
}
.stats,
.model-list,
.warning {
  border-top: 1px solid var(--border);
  padding: 10px 14px;
}
.summary {
  justify-content: space-between;
}
.summary b {
  font-size: 14px;
  margin-left: 3px;
}
.mem {
  display: flex;
  height: 7px;
  border-radius: 5px;
  overflow: hidden;
  margin: 9px 0;
  background: var(--soft);
}
.breakdown i {
  width: 7px;
  height: 7px;
  border-radius: 2px;
  flex: none;
}
.model {
  background: #4889d6;
}
.app {
  background: var(--accent);
}
.other {
  background: #879098;
}
.free {
  background: var(--soft);
}
.breakdown,
small {
  font-size: 11px;
  color: var(--muted);
}
.device {
  margin-top: 6px;
  border-top: 1px solid var(--border);
  padding-top: 4px;
}
.device small {
  margin-right: 8px;
}
.contents {
  overflow: auto;
  min-height: 0;
  border-radius: inherit;
  overscroll-behavior: contain;
}
.target {
  flex: 1;
  min-width: 0;
  padding: 1px 0;
  text-align: left;
}
.resident b {
  display: block;
}
.loading {
  display: flex;
  gap: 6px;
  justify-content: space-between;
}
.private-model {
  display: block;
  padding-top: 4px;
}
.size-edge {
  position: absolute;
  touch-action: none;
  z-index: 1;
}
.n,
.s {
  left: 10px;
  right: 10px;
  height: 6px;
  cursor: ns-resize;
}
.w,
.e {
  top: 10px;
  bottom: 10px;
  width: 6px;
  cursor: ew-resize;
}
.nw,
.ne,
.sw,
.se {
  width: 12px;
  height: 12px;
  cursor: nwse-resize;
}
.ne,
.sw {
  cursor: nesw-resize;
}
.n,
.ne,
.nw {
  top: -2px;
}
.s,
.se,
.sw {
  bottom: -2px;
}
.w,
.nw,
.sw {
  left: -2px;
}
.e,
.ne,
.se {
  right: -2px;
}
.se::after {
  content: '';
  position: absolute;
  bottom: 7px;
  right: 5px;
  width: 10px;
  border-bottom: 2px solid var(--border-strong);
  transform: rotate(-45deg);
}
header b:focus-visible,
.se:focus-visible {
  outline: 2px solid var(--accent);
  border-radius: 5px;
}
.resident + .resident {
  margin-top: 8px;
}
</style>
