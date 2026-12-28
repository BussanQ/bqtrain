<script setup lang="ts">
import { browserMode } from '../web'
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { ArrowDownToLine, FolderOpen, LoaderCircle, AlertCircle } from 'lucide-vue-next'
import { api, pick, notify, engine } from '../api'
import {
  errorText,
  size,
  query,
  type DownloadInput,
  type Kind,
  type TransferMode,
  type TransferOptions,
} from './catalog'
import CatalogDialog from './CatalogDialog.vue'
import FolderBrowser from './FolderBrowser.vue'
import type { Transfers } from './transfers'

const props = defineProps<{ kind: Kind; input: DownloadInput; bytes?: number; queue: Transfers }>()
const emit = defineEmits<{ close: []; started: [] }>()
const mode = ref<TransferMode>('auto')
const current = ref<TransferOptions>()
const folder = ref('')
const override = ref('')
const ready = ref(false)
const browse = ref(false)
const optionsError = ref('')
const partial = ref<{ has_partial: boolean; last_transport?: string; resumable: boolean }>()
const isModel = computed(() => props.kind === 'models')
const isBusy = computed(() => props.queue.busy.value)
const updating = computed(() => !!props.input.update_cache_path)
async function choose() {
  if (!browserMode && engine.value?.platform === 'windows') {
    browse.value = true
    return
  }
  try {
    const next = await pick('directory', '选择模型保存目录')
    if (next) {
      override.value = next
      void prepare()
    }
  } catch (e) {
    notify(errorText(e), 'error')
  }
}
const plan = ref<{ expected_bytes: number; file_count: number; hub_source: string; revision: string }>()
const planning = ref(false)
const planError = ref('')
let request: AbortController | undefined
const amount = computed(() => plan.value?.expected_bytes ?? props.bytes)
async function prepare() {
  request?.abort()
  const controller = (request = new AbortController())
  plan.value = undefined
  planError.value = ''
  partial.value = undefined
  const { repo_id, gguf_variant, update_cache_path, engram_precision, hub_source, revision } = props.input
  const base = isModel.value ? '/api/hub' : '/api/hub/datasets'
  const native = !!current.value?.native_models
  planning.value = native
  const params = query({
    repo_id,
    gguf_variant,
    update_cache_path,
    ...(native ? { plan: true, engram_precision, hub_source, revision, download_dir: override.value } : {}),
  })
  try {
    const result = await api(base + '/transport-status?' + params, undefined, 'GET', undefined, controller.signal)
    if (controller.signal.aborted) return
    partial.value = result
    if (native) plan.value = result
  } catch (e) {
    if (native && !controller.signal.aborted) planError.value = errorText(e)
  } finally {
    if (!controller.signal.aborted) planning.value = false
  }
}
onBeforeUnmount(() => request?.abort())
onMounted(async () => {
  if (isModel.value)
    void api<{ path: string }>('/api/hub/models-folder')
      .then((data) => (folder.value = data.path))
      .catch(() => {})
  try {
    current.value = await api<TransferOptions>('/api/settings/download-transport')
    mode.value = current.value.mode === 'xet' && !current.value.xet_available ? 'auto' : current.value.mode
  } catch (e) {
    optionsError.value = errorText(e)
  }
  void prepare()
  ready.value = true
})
async function start() {
  if (planning.value || planError.value || isBusy.value) return
  const input: DownloadInput = { ...props.input, transport_mode: mode.value }
  if (plan.value) {
    input.hub_source = plan.value.hub_source
    input.revision = plan.value.revision
  }
  if (override.value && !updating.value) input.download_dir = override.value
  if (await props.queue.start(input, amount.value)) emit('started')
}
</script>
<template>
  <CatalogDialog
    :title="updating ? '更新模型' : isModel ? '下载模型' : '下载数据集'"
    :width="540"
    :locked="isBusy"
    @close="emit('close')"
  >
    <div class="stack">
      <div class="row">
        <span class="mark"><ArrowDownToLine :size="18" /></span>
        <div class="push">
          <h3 class="truncate" :title="input.repo_id">{{ input.repo_id }}</h3>
          <div class="meta">
            <span v-if="input.gguf_variant">{{ input.gguf_variant }}</span>
            <span v-if="input.engram_precision">Engram {{ input.engram_precision }}</span>
            <span v-if="plan">
              {{ plan.hub_source === 'modelscope' ? 'ModelScope' : 'Hugging Face' }} · {{ plan.file_count }} 个文件
            </span>
            <span>{{ planning ? '正在核对文件清单…' : amount ? size(amount) : '大小待确认' }}</span>
          </div>
        </div>
      </div>
      <div v-if="optionsError" class="error-box">
        <AlertCircle :size="15" />
        {{ optionsError }}
      </div>
      <div v-if="planError" class="error-box">
        <AlertCircle :size="15" />
        <span class="push">{{ planError }}</span>
        <button class="link" @click="prepare">重试</button>
      </div>
      <div v-if="partial?.has_partial && (!override || plan)" class="note">
        检测到未完成的 {{ partial.last_transport?.toUpperCase() }} 文件。{{
          partial.resumable ? '沿用原传输方式可续传。' : '此传输可能需要重新下载部分文件。'
        }}
      </div>
      <label class="field">
        传输方式
        <select v-model="mode" :disabled="!ready || isBusy">
          <option value="auto">
            自动{{ current?.auto_resolves_to ? '（' + current.auto_resolves_to.toUpperCase() + '）' : '' }}
          </option>
          <option value="http">HTTP</option>
          <option value="xet" :disabled="!current?.xet_available">Xet</option>
        </select>
      </label>
      <p v-if="current?.native_models" class="hint">
        {{ current.xet_unavailable_reason }}
      </p>
      <div v-if="isModel" class="field">
        <div class="row">
          保存位置
          <span class="push" />
          <button
            v-if="override"
            class="link"
            @click="
              () => {
                override = ''
                prepare()
              }
            "
          >
            恢复默认
          </button>
          <button v-if="!updating" class="link" @click="choose">
            <FolderOpen :size="14" />
            选择目录
          </button>
        </div>
        <div class="path">
          {{ override ? override + '/hub/' : input.update_cache_path || folder || '默认缓存目录' }}
        </div>
        <span v-if="override" class="hint">此位置也会加入自定义扫描目录。</span>
      </div>
      <FolderBrowser
        v-if="browse"
        :initial="override || folder"
        create
        @close="browse = false"
        @select="
          ($event) => {
            override = $event
            prepare()
            browse = false
          }
        "
      />
      <p class="hint">开始下载前，请确认已阅读仓库的使用条款，且本机有足够的可用空间。</p>
    </div>
    <template #footer>
      <button :disabled="isBusy" @click="emit('close')">取消</button>
      <button class="primary" :disabled="!ready || isBusy || browse || planning || !!planError" @click="start">
        <LoaderCircle v-if="isBusy" :size="15" class="spin" />
        <ArrowDownToLine v-else :size="15" />
        {{ updating ? '确认更新' : '开始下载' }}
      </button>
    </template>
  </CatalogDialog>
</template>
