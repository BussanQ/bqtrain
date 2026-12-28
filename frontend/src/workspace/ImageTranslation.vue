<script setup lang="ts">
import { ref, watch } from 'vue'
import { alertError, desktop, notify } from '../api'
type Box = { text: string; x: number; y: number; w: number; h: number; confidence: number }
const props = defineProps<{ url: string; lines: Box[]; result: string }>()
const canvas = ref<HTMLCanvasElement>()
const show = ref(true),
  foreground = ref('#101820'),
  background = ref('#ffffff'),
  opacity = ref(0.93)
const issue = ref('')
let rev = 0
watch(
  () => [canvas.value, props.url, props.result, show.value, foreground.value, background.value, opacity.value],
  draw,
  { flush: 'post' }
)
async function draw() {
  const c = canvas.value
  if (!c) return
  const current = ++rev
  const image = new Image()
  image.src = props.url
  try {
    await image.decode()
  } catch {
    return
  }
  if (current !== rev) return
  const scale = Math.min(1, 5500 / Math.max(image.width, image.height))
  c.width = Math.round(image.width * scale)
  c.height = Math.round(image.height * scale)
  const ctx = c.getContext('2d')
  if (!ctx) return
  ctx.drawImage(image, 0, 0, c.width, c.height)
  const rows = props.result.trim().split(/\r?\n/)
  issue.value =
    props.result && rows.length !== props.lines.length ? '译文行数与识别框不一致，请检查后再导出。' : ''
  if (!show.value || !props.result || issue.value) return
  ctx.textBaseline = 'middle'
  for (const [index, line] of props.lines.entries()) {
    const text = rows[index].trim()
    const x = Math.floor(line.x * c.width),
      y = Math.floor(line.y * c.height),
      w = Math.ceil(line.w * c.width),
      h = Math.ceil(line.h * c.height)
    if (!text || !w || !h) continue
    const pad = Math.max(1, h * 0.08)
    ctx.globalAlpha = opacity.value
    ctx.fillStyle = background.value
    ctx.fillRect(x - pad, y - pad, w + pad * 2, h + pad * 2)
    ctx.globalAlpha = 1
    ctx.fillStyle = foreground.value
    ctx.font = '500 ' + Math.max(5, Math.floor(h * 0.86)) + 'px system-ui, sans-serif'
    ctx.fillText(text, x, y + h * 0.5, w)
  }
}
async function save() {
  if (!canvas.value || issue.value) return
  try {
    const raw = canvas.value.toDataURL('image/png').split(',')[1]
    if (!raw) throw new Error('当前图片超过系统画布限制')
    if (await desktop().SavePNG('翻译.png', raw)) notify('图片已保存')
  } catch (e) {
    alertError(e)
  }
}
</script>
<template>
  <div class="panel stack">
    <div class="tools">
      <label class="check">
        <input v-model="show" type="checkbox" />
        显示叠加译文
      </label>
      <label class="row">
        字色
        <input type="color" v-model="foreground" />
      </label>
      <label class="row">
        底色
        <input type="color" v-model="background" />
      </label>
      <label class="row">
        底色透明度
        <input type="range" min="0" max="1" step=".05" v-model.number="opacity" />
      </label>
      <span class="fill" />
      <button class="secondary" @click="save" :disabled="!!issue || !show || !result">保存译文图片</button>
    </div>
    <p class="hint">已识别 {{ lines.length }} 行。按行编辑译文可调整叠加内容，保存时最长边不超过 5500 像素。</p>
    <p v-if="issue" class="failure">{{ issue }}</p>
    <canvas ref="canvas" aria-label="翻译图片预览"></canvas>
  </div>
</template>
<style scoped>
canvas {
  align-self: center;
  max-width: 100%;
  max-height: 55vh;
  object-fit: contain;
}
input[type='color'] {
  padding: 0;
  width: 27px;
  height: 27px;
}
input[type='range'] {
  max-width: 130px;
}
</style>
