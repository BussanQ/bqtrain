<script setup lang="ts">
import { label as translateUI } from '../words'
import { displayZone } from '../formatting.ts'
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import { Download, RefreshCw } from 'lucide-vue-next'
import { api, download, navigate } from '../api'
import { restricted } from '../web'
import { profilePath } from '../profile'
import { date, duration, useAction, useLoad } from './common'

type Usage = {
  messages: number
  api_requests: number
  input: number
  output: number
  total: number
  chat_tokens: number
  api_tokens: number
  cached: number
}
type Day = Usage & { date: string }
type Training = {
  runs: number
  completed: number
  steps: number
  tokens: number
  seconds: number
  best_loss: number | null
  recent: {
    id: string
    model: string
    steps: number
    loss: number | null
    media: boolean
    started: number
    status: string
  }[]
}
type Summary = Usage & {
  today: string
  days: Day[]
  models: (Usage & { name: string })[]
  chats: number
  longest_chat: number
  peak: number
  peak_day: string
  streak: number
  longest_streak: number
  tools: number
  attachments: number
  elapsed_ms: number
  average_speed: number
  best_speed: number
  first_ms: number
  training: Training
}
type Point = { key: string; label: string; tokens: number; messages: number; calls: number; hidden?: boolean }

const stats = shallowRef<Summary>()
const mode = ref<'daily' | 'weekly' | 'cumulative'>('daily')
const year = ref(0),
  highlight = ref<Point>(),
  diagram = ref<HTMLElement>()
const showAll = ref(false)
const tz = '?timezone=' + encodeURIComponent(displayZone())
const { busy, perform } = useAction()
const { reload, loading, error } = useLoad(async () => {
  stats.value = await api<Summary>(profilePath + '/stats' + tz)
})
const byDay = computed(() => new Map(stats.value?.days.map((d) => [d.date, d]) || []))
const years = computed(() =>
  [...new Set(stats.value?.days.map((v) => Number(v.date.slice(0, 4))) || [])].reverse()
)
const format = (value: number) => value.toLocaleString('zh-CN', { maximumFractionDigits: 2 })
const rate = (value: number) => (value > 0 ? format(value) + ' tok/s' : '—')
const chartTitle = { daily: '每日用量', weekly: '每周用量', cumulative: '累计用量' }
const activity = computed(() => {
  const v = stats.value
  if (!v) return []
  return [
    ['对话总数', format(v.chats)],
    ['消息数', format(v.messages)],
    ['API 请求', format(v.api_requests)],
    ['输入 token', format(v.input)],
    ['输出 token', format(v.output)],
    ['缓存 token', format(v.cached) + (v.input ? ' · ' + format((v.cached / v.input) * 100) + '%' : '')],
    ['聊天 token', format(v.chat_tokens)],
    ['API token', format(v.api_tokens)],
    ['每次对话平均 token', v.chats ? format(v.chat_tokens / v.chats) : '—'],
    ['最长对话', format(v.longest_chat) + ' 条消息'],
    ['累计生成时长', duration(v.elapsed_ms / 1000)],
    ['活跃天数', format(v.days.length)],
    ['工具调用', format(v.tools)],
    ['附件数', format(v.attachments)],
    ['最长连续天数', format(v.longest_streak)],
    ['平均解码速度', rate(v.average_speed)],
    ['最高解码速度', rate(v.best_speed)],
    ['平均首个 token', v.first_ms ? format(v.first_ms) + ' ms' : '—'],
  ]
})
const training = computed(() => {
  const v = stats.value?.training
  if (!v) return []
  return [
    ['运行次数', format(v.runs)],
    ['完成次数', format(v.completed)],
    ['训练步数', format(v.steps)],
    ['训练 token', format(v.tokens)],
    ['训练时长', duration(v.seconds)],
    ['最低 loss', v.best_loss?.toPrecision(5) || '—'],
  ]
})
const chart = computed(() => {
  const result: { daily: Point[]; weeks: Point[]; total: number; since: string } = {
    daily: [],
    weeks: [],
    total: 0,
    since: '',
  }
  const v = stats.value
  if (!v) return result
  const day = 86400000
  const today = Date.parse(v.today)
  const end = year.value ? Math.min(Date.UTC(year.value, 11, 31), today) : today
  const start = year.value ? Date.UTC(year.value, 0, 1) : end - 364 * day
  const monday = start - ((new Date(start).getUTCDay() + 6) % 7) * day
  const key = (ms: number) => new Date(ms).toISOString().slice(0, 10)
  result.since = key(start)
  let sum = v.days.filter((d) => d.date < result.since).reduce((n, d) => n + d.total, 0)
  for (let week = monday; week <= end; week += 7 * day) {
    const p: Point = {
      key: key(week),
      label: key(Math.max(week, start)) + ' 至 ' + key(Math.min(week + 6 * day, end)),
      tokens: 0,
      messages: 0,
      calls: 0,
    }
    for (let i = 0; i < 7; i++) {
      const stamp = week + i * day
      const date = key(stamp)
      const hidden = stamp < start || stamp > end
      const d = hidden ? undefined : byDay.value.get(date)
      const cell = {
        key: date,
        label: date,
        tokens: d?.total || 0,
        messages: d?.messages || 0,
        calls: d?.api_requests || 0,
        hidden,
      }
      result.daily.push(cell)
      p.tokens += cell.tokens
      p.messages += cell.messages
      p.calls += cell.calls
    }
    result.total += p.tokens
    sum += p.tokens
    if (mode.value === 'cumulative') p.tokens = sum
    result.weeks.push(p)
  }
  return result
})
const points = computed(() => (mode.value === 'daily' ? chart.value.daily : chart.value.weeks))
const max = computed(() => Math.max(1, ...points.value.map((p) => p.tokens)))
const level = (p: Point) => (p.tokens ? Math.max(1, Math.ceil(5 * Math.sqrt(p.tokens / max.value))) : 0)
function tooltip(p: Point) {
  return (
    p.label +
    ' · ' +
    (mode.value === 'cumulative' ? '累计 ' : '') +
    format(p.tokens) +
    ' token' +
    (mode.value === 'cumulative' ? '' : ' · ' + format(p.messages) + ' 条消息 · ' + format(p.calls) + ' 次 API')
  )
}
function saveCSV() {
  perform(async () => {
    await download(profilePath + '/stats/export' + tz, 'BQTrain-usage-' + stats.value?.today + '.csv')
  })
}
watch([stats, mode, year], async () => {
  highlight.value = undefined
  await nextTick()
  if (diagram.value) diagram.value.scrollLeft = diagram.value.scrollWidth
})
const labels: Record<string, string> = {
  completed: '完成',
  failed: '失败',
  stopped: '已停止',
  running: '运行中',
  cancelled: '已取消',
}
</script>
<template>
  <section class="panel stack usage">
    <div class="between">
      <h2>用量统计</h2>
      <div class="tools">
        <button class="icon" title="刷新统计" :disabled="loading" @click="reload"><RefreshCw :size="15" /></button>
        <button class="secondary" :disabled="busy || !stats?.days.length" @click="saveCSV">
          <Download :size="14" />
          导出 CSV
        </button>
      </div>
    </div>
    <p class="hint">
      由当前账户的对话和训练历史及 API 汇总计算。只统计实际记录的 token。统计功能不会保存 API
      的提示词、回复或密钥。
    </p>
    <p v-if="error" class="warning" role="alert">{{ error }}</p>
    <template v-if="stats">
      <div class="highlights">
        <div>
          <small>累计 token</small>
          <strong>{{ format(stats.total) }}</strong>
        </div>
        <div>
          <small>单日峰值</small>
          <strong :title="stats.peak_day">{{ format(stats.peak) }}</strong>
        </div>
        <div>
          <small>当前连续天数</small>
          <strong>{{ stats.streak }}</strong>
        </div>
      </div>
      <template v-if="stats.days.length">
        <div class="between tools">
          <h3>Token 活跃度</h3>
          <div class="tools">
            <select v-model.number="year" aria-label="统计年份">
              <option :value="0">最近 365 天</option>
              <option v-for="n in years" :key="n" :value="n">{{ n }} 年</option>
            </select>
            <select v-model="mode" aria-label="统计模式">
              <option value="daily">按天</option>
              <option value="weekly">按周</option>
              <option value="cumulative">累计</option>
            </select>
          </div>
        </div>
        <div class="scroll" ref="diagram">
          <div
            class="graph"
            role="group"
            :class="mode"
            :aria-label="chartTitle[mode]"
            @mouseleave="highlight = undefined"
          >
            <div v-for="p in points" :key="p.key" class="slot" :class="{ hidden: p.hidden }">
              <button
                v-if="!p.hidden"
                :title="tooltip(p)"
                :aria-label="tooltip(p)"
                :style="{ height: mode === 'daily' ? '100%' : Math.max(2, (100 * p.tokens) / max) + '%' }"
                :data-level="level(p)"
                @mouseenter="highlight = p"
                @focus="highlight = p"
                @click="highlight = p"
              />
            </div>
          </div>
        </div>
        <div class="between legend">
          <span class="hint" aria-live="polite">
            {{ highlight ? tooltip(highlight) : chart.since + ' 起共 ' + format(chart.total) + ' token' }}
          </span>
          <span class="row hint">
            少
            <i v-for="n in 6" :key="n" :data-level="n - 1" />
            多
          </span>
        </div>
        <div class="metrics">
          <div v-for="[name, value] in activity" :key="name">
            <small>{{ translateUI(name) }}</small>
            <b>{{ value }}</b>
          </div>
        </div>
        <div class="between">
          <h3>最常用的模型</h3>
          <button v-if="stats.models.length > 6" @click="showAll = !showAll">
            {{ showAll ? '收起' : '全部模型' }}
          </button>
        </div>
        <div class="model" v-for="m in stats.models.slice(0, showAll ? undefined : 6)" :key="m.name">
          <div class="between">
            <b class="truncate" :title="m.name">{{ m.name }}</b>
            <small>{{ format(m.total) }} token · {{ m.messages }} 次回复 · {{ m.api_requests }} 次 API</small>
          </div>
          <div class="track">
            <i :style="{ width: (100 * m.total) / Math.max(1, stats.models[0].total) + '%' }" />
          </div>
        </div>
        <p v-if="!stats.models.length" class="hint">尚未记录模型用量。</p>
      </template>
      <p class="hint" v-else>暂无聊天或 API 活动。保存对话或通过已认证的 API 调用模型后，这里会显示活跃度。</p>
      <div class="between">
        <h3>训练</h3>
        <button v-if="!restricted && stats.training.runs" @click="navigate('runs')">查看训练记录</button>
      </div>
      <div class="metrics">
        <div v-for="[name, value] in training" :key="name">
          <small>{{ translateUI(name) }}</small>
          <b>{{ value }}</b>
        </div>
      </div>
      <div v-if="stats.training.recent.length" class="stack recent">
        <div v-for="run in stats.training.recent" :key="run.id" class="between">
          <b class="truncate" :title="run.model">{{ run.model }}</b>
          <span class="hint">
            {{ date(run.started) }} · {{ translateUI(labels[run.status] || run.status) }} · {{ run.steps }} 步
            {{ run.loss !== null ? ' · loss ' + run.loss.toPrecision(4) : '' }}
          </span>
        </div>
      </div>
    </template>
  </section>
</template>
<style scoped>
.usage {
  font-variant-numeric: tabular-nums;
}
.usage small {
  color: var(--muted);
  font-size: 12px;
}
.highlights,
.metrics {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 14px 18px;
  overflow-wrap: anywhere;
}
.highlights {
  background: var(--tint);
  padding: 16px;
  border-radius: 12px;
}
.highlights div,
.metrics div {
  display: grid;
  align-content: start;
  gap: 6px;
}
.highlights strong {
  font-size: clamp(17px, 1.65vw, 25px);
  line-height: 1.2;
  letter-spacing: -0.025em;
}
.scroll {
  overflow-x: auto;
  min-width: 0;
}
.graph {
  display: grid;
  grid-auto-flow: column;
  grid-auto-columns: minmax(7px, 1fr);
  gap: 3px;
  min-width: 530px;
}
.graph.daily {
  grid-template-rows: repeat(7, 11px);
}
.graph:not(.daily) {
  height: 100px;
}
.slot {
  display: flex;
  align-items: flex-end;
  border-radius: 3px;
}
.slot button,
.legend i {
  width: 100%;
  display: block;
  border-radius: 3px;
  min-height: 0;
  padding: 0;
}
.slot button:hover,
.slot button:focus-visible {
  outline: 1px solid var(--text);
  outline-offset: 0;
}
[data-level='0'] {
  background: color-mix(in srgb, var(--muted) 12%, transparent);
}
[data-level='1'] {
  background: color-mix(in srgb, var(--accent) 24%, transparent);
}
[data-level='2'] {
  background: color-mix(in srgb, var(--accent) 45%, transparent);
}
[data-level='3'] {
  background: color-mix(in srgb, var(--accent) 60%, transparent);
}
[data-level='4'] {
  background: color-mix(in srgb, var(--accent) 80%, transparent);
}
[data-level='5'] {
  background: var(--accent);
}
.legend .row {
  gap: 4px;
  white-space: nowrap;
}
.legend i {
  width: 10px;
  height: 10px;
}
.legend {
  flex-wrap: wrap;
}
.metrics {
  padding: 8px 0 12px;
}
.metrics b {
  font-size: 15px;
  font-weight: 550;
}
.model small {
  flex: none;
}
.track {
  height: 5px;
  background: var(--tint);
  border-radius: 5px;
  margin-top: 7px;
  overflow: hidden;
}
.track > i {
  display: block;
  border-radius: inherit;
  background: var(--accent);
  height: 100%;
}
.recent .hint {
  text-align: right;
}
.warning {
  color: var(--danger);
}
@media (max-width: 740px) {
  .metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .model .between {
    flex-wrap: wrap;
  }
}
</style>
