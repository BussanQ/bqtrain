<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ChevronLeft,
  ChevronRight,
  Copy,
  Download,
  Focus,
  LocateFixed,
  Trash2,
  X,
  ZoomIn,
  ZoomOut,
} from 'lucide-vue-next'
import { blob, desktop, download, engine, route } from '../api'
import { label } from '../words'
import { dataURL, onlyBase64 } from './attachments'
import { pictureView, type Picture } from './pictures'

const viewer = ref<HTMLDialogElement>(),
  stage = ref<HTMLElement>(),
  img = ref<HTMLImageElement>()
const index = ref(pictureView.value?.index || 0)
const current = computed(() => pictureView.value?.items[index.value])
const count = computed(() => pictureView.value?.items.length || 0)
const title = computed(() => current.value?.name || label('查看图片'))
const w = ref(0),
  h = ref(0),
  source = ref(''),
  zoom = ref(1),
  x = ref(0),
  y = ref(0)
const error = ref(''),
  note = ref(''),
  busy = ref(false)
const ready = computed(() => !!w.value && !!h.value && !!source.value)
const imageStyle = computed(() => ({
  width: w.value * zoom.value + 'px',
  height: h.value * zoom.value + 'px',
  transform: 'translate(calc(-50% + ' + x.value + 'px), calc(-50% + ' + y.value + 'px))',
}))
const pointers = new Map<number, { x: number; y: number }>()
let observer: ResizeObserver | undefined
let sequence = 0
let owned = ''
function close() {
  viewer.value?.close()
  pictureView.value = undefined
}
function origin() {
  const el = current.value?.origin
  close()
  void nextTick(() => {
    if (el?.isConnected) {
      el.scrollIntoView({ block: 'center' })
      el.focus({ preventScroll: true })
    }
  })
}
function clearObject() {
  if (owned) URL.revokeObjectURL(owned)
  owned = ''
}
watch(
  current,
  async (item) => {
    const id = ++sequence
    clearObject()
    pointers.clear()
    source.value = error.value = note.value = ''
    w.value = h.value = x.value = y.value = 0
    if (!item) return
    try {
      const base = engine.value?.base
      if (base && item.src.startsWith(base + '/api/')) {
        const file = await blob(item.src.slice(base.length))
        if (id !== sequence) return
        if (!/^image\/(png|webp|jpeg|gif|bmp|avif)$/i.test(file.type) || file.size > 64 << 20)
          throw new Error('图片格式无效或尺寸过大')
        owned = URL.createObjectURL(file)
      }
      source.value = owned || item.src
    } catch (e) {
      if (id === sequence) error.value = String(e)
    }
  },
  { immediate: true }
)
watch([() => engine.value?.base, () => route.key], close)
onMounted(() => {
  viewer.value?.showModal()
  if (stage.value) {
    observer = new ResizeObserver(() => fit())
    observer.observe(stage.value)
  }
})
onBeforeUnmount(() => {
  sequence++
  clearObject()
  observer?.disconnect()
  viewer.value?.close()
})
function next(step: number) {
  if (count.value > 1 && !busy.value) index.value = (index.value + step + count.value) % count.value
}
function dimensions() {
  if (!img.value) return
  w.value = img.value.naturalWidth
  h.value = img.value.naturalHeight
  fit()
}
function minScale() {
  const box = stage.value
  return !ready.value || !box
    ? 1
    : Math.max(
        0.001,
        Math.min(1, Math.max(1, box.clientWidth - 22) / w.value, Math.max(1, box.clientHeight - 22) / h.value)
      )
}
function fit() {
  x.value = y.value = 0
  zoom.value = minScale()
}
function clamp(val: number, bound: number) {
  return Math.max(-bound, Math.min(val, bound))
}
function move(px: number, py: number) {
  const rect = stage.value!
  x.value = clamp(px, Math.max(0, (w.value * zoom.value - rect.clientWidth) / 2 + 12))
  y.value = clamp(py, Math.max(0, (h.value * zoom.value - rect.clientHeight) / 2 + 12))
}
function scale(target: number, cx?: number, cy?: number) {
  const box = stage.value?.getBoundingClientRect()
  if (!box || !ready.value) return
  const before = zoom.value
  zoom.value = Math.max(minScale(), Math.min(12, target))
  const a = cx === undefined ? 0 : cx - box.left - box.width / 2
  const b = cy === undefined ? 0 : cy - box.top - box.height / 2
  move(a + ((x.value - a) * zoom.value) / before, b + ((y.value - b) * zoom.value) / before)
}
function distance() {
  const [a, b] = [...pointers.values()]
  return a && b ? Math.hypot(a.x - b.x, a.y - b.y) : 0
}
function down(e: PointerEvent) {
  if (e.button !== 0 || !ready.value) return
  pointers.set(e.pointerId, { x: e.clientX, y: e.clientY })
  stage.value?.setPointerCapture(e.pointerId)
}
function drag(e: PointerEvent) {
  const p = pointers.get(e.pointerId)
  if (!p || !ready.value) return
  const old = distance()
  pointers.set(e.pointerId, { x: e.clientX, y: e.clientY })
  if (old > 0 && pointers.size === 2) {
    const [a, b] = [...pointers.values()]
    scale((zoom.value * distance()) / old, (a.x + b.x) / 2, (a.y + b.y) / 2)
  } else move(x.value + e.clientX - p.x, y.value + e.clientY - p.y)
}
function remove() {
  const view = pictureView.value,
    id = current.value?.draft
  if (!view || !id || !view.remove) return
  view.remove(id)
  if (view.items.length <= 1) {
    close()
    return
  }
  const rest = view.items.filter((v) => v.draft !== id)
  index.value = Math.min(index.value, rest.length - 1)
  pictureView.value = { ...view, items: rest, index: index.value }
}
function png(): Promise<Blob> {
  if (!img.value || !ready.value || w.value * h.value > 40000000) throw new Error('图片过大，请下载原文件')
  if (source.value.startsWith('data:image/png;base64,')) {
    return Promise.resolve(
      new Blob([Uint8Array.from(atob(onlyBase64(source.value)), (c) => c.charCodeAt(0))], { type: 'image/png' })
    )
  }
  const canvas = document.createElement('canvas')
  canvas.width = w.value
  canvas.height = h.value
  const ctx = canvas.getContext('2d')
  if (!ctx) throw new Error('无法读取图片')
  ctx.drawImage(img.value, 0, 0)
  return new Promise((resolve, reject) =>
    canvas.toBlob((b) => (b ? resolve(b) : reject(new Error('无法读取图片'))), 'image/png')
  )
}
async function copyImage() {
  if (!ready.value || busy.value) return
  busy.value = true
  try {
    const contents = png()
    if (navigator.clipboard?.write && typeof ClipboardItem !== 'undefined') {
      try {
        await navigator.clipboard.write([new ClipboardItem({ 'image/png': contents })])
      } catch (e) {
        if (!window.go?.main.App.CopyPNG) throw e
        await window.go.main.App.CopyPNG(onlyBase64(await dataURL(await contents)))
      }
    } else if (window.go?.main.App.CopyPNG)
      await window.go.main.App.CopyPNG(onlyBase64(await dataURL(await contents)))
    else {
      await contents
      throw new Error('当前浏览器无法复制图片，请使用下载')
    }
    note.value = label('已复制图片')
  } catch (e) {
    note.value = String(e)
  } finally {
    busy.value = false
  }
}
function fileName(item: Picture) {
  const name = item.name
    .split(/[\\/]/)
    .at(-1)
    ?.replace(/[\x00-\x1f:*?"<>|]/g, '_')
    .slice(0, 150)
  return name || 'image'
}
async function save() {
  const item = current.value
  if (!item || busy.value) return
  busy.value = true
  try {
    if (item.path) {
      await download(item.path, fileName(item))
      return
    }
    const name = fileName(item).replace(/\.(jpg|jpeg|webp|png|gif|avif|bmp)$/i, '') + '.png'
    if (await desktop().SavePNG(name, onlyBase64(await dataURL(await png())))) note.value = label('图片已保存')
  } catch (e) {
    note.value = String(e)
  } finally {
    busy.value = false
  }
}
function key(e: KeyboardEvent) {
  if (e.metaKey || e.ctrlKey) {
    if (e.key === 'c') void copyImage()
    else if (e.key === 's') void save()
    else return
  } else if (e.key === 'ArrowLeft') next(-1)
  else if (e.key === 'ArrowRight') next(1)
  else if (e.key === '+' || e.key === '=') scale(zoom.value * 1.3)
  else if (e.key === '-') scale(zoom.value / 1.3)
  else if (e.key === '0') fit()
  else return
  e.preventDefault()
  e.stopPropagation()
}
</script>
<template>
  <Teleport to="body">
    <dialog
      ref="viewer"
      class="photo-viewer"
      aria-label="查看图片"
      @cancel.prevent="close"
      @keydown="key"
      @click.self="close"
    >
      <header>
        <div class="name">
          <strong>{{ title }}</strong>
          <small v-if="ready">{{ w }} × {{ h }}</small>
        </div>
        <button title="返回图片位置" @click="origin"><LocateFixed :size="19" /></button>
        <button v-if="current?.draft" title="从消息中移除" :disabled="busy" @click="remove">
          <Trash2 :size="19" />
        </button>
        <button title="复制图片" :disabled="!ready || busy" @click="copyImage"><Copy :size="19" /></button>
        <button title="下载图片" :disabled="busy || (!ready && !current?.path)" @click="save">
          <Download :size="19" />
        </button>
        <button title="关闭" @click="close"><X :size="20" /></button>
      </header>
      <div
        ref="stage"
        class="photo-stage"
        :class="{ pan: zoom > minScale() }"
        @wheel.prevent="scale(zoom * (($event.deltaY || 0) > 0 ? 1 / 1.18 : 1.18), $event.clientX, $event.clientY)"
        @pointerdown="down"
        @pointermove="drag"
        @lostpointercapture="pointers.delete($event.pointerId)"
        @pointercancel="pointers.delete($event.pointerId)"
        @dblclick="zoom > minScale() ? fit() : scale(Math.max(1, zoom * 2), $event.clientX, $event.clientY)"
      >
        <img
          ref="img"
          v-if="source"
          draggable="false"
          :src="source"
          :key="index"
          :style="imageStyle"
          :alt="title"
          @load="dimensions"
          @error="error = label('图片加载失败')"
        />
        <span v-if="error" role="alert">{{ error }}</span>
        <span v-else-if="!ready">正在读取…</span>
      </div>
      <footer>
        <span v-if="note" class="result" role="status">{{ note }}</span>
        <template v-if="count > 1">
          <button title="上一张" :disabled="busy" @click="next(-1)"><ChevronLeft :size="18" /></button>
          <span>{{ index + 1 }} / {{ count }}</span>
          <button title="下一张" :disabled="busy" @click="next(1)"><ChevronRight :size="18" /></button>
        </template>
        <button title="缩小" :disabled="!ready || zoom <= minScale()" @click="scale(zoom / 1.3)">
          <ZoomOut :size="18" />
        </button>
        <button title="原始尺寸" :disabled="!ready" @click="scale(1)">{{ Math.round(zoom * 100) }}%</button>
        <button title="放大" :disabled="!ready || zoom >= 12" @click="scale(zoom * 1.3)">
          <ZoomIn :size="18" />
        </button>
        <button title="适应窗口" :disabled="!ready" @click="fit"><Focus :size="18" /></button>
      </footer>
    </dialog>
  </Teleport>
</template>
<style scoped>
.photo-viewer[open] {
  position: fixed;
  inset: 0;
  display: grid;
  grid-template-rows: auto minmax(0, 1fr) auto;
  width: 100%;
  height: 100%;
  max-width: none;
  max-height: none;
  overflow: hidden;
  background: #111618f5;
  color: #f4f6f7;
  margin: 0;
  padding: 0;
  border: 0;
  border-radius: 0;
  user-select: none;
}
.photo-viewer::backdrop {
  background: #090f12ee;
}
header,
footer {
  display: flex;
  align-items: center;
  gap: 5px;
  padding: 12px 20px;
}
header {
  border-bottom: 1px solid #ffffff16;
}
.name {
  display: grid;
  flex: 1;
  min-width: 0;
  gap: 3px;
}
.name strong,
.result {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.name small {
  color: #b2bfca;
}
footer {
  justify-content: center;
  position: relative;
  font-variant-numeric: tabular-nums;
  flex-wrap: wrap;
}
.result {
  position: absolute;
  bottom: 100%;
  max-width: 88vw;
  padding: 7px 16px;
  border-radius: 12px;
  background: #33434c;
  text-align: center;
}
.photo-stage {
  overflow: hidden;
  position: relative;
  display: grid;
  place-items: center;
  touch-action: none;
  cursor: zoom-in;
}
.photo-stage.pan {
  cursor: grab;
}
.photo-stage.pan:active {
  cursor: grabbing;
}
.photo-stage img {
  display: block;
  max-width: none;
  max-height: none;
  position: absolute;
  top: 50%;
  left: 50%;
  pointer-events: none;
  object-fit: contain;
}
button {
  background: transparent;
  color: inherit;
  min-width: 36px;
  min-height: 36px;
  border: 0;
  border-radius: 10px;
  font-size: 14px;
  padding: 6px 9px;
  display: grid;
  place-items: center;
}
button:enabled:hover,
button:focus-visible {
  background: #ffffff20;
  color: white;
}
button:disabled {
  opacity: 0.4;
}
@media (max-width: 640px) {
  header,
  footer {
    padding: 9px 10px;
    gap: 2px;
  }
}
</style>
