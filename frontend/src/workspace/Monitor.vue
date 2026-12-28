<script setup lang="ts">
import { label as translateUI } from '../words'
import { temperature } from '../formatting.ts'
import { display as d } from '../display'
import { plot, type Reading } from './monitorMath'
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
import { api, navigate, confirmAction, alertError, route } from '../api'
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
const system = shallowRef<any>(live.system)
const hardware = shallowRef<any>(live.hw)
const series = shallowRef<Record<string, Reading[]>>({})
const ranges = computed(() =>
  Array.from(new Set([1, 5, 15, d.extraMinutes].filter((n) => n > 0 && n <= 120))).sort((a, b) => a - b)
)
const { loading, error, reload } = useLoad(sample)
watch(
  [() => d.refresh, () => route.page, paused],
  ([seconds, page, stopped], _, clean) => {
    if (page !== 'monitor' || stopped) return
    const timer = window.setInterval(() => {
      if (!loading.value && !document.hidden) void reload()
    }, seconds * 1000)
    clean(() => clearInterval(timer))
  },
  { immediate: true }
)
async function sample() {
  if (paused.value) return
  const [machine, counts, hw, resources] = await Promise.all([
    api('/api/system'),
    api('/api/system/live'),
    hardware.value || api('/api/system/hardware').catch(() => null),
    api('/api/resources').catch(() => null),
  ])
  compute.value = resources?.jobs || []
  system.value = live.system = machine
  hardware.value = live.hw = hw
  counters.value = live.details = counts
  const next = { ...series.value }
  const time = counts.sampled_at
  for (const card of cards.value) {
    if (card.value == null || !Number.isFinite(card.value)) continue
    const values = next[card.id] || []
    next[card.id] = [
      ...values.filter((r) => r.time >= time - 7200000 && r.time < time).slice(-7200),
      { time, value: Number(card.value) },
    ]
  }
  series.value = next
}
const cards = computed(() => {
  const s = system.value
  const g = s?.gpu?.devices?.[0]
  return [
    {
      id: 'cpu',
      label: '处理器',
      value: s?.cpu?.usage_percent,
      icon: Cpu,
      note: counters.value?.cpu?.name || s?.cpu_count + ' 核',
      color: 'var(--accent)',
    },
    {
      id: 'memory',
      label: '内存',
      value: s?.memory?.percent_used,
      icon: MemoryStick,
      note: s?.memory?.available_gb + translateUI(' GB 可用 · 共 ') + s?.memory?.total_gb + ' GB',
      color: '#5785d4',
    },
    ...(g
      ? [
          {
            id: 'gpu',
            label: 'GPU',
            value: g.gpu_utilization_pct,
            icon: CircuitBoard,
            note: g.name,
            color: '#8976ce',
          },
        ]
      : []),
    {
      id: 'disk',
      label: '存储',
      value: s?.disk?.percent_used,
      icon: HardDrive,
      note: s?.disk?.free_gb + translateUI(' GB 可用'),
      color: '#cb9341',
    },
  ]
})
function points(id: string) {
  return plot(series.value[id] || [], counters.value?.sampled_at || Date.now(), d.minutes)
}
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
        <article class="panel metric" v-for="m in cards" :key="m.id" :style="{ '--chart': m.color }">
          <div class="between">
            <h3>{{ tr(m.label) }}</h3>
            <component :is="m.icon" :size="17" />
          </div>
          <b>{{ percent(m.value) }}</b>
          <p class="truncate" :title="m.note">{{ m.note }}</p>
          <svg viewBox="0 0 188 48" preserveAspectRatio="none">
            <path stroke="var(--border)" stroke-dasharray="3 4" d="M0 4H188 M0 24H188 M0 44H188" fill="none" />
            <polyline
              :points="points(m.id)"
              stroke="var(--chart)"
              stroke-width="2"
              fill="none"
              stroke-linecap="round"
              stroke-linejoin="round"
            />
            <circle v-if="m.value != null" cx="187" :cy="44 - m.value * 0.4" r="2.7" fill="var(--chart)" />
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
      <section v-for="g in system.gpu?.devices" :key="g.index" class="panel">
        <div class="between">
          <h2>{{ g.name }}</h2>
          <span class="badge tinted">{{ system.device_backend?.toUpperCase() }}</span>
        </div>
        <div class="gpu">
          <div class="fill">
            <div class="between">
              <span>{{ g.shared_memory ? '统一内存' : '显存' }} · 已分配 {{ g.vram_used_gb ?? '—' }} GB</span>
              <span>共 {{ g.memory_total_gb ?? g.vram_total_gb ?? '—' }} GB</span>
            </div>
            <div class="bar"><span :style="{ width: (g.vram_utilization_pct || 0) + '%' }"></span></div>
            <div class="hint">
              可用 {{ g.vram_free_gb ?? '—' }} GB
              <span v-if="g.metal_working_set_gb">· Metal 工作集 {{ g.metal_working_set_gb }} GB</span>
            </div>
          </div>
          <div class="stat" v-if="g.temperature_c != null">
            <span>温度</span>
            <b>{{ temperature(g.temperature_c) }}</b>
          </div>
          <div class="stat" v-if="g.power_draw_w != null">
            <span>功耗</span>
            <b>{{ g.power_draw_w }} W</b>
          </div>
          <div class="stat">
            <span>使用率</span>
            <b>{{ percent(g.gpu_utilization_pct) }}</b>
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
            交换空间 {{ system.memory?.swap_used_gb }} / {{ system.memory?.swap_total_gb }} GB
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
  gap: 35px;
  margin-top: 18px;
  font-size: 13px;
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
