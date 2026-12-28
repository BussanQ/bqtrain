<script setup lang="ts">
import { computed, ref, watch, nextTick } from 'vue'
import { Brush, Eraser, Undo, Redo, Contrast, Trash2 } from 'lucide-vue-next'
const props = defineProps<{ source: string; mask?: string }>()
const emit = defineEmits<{ apply: [value: string] }>()
const canvas = ref<HTMLCanvasElement>()
const ready = ref(false),
  error = ref(''),
  erase = ref(false),
  radius = ref(18),
  overlay = ref(true)
const history = ref<string[]>([]),
  index = ref(-1)
const ratio = ref(1)
let pointer = -1
let previous: { x: number; y: number } | undefined
let request = 0
function read(url: string) {
  return new Promise<HTMLImageElement>((resolve, reject) => {
    if (!url.startsWith('data:image/')) {
      reject(new Error('仅可使用内嵌图片'))
      return
    }
    const image = new window.Image()
    image.onload = () => resolve(image)
    image.onerror = () => reject(new Error('无法打开图片或蒙版'))
    image.src = url
  })
}
async function draw(value?: string) {
  const el = canvas.value,
    ctx = el?.getContext('2d')
  if (!ctx || !el) return
  if (!value) {
    ctx.fillStyle = 'black'
    ctx.fillRect(0, 0, el.width, el.height)
    return
  }
  const image = await read(value)
  ctx.fillStyle = 'black'
  ctx.fillRect(0, 0, el.width, el.height)
  ctx.drawImage(image, 0, 0, el.width, el.height)
}
function snapshot() {
  const value = canvas.value?.toDataURL('image/png')
  if (!value || value === history.value[index.value]) return
  const states = history.value.slice(0, index.value + 1)
  states.push(value)
  let bytes = states.reduce((n, x) => n + x.length, 0)
  while (states.length > 1 && (states.length > 14 || bytes > 24 * 1024 * 1024)) bytes -= states.shift()!.length
  history.value = states
  index.value = states.length - 1
}
async function restore(i: number) {
  if (!ready.value || !history.value[i]) return
  ready.value = false
  try {
    await draw(history.value[i])
    index.value = i
  } finally {
    ready.value = true
  }
}
watch(
  () => [props.source, props.mask],
  async () => {
    const seq = ++request
    ready.value = false
    error.value = ''
    try {
      await nextTick()
      const image = await read(props.source)
      if (!canvas.value || seq !== request) return
      const { naturalWidth: w, naturalHeight: h } = image
      if (!w || !h || w * h > 24000000 || Math.max(w, h) > 16384)
        throw new Error('图片尺寸过大，请先缩小后再创建蒙版。')
      canvas.value.width = w
      canvas.value.height = h
      ratio.value = w / h
      await draw(props.mask)
      if (seq !== request) return
      history.value = []
      index.value = -1
      snapshot()
      ready.value = true
    } catch (e) {
      error.value = e instanceof Error ? e.message : String(e)
    }
  },
  { immediate: true }
)
const width = computed(() => 'min(100%, ' + Math.round(ratio.value * 360) + 'px)')
function stroke(e: PointerEvent) {
  const el = canvas.value
  if (!el || e.pointerId !== pointer) return
  const rect = el.getBoundingClientRect()
  const scale = el.width / rect.width
  const point = { x: (e.clientX - rect.left) * scale, y: ((e.clientY - rect.top) * el.height) / rect.height }
  const ctx = el.getContext('2d')!
  ctx.fillStyle = ctx.strokeStyle = erase.value ? 'black' : 'white'
  ctx.lineCap = 'round'
  ctx.lineWidth = radius.value * scale
  ctx.beginPath()
  if (previous) {
    ctx.moveTo(previous.x, previous.y)
    ctx.lineTo(point.x, point.y)
    ctx.stroke()
  } else {
    ctx.arc(point.x, point.y, ctx.lineWidth / 2, 0, Math.PI * 2)
    ctx.fill()
  }
  previous = point
}
function begin(e: PointerEvent) {
  if (!ready.value || pointer !== -1 || e.button !== 0) return
  pointer = e.pointerId
  canvas.value!.setPointerCapture(pointer)
  previous = undefined
  stroke(e)
}
function end(e: PointerEvent) {
  if (e.pointerId !== pointer) return
  pointer = -1
  previous = undefined
  snapshot()
}
function invert() {
  const el = canvas.value,
    ctx = el?.getContext('2d')
  if (!el || !ctx) return
  ctx.save()
  ctx.globalCompositeOperation = 'difference'
  ctx.fillStyle = 'white'
  ctx.fillRect(0, 0, el.width, el.height)
  ctx.restore()
  snapshot()
}
</script>
<template>
  <div class="stack">
    <div v-if="error" class="failure">{{ error }}</div>
    <div class="frame" :style="{ width }">
      <img v-if="overlay" :src="source" alt="原图" draggable="false" />
      <canvas
        ref="canvas"
        :class="{ overlay }"
        aria-label="蒙版画布"
        @pointerdown.prevent="begin"
        @pointermove.prevent="stroke"
        @pointerup="end"
        @pointercancel="end"
        @lostpointercapture="end"
      />
    </div>
    <div v-if="ready" class="row mask-tools">
      <button class="icon" title="选中笔刷" :aria-pressed="!erase" @click="erase = false">
        <Brush :size="15" />
      </button>
      <button class="icon" title="擦除" :aria-pressed="erase" @click="erase = true"><Eraser :size="15" /></button>
      <label class="row">
        笔宽
        <input aria-label="笔宽" type="range" min="1" max="80" v-model.number="radius" />
        {{ radius }}
      </label>
      <button class="icon" :disabled="index <= 0" title="撤销笔画" @click="restore(index - 1)">
        <Undo :size="15" />
      </button>
      <button class="icon" :disabled="index >= history.length - 1" title="重做笔画" @click="restore(index + 1)">
        <Redo :size="15" />
      </button>
      <button class="icon" title="反转蒙版" @click="invert"><Contrast :size="15" /></button>
      <button class="icon" title="清空蒙版" @click="draw().then(snapshot)"><Trash2 :size="15" /></button>
      <label class="row">
        <input type="checkbox" v-model="overlay" />
        叠加原图
      </label>
      <button class="primary" @click="emit('apply', history[index])">使用蒙版</button>
    </div>
    <small>白色区域将被重绘。可用笔刷补充选区，或关闭叠加查看黑白蒙版。</small>
  </div>
</template>
<style scoped>
.frame {
  position: relative;
  margin: auto;
  background: #000;
  border-radius: 8px;
  overflow: hidden;
  isolation: isolate;
}
.frame img {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  pointer-events: none;
  object-fit: fill;
}
canvas {
  display: block;
  position: relative;
  width: 100%;
  height: auto;
  touch-action: none;
  cursor: crosshair;
}
canvas.overlay {
  mix-blend-mode: screen;
  opacity: 0.54;
}
.mask-tools {
  flex-wrap: wrap;
  gap: 6px;
}
.mask-tools input[type='range'] {
  width: 88px;
}
.mask-tools button[aria-pressed='true'] {
  color: var(--accent);
  background: var(--hover);
}
</style>
