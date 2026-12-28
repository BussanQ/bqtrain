<script setup lang="ts">
import { reactive, ref, computed, watch, onBeforeUnmount, onDeactivated, onMounted } from 'vue'
import type { MediaRecord } from './media'
import { Scan, Maximize2, Square, WandSparkles, Undo2, LoaderCircle } from 'lucide-vue-next'
import { api, confirmAction, notify } from '../api'
import { bytes, modelKey, modelRequestID, newID, humanError } from './protocol'
import { useModels } from './models'
import Dialog from './Dialog.vue'
import MaskEditor from './MaskEditor.vue'
const props = defineProps<{
  kind: 'video' | 'image'
  prompt: string
  image: string
  mask: string
  refs: string[]
}>()
const emit = defineEmits<{
  mask: [value: string]
  prompt: [value: string]
  choose: []
  enlarged: [value: MediaRecord]
  available: [models: Item[]]
  segments: [models: Item[]]
}>()
type Tool = 'segment' | 'prompt-upsampler' | 'upscale'
type Item = { id: string; name: string; repo: string; downloaded: boolean }
type Status = {
  items: Item[]
  busy: boolean
  operation: string
  token: string
  warming: string
  ready: boolean
  progress?: { expected_bytes: number; downloaded_bytes: number }
}
const open = ref<Tool>()
const managing = ref(false)
const enlarge = computed(() => open.value === 'upscale')
const factor = ref(2)
const segment = computed(() => open.value === 'segment')
const base = computed(() => '/api/inference/images/' + open.value)
const status = ref<Status>()
const choice = ref(''),
  useDedicated = ref(false),
  boxes = ref(false),
  includeRefs = ref(false)
const models = reactive(useModels())
const selection = ref('')
const selected = computed(() => models.choices.find((i) => modelKey(i) === selection.value))
const item = computed(() => status.value?.items.find((i) => i.id === choice.value))
const source = computed(() => [props.image, ...props.refs].filter(Boolean).slice(0, 4))
const concept = ref(''),
  threshold = ref(0.35),
  inverted = ref(false),
  mask = ref(''),
  details = ref('')
const generated = ref(''),
  original = ref(''),
  undo = ref<{ before: string; after: string }>()
const busy = ref(''),
  failure = ref('')
let controller: AbortController | undefined
let poll = 0,
  token = ''
let view = 0
function cancel() {
  if (!open.value) return
  if (token) void api(base.value + '/cancel', { token }).catch(() => {})
  controller?.abort()
}
function close() {
  view++
  if (busy.value) cancel()
  controller = undefined
  token = ''
  window.clearInterval(poll)
  busy.value = ''
  open.value = undefined
  status.value = undefined
  mask.value = ''
  generated.value = ''
  failure.value = ''
  details.value = ''
}
onBeforeUnmount(close)
onDeactivated(close)
onMounted(async () => {
  if (props.kind === 'image') {
    await Promise.allSettled(
      ['segment', 'upscale'].map(async (tool) => {
        const info = await api<Status>('/api/inference/images/' + tool + '/status')
        if (tool === 'upscale')
          emit(
            'available',
            info.items.filter((i) => i.downloaded)
          )
        else
          emit(
            'segments',
            info.items.filter((i) => i.downloaded)
          )
      })
    )
  }
})
watch(
  () => props.image,
  () => {
    if (segment.value || enlarge.value) close()
  }
)
async function refresh() {
  const session = view
  if (!open.value) return
  const result = await api<Status>(base.value + '/status')
  if (view === session) {
    status.value = result
    if (enlarge.value)
      emit(
        'available',
        result.items.filter((i) => i.downloaded)
      )
    if (segment.value)
      emit(
        'segments',
        result.items.filter((i) => i.downloaded)
      )
  }
}
async function show(tool: Tool, manage = false) {
  managing.value = manage
  if (tool !== 'prompt-upsampler' && !props.image && !manage) {
    emit('choose')
    return
  }
  const session = ++view
  open.value = tool
  original.value = props.prompt
  mask.value = props.mask
  concept.value = ''
  inverted.value = false
  includeRefs.value = false
  boxes.value = false
  choice.value = ''
  try {
    if (tool === 'prompt-upsampler') await models.refresh()
    if (session !== view) return
    const active = models.local.find((m) => m.loaded)
    selection.value = active ? modelKey(active) : ''
    useDedicated.value = tool !== 'prompt-upsampler' || !active
    await refresh()
    if (session !== view) return
    choice.value =
      tool === 'upscale'
        ? 'lanczos'
        : status.value?.warming ||
          status.value?.items.find((i) => i.downloaded)?.id ||
          status.value?.items[0]?.id ||
          ''
  } catch (e) {
    if (session === view) failure.value = humanError(e)
  }
}
async function task(kind: string, action: (signal: AbortSignal) => Promise<void>) {
  if (busy.value) return
  failure.value = ''
  busy.value = kind
  token = newID()
  const session = view
  const ctrl = new AbortController()
  controller = ctrl
  poll = window.setInterval(() => void refresh().catch(() => {}), 1300)
  try {
    await action(ctrl.signal)
  } catch (e) {
    if (!ctrl.signal.aborted && session === view) failure.value = humanError(e)
  } finally {
    if (session === view) {
      clearInterval(poll)
      busy.value = ''
      token = ''
      void refresh().catch(() => {})
    }
  }
}
function prepare(action: 'warm' | 'release' | 'download') {
  void task({ warm: '正在预热', release: '正在释放', download: '检查下载文件' }[action], async (signal) => {
    const id = choice.value
    let opts: Record<string, unknown> = {}
    if (action === 'download') {
      const plan = await api<{ bytes: number; files: string[]; revision: string; repo: string; source: string }>(
        base.value + '/plan',
        { id, token },
        'POST',
        undefined,
        signal
      )
      if (
        signal.aborted ||
        !(await confirmAction(
          '将从 ' +
            plan.source +
            ' 下载 ' +
            plan.repo +
            '（' +
            plan.revision.slice(0, 10) +
            '），共 ' +
            bytes(plan.bytes) +
            '。\n' +
            plan.files.join('、') +
            '\n继续？'
        )) ||
        signal.aborted
      )
        return
      busy.value = '下载中'
      opts = { ...plan, confirmed: true }
    }
    await api(base.value + '/' + action, { ...opts, id, token }, 'POST', undefined, signal)
    if (!signal.aborted)
      notify(action === 'download' ? '辅助模型已下载' : action === 'warm' ? '已完成预热' : '已释放模型')
  })
}
function upscale() {
  void task('正在放大', async (signal) => {
    const record = await api<MediaRecord>(
      base.value,
      { id: choice.value, scale: factor.value, token, image: props.image },
      'POST',
      undefined,
      signal
    )
    if (!signal.aborted) {
      emit('enlarged', record)
      busy.value = ''
      close()
      notify('已放大并保存到图库')
    }
  })
}
function detect() {
  void task('识别中', async (signal) => {
    const result = await api<{ mask: string; coverage: number }>(
      base.value,
      {
        token,
        id: choice.value,
        prompt: concept.value,
        threshold: threshold.value,
        invert: inverted.value,
        image: props.image,
      },
      'POST',
      undefined,
      signal
    )
    if (signal.aborted) return
    mask.value = result.mask
    details.value =
      result.coverage > 0
        ? '选区覆盖 ' + (result.coverage * 100).toFixed(1) + '%'
        : '没有识别到选区，请降低阈值或修改描述。'
  })
}
function enhance() {
  void task('正在增强', async (signal) => {
    const data: Record<string, unknown> = {
      id: choice.value,
      token,
      prompt: original.value,
      target: props.kind,
      boxes: boxes.value,
    }
    if (includeRefs.value) data.reference_images = source.value
    if (!useDedicated.value) {
      const target = selected.value
      if (!target) return
      if (!target.provider && !models.loaded(target) && !(await models.load(target))) return
      if (signal.aborted) return
      if (
        target.provider &&
        !(await confirmAction(
          '允许把提示词' +
            (includeRefs.value ? '和 ' + source.value.length + ' 张参考图' : '') +
            '发送到「' +
            target.provider.display_name +
            '」？'
        ))
      )
        return
      Object.assign(data, {
        model: modelRequestID(target),
        provider: target.provider?.id,
        version: target.provider?.updated_at,
        share: !!target.provider,
      })
    }
    if (signal.aborted) return
    const result = await api<{ enhanced_prompt: string }>(base.value + '/preview', data, 'POST', undefined, signal)
    if (!signal.aborted) generated.value = result.enhanced_prompt
  })
}
defineExpose({ manage: () => show('segment', true) })
function apply() {
  if (!generated.value.trim()) return
  undo.value = { before: props.prompt, after: generated.value }
  emit('prompt', generated.value)
  close()
}
</script>
<template>
  <div class="button-row assist-bar">
    <button type="button" class="secondary" :disabled="!prompt.trim()" @click="show('prompt-upsampler')">
      <WandSparkles :size="14" />
      增强提示词
    </button>
    <button
      type="button"
      v-if="undo && prompt === undo.after"
      class="icon"
      title="撤销增强"
      @click="
        () => {
          if (!undo || prompt !== undo.after) return
          emit('prompt', undo.before)
          undo = undefined
        }
      "
    >
      <Undo2 :size="15" />
    </button>
    <button type="button" v-if="kind === 'image'" class="secondary" @click="show('segment')">
      <Scan :size="14" />
      {{ image ? '选区与蒙版' : '添加原图' }}
    </button>
    <button type="button" v-if="kind === 'image' && image" class="secondary" @click="show('upscale')">
      <Maximize2 :size="14" />
      放大原图
    </button>
  </div>
  <Dialog
    v-if="open"
    :title="managing ? '选区模型' : enlarge ? '放大原图' : segment ? '选区与蒙版' : '增强提示词'"
    :width="670"
    @close="close"
  >
    <div class="stack controls-helper">
      <div v-if="!segment && !enlarge" class="row">
        <label class="row">
          <input v-model="useDedicated" type="checkbox" :disabled="!!busy" />
          专用 FLUX.3 模型
        </label>
        <select v-if="!useDedicated" v-model="selection" aria-label="增强模型" :disabled="!!busy">
          <option value="">选择增强模型</option>
          <option v-for="m in models.choices" :key="modelKey(m)" :value="modelKey(m)">
            {{ m.provider?.display_name || '本机' }} · {{ m.name }}
          </option>
        </select>
      </div>
      <div v-if="useDedicated" class="stack">
        <div class="row wrap">
          <select v-model="choice" aria-label="辅助模型" :disabled="!!busy">
            <option v-if="enlarge" value="lanczos">Lanczos · 无需下载</option>
            <option v-for="opt of status?.items" :key="opt.id" :value="opt.id">
              {{ opt.name }}{{ opt.downloaded ? ' · 已下载' : '' }}
            </option>
          </select>
          <button
            v-if="item && !item.downloaded"
            class="secondary"
            :disabled="!!busy"
            @click="prepare('download')"
          >
            检查并下载
          </button>
          <button
            v-else-if="!enlarge && item && (!status?.ready || status.warming !== choice)"
            class="secondary"
            :disabled="!!busy"
            @click="prepare('warm')"
          >
            预热模型
          </button>
          <button v-if="status?.ready" :disabled="!!busy" @click="prepare('release')">释放模型</button>
        </div>
        <small v-if="enlarge">
          {{ item?.repo || 'Lanczos' }} · 本机放大，原图保留。可在生成时将已下载的模型用于高分辨率修复。
        </small>
        <small v-else>
          {{ item?.repo }} ·
          {{
            segment
              ? '本机 CPU 识别，空闲五分钟后自动释放。无需模型也可手绘。'
              : '需要 llama.cpp，按独立模型加载。'
          }}
        </small>
      </div>
      <template v-if="managing"><small>完成下载后即可在生成图片时启用局部修复。</small></template>
      <template v-else-if="enlarge">
        <div class="row">
          <label class="row">
            放大倍数
            <input type="number" min="1" max="4" step=".05" v-model.number="factor" />
          </label>
          <button
            class="primary"
            :disabled="!!busy || !image || !factor || (choice !== 'lanczos' && !item?.downloaded)"
            @click="upscale"
          >
            放大并保存
          </button>
        </div>
        <img :src="image" alt="原图" style="max-width: 100%; max-height: 240px; object-fit: contain" />
      </template>
      <template v-else-if="segment">
        <label>
          文字选区
          <textarea
            v-model="concept"
            rows="2"
            placeholder="每行一个目标，例如 red car。以 - 开头可排除区域。"
            :disabled="!!busy"
          />
        </label>
        <div class="row wrap">
          <label class="row">
            阈值
            <input type="range" v-model.number="threshold" min=".01" max=".99" step=".01" />
            {{ threshold }}
          </label>
          <label class="row">
            <input type="checkbox" v-model="inverted" />
            反选
          </label>
          <button class="secondary" :disabled="!!busy || !item?.downloaded || !concept.trim()" @click="detect">
            识别选区
          </button>
          <small>{{ details }}</small>
        </div>
      </template>
      <template v-else>
        <label>
          原始提示词
          <textarea v-model="original" rows="3" :disabled="!!busy" />
        </label>
        <div class="row wrap">
          <label v-if="source.length" class="row">
            <input type="checkbox" v-model="includeRefs" />
            附带 {{ source.length }} 张参考图
          </label>
          <label v-if="useDedicated" class="row">
            <input type="checkbox" v-model="boxes" />
            生成布局框
          </label>
          <button
            class="secondary"
            :disabled="
              !!busy ||
              !original.trim() ||
              (useDedicated ? !status?.ready || status.warming !== choice : !selected)
            "
            @click="enhance"
          >
            生成预览
          </button>
        </div>
        <label v-if="generated">
          增强结果
          <textarea v-model="generated" rows="7" />
        </label>
      </template>
      <div v-if="failure" class="failure">{{ failure }}</div>
      <div class="row" v-if="busy">
        <LoaderCircle :size="16" class="spin" />
        {{ busy }}
        <span v-if="status?.progress">
          {{ bytes(status.progress.downloaded_bytes) }} / {{ bytes(status.progress.expected_bytes) }}
        </span>
        <button @click="cancel">
          <Square :size="13" />
          取消
        </button>
      </div>
      <MaskEditor
        v-if="segment && !managing"
        :source="image"
        :mask="mask"
        @apply="
          (value) => {
            emit('mask', value)
            close()
          }
        "
      />
    </div>
    <template #footer v-if="!segment && !enlarge">
      <button @click="close">取消</button>
      <button class="primary" :disabled="!generated.trim() || !!busy" @click="apply">使用增强结果</button>
    </template>
  </Dialog>
</template>
<style scoped>
.controls-helper {
  font-size: 13px;
}
.controls-helper small {
  color: var(--muted);
  overflow-wrap: anywhere;
}
.controls-helper select {
  min-width: 0;
  flex: 1;
  max-width: 100%;
}
.controls-helper .wrap,
.assist-bar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.controls-helper textarea {
  display: block;
  width: 100%;
  margin-top: 5px;
  resize: vertical;
}
</style>
