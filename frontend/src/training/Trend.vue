<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { init, use, type ECharts } from 'echarts/core'
import { LineChart } from 'echarts/charts'
import { CanvasRenderer } from 'echarts/renderers'
import { DataZoomComponent, GridComponent, TooltipComponent, LegendComponent } from 'echarts/components'
import { ChartSpline, Download, Maximize2, Minimize2 } from 'lucide-vue-next'
import { saveText } from '../api'
import { csv, fmt, metricLabel, type MetricMap, type Point } from './metrics'

use([LineChart, CanvasRenderer, DataZoomComponent, GridComponent, TooltipComponent, LegendComponent])
const props = defineProps<{
  data: MetricMap
  label?: string
  compare?: MetricMap
  compareLabel?: string
  name: string
}>()
const key = ref('loss')
const smooth = ref(false)
const large = ref(false)
const keys = computed(() => [...new Set([...Object.keys(props.data), ...Object.keys(props.compare || {})])])
const active = computed(() => (keys.value.includes(key.value) ? key.value : keys.value[0]))
const chartNode = ref<HTMLDivElement>()
let chart: ECharts | undefined
let resize: ResizeObserver | undefined
let theme: MutationObserver | undefined

function line(data: Point[]) {
  if (!smooth.value) return data
  let previous = data[0]?.[1] || 0
  return data.map(([x, y]) => [x, (previous = previous * 0.8 + y * 0.2)])
}
const lines = computed(() => {
  const k = active.value
  if (!k) return []
  const rows: { name: string; data: Point[] }[] = []
  if (props.data[k]?.length)
    rows.push({ name: props.compare ? 'A · ' + (props.label || '当前记录') : metricLabel(k), data: props.data[k] })
  if (props.compare?.[k]?.length)
    rows.push({ name: 'B · ' + (props.compareLabel || '对照记录'), data: props.compare[k] })
  else if (k === 'loss' && !props.compare && props.data.eval_loss?.length)
    rows.push({ name: '验证损失', data: props.data.eval_loss })
  return rows
})
function draw(reset = false) {
  const node = chartNode.value
  if (!node || !chart) return
  if (!lines.value.length) {
    chart.clear()
    return
  }
  const style = getComputedStyle(node)
  const color = (s: string) => style.getPropertyValue(s).trim()
  const muted = color('--muted'),
    border = color('--border'),
    fg = color('--text')
  const colors = [color('--accent'), color('--ft-orange')]
  const series = lines.value.map((l, i) => ({
    type: 'line',
    name: l.name,
    data: line(l.data),
    showSymbol: l.data.length < 30,
    symbol: 'circle',
    symbolSize: l.data.length < 3 ? 7 : 4,
    sampling: 'lttb',
    smooth: false,
    lineStyle: { width: 2 },
    color: colors[i],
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
        type: 'value',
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
watch([lines, smooth], () => draw())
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
        <label class="ft-check">
          <input v-model="smooth" type="checkbox" />
          指数平滑
        </label>
        <button
          type="button"
          class="icon"
          title="导出原始指标 CSV"
          :disabled="!Object.keys(data).length"
          @click="saveText(name + '.csv', csv(data))"
        >
          <Download :size="15" />
        </button>
        <button type="button" class="icon" :title="large ? '恢复高度' : '放大图表'" @click="large = !large">
          <component :is="large ? Minimize2 : Maximize2" :size="15" />
        </button>
      </div>
    </div>
    <div v-if="keys.length" class="ft-pills">
      <button v-for="k in keys" :key="k" :class="{ active: active === k }" @click="key = k">
        {{ metricLabel(k) }}
      </button>
    </div>
    <div v-if="lines.length" class="ft-wrap legend">
      <div v-for="(l, i) in lines" :key="i" class="ft-row">
        <i :class="{ second: i === 1 }" />
        <span class="truncate" :title="l.name">{{ l.name }}</span>
        <strong>{{ smooth ? '原值 ' : '' }}{{ fmt(l.data.at(-1)?.[1], 6) }}</strong>
      </div>
    </div>
    <div class="graph" :class="{ large }">
      <div ref="chartNode" class="plot" />
      <div v-if="!lines.length" class="empty">暂无记录的指标</div>
    </div>
    <div v-if="lines.length" class="ft-split ft-note">
      <span>横轴为训练步数 · Ctrl + 滚轮缩放{{ smooth ? ' · 平滑系数 0.8' : '' }}</span>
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
