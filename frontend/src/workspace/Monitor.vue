<script setup lang="ts">
import { computed, ref, shallowRef } from 'vue'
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
import { api, navigate } from '../api'
import { live } from '../preferences'
import { bytes, duration, useLoad, date } from './common'
import Blank from './Blank.vue'
const paused = ref(false)
const counters = shallowRef<any>()
const system = shallowRef<any>(live.system)
const hardware = shallowRef<any>(live.hw)
const series = ref<Record<string, number[]>>({})
const { loading, error, reload } = useLoad(sample, 2500)
async function sample() {
  if (paused.value) return
  const [machine, counts, hw] = await Promise.all([
    api('/api/system'),
    api('/api/system/live'),
    hardware.value || api('/api/system/hardware').catch(() => null),
  ])
  system.value = live.system = machine
  hardware.value = live.hw = hw
  counters.value = counts
  for (const card of cards.value) {
    const values = series.value[card.id] ?? []
    if (card.value != null) series.value[card.id] = [...values.slice(-47), Number(card.value)]
  }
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
      note: s?.memory?.available_gb + ' GB 可用 · 共 ' + s?.memory?.total_gb + ' GB',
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
      note: s?.disk?.free_gb + ' GB 可用',
      color: '#cb9341',
    },
  ]
})
function points(id: string) {
  const arr = series.value[id] ?? []
  return arr
    .map((value, i) => [(48 - arr.length + i) * 4, 44 - Math.max(0, Math.min(100, value)) * 0.4].join(','))
    .join(' ')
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
                ? '上次采样 ' + date(counters.sampled_at, true) + ' · 每 2.5 秒刷新'
                : '读取硬件信息'
          }}
        </p>
      </div>
      <div class="row">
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
            <h3>{{ m.label }}</h3>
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
      <section v-for="g in system.gpu?.devices" :key="g.index" class="panel">
        <div class="between">
          <h2>{{ g.name }}</h2>
          <span class="badge tinted">{{ system.device_backend?.toUpperCase() }}</span>
        </div>
        <div class="gpu">
          <div class="fill">
            <div class="between">
              <span>{{ g.shared_memory ? '统一内存' : '显存' }} · 已分配 {{ g.vram_used_gb ?? '—' }} GB</span>
              <span>共 {{ g.memory_total_gb }} GB</span>
            </div>
            <div class="bar"><span :style="{ width: (g.vram_utilization_pct || 0) + '%' }"></span></div>
            <div class="hint">
              可用 {{ g.vram_free_gb ?? '—' }} GB
              <span v-if="g.metal_working_set_gb">· Metal 工作集 {{ g.metal_working_set_gb }} GB</span>
            </div>
          </div>
          <div class="stat" v-if="g.temperature_c != null">
            <span>温度</span>
            <b>{{ g.temperature_c }} °C</b>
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
            <span v-if="counters?.cpu?.temperature_c">{{ counters.cpu.temperature_c }} °C</span>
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
