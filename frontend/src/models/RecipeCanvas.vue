<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, nextTick, onActivated, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ArrowRight,
  Braces,
  CodeXml,
  Database,
  EyeOff,
  FileImage,
  GitBranch,
  GripVertical,
  Maximize,
  Minus,
  Plus,
  Replace,
  ScanText,
  Shuffle,
  Sparkles,
  StickyNote,
  SquareFunction,
  Waypoints,
  Workflow,
} from 'lucide-vue-next'
import { nodeHeight, nodeWidth, recipeGraph, type Block, type Point, type RecipePayload } from './recipe'

const props = defineProps<{ payload: RecipePayload; highlights: string[] }>()
const emit = defineEmits<{
  edit: [block: Block]
  move: [block: Block, point: Point]
  arrange: []
  insert: [input?: string]
  connect: [input: string, target: Block]
}>()
const viewport = ref<HTMLElement>()
const origin = ref({ x: 0, y: 0 })
const zoom = ref(1)
let observer: ResizeObserver | undefined
let manual = false
const drag = ref<{ block?: Block; pointer: number; start: Point; prev: Point; now: Point; connect?: boolean }>()
const blocks = computed(() => recipeGraph(props.payload))
const points = computed(() =>
  blocks.value.map((b) => {
    const d = drag.value
    return d?.block?.id === b.id && !d?.connect ? { ...b, ...d.now } : b
  })
)
const shape = computed(() => blocks.value.map((b) => b.id + '-' + b.inputs.join()).join('\n'))
const links = computed(() => {
  const map = new Map(points.value.map((b) => [b.id, b]))
  return points.value.flatMap((to) =>
    to.inputs
      .map((id) => {
        const from = map.get(id)
        if (!from || from.id === to.id) return
        return { d: path(from, { x: to.x, y: to.y + nodeHeight / 2 }), isModel: from.kind === 'model' }
      })
      .filter(Boolean)
  )
})
function path(from: Point, to: Point) {
  const sx = from.x + nodeWidth,
    sy = from.y + nodeHeight / 2,
    dx = Math.max(32, Math.abs(to.x - sx) * 0.45)
  return (
    'M' + sx + ' ' + sy + ' C' + (sx + dx) + ' ' + sy + ' ' + (to.x - dx) + ' ' + to.y + ' ' + to.x + ' ' + to.y
  )
}
function frame() {
  const el = viewport.value,
    list = points.value
  if (!el || !el.clientWidth || !list.length) return
  const minX = Math.min(...list.map((b) => b.x)),
    minY = Math.min(...list.map((b) => b.y))
  const w = Math.max(...list.map((b) => b.x)) + nodeWidth - minX,
    h = Math.max(...list.map((b) => b.y)) + nodeHeight - minY
  const scale = Math.max(0.35, Math.min(1.1, (el.clientWidth - 72) / w, (el.clientHeight - 94) / h))
  zoom.value = scale
  origin.value = {
    x: Math.round((el.clientWidth - w * scale) / 2 - minX * scale),
    y: Math.round((el.clientHeight - h * scale - 25) / 2 - minY * scale),
  }
  manual = false
}
function scale(factor: number, center?: Point) {
  if (!viewport.value) return
  const el = viewport.value
  const c = center || { x: el.clientWidth / 2, y: el.clientHeight / 2 }
  const val = Math.max(0.28, Math.min(2.1, zoom.value * factor))
  origin.value = {
    x: c.x - ((c.x - origin.value.x) * val) / zoom.value,
    y: c.y - ((c.y - origin.value.y) * val) / zoom.value,
  }
  manual = true
  zoom.value = val
}
function wheel(event: WheelEvent) {
  if (!viewport.value || !points.value.length) return
  if (event.ctrlKey || event.metaKey) {
    const r = viewport.value.getBoundingClientRect()
    scale(Math.exp(-event.deltaY * 0.008), { x: event.clientX - r.left, y: event.clientY - r.top })
  } else {
    origin.value = { x: origin.value.x - event.deltaX, y: origin.value.y - event.deltaY }
    manual = true
  }
}
let suppress = false
function down(event: PointerEvent, block?: Block, connect = false) {
  const el = viewport.value
  if (!el || event.button !== 0 || drag.value || !blocks.value.length) return
  const start = { x: event.clientX, y: event.clientY }
  const prev =
    connect && block
      ? { x: block.x + nodeWidth, y: block.y + nodeHeight / 2 }
      : block
        ? { x: block.x, y: block.y }
        : { ...origin.value }
  drag.value = { pointer: event.pointerId, block, start, now: prev, prev, connect }
  ;(event.currentTarget as HTMLElement).setPointerCapture(event.pointerId)
  suppress = false
}
function moved(event: PointerEvent) {
  const d = drag.value
  if (!d || event.pointerId !== d.pointer) return
  const x = event.clientX - d.start.x,
    y = event.clientY - d.start.y
  if (Math.hypot(x, y) < 4 && !suppress) return
  suppress = true
  const f = d.block ? zoom.value : 1
  d.now = { x: d.prev.x + x / f, y: d.prev.y + y / f }
  if (!d.connect) manual = true
  if (!d.block) origin.value = d.now
}
function release(event: PointerEvent) {
  const d = drag.value
  if (!d || event.pointerId !== d.pointer) return
  drag.value = undefined
  if (d.block && d.connect) {
    const target = document.elementFromPoint(event.clientX, event.clientY)?.closest<HTMLElement>('[data-node]')
    const b = points.value.find((b) => b.id === target?.dataset.node)
    if (b && b.id !== d.block.id) emit('connect', d.block.id, b)
    else if (!suppress) emit('insert', d.block.id)
  } else if (d.block && suppress) emit('move', d.block, { x: Math.round(d.now.x), y: Math.round(d.now.y) })
  window.setTimeout(() => {
    suppress = false
  }, 0)
}
function icon(b: Block) {
  if (b.kind === 'note') return StickyNote
  if (b.kind === 'seed') return Database
  if (b.kind === 'model') return Sparkles
  if (b.kind === 'processor') return Replace
  const t = props.payload.recipe.columns[b.index]?.column_type
  switch (t) {
    case 'sampler':
      return Shuffle
    case 'expression':
      return SquareFunction
    case 'llm-code':
    case 'validation':
      return CodeXml
    case 'llm-structured':
      return Braces
    case 'image':
      return FileImage
    case 'embedding':
      return Waypoints
    case 'llm-judge':
      return ScanText
    default:
      return Sparkles
  }
}
function arrange() {
  emit('arrange')
  nextTick(frame)
}
watch(shape, () => nextTick(frame))
onMounted(() => {
  frame()
  observer = new ResizeObserver(() => {
    if (!manual) frame()
  })
  if (viewport.value) observer.observe(viewport.value)
})
onActivated(() => {
  if (!manual) nextTick(frame)
})
onBeforeUnmount(() => observer?.disconnect())
</script>
<template>
  <div
    class="canvas"
    ref="viewport"
    :class="{ holding: drag }"
    :style="{ backgroundPosition: origin.x + 'px ' + origin.y + 'px' }"
    @wheel.prevent="wheel"
    @pointerdown="down($event)"
    @pointermove="moved"
    @pointerup="release"
    @pointercancel="drag = undefined"
  >
    <div v-if="!points.length" class="empty">
      <span class="empty-mark"><Workflow :size="24" /></span>
      <h3>选择数据的起点</h3>
      <p>从采样列生成新数据，或导入种子数据后用表达式和模型扩展字段。</p>
      <div class="row">
        <button class="secondary" @click="emit('edit', { kind: 'seed' } as Block)">
          <Database :size="15" />
          添加种子
        </button>
        <button class="primary" @click="emit('insert')">
          <Plus :size="16" />
          添加列
        </button>
      </div>
    </div>
    <template v-else>
      <div
        class="plane"
        :style="{ transform: 'translate(' + origin.x + 'px,' + origin.y + 'px) scale(' + zoom + ')' }"
      >
        <svg class="connectors" width="1" height="1" aria-hidden="true">
          <path v-for="(edge, i) in links" :key="i" :class="{ model: edge?.isModel }" :d="edge?.d" />
          <path v-if="drag?.connect && drag.block" class="draft" :d="path(drag.block, drag.now)" />
        </svg>
        <div
          v-for="b in points"
          :key="b.kind + '-' + b.index"
          class="block"
          :data-node="b.id"
          :class="['block-' + b.kind, { invalid: highlights.includes(b.id) }]"
          :style="{ left: b.x + 'px', top: b.y + 'px', width: nodeWidth + 'px', height: nodeHeight + 'px' }"
        >
          <button
            class="edit"
            :title="'编辑 ' + b.detail"
            @pointerdown.stop="down($event, b)"
            @click="!suppress && emit('edit', b)"
          >
            <span class="node-type">
              <component :is="icon(b)" :size="14" />
              {{ translateUI(b.title) }}
              <EyeOff v-if="b.drop" :size="13" />
              <span class="push" />
              <GripVertical :size="14" />
            </span>
            <strong class="truncate">{{ b.detail }}</strong>
            <span class="truncate summary">{{ b.description || '点击编辑' }}</span>
          </button>
          <i v-if="b.inputs.length" class="socket" />
          <button
            v-if="b.kind === 'column'"
            class="output"
            :aria-label="'引用 ' + b.detail"
            title="点击新增下游列，或拖到另一列插入引用"
            @pointerdown.stop="down($event, b, true)"
            @click.stop="!$event.detail && emit('insert', b.id)"
          >
            <Plus :size="12" />
          </button>
          <i v-else-if="b.kind !== 'processor' && b.kind !== 'note'" class="socket right" />
        </div>
      </div>
      <div class="bottom" @pointerdown.stop>
        <div class="caption">
          <ArrowRight :size="14" />
          拖动节点排版，从 ＋ 拖至下一列建立引用
        </div>
        <div class="zoom">
          <button aria-label="缩小" @click="scale(1 / 1.2)"><Minus :size="14" /></button>
          <button title="还原为 100%" @click="scale(1 / zoom)">{{ Math.round(zoom * 100) }}%</button>
          <button aria-label="放大" @click="scale(1.2)"><Plus :size="14" /></button>
          <button title="适应画布" @click="frame"><Maximize :size="14" /></button>
          <button title="自动排版" @click="arrange">
            <GitBranch :size="14" />
            排版
          </button>
        </div>
      </div>
    </template>
  </div>
</template>
<style scoped>
.canvas {
  position: relative;
  min-height: 370px;
  overflow: hidden;
  flex: 1;
  border: var(--cat-line);
  border-radius: 12px;
  cursor: grab;
  user-select: none;
  -webkit-user-select: none;
  touch-action: none;
  background:
    radial-gradient(var(--border) 1px, transparent 1.2px) 0 0/18px 18px,
    color-mix(in srgb, var(--soft) 56%, var(--surface));
}
.canvas.holding,
.canvas.holding .edit {
  cursor: grabbing;
}
.empty {
  position: absolute;
  inset: 0;
  cursor: default;
}
.plane {
  position: absolute;
  top: 0;
  left: 0;
  transform-origin: 0 0;
  will-change: transform;
}
.connectors {
  position: absolute;
  overflow: visible;
  pointer-events: none;
  top: 0;
  left: 0;
}
.connectors path {
  stroke: color-mix(in srgb, var(--accent) 52%, var(--border));
  stroke-width: 1.8;
  fill: none;
}
.connectors .model {
  stroke-dasharray: 5 4;
  stroke: var(--muted);
}
.connectors .draft {
  stroke: var(--accent);
  stroke-width: 2.4;
}
.block {
  position: absolute;
  background: var(--surface);
  border: 1px solid color-mix(in srgb, var(--muted) 22%, var(--border));
  border-radius: 13px;
  box-shadow: 0 2px 5px rgb(0 0 0 / 0.045);
}
.block:hover,
.block:focus-within {
  border-color: var(--accent);
  box-shadow: 0 0 0 3px var(--tint);
}
.block.invalid {
  border-color: var(--danger);
}
.edit {
  width: 100%;
  height: 100%;
  padding: 12px 15px;
  display: flex;
  flex-direction: column;
  align-items: stretch;
  text-align: left;
  cursor: pointer;
  border-radius: 13px;
  gap: 7px;
  background: none;
}
.node-type {
  font-size: 12px;
  line-height: 17px;
  color: var(--accent);
  display: flex;
  gap: 5px;
  align-items: center;
}
.node-type svg:last-child {
  color: var(--muted);
  opacity: 0.6;
  cursor: grab;
}
.block-note {
  background: color-mix(in srgb, var(--warning) 9%, var(--surface));
}
.block-note .node-type {
  color: var(--warning);
}
.block-model .node-type {
  color: color-mix(in srgb, #9270c5 84%, var(--text));
}
.block-seed .node-type {
  color: color-mix(in srgb, #4782ba 84%, var(--text));
}
.edit strong {
  font-size: 15px;
  line-height: 21px;
}
.edit .summary {
  font-size: 12px;
  color: var(--muted);
  line-height: 17px;
}
.socket,
.output {
  position: absolute;
  top: 50%;
  left: -5px;
  margin-top: -4px;
  width: 8px;
  height: 8px;
  background: var(--accent);
  border-radius: 50%;
  box-shadow: 0 0 0 2px var(--surface);
}
.right {
  left: auto;
  right: -5px;
}
.output {
  left: auto;
  right: -9px;
  padding: 0;
  width: 16px;
  height: 16px;
  margin-top: -8px;
  color: var(--surface);
  cursor: crosshair;
}
.output:hover {
  background: var(--accent-hover);
  transform: scale(1.2);
}
.bottom {
  position: absolute;
  left: 13px;
  right: 13px;
  bottom: 13px;
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 10px;
  pointer-events: none;
}
.caption {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--muted);
  font-size: 12px;
  padding: 5px 8px;
  background: var(--soft);
  border-radius: 6px;
}
.zoom {
  display: flex;
  align-items: center;
  gap: 1px;
  padding: 3px;
  background: var(--surface);
  border-radius: 9px;
  border: var(--cat-line);
  pointer-events: auto;
  cursor: default;
  margin-left: auto;
}
.zoom button {
  font-size: 12px;
  padding: 6px 8px;
  border-radius: 5px;
  height: 28px;
}
@container (max-width:790px) {
  .caption {
    display: none;
  }
}
</style>
