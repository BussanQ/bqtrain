<script setup lang="ts">
import { label as translateUI } from '../words'
import { temperature } from '../formatting.ts'
import { display as d } from '../display'
import { gpuMemory, gpuReadings, plot, type Reading } from './monitorMath'
import { label as tr } from '../language'
import { computed, ref, shallowRef, watch } from 'vue'
import {
  Activity,
  Cpu,
  MemoryStick,
  HardDrive,
  CircuitBoard,
  Pause,
  Play,
  Radio,
  ArrowDown,
  ArrowUp,
  RefreshCw,
} from 'lucide-vue-next'
import { api, navigate, confirmAction, alertError, engine, route } from '../api'
import { live } from '../preferences'
import { bytes, duration, useLoad, date } from './common'
import Blank from './Blank.vue'
const paused = ref(false)
const compute = ref<{ id: string; kind: string; queued: boolean; cancellable: boolean; since: number }[]>([])
const labels: Record<string, string> = {
  train: '训练',
  diffusion: '媒体训练',
  inference: '模型推理',
  embedding: '嵌入',
  export: '导出',
  load: '加载模型',
  preview: '数据预览',
  decision: '决策',
  image: '图片生成',
  video: '视频生成',
  transcription: '转写',
}
async function cancelJob(id: string) {
  if (!(await confirmAction('会立即停止该任务，未保存的数据可能丢失。', '取消计算任务？'))) return
  try {
    await api('/api/resources/cancel', { id })
    await reload()
  } catch (e) {
    alertError(e)
  }
}
const counters = shallowRef<any>()
const system = shallowRef<any>()
const hardware = shallowRef<any>(live.hw)
const series = shallowRef<Record<string, Reading[]>>({})
const ranges = computed(() =>
  Array.from(new Set([1, 5, 15, d.extraMinutes].filter((n) => n > 0 && n <= 120))).sort((a, b) => a - b)
)
const { loading, error, reload } = useLoad(sample)
const failed = ref(false)
const gpus = computed(() => gpuReadings(system.value, failed.value))
let request: AbortController | undefined
watch(
  [() => d.refresh, () => route.page, paused],
  ([seconds, page, stopped], _, clean) => {
    if (page !== 'monitor' || stopped) return
    const timer = window.setInterval(() => {
      if (!loading.value && !document.hidden) void reload()
    }, seconds * 1000)
    clean(() => {
      clearInterval(timer)
      request?.abort()
      request = undefined
    })
  },
  { immediate: true }
)
async function sample() {
  if (paused.value || route.page !== 'monitor') return
  const base = engine.value?.base
  const controller = (request = new AbortController())
  const timeout = window.setTimeout(() => controller.abort(), 10000)
  const read = (path: string) => api(path, undefined, undefined, undefined, controller.signal)
  try {
    const [machine, counts, hw, resources] = await Promise.all([
      read('/api/system'),
      read('/api/system/live'),
      hardware.value || read('/api/system/hardware').catch(() => null),
      read('/api/resources').catch(() => null),
    ])
    if (controller !== request || base !== engine.value?.base) return
    if (controller.signal.aborted) throw new Error(tr('读取硬件信息超时'))
    failed.value = live.failed = false
    compute.value = resources?.jobs || []
    system.value = live.system = machine
    hardware.value = live.hw = hw
    counters.value = live.details = counts
    const next: Record<string, Reading[]> = {}
    for (const card of cards.value) {
      const time = card.time ?? counts.sampled_at
      if (!Number.isFinite(card.value) || !Number.isFinite(time)) continue
      const values = series.value[card.id] || []
      next[card.id] = [
        ...values.filter((r) => r.time >= time - 7200000 && r.time < time).slice(-7200),
        { time, value: Number(card.value) },
      ]
    }
    series.value = next
  } catch (e) {
    if (controller !== request || base !== engine.value?.base) return
    failed.value = live.failed = true
    series.value = {}
    if (controller.signal.aborted) throw new Error(tr('读取硬件信息超时'))
    throw e
  } finally {
    clearTimeout(timeout)
    controller.abort()
    request = undefined
  }
}
const cards = computed(() => {
  const s = system.value
  const multi = gpus.value.length > 1
  return [
    {
      id: 'cpu',
      label: '处理器',
      value: s?.cpu?.usage_percent,
      time: s?.sampled_at,
      icon: Cpu,
      note: counters.value?.cpu?.name || s?.cpu_count + ' 核',
      color: 'var(--accent)',
    },
    {
      id: 'memory',
      label: '内存',
      value: s?.memory?.percent_used,
      time: s?.sampled_at,
      icon: MemoryStick,
      note: s?.memory?.available_gb + translateUI(' GiB 可用 · 共 ') + s?.memory?.total_gb + ' GiB',
      color: '#5785d4',
    },
    ...gpus.value.flatMap((g) => {
      const id = JSON.stringify([g.index, g.name, g.shared])
      const suffix = multi ? ' ' + g.index : ''
      return [
        {
          id: 'gpu' + id,
          label: 'GPU' + suffix,
          value: g.utilization,
          time: g.time,
          icon: CircuitBoard,
          note: g.name,
          color: '#8976ce',
        },
        {
          id: 'vram' + id,
          label: (g.shared ? tr('GPU 在用内存') : tr('显存')) + suffix,
          value: g.used,
          time: g.time,
          icon: MemoryStick,
          note: g.shared ? tr('统一内存') : g.name,
          color: '#507e9e',
          memory: true,
          total: g.total,
        },
      ]
    }),
    {
      id: 'disk',
      label: '存储',
      value: s?.disk?.percent_used,
      time: s?.sampled_at,
      icon: HardDrive,
      note: s?.disk?.free_gb + translateUI(' GiB 可用'),
      color: '#cb9341',
    },
  ]
})
const charts = computed(() =>
  cards.value.map((card) => {
    const end = card.time ?? counters.value?.sampled_at ?? Date.now()
    const values = series.value[card.id] || []
    const memory = 'memory' in card
    // Use a labelled GiB axis for shared memory. A recommended working set
    // is neither a fixed capacity nor a denominator for utilization.
    const scale = memory
      ? (card.total ??
        Math.ceil(
          values.reduce((max, r) => (r.time >= end - d.minutes * 60000 ? Math.max(max, r.value) : max), 1)
        ))
      : 100
    const value = Number.isFinite(card.value) ? card.value : undefined
    return {
      ...card,
      text: memory ? gpuMemory(value) : percent(value),
      note: memory && value != null ? tr('纵轴') + ' 0–' + Number(scale.toFixed(2)) + ' GiB' : card.note,
      points: value == null ? '' : plot(values, end, d.minutes, scale),
      y: value == null ? undefined : 44 - (40 * value) / scale,
    }
  })
)
const versions = computed(() => ({ ...counters.value?.software, ...hardware.value?.versions }))
function percent(v?: number) {
  return v == null ? '—' : v.toFixed(1) + '%'
}
function rate(v?: number) {
  return v == null ? '—' : bytes(v) + '/s'
}
function toggle() {
  paused.value = !paused.value
  if (!paused.value) reload()
}
</script>
<template>
  <div class="page space">
    <div class="page-head">
      <div>
        <h1>系统监控</h1>
        <p>
          {{
            paused
              ? '暂停采样'
              : counters
                ? '上次采样 ' + date(counters.sampled_at, true) + ' · 每 ' + d.refresh + ' 秒刷新'
                : '读取硬件信息'
          }}
        </p>
      </div>
      <div class="row monitor-actions">
        <select v-model="d.minutes" aria-label="图表范围">
          <option v-for="n in ranges" :key="n" :value="n">{{ n }} 分钟</option>
        </select>
        <select v-model="d.refresh" aria-label="刷新间隔">
          <option v-for="n in [1, 2.5, 5, 10, 30]" :key="n" :value="n">{{ n }} 秒</option>
        </select>
        <button class="secondary" :aria-pressed="d.floating" @click="d.floating = !d.floating">悬浮监控</button>
        <button class="secondary" @click="toggle">
          <Play v-if="paused" :size="15" />
          <Pause v-else :size="15" />
          {{ paused ? '继续' : '暂停' }}
        </button>
        <button class="primary" @click="navigate('requests')">
          <Activity :size="15" />
          API 监控
        </button>
      </div>
    </div>
    <div v-if="error" class="failure between">
      {{ error }}
      <button @click="reload">
        <RefreshCw :size="14" />
        重试
      </button>
    </div>
    <Blank v-if="!system" title="无法读取指标" :loading="loading" />
    <div v-else class="stack">
      <section class="metrics">
        <article class="panel metric" v-for="m in charts" :key="m.id" :style="{ '--chart': m.color }">
          <div class="between">
            <h3>{{ tr(m.label) }}</h3>
            <component :is="m.icon" :size="17" />
          </div>
          <b>{{ m.text }}</b>
          <p class="truncate" :title="m.note">{{ m.note }}</p>
          <svg viewBox="0 0 188 48" preserveAspectRatio="none">
            <path stroke="var(--border)" stroke-dasharray="3 4" d="M0 4H188 M0 24H188 M0 44H188" fill="none" />
            <polyline
              :points="m.points"
              stroke="var(--chart)"
              stroke-width="2"
              fill="none"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
            <circle v-if="m.y != null" cx="187" :cy="m.y" r="2.7" fill="var(--chart)" />
          </svg>
        </article>
      </section>
      <section v-if="compute.length" class="panel stack">
        <h2>本机计算队列</h2>
        <div v-for="item in compute" :key="item.id" class="between">
          <div class="row">
            <b>{{ translateUI(labels[item.kind] || item.kind) }}</b>
            <span class="badge">{{ item.queued ? '等待中' : '执行中' }}</span>
            <span class="hint">{{ date(item.since) }}</span>
          </div>
          <button v-if="item.cancellable" class="danger" @click="cancelJob(item.id)">取消任务</button>
        </div>
      </section>
      <section v-for="g in gpus" :key="g.index" class="panel">
        <div class="between">
          <h2>{{ gpus.length > 1 ? 'GPU ' + g.index + ' · ' : '' }}{{ g.name }}</h2>
          <span class="badge tinted">{{ system.device_backend?.toUpperCase() }}</span>
        </div>
        <div class="gpu">
          <div v-if="g.shared" class="fill">
            <div class="row">
              <span>统一内存 · 全机 GPU 在用 {{ gpuMemory(g.used) }}</span>
              <span>已分配 {{ gpuMemory(g.allocated) }}</span>
            </div>
            <div class="hint" v-if="g.budget != null">Metal 推荐工作集 {{ gpuMemory(g.budget) }}</div>
          </div>
          <div v-else class="fill">
            <div class="between">
              <span>显存 {{ gpuMemory(g.used) }} / {{ gpuMemory(g.total) }}</span>
              <span>{{ percent(g.percent) }}</span>
            </div>
            <div class="bar" v-if="g.percent != null"><span :style="{ width: g.percent + '%' }"></span></div>
            <div class="hint">可用 {{ gpuMemory(g.free) }}</div>
          </div>
          <div class="stat" v-if="g.temperature != null">
            <span>温度</span>
            <b>{{ temperature(g.temperature) }}</b>
          </div>
          <div class="stat" v-if="g.power != null">
            <span>功耗</span>
            <b>{{ g.power.toFixed(1) }} W</b>
          </div>
          <div class="stat">
            <span>使用率</span>
            <b>{{ percent(g.utilization) }}</b>
          </div>
        </div>
      </section>
      <section class="grid2">
        <div class="panel stack">
          <div class="between">
            <h2>CPU 核心</h2>
            <span class="hint">{{ system.cpu?.physical_count }} 核心 · {{ system.cpu?.logical_count }} 线程</span>
          </div>
          <div class="cores">
            <div
              v-for="(v, i) in counters?.cpu?.per_core_percent"
              :key="i"
              :style="{ background: 'color-mix(in srgb,var(--accent) ' + (v * 0.38 + 5) + '%,var(--soft))' }"
              :title="'核心 ' + (Number(i) + 1) + ' · ' + percent(v)"
            >
              {{ Math.round(v) }}%
            </div>
          </div>
          <div class="between hint">
            <span>系统运行 {{ duration(system.uptime_seconds) }}</span>
            <span v-if="counters?.cpu?.temperature_c">{{ temperature(counters.cpu.temperature_c) }}</span>
          </div>
        </div>
        <div class="panel stack">
          <h2>实时吞吐</h2>
          <div class="flow">
            <span class="row">
              <Radio :size="16" />
              网络
            </span>
            <span class="row">
              <ArrowDown :size="14" />
              {{ rate(counters?.network?.recv_bytes_per_s) }}
            </span>
            <span class="row">
              <ArrowUp :size="14" />
              {{ rate(counters?.network?.sent_bytes_per_s) }}
            </span>
          </div>
          <div class="flow">
            <span class="row">
              <HardDrive :size="16" />
              磁盘
            </span>
            <span>读 {{ rate(counters?.disk?.read_bytes_per_s) }}</span>
            <span>写 {{ rate(counters?.disk?.write_bytes_per_s) }}</span>
          </div>
          <small class="hint">
            交换空间 {{ system.memory?.swap_used_gb }} / {{ system.memory?.swap_total_gb }} GiB
          </small>
        </div>
      </section>
      <section v-if="counters?.process?.processes?.length">
        <div class="between">
          <h2>服务进程</h2>
          <button @click="navigate('runtime')">查看运行日志</button>
        </div>
        <div class="table-wrap">
          <table>
            <thead>
              <tr>
                <th>名称</th>
                <th>进程号</th>
                <th>CPU</th>
                <th>常驻内存</th>
                <th>线程</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="p in counters.process.processes" :key="p.pid">
                <td>{{ p.name }}</td>
                <td>{{ p.pid }}</td>
                <td>{{ percent(p.cpu_percent) }}</td>
                <td>{{ bytes(p.rss_bytes) }}</td>
                <td>{{ p.threads }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </section>
      <section class="panel">
        <h2>软件环境</h2>
        <div class="tools">
          <template v-for="(v, k) in versions" :key="k">
            <span v-if="v" class="badge">{{ k }} · {{ v }}</span>
          </template>
        </div>
      </section>
    </div>
  </div>
</template>
<style scoped>
.monitor-actions {
  flex-wrap: wrap;
}
.monitor-actions select {
  width: auto;
}
.monitor-actions button[aria-pressed='true'] {
  background: var(--tint);
  color: var(--accent);
}
.metrics {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(145px, 1fr));
  gap: 13px;
}
.metric {
  padding: 17px 18px;
  min-width: 0;
}
.metric .between {
  color: var(--chart);
}
.metric h3 {
  color: var(--text);
  font-size: 13px;
  font-weight: 520;
}
.metric > b {
  font-size: 26px;
  font-variant-numeric: tabular-nums;
  letter-spacing: -1px;
  display: block;
  margin: 9px 0 1px;
  font-weight: 570;
}
.metric p {
  color: var(--muted);
  font-size: 12px;
}
.metric > svg {
  width: 100%;
  height: 47px;
  display: block;
  margin-top: 13px;
  overflow: visible;
}
.gpu {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 16px 35px;
  margin-top: 18px;
  font-size: 13px;
}
.gpu .row {
  flex-wrap: wrap;
  gap: 4px 24px;
  margin-bottom: 6px;
}
.bar {
  background: var(--soft);
  border-radius: 6px;
  overflow: hidden;
  margin: 9px 0;
}
.bar span {
  display: block;
  height: 7px;
  border-radius: 6px;
  background: var(--accent);
}
.stat {
  display: grid;
  gap: 6px;
  color: var(--muted);
  font-size: 12px;
}
.stat b {
  font-size: 18px;
  color: var(--text);
}
.cores {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(48px, 1fr));
  gap: 5px;
}
.cores div {
  border-radius: 5px;
  font: 11px var(--mono);
  padding: 9px 2px;
  text-align: center;
}
.flow {
  display: grid;
  grid-template-columns: 0.75fr 1fr 1fr;
  gap: 5px;
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}
</style>
