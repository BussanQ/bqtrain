<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { init, use, type ECharts } from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { CanvasRenderer } from 'echarts/renderers'
import { DataZoomComponent, GridComponent, TooltipComponent, LegendComponent } from 'echarts/components'
import { ChartSpline, Download, Maximize2, Minimize2 } from 'lucide-vue-next'
import { saveText } from '../api'
import CurveSettings from './CurveSettings.vue'
import { curves, windowStart, defaultCurves } from './curve'
import { label as translateUI } from '../words'
import { csv, fmt, metricLabel, type MetricMap, type Point } from './metrics'

use([LineChart, CanvasRenderer, DataZoomComponent, GridComponent, TooltipComponent, LegendComponent])
const props = defineProps<{
  data: MetricMap
  label?: string
  compare?: MetricMap
  compareLabel?: string
  evaluation?: number
  loadingHistory?: boolean
  incomplete?: boolean
  name: string
}>()
const key = ref('loss')
const settings = ref(defaultCurves())
const large = ref(false)
const keys = computed(() => [...new Set([...Object.keys(props.data), ...Object.keys(props.compare || {})])])
const active = computed(() => (keys.value.includes(key.value) ? key.value : keys.value[0] || ''))
const chartNode = ref<HTMLDivElement>()
let chart: ECharts | undefined
let resize: ResizeObserver | undefined
let theme: MutationObserver | undefined

function metricTitle(name: string) {
  if (name.startsWith('rewards.')) return translateUI('奖励') + ' · ' + name.slice(8)
  return translateUI(metricLabel(name))
}
const sources = computed(() => {
  const k = active.value
  if (!k) return []
  const rows: { name: string; data: Point[] }[] = []
  if (props.data[k]?.length)
    rows.push({
      name: props.compare ? 'A · ' + (props.label || translateUI('当前记录')) : metricTitle(k),
      data: props.data[k],
    })
  if (props.compare) {
    if (props.compare[k]?.length)
      rows.push({ name: 'B · ' + (props.compareLabel || translateUI('对照记录')), data: props.compare[k] })
  } else {
    const overlay: Record<string, string> = {
      loss: 'eval_loss',
      reward: 'eval_reward',
      chosen_reward: 'rejected_reward',
      kl: 'eval_kl',
      completion_length: 'eval_completion_length',
    }
    const second = overlay[k]
    if (second && props.data[second]?.length) rows.push({ name: metricTitle(second), data: props.data[second] })
  }
  return rows
})
const start = computed(() => windowStart(props.data, props.compare, settings.value.window))
const view = computed(() => curves(active.value, sources.value, settings.value, start.value))
const lines = computed(() =>
  view.value.lines.map((item) => ({
    ...item,
    name: item.name + (item.style === 'mean' ? ' · ' + translateUI('平均') : item.style === 'ema' ? ' · EMA' : ''),
  }))
)
function draw(reset = false) {
  const node = chartNode.value
  if (!node || !chart) return
  if (!view.value.visible) {
    chart.clear()
    return
  }
  const style = getComputedStyle(node)
  const color = (s: string) => style.getPropertyValue(s).trim()
  const muted = color('--muted'),
    border = color('--border'),
    fg = color('--text')
  const colors = [color('--accent'), color('--ft-orange')]
  const { axis, limit } = view.value
  const series = lines.value.map((l, i) => ({
    id: String(i) + '-' + l.style,
    type: 'line',
    name: l.name,
    data: l.data.map(([step, value]) => [
      step,
      axis.log && value <= 0 ? null : limit !== undefined ? Math.min(limit, value) : value,
      value,
    ]),
    dimensions: ['step', 'display', 'value'],
    encode: { x: 0, y: 1, tooltip: [2] },
    showSymbol: l.style !== 'mean' && l.data.length < 30,
    symbol: 'circle',
    symbolSize: l.data.length < 3 ? 7 : 4,
    sampling: 'lttb',
    smooth: false,
    lineStyle: {
      width: l.style === 'mean' ? 1.5 : 2,
      type: l.style === 'mean' ? 'dashed' : 'solid',
      opacity: l.style === 'raw' && lines.value.some((v) => v.style === 'ema') ? 0.42 : 1,
    },
    color: colors[l.color],
    areaStyle: lines.value.length === 1 ? { color: colors[0], opacity: 0.06 } : undefined,
    emphasis: { focus: 'series' },
  }))
  chart.setOption(
    {
      animation: false,
      grid: { left: 12, right: 16, top: 24, bottom: 19, containLabel: true },
      tooltip: {
        trigger: 'axis',
        renderMode: 'richText',
        confine: true,
        backgroundColor: color('--surface'),
        textStyle: { color: fg, fontSize: 12 },
        borderColor: border,
        axisPointer: { type: 'line' },
      },
      xAxis: {
        type: 'value',
        minInterval: 1,
        scale: true,
        axisLine: { lineStyle: { color: border } },
        axisLabel: { color: muted, hideOverlap: true, fontSize: 11 },
        splitNumber: 5,
        splitLine: { show: false },
        axisPointer: { label: { formatter: 'Step {value}' } },
      },
      yAxis: {
        type: axis.log ? 'log' : 'value',
        scale: true,
        splitNumber: 4,
        axisLabel: { color: muted, hideOverlap: true, fontSize: 11, formatter: (x: number) => fmt(x, 4) },
        splitLine: { lineStyle: { color: border, type: 'dashed' } },
      },
      dataZoom: [{ type: 'inside', filterMode: 'none', zoomOnMouseWheel: 'ctrl', moveOnMouseMove: true }],
      series,
    },
    { notMerge: reset, replaceMerge: ['series'], lazyUpdate: true }
  )
}
onMounted(() => {
  const node = chartNode.value
  if (!node) return
  // A retained route may finish mounting while another page is visible.
  resize = new ResizeObserver(() => {
    if (!node.isConnected || !node.clientWidth || !node.clientHeight) return
    if (chart) chart.resize()
    else {
      chart = init(node)
      draw(true)
    }
  })
  resize.observe(node)
  theme = new MutationObserver(() => draw())
  theme.observe(document.documentElement, { attributeFilter: ['class', 'data-theme', 'style'] })
})
watch(lines, () => draw())
watch([() => settings.value.window, () => view.value.axis.log, () => view.value.axis.clip], () => draw(true))
watch([active, () => props.name], () => draw(true))
onUnmounted(() => {
  resize?.disconnect()
  theme?.disconnect()
  chart?.dispose()
})
</script>

<template>
  <section class="panel ft-column trend">
    <div class="ft-split">
      <h3 class="ft-caption">
        <ChartSpline :size="17" />
        训练曲线
      </h3>
      <div class="ft-row">
        <button
          type="button"
          class="icon"
          title="导出原始指标 CSV"
          :disabled="incomplete || loadingHistory || !Object.keys(data).length"
          @click="saveText(name + '.csv', csv(data))"
        >
          <Download :size="15" />
        </button>
        <button type="button" class="icon" :title="large ? '恢复高度' : '放大图表'" @click="large = !large">
          <component :is="large ? Minimize2 : Maximize2" :size="15" />
        </button>
      </div>
    </div>
    <CurveSettings v-model="settings" />
    <p class="ft-note" v-if="loadingHistory">正在读取较早的训练指标…</p>
    <div v-if="keys.length" class="ft-pills">
      <button v-for="k in keys" :key="k" :class="{ active: active === k }" @click="key = k">
        {{ metricTitle(k) }}
      </button>
    </div>
    <div v-if="lines.length" class="ft-wrap legend">
      <div v-for="(l, i) in lines" :key="i" class="ft-row">
        <i :class="{ second: l.color === 1, mean: l.style === 'mean', ema: l.style === 'ema' }" />
        <span class="truncate" :title="l.name">{{ l.name }}</span>
        <strong>{{ fmt(l.value, 6) }}</strong>
      </div>
    </div>
    <div class="graph" :class="{ large }">
      <div ref="chartNode" class="plot" />
      <div v-if="!view.visible" class="empty">
        {{ view.omitted ? '当前范围内没有可用的正值' : keys.length ? '当前范围内没有记录' : '暂无记录的指标' }}
      </div>
    </div>
    <p v-if="view.omitted || view.clipped" class="ft-note">
      对数轴跳过 {{ view.omitted }} 个点 · 裁剪 {{ view.clipped }} 个点
      <span v-if="view.clipped">· 上限 {{ fmt(view.limit, 6) }}</span>
    </p>
    <p class="ft-note" v-if="active === 'loss' && !compare && evaluation != null && !data.eval_loss?.length">
      {{
        evaluation > 0
          ? '正在等待首次评估，达到评估间隔后显示验证损失。'
          : '未配置评估。指定验证集和评估间隔可追踪验证损失。'
      }}
    </p>
    <div v-if="lines.length" class="ft-split ft-note">
      <span>横轴为训练步数 · Ctrl + 滚轮缩放</span>
      <button class="ft-link" @click="chart?.dispatchAction({ type: 'dataZoom', start: 0, end: 100 })">
        恢复范围
      </button>
    </div>
  </section>
</template>
<style scoped>
.trend {
  gap: 12px;
}
.legend {
  justify-content: space-between;
  font-size: 12px;
}
.legend > div {
  min-width: 0;
  max-width: 100%;
}
.legend i {
  width: 9px;
  height: 9px;
  background: var(--accent);
  border-radius: 50%;
  flex: none;
}
.legend {
  flex-wrap: wrap;
  gap: 8px;
}
.legend i.ema {
  border-radius: 2px;
}
.legend i.mean {
  height: 2px;
  width: 14px;
  border-radius: 0;
}
.legend i.second {
  background: var(--ft-orange);
}
.graph {
  position: relative;
  height: 235px;
}
.graph.large {
  height: min(52vh, 530px);
}
.plot {
  width: 100%;
  height: 100%;
}
.empty {
  position: absolute;
  inset: 0;
  display: grid;
  place-items: center;
  color: var(--muted);
  font-size: 13px;
  background: var(--soft);
  border-radius: 8px;
}
</style>
