<script setup lang="ts">
import { label as translateUI } from '../words'
import { ref, shallowRef, computed, watch, onActivated, onDeactivated, onBeforeUnmount } from 'vue'
import { CheckCheck, ChevronLeft, Cpu, Info, LoaderCircle, Play, RotateCcw, Save, X } from 'lucide-vue-next'
import { api, confirmAction, engine, notify, route, pick, alertError } from '../api'
import { nativeInference, resolveEngine, type EngineChoice } from './engineChoice'
import { errorText, query, size } from './catalog'
import { draftNotice, previewSplash, type SplashPreview } from './splash'
import {
  inventory,
  ensureRuntime,
  engineNames,
  managedNames,
  systemEngines,
  managedPath,
  type ManagedJob,
  type EngineInventory,
  type NPUModel,
} from './managed'
import { launchBody, readLaunch, memoryQuote, storedPreferences, adapterRows, changeAdapter } from './launch'
import CatalogDialog from './CatalogDialog.vue'
import LaunchProfiles from './LaunchProfiles.vue'
import LaunchTransfer from './LaunchTransfer.vue'
import LaunchDevices from './LaunchDevices.vue'
import { canManageHost } from '../api'
import RemoteCode from '../training/RemoteCode.vue'
import '../training/training.css'

interface MemoryQuote {
  available: boolean
  reason?: string
  mlx_offload_bytes?: number
  mlx_scratch_bytes?: number
  weights_bytes: number
  kv_bytes: number
  compute_bytes: number
  total_bytes: number
  gpu_bytes: number
  n_ctx: number
  kv_estimable: boolean
  drafter_kv_unsized?: boolean
  adapters_unsized?: boolean
  context_is_pinned: boolean
}
interface Validation {
  warning?: string
  local_path?: string
  fraction?: number
  tool_parser?: string
  context_estimated?: boolean
  valid: boolean
  message: string
  is_vision?: boolean
  is_lora?: boolean
  context_length?: number
  requires_trust_remote_code?: boolean
  requires_security_review?: boolean
}
interface Progress {
  phase?: string
  fraction: number
  file?: string
  warning?: string
  bytes_loaded: number
  bytes_total: number
}
const props = defineProps<{
  name: string
  model: string
  variant?: string
  engram?: string
  isGGUF?: boolean
  format?: string
  isLora?: boolean
  remote?: boolean
  localPath?: string
  npu?: NPUModel
  vision?: boolean
  quantized?: boolean
}>()
const emit = defineEmits<{ close: []; loaded: []; changed: [] }>()
const extra = ref<EngineInventory>()
const installing = ref<ManagedJob>()
async function cancelInstall() {
  if (!installing.value) return
  try {
    await api(managedPath, { action: 'cancel', id: installing.value.id })
  } catch (e) {
    notify(errorText(e), 'error')
  }
}
const profileRevision = ref(0)
function profileOptions() {
  if (!form.value?.reportValidity()) throw new Error('请检查参数。')
  return {
    ...settingsBody(),
    engine: prefs.value.engine,
    engram_precision: splash.value ? undefined : props.engram,
  }
}
function chooseProfile(item: Record<string, unknown>) {
  prefs.value = readLaunch(Object.keys(item).length ? item : saved.value)
  fingerprint.value = ''
}
const saved = ref<Record<string, unknown>>({})
const savedKey = ref('')
const prefs = ref(readLaunch())
const fingerprint = ref('')
const adapters = ref<{ repo_id: string; filename: string; path: string }[]>()
const reviewing = computed(
  () => !!checked.value?.requires_trust_remote_code || !!checked.value?.requires_security_review
)
async function readAdapters() {
  return run('adapters', async () => {
    const result = await api<{ adapters: { repo_id: string; filename: string; path: string }[] }>(
      '/api/hub/cached-lora-adapters'
    )
    adapters.value = result.adapters.filter((a) => a.path && !a.path.includes('\n'))
    if (!adapters.value.length) notify('尚未找到本地 GGUF 适配器。', 'info')
  })
}
const adapterInput = ref('')
const selectedAdapters = computed(() => adapterRows(prefs.value.llama_extra_args).rows)
async function pickAdapter() {
  try {
    const value = await pick('file', '选择 GGUF LoRA 适配器')
    if (value) insertAdapter(value)
  } catch (e) {
    alertError(e)
  }
}
function insertAdapter(path: string) {
  path = path.trim()
  if (!path.toLowerCase().endsWith('.gguf') || /[\r\n,]/.test(path))
    return notify('请选择本机 GGUF 文件，路径不能包含逗号或换行。', 'info')
  adapterInput.value = ''
  const args = prefs.value.llama_extra_args.trim()
  if (args.split('\n').includes(path)) return
  prefs.value.llama_extra_args = [args, '--lora', path].filter(Boolean).join('\n')
}
const prefsReady = ref(false)
const alongside = ref(false)
const reload = ref(false)
const quote = ref<MemoryQuote>()
const checked = ref<Validation>()
const progress = ref<Progress>()
const loadingId = ref('')
const cancelling = ref(false)
const busy = ref('')
const error = ref('')
const settingWarning = ref('')
const form = ref<HTMLFormElement>()
const lock = computed(() => !!busy.value)
const overrideKey = computed(() => props.model + (props.variant ? ':' + props.variant : ''))
const overrideURL = '/api/settings/openai-auto-switch/overrides'
const phaseLabel: Record<string, string> = {
  fit: '分配设备',
  mmap: '读取权重',
  downloading: '下载依赖项',
  ready: '准备完成',
  loading_weights: '加载权重',
}
const kvTypes = ['f16', 'bf16', 'q8_0', 'q4_0', 'q4_1', 'q5_0', 'q5_1', 'iq4_nl', 'f32']
const reason: Record<string, string> = {
  not_gguf: '引擎无法为此格式估算内存',
  not_downloaded: '权重尚未下载',
  unsupported_source: '当前来源不支持估算',
  unsizable: '缺少估算所需的权重信息',
}
let timer: number | undefined
let disposed = false
function resetEstimate() {
  quote.value = undefined
  checked.value = undefined
  error.value = ''
}
watch(prefs, resetEstimate, { deep: true })
async function readSaved() {
  const result = await api<{ resolved?: Record<string, unknown>; resolved_key?: string }>(
    overrideURL + '?' + query({ model_id: props.model, gguf_variant: props.variant })
  )
  saved.value = result.resolved || {}
  savedKey.value = result.resolved_key || ''
  prefs.value = readLaunch(saved.value)
  if (localOwner.value) {
    extra.value = await inventory().catch(() => undefined)
    automatic.value = await resolveEngine({
      engine: 'auto',
      model_path: props.model,
      gguf_variant: props.variant,
      is_lora: props.isLora,
      use_saved_settings: true,
      engram_precision: props.engram || undefined,
    })
    if (['llama_cpp', 'llama-server'].includes(prefs.value.engine)) prefs.value.engine = 'llama.cpp'
    if (prefs.value.engine === 'mlx') prefs.value.engine = 'mlx-lm'
    if (props.npu) {
      prefs.value.engine = props.npu.engine
      prefs.value.npu_family = props.npu.family
    }
  }
  settingWarning.value = ''
  prefsReady.value = true
  profileRevision.value++
}
async function run(label: string, fn: () => Promise<void>) {
  if (lock.value) return
  error.value = ''
  const signal = label === 'load' && (splash.value || managed.value) ? lifetime.value?.signal : undefined
  if (signal) pending = { model: props.model, base: engine.value?.base, engine: effective.value }
  busy.value = label
  try {
    await fn()
  } catch (e) {
    if (!signal?.aborted) error.value = errorText(e)
  } finally {
    if (signal && !signal.aborted) pending = undefined
    if (!signal?.aborted) busy.value = ''
  }
}
const localOwner = computed(nativeInference)
const automatic = ref<EngineChoice>()
const effective = computed(() =>
  localOwner.value && prefs.value.engine === 'auto' ? automatic.value?.engine || 'auto' : prefs.value.engine
)
const prefill = computed({
  get: () => (prefs.value.mlx_int8_prefill ? 'int8' : prefs.value.mlx_ane_prefill ? 'ane' : 'off'),
  set: (v: string) => {
    prefs.value.mlx_int8_prefill = v === 'int8'
    prefs.value.mlx_ane_prefill = v === 'ane'
  },
})
const featureNames: Record<string, string> = {
  mlx_ple_offload: 'PLE',
  mlx_expert_offload: 'MoE',
  mlx_int8_prefill: 'INT8',
  mlx_ane_prefill: 'ANE',
  mlx_fast_verify: '快速验证',
}
type FeatureReport = Record<string, { available: boolean; reason: string }>
const capabilities = ref<FeatureReport>()
const probeInput = computed(() => ({
  model_path: props.model,
  gguf_variant: props.variant,
  text_precision: prefs.value.text_precision,
  spec_draft_model: prefs.value.spec_draft_model,
  engine: effective.value,
}))
watch(probeInput, () => {
  capabilities.value = undefined
})
function checkAcceleration() {
  return run('mlx-check', async () => {
    const input = probeInput.value
    const report = await api<FeatureReport>('/api/inference/mlx-features', input)
    if (input === probeInput.value) capabilities.value = report
  })
}
const managed = computed(() => managedNames.includes(effective.value))
const distributed = computed(() => ['vllm', 'sglang'].includes(effective.value))
const eligible = computed(() =>
  (extra.value?.items || []).filter(
    (i) =>
      !i.reason &&
      systemEngines.includes(i.id) &&
      !props.isLora &&
      !props.remote &&
      (props.isGGUF
        ? i.id === 'strata'
        : props.format === 'exl3'
          ? i.id === 'exllamav3'
          : props.format === 'safetensors' && i.id !== 'strata')
  )
)
const runtimeItem = computed(() => extra.value?.items.find((i) => i.id === effective.value))
const textWorker = computed(
  () => localOwner.value && ['mlx-lm', 'mlx-vlm', 'transformers'].includes(effective.value)
)
const nativeGGUF = computed(() => localOwner.value && effective.value === 'llama.cpp')
const canSplash = computed(
  () =>
    localOwner.value &&
    !props.remote &&
    !props.isLora &&
    (props.isGGUF || props.format === 'mlx' || props.format === 'safetensors')
)
const splash = computed(() => localOwner.value && effective.value === 'splash')
const fallback = computed(
  () => localOwner.value && prefs.value.engine === 'auto' && automatic.value?.engine_reason
)
const preview = ref<SplashPreview>()
const previewError = ref('')
// KeepAlive hides the dialog without unmounting it. A returning page must
// never inherit a previous confirmation, preview or load continuation.
const lifetime = shallowRef<AbortController | undefined>(new AbortController())
let pending: { id?: string; model: string; base?: string; engine: string } | undefined
let active = true
function leaveSplash() {
  const load = pending
  pending = undefined
  if (load?.id && engine.value?.base === load.base && localOwner.value) {
    void api('/api/inference/unload', {
      model_path: load.model,
      cancel_load_request_id: load.id,
      engine: load.engine,
    }).catch(() => {}) // The aborted HTTP request may have already cancelled it.
  }
  lifetime.value?.abort()
  lifetime.value = undefined
  if (load) {
    clearTimeout(timer)
    loadingId.value = ''
    progress.value = undefined
    cancelling.value = false
    busy.value = ''
    installing.value = undefined
  }
}
function resumeSplash() {
  if (active && (route.page === 'models' || route.page === 'runtime') && localOwner.value)
    lifetime.value ??= new AbortController()
}
onDeactivated(() => {
  active = false
  leaveSplash()
})
onActivated(() => {
  active = true
  resumeSplash()
})
watch(
  [
    () => route.page,
    () => route.key,
    () => engine.value?.base,
    () => props.model,
    () => props.variant,
    localOwner,
  ],
  () => {
    leaveSplash()
    resumeSplash()
  },
  { flush: 'sync' }
)
watch(
  [lifetime, splash, () => props.model, () => props.variant, () => prefs.value.splash_draft],
  (_, __, cleanup) => {
    preview.value = undefined
    previewError.value = ''
    if (!splash.value || !lifetime.value) return
    const request = new AbortController()
    const timeout = window.setTimeout(async () => {
      try {
        const result = await previewSplash(withModel(), request.signal)
        if (!request.signal.aborted) preview.value = result
      } catch (e) {
        if (!request.signal.aborted) previewError.value = errorText(e)
      }
    }, 250)
    cleanup(() => {
      clearTimeout(timeout)
      request.abort()
    })
  },
  { flush: 'sync' }
)
const unsupportedFormat = computed(
  () => prefsReady.value && !textWorker.value && !nativeGGUF.value && !splash.value && !managed.value
)
watch(
  localOwner,
  async () => {
    prefsReady.value = false
    try {
      await readSaved()
    } catch (e) {
      settingWarning.value = translateUI('未读取到启动偏好，请重新打开加载设置。') + errorText(e)
    }
  },
  { immediate: true }
)
onBeforeUnmount(() => {
  disposed = true
  leaveSplash()
  clearTimeout(timer)
})
function settingsBody() {
  // Show and submit the effective engine’s fields, keeping the user’s
  // selection separate so saving a context length never pins a default.
  return launchBody(
    splash.value || managed.value ? { ...prefs.value, engine: effective.value } : prefs.value,
    effective.value
  )
}
function withModel() {
  const settings = settingsBody()
  return {
    ...settings,
    ...(textWorker.value && !splash.value
      ? { n_parallel: 1, cache_type_kv: undefined, gpu_memory_mode: 'auto', n_ubatch: undefined }
      : {}),
    engine: prefs.value.engine,
    expected_engine: localOwner.value ? effective.value : undefined,
    is_lora: !!props.isLora,
    model_path: props.model,
    gguf_variant: props.variant || undefined,
    engram_precision: splash.value ? undefined : props.engram || undefined,
  }
}
async function validateTemplate() {
  if (splash.value || managed.value) return
  const template = prefs.value.chat_template_override
  if (!template.trim()) return
  const valid = await api<{ valid: boolean; error?: string }>('/api/picker/validate-chat-template', { template })
  if (!valid.valid) throw new Error(valid.error || '对话模板无效。')
}
function getTemplate() {
  return run('template', async () => {
    if (prefs.value.chat_template_override && !(await confirmAction('覆盖当前模板编辑内容？'))) return
    const data = await api<{ chat_template?: string }>(
      '/api/picker/chat-template/' +
        encodeURIComponent(props.model) +
        '?' +
        query({ gguf_variant: props.variant, engine: localOwner.value ? prefs.value.engine : undefined })
    )
    if (!data.chat_template) throw new Error('模型没有可读取的默认模板。')
    prefs.value.chat_template_override = data.chat_template
  })
}
function validate() {
  if (!form.value?.reportValidity()) return
  return run('validate', async () => {
    resetEstimate()
    await validateTemplate()
    const body = withModel()
    checked.value = await api('/api/inference/validate', { ...body, include_context_length: true })
    if (!checked.value?.valid) throw new Error(checked.value?.message || '模型无法加载。')
    quote.value = await api('/api/inference/estimate-memory', memoryQuote(body))
  })
}
function save() {
  if (!form.value?.reportValidity()) return
  return run('save', async () => {
    await validateTemplate()
    const body = storedPreferences(
      { ...settingsBody(), engine: prefs.value.engine, engram_precision: splash.value ? undefined : props.engram },
      saved.value,
      overrideKey.value
    )
    await api(overrideURL, { ...body, always_use: true }, 'PUT')
    await readSaved()
    emit('changed')
    notify('已保存此模型的启动偏好。')
  })
}
function followGlobal() {
  return run('follow', async () => {
    await api(overrideURL, { ...saved.value, model_id: overrideKey.value, engine: 'auto', remove: false }, 'PUT')
    await readSaved()
    emit('changed')
    notify('此模型已跟随全局引擎，其他偏好保留。')
  })
}
function clear() {
  return run('clear', async () => {
    if (savedKey.value) {
      if (!(await confirmAction('删除 ' + savedKey.value + ' 的启动偏好并恢复默认值？'))) return
      await api(overrideURL, { model_id: savedKey.value, remove: true }, 'PUT')
      await readSaved()
      emit('changed')
    } else prefs.value = readLaunch(props.npu ? { engine: props.npu.engine, npu_family: props.npu.family } : {})
  })
}
async function sample(id: string) {
  if (disposed || id !== loadingId.value) return
  try {
    const signal = pending?.id === id ? lifetime.value?.signal : undefined
    const data = await api<Progress>('/api/inference/load-progress', undefined, 'GET', undefined, signal)
    if (id === loadingId.value) progress.value = data
  } catch {
    /* The blocking load call remains authoritative. */
  }
  if (!disposed && loadingId.value === id) timer = window.setTimeout(() => sample(id), 1200)
}
function load() {
  if (!form.value?.reportValidity()) return
  return run('load', async () => {
    const body = withModel()
    const signal = splash.value || managed.value ? lifetime.value?.signal : undefined
    if ((splash.value || managed.value) && !signal) return
    if (managed.value) {
      try {
        if (!(await ensureRuntime(effective.value, signal, (j) => (installing.value = j)))) return
        extra.value = await inventory(signal)
      } finally {
        installing.value = undefined
      }
    }
    const plan = splash.value && signal ? await previewSplash(body, signal) : undefined
    if (disposed || signal?.aborted) return
    if (plan?.splash_reason) throw new Error(plan.splash_reason)
    if (plan) preview.value = plan
    if (
      !(await confirmAction(
        (plan ? draftNotice(plan) + '\n' : '') +
          (effective.value === 'strata' ? 'Strata 可能需要联网下载兼容的计算组件和配套文件。' : '') +
          (props.npu?.tag ? 'NPU 运行时可能下载模型和相关计算组件。' : '') +
          (effective.value === 'flm' ? 'FastFlowLM 在本机回环端口提供服务，本机其他进程也可能访问此端口。' : '') +
          (props.remote ? '加载可能会下载模型及其依赖文件。' : '') +
          (alongside.value ? '将尝试保留当前模型。' : '需要时会卸载当前模型以释放资源。') +
          '\n\n加载 ' +
          props.name +
          '？',
        '确认加载'
      ))
    )
      return
    if (disposed || signal?.aborted) return
    await validateTemplate()
    if (disposed || signal?.aborted) return
    const id =
      crypto.randomUUID?.() ||
      Array.from(crypto.getRandomValues(new Uint8Array(16)), (v) => v.toString(16).padStart(2, '0')).join('')
    if (signal && pending) pending.id = id
    loadingId.value = id
    timer = window.setTimeout(() => sample(id), 800)
    try {
      const res = await api<{ status: string; display_name: string; memory_warning?: string }>(
        '/api/inference/load',
        {
          ...body,
          trust_remote_code: !splash.value && !!fingerprint.value,
          approved_remote_code_fingerprint: splash.value ? undefined : fingerprint.value || undefined,
          splash_download: plan?.splash_download,
          engine_download: effective.value === 'strata' || !!props.npu || undefined,
          load_request_id: id,
          remember_launch: !props.npu || undefined,
          require_idle: !alongside.value,
          alongside: alongside.value,
          force_reload: reload.value,
          is_lora: !!props.isLora,
        },
        'POST',
        undefined,
        signal
      )
      if (disposed || signal?.aborted || loadingId.value !== id) return
      if (!res.status) throw new Error('未收到加载状态，请重新检查已加载模型。')
      notify(res.display_name + ' 已加载。')
      if (res.memory_warning) notify(res.memory_warning, 'info')
      emit('loaded')
    } finally {
      if (loadingId.value === id) {
        pending = undefined
        clearTimeout(timer)
        loadingId.value = ''
        progress.value = undefined
      }
    }
  })
}
async function cancel() {
  if (!loadingId.value || cancelling.value) return
  const signal = pending ? lifetime.value?.signal : undefined
  cancelling.value = true
  try {
    await api('/api/inference/unload', {
      model_path: props.model,
      cancel_load_request_id: loadingId.value,
      engine: signal ? effective.value : undefined,
    })
    if (!signal?.aborted) notify('已请求取消这次加载。', 'info')
  } catch (e) {
    if (!signal?.aborted) notify(errorText(e), 'error')
  } finally {
    if (!signal?.aborted) cancelling.value = false
  }
}
</script>
<template>
  <CatalogDialog v-if="unsupportedFormat" title="加载模型" :width="640" @close="emit('close')">
    <LaunchTransfer
      v-if="prefsReady && !npu && canManageHost()"
      :locked="lock"
      :settings="profileOptions"
      :current="prefs"
      @apply="chooseProfile"
    />
    <p v-if="fallback" class="note">{{ fallback }}</p>
    <p class="note">当前引擎无法加载此格式。请选择本机 GGUF、MLX 或受支持的文本模型目录。</p>
    <button v-for="i of eligible" :key="i.id" class="secondary" @click="prefs.engine = i.id">
      使用 {{ i.name }}
    </button>
    <button v-if="canSplash" class="secondary" @click="prefs.engine = 'splash'">
      使用独立 Splash 加载文本模型
    </button>
    <button v-if="canSplash && !isGGUF && !vision" class="secondary" @click="prefs.engine = 'mlx-lm'">
      尝试用独立 mlx-lm 加载文本模型
    </button>
    <button
      v-if="localOwner && !!saved.engine && saved.engine !== 'auto'"
      class="secondary"
      :disabled="lock"
      @click="followGlobal"
    >
      保存跟随全局
    </button>
    <div v-if="error" class="error-box">{{ error }}</div>
  </CatalogDialog>
  <CatalogDialog v-else title="加载模型" :width="740" :locked="lock" @close="emit('close')">
    <div v-if="settingWarning" class="note">{{ settingWarning }}</div>
    <div class="row overview">
      <span class="mark"><Cpu :size="18" /></span>
      <div class="push">
        <h3 class="truncate" :title="name">{{ name }}</h3>
        <div class="meta">
          <span v-if="variant" class="pill">{{ variant }}</span>
          <span>{{ savedKey ? '已读取模型偏好' : '自定义加载参数' }}</span>
        </div>
      </div>
      <button :disabled="lock" @click="clear">
        <RotateCcw :size="14" />
        恢复默认
      </button>
      <button class="secondary" :disabled="lock || !prefsReady" @click="save">
        <Save :size="14" />
        保存偏好
      </button>
    </div>
    <LaunchProfiles
      v-if="prefsReady && !npu && localOwner"
      :locked="lock"
      :model="overrideKey"
      :revision="profileRevision"
      :options="profileOptions"
      @select="chooseProfile"
      @change="emit('changed')"
    />
    <LaunchTransfer
      v-if="prefsReady && !npu && canManageHost()"
      :locked="lock"
      :settings="profileOptions"
      :current="prefs"
      @apply="chooseProfile"
    />
    <p v-if="fallback" class="note">{{ fallback }}</p>
    <div v-if="splash" class="note">
      <template v-if="preview">
        <div>
          {{
            preview.splash_reason ||
            'Splash ' + preview.splash_version + ' · ' + preview.splash_source + ' ' + preview.splash_path
          }}
        </div>
        <div>{{ draftNotice(preview) }}</div>
      </template>
      <template v-else>{{ previewError || '正在检查本机 Splash 并匹配 DFlash2 草稿…' }}</template>
    </div>
    <p v-else-if="textWorker" class="note">
      {{ effective }} 使用独立 Python 进程，单路生成。{{
        vision ? '支持内嵌图片，视觉处理器会将图像转换成输入词元。' : ''
      }}
    </p>
    <div v-else-if="managed" class="note">
      {{
        runtimeItem?.reason ||
        runtimeItem?.problem ||
        (runtimeItem?.name || engineNames[effective]) + ' · ' + (runtimeItem?.ready ? '已就绪' : '加载前需要安装')
      }}
      <p v-if="extra?.cards?.length && !npu" class="hint">
        <span v-for="c in extra.cards" :key="c.index">
          {{ c.index }} · {{ c.name }} {{ c.free_gb ?? '—' }} / {{ c.total_gb ?? '—' }} GiB　
        </span>
      </p>
      <p v-if="npu?.engine === 'lemonade'" class="hint">此 ONNX 模型由 AMD 运行时管理，使用默认计算设置。</p>
    </div>
    <form ref="form" @submit.prevent="load">
      <fieldset :disabled="lock || !prefsReady" class="stack">
        <div class="fields">
          <label class="field">
            推理引擎
            <span v-if="npu">{{ engineNames[npu.engine] }}</span>
            <select v-else-if="localOwner" v-model="prefs.engine">
              <option value="auto">跟随全局 · {{ automatic?.engine || '自动选择' }}</option>
              <option v-if="isGGUF || prefs.engine === 'llama.cpp'" value="llama.cpp">llama.cpp</option>
              <option v-if="(canSplash && !isGGUF && !vision) || prefs.engine === 'mlx-lm'" value="mlx-lm">
                MLX（mlx-lm）
              </option>
              <option
                v-if="(!isGGUF && vision && engine?.platform === 'darwin') || prefs.engine === 'mlx-vlm'"
                value="mlx-vlm"
              >
                MLX-VLM · 本机视觉
              </option>
              <option v-if="!isGGUF && format !== 'mlx' && format !== 'exl3'" value="transformers">
                Transformers · 文本与视觉
              </option>
              <option v-if="canSplash || prefs.engine === 'splash'" value="splash">Splash · 仅文本</option>
              <option v-for="item in eligible" :key="item.id" :value="item.id">
                {{ item.name }}{{ item.ready ? '' : ' · 需安装' }}
              </option>
              <option
                v-if="
                  ![
                    'auto',
                    'llama.cpp',
                    'mlx-lm',
                    'mlx-vlm',
                    'transformers',
                    'splash',
                    ...eligible.map((i) => i.id),
                  ].includes(prefs.engine)
                "
                :value="prefs.engine"
              >
                {{ prefs.engine }}
              </option>
            </select>
          </label>
          <label class="field">
            上下文长度（0 为自动）
            <input v-model.number="prefs.max_seq_length" min="0" max="1048576" type="number" required />
          </label>
          <label class="field">
            空闲卸载（秒，0 为关闭）
            <input v-model.number="prefs.idle_seconds" type="number" placeholder="沿用全局" min="0" max="604800" />
          </label>
          <label v-if="splash" class="field">
            Metal 预算（GiB）
            <input
              type="number"
              v-model.number="prefs.splash_memory_gib"
              min="0"
              max="4096"
              placeholder="自动，多模型并存建议指定"
            />
          </label>
          <label v-if="splash" class="field wide">
            DFlash2 草稿目录
            <input
              v-model="prefs.splash_draft"
              placeholder="留空自动匹配，也可填写本地绝对路径"
              spellcheck="false"
            />
          </label>
          <label v-if="nativeGGUF && !splash" class="field">
            随机种子
            <input type="number" min="0" max="2147483647" placeholder="自动" v-model.number="prefs.engine_seed" />
          </label>
          <label v-if="textWorker && effective !== 'mlx-vlm' && !isLora && !quantized" class="field">
            加载精度
            <select v-model="prefs.text_precision">
              <option value="stored">使用保存的精度</option>
              <option value="fp16">FP16</option>
              <option value="bf16">BF16</option>
              <option
                v-if="effective === 'mlx-lm' || ['cuda', 'rocm', 'xpu'].includes(extra?.device || '')"
                value="int4"
              >
                4 位量化
              </option>
            </select>
          </label>
          <label v-if="effective === 'transformers' && engine?.platform !== 'darwin'" class="field">
            计算卡编号
            <input v-model="prefs.gpu_ids" placeholder="例如 0,1，留空自动选择" />
          </label>
          <LaunchDevices
            v-if="effective === 'transformers' && engine?.platform !== 'darwin' && canManageHost()"
            v-model:ids="prefs.gpu_ids"
            v-model:shares="prefs.tensor_split"
          />
          <label v-if="splash || (!textWorker && !managed)" class="field">
            并行请求数
            <input type="number" v-model.number="prefs.n_parallel" min="1" max="64" placeholder="自动" />
          </label>
          <label v-if="nativeGGUF" class="field">
            推测解码
            <select v-model="prefs.speculative_type">
              <option value="auto">自动</option>
              <option value="off">关闭</option>
              <option
                v-for="spec in ['mtp', 'dflash', 'dspark', 'ngram', isGGUF ? 'mtp+ngram' : 'eagle3']"
                :key="spec"
                :value="spec"
              >
                {{ spec.toUpperCase() }}
              </option>
            </select>
          </label>
        </div>
        <div class="wrap-row checks">
          <label class="check" v-if="!splash && !isGGUF && !textWorker && !managed">
            <input type="checkbox" v-model="prefs.load_in_4bit" />
            4 位量化
          </label>
          <label v-if="!splash && (!textWorker || vision)" class="check">
            <input type="checkbox" v-model="prefs.disable_vision" />
            禁用视觉
          </label>
          <label class="check">
            <input type="checkbox" v-model="alongside" />
            与当前模型并存
          </label>
          <label class="check">
            <input type="checkbox" v-model="reload" />
            强制重新加载
          </label>
        </div>
        <details v-if="managed && !npu" open>
          <summary>引擎参数</summary>
          <div class="fields">
            <label class="field">
              <template v-if="!distributed">模型原始精度</template>
              <template v-else>精度</template>
              <select v-if="distributed" v-model="prefs.engine_precision">
                <option
                  v-for="v in [
                    'auto',
                    'bf16',
                    'fp16',
                    'fp8',
                    ...(effective === 'vllm' ? ['int8'] : []),
                    ...(extra?.device === 'cuda' ? ['int4'] : []),
                  ]"
                  :key="v"
                >
                  {{ v }}
                </option>
              </select>
            </label>
            <label v-if="engine?.platform !== 'darwin'" class="field">
              计算卡编号
              <input v-model="prefs.gpu_ids" placeholder="例如 0,1，默认 0" />
            </label>
            <LaunchDevices
              v-if="engine?.platform !== 'darwin' && canManageHost()"
              v-model:ids="prefs.gpu_ids"
              v-model:shares="prefs.tensor_split"
            />
            <template v-if="distributed">
              <label class="field">
                并行方式
                <select v-model="prefs.engine_parallelism">
                  <option value="tensor">张量</option>
                  <option value="pipeline">流水线</option>
                  <option value="data">数据</option>
                </select>
              </label>
              <label class="field">
                GPU 内存比例
                <input
                  type="number"
                  min=".05"
                  max=".99"
                  step=".01"
                  placeholder="自动"
                  v-model.number="prefs.engine_gpu_memory_utilization"
                />
              </label>
              <label class="field">
                随机种子
                <input
                  type="number"
                  min="0"
                  max="2147483647"
                  placeholder="自动"
                  v-model.number="prefs.engine_seed"
                />
              </label>
              <label class="field">
                KV 缓存精度
                <select v-model="prefs.engine_kv_cache_dtype">
                  <option value="auto">自动</option>
                  <option value="fp8">FP8</option>
                </select>
              </label>
            </template>
            <template v-if="effective === 'strata'">
              <label class="field">
                MTP
                <select v-model="prefs.engine_mtp">
                  <option value="auto">自动</option>
                  <option value="on">开启</option>
                  <option value="off">关闭</option>
                </select>
              </label>
              <label class="field">
                Strata 并行请求数
                <input
                  type="number"
                  min="1"
                  max="64"
                  placeholder="自动"
                  v-model.number="prefs.engine_parallel_requests"
                />
              </label>
            </template>
          </div>
        </details>
        <details v-if="nativeGGUF">
          <summary>设备、内存与缓存</summary>
          <div class="fields">
            <label class="field">
              GPU 编号
              <input v-model="prefs.gpu_ids" placeholder="自动，或 0, 1" />
            </label>
            <label class="field">
              GPU 分配比例
              <input v-model="prefs.tensor_split" placeholder="例如 2, 1" />
            </label>
            <LaunchDevices
              v-if="canManageHost()"
              v-model:ids="prefs.gpu_ids"
              v-model:shares="prefs.tensor_split"
              weights
            />
            <template v-if="isGGUF">
              <label class="field">
                GPU 显存策略
                <select v-model="prefs.gpu_memory_mode">
                  <option value="auto">引擎自动分配</option>
                  <option value="manual">手动指定</option>
                </select>
              </label>
              <label class="field">
                KV 缓存类型
                <select v-model="prefs.cache_type_kv">
                  <option value="">自动</option>
                  <option v-for="v in kvTypes" :key="v">{{ v }}</option>
                </select>
              </label>
              <template v-if="prefs.gpu_memory_mode === 'manual'">
                <label class="field">
                  GPU 层数（−1 为自动）
                  <input v-model.number="prefs.gpu_layers" type="number" min="-1" required />
                </label>
                <label class="field">
                  保留在 CPU 的 MoE 层数
                  <input v-model.number="prefs.n_cpu_moe" type="number" min="0" max="1024" required />
                </label>
              </template>
              <label class="field">
                权重读取方式
                <select v-model="prefs.load_mode">
                  <option value="">默认</option>
                  <option v-for="v in ['auto', 'mmap', 'mlock', 'mmap+mlock', 'dio', 'none']" :key="v">
                    {{ v }}
                  </option>
                </select>
              </label>
              <label class="check">
                <input type="checkbox" v-model="prefs.tensor_parallel" />
                多卡张量并行
              </label>
            </template>
            <label class="field">
              上下文检查点数量
              <input v-model.number="prefs.ctx_checkpoints" placeholder="默认" type="number" min="0" max="256" />
            </label>
            <label class="field">
              提示缓存（MiB）
              <input v-model.number="prefs.cache_ram" placeholder="默认" type="number" min="-1" max="1048576" />
            </label>
          </div>
        </details>
        <details v-if="effective === 'mlx-lm' || effective === 'mlx-vlm'">
          <summary>Apple Silicon · MLX</summary>
          <div class="fields">
            <label class="field">
              KV 缓存量化
              <select v-model="prefs.mlx_kv_quant">
                <option value="auto">自动</option>
                <option v-for="n in ['4', '3.5', '3', '2']" :key="'tq' + n" :value="'tq' + n">
                  TurboQuant {{ n }} 位
                </option>
                <option v-for="v in ['8', '6', '5', '4', '3', '2']" :key="v">
                  {{ v }}
                </option>
              </select>
            </label>
            <div v-if="prefs.mlx_kv_quant.startsWith('tq')" class="hint wide">
              TurboQuant 由独立 mlx-vlm 计算，3.5 位对应 3 位键、4 位值。滑动窗口与循环层保留模型自己的缓存。
            </div>
            <template v-if="effective === 'mlx-lm'">
              <label class="field">
                草稿模型
                <input v-model="prefs.spec_draft_model" placeholder="本地目录或已缓存仓库" />
              </label>
              <label class="field">
                每轮草稿词元数
                <input type="number" min="1" max="16" placeholder="3" v-model.number="prefs.spec_draft_n_max" />
              </label>
              <p class="hint wide">草稿需为词表一致的独立文本模型。</p>
              <label class="check">
                <input type="checkbox" v-model="prefs.mlx_fast_verify" />
                快速验证草稿
              </label>
              <label class="check">
                <input
                  type="checkbox"
                  v-model="prefs.mlx_preserve_dtype"
                  :disabled="prefs.text_precision !== 'stored'"
                />
                保留模型声明的精度
              </label>
              <template v-if="!isLora && prefs.text_precision !== 'int4'">
                <label class="field">
                  PLE 按需读取比例
                  <input v-model="prefs.mlx_ple_offload" placeholder="auto / off / 0–1" />
                </label>
                <label class="field">
                  MoE 按需读取比例
                  <input v-model="prefs.mlx_expert_offload" placeholder="auto / off / 0–1" />
                </label>
                <p class="hint wide">auto 按可用内存分配，off 关闭。比例越高，常驻内存越少，磁盘读取可能越慢。</p>
                <label class="field wide">
                  提示预填充
                  <select v-model="prefill">
                    <option value="off">关闭</option>
                    <option value="int8">INT8 权重（实验）</option>
                    <option value="ane">ANE 神经网络引擎（实验）</option>
                  </select>
                </label>
                <p v-if="prefill !== 'off'" class="hint wide">
                  预填充加速会增加内存占用，可能影响精度。ANE 需要 coremltools，由系统决定是否使用神经网络引擎。
                </p>
              </template>
              <button class="secondary wide" type="button" :disabled="lock" @click="checkAcceleration">
                {{ busy === 'mlx-check' ? '检查中…' : '检查 MLX 加速条件' }}
              </button>
              <div v-if="capabilities" class="hint wide" aria-live="polite">
                <div v-for="(feature, key) in capabilities" :key="key">
                  {{ translateUI(featureNames[key] || key) }} ·
                  {{ feature.available ? '可用' : translateUI(feature.reason) }}
                </div>
              </div>
            </template>
          </div>
        </details>
        <details v-if="effective === 'flm'" open>
          <summary>AMD NPU · FastFlowLM</summary>
          <div class="fields">
            <label class="field">
              电源模式
              <select v-model="prefs.npu_power_mode">
                <option value="">默认</option>
                <option v-for="v in ['default', 'powersaver', 'balanced', 'performance', 'turbo']" :key="v">
                  {{ v }}
                </option>
              </select>
            </label>
            <label class="field">
              预填充分块
              <input
                type="number"
                min="1"
                max="1048576"
                v-model.number="prefs.npu_prefill_chunk_len"
                placeholder="默认"
              />
            </label>
            <label class="field">
              图像缩放级别
              <input
                type="number"
                min="0"
                max="4"
                v-model.number="prefs.npu_img_pre_resize"
                placeholder="0 至 4"
              />
            </label>
            <p class="hint">仅在兼容的 AMD NPU 设备上生效。</p>
          </div>
        </details>
        <details v-if="nativeGGUF" :open="!!selectedAdapters.length">
          <summary>LoRA 适配器 · {{ selectedAdapters.length }}</summary>
          <p class="hint">
            选择与基座匹配的 GGUF LoRA。强度 0 可临时停用，1 使用原始强度。换适配器后请重新加载模型。
          </p>
          <div v-for="item in selectedAdapters" :key="item.index" class="wrap-row adapter">
            <span class="truncate push" :title="item.path">{{ item.path.split(/[\\/]/).at(-1) }}</span>
            <label class="row">
              强度
              <input
                type="number"
                step="any"
                required
                :value="item.scale"
                @change="
                  prefs.llama_extra_args = changeAdapter(
                    prefs.llama_extra_args,
                    item.index,
                    ($event.target as HTMLInputElement).valueAsNumber
                  )
                "
              />
            </label>
            <button
              type="button"
              class="icon"
              :aria-label="'移除适配器 ' + item.path"
              @click="prefs.llama_extra_args = changeAdapter(prefs.llama_extra_args, item.index)"
            >
              <X :size="15" />
            </button>
          </div>
          <div class="wrap-row adapter">
            <input
              class="push"
              v-model="adapterInput"
              placeholder="其他 LoRA 路径"
              aria-label="LoRA 适配器 GGUF 路径"
              @keydown.enter.prevent="insertAdapter(adapterInput)"
            />
            <button type="button" @click="pickAdapter">选择文件</button>
            <button
              type="button"
              :disabled="!adapterInput.trim()"
              @click="insertAdapter(adapterInput)"
              class="secondary"
            >
              添加适配器
            </button>
          </div>
          <div class="wrap-row">
            <button type="button" class="link" @click="readAdapters">列出缓存中的 GGUF LoRA</button>
            <button
              v-for="a of adapters"
              type="button"
              :key="a.path"
              class="pill"
              :title="a.path"
              :disabled="selectedAdapters.some((x) => x.path === a.path)"
              @click="insertAdapter(a.path)"
            >
              ＋ {{ a.filename }}
            </button>
          </div>
        </details>
        <details v-if="nativeGGUF">
          <summary>提示批次、推理与高级设置</summary>
          <div class="fields">
            <label class="field">
              逻辑批次大小
              <input v-model.number="prefs.n_batch" placeholder="默认" type="number" min="1" max="65536" />
            </label>
            <label class="field">
              物理微批次大小
              <input v-model.number="prefs.n_ubatch" placeholder="默认" type="number" min="1" max="65536" />
            </label>
            <label class="field">
              每步最大草稿词元
              <input v-model.number="prefs.spec_draft_n_max" placeholder="默认" type="number" min="1" max="16" />
            </label>
            <label class="field" v-if="isGGUF">
              草稿模型缓存类型
              <select v-model="prefs.spec_draft_cache_type">
                <option value="">自动</option>
                <option v-for="v in kvTypes" :key="v">{{ v }}</option>
              </select>
            </label>
            <label class="field">
              推理词元预算（−1 为默认）
              <input v-model.number="prefs.reasoning_budget" type="number" min="-1" max="2147483647" required />
            </label>
            <label class="field">
              预算耗尽提示
              <input v-model="prefs.reasoning_budget_message" placeholder="可选" />
            </label>
            <label v-if="isGGUF" class="field wide">
              附加 llama.cpp 参数（每行一个参数或值）
              <textarea v-model="prefs.llama_extra_args" class="path" rows="3" placeholder="--top-k&#10;20" />
            </label>
          </div>
        </details>
        <details v-if="!splash && !managed">
          <summary>自定义对话模板</summary>
          <label class="field">
            Jinja 模板
            <textarea
              class="path"
              v-model="prefs.chat_template_override"
              rows="5"
              placeholder="留空使用模型默认模板"
            />
          </label>
          <button type="button" class="link" @click="getTemplate">读取默认模板</button>
        </details>
      </fieldset>
    </form>
    <details v-if="distributed" class="ft review" :open="reviewing">
      <summary>自定义模型代码审查{{ fingerprint ? ' · 已确认当前版本' : '' }}</summary>
      <fieldset :disabled="lock">
        <RemoteCode v-model="fingerprint" :name="model" token="" :path="localPath || checked?.local_path" />
      </fieldset>
    </details>
    <div v-if="checked?.valid" class="result">
      <div class="wrap-row">
        <span class="pill positive">
          <CheckCheck :size="13" />
          已识别
        </span>
        <span v-if="checked.is_vision" class="pill">视觉</span>
        <span v-if="checked.is_lora" class="pill">LoRA</span>
        <span v-if="checked.context_length" class="hint">
          {{ splash ? '参考上下文' : checked.context_estimated ? '回退上下文' : '原生上下文' }}
          {{ checked.context_length.toLocaleString() }}
        </span>
        <span class="push" />
        <b v-if="splash && quote?.available">目标与草稿文件 {{ size(quote.weights_bytes) }}</b>
        <b v-else-if="quote?.available">
          {{ !quote.kv_estimable || quote.drafter_kv_unsized || quote.adapters_unsized ? '至少' : '预计' }}需要
          {{ size(quote.total_bytes) }}
        </b>
      </div>
      <p v-if="checked.warning" class="bad">{{ checked.warning }}</p>
      <p v-if="reviewing && !fingerprint" class="bad">该模型要求额外审查。请检查扫描结果并确认可信后加载。</p>
      <p v-if="splash" class="hint">
        文件大小不等于实际内存占用。多个模型并存时请为其他进程预留内存。加载后可在推理与资源中查看引擎预算。
      </p>
      <template v-else-if="quote?.available">
        <div class="estimate">
          <span
            v-for="(n, i) in [quote.weights_bytes, quote.kv_bytes, quote.compute_bytes]"
            :key="i"
            :style="{ width: (100 * n) / Math.max(1, quote.total_bytes) + '%' }"
          ></span>
        </div>
        <div class="meta">
          <span>权重 {{ size(quote.weights_bytes) }}</span>
          <span>KV {{ quote.kv_estimable ? size(quote.kv_bytes) : '未知' }}</span>
          <span>计算 {{ size(quote.compute_bytes) }}</span>
          <span>GPU {{ size(quote.gpu_bytes) }}</span>
          <span>上下文 {{ quote.n_ctx }}</span>
          <span v-if="quote.mlx_offload_bytes">按需读取 {{ size(quote.mlx_offload_bytes) }}</span>
          <span v-if="quote.mlx_scratch_bytes">加速额外开销 {{ size(quote.mlx_scratch_bytes) }}</span>
        </div>
        <p class="hint" v-if="!quote.context_is_pinned">自动适配可能缩短实际上下文。</p>
      </template>
      <p v-else-if="quote?.reason" class="hint">{{ reason[quote.reason] || quote.reason }}</p>
    </div>
    <template #footer>
      <div v-if="error" class="status error-box">
        <Info :size="16" />
        {{ error }}
      </div>
      <div v-if="loadingId" class="status">
        <div class="meta">
          <span>{{ phaseLabel[progress?.phase || ''] || '正在加载' }} {{ progress?.file }}</span>
          <span v-if="progress?.bytes_total">
            {{ size(progress.bytes_loaded) }} / {{ size(progress.bytes_total) }}
          </span>
        </div>
        <progress :value="progress?.fraction || undefined" max="1" aria-label="加载进度" />
        <p v-if="progress?.warning" class="hint">{{ progress.warning }}</p>
      </div>
      <template v-if="installing">
        <div class="status">
          正在安装 {{ engineNames[installing.engine] }} · {{ installing.log?.at(-1) }}
          <progress
            :value="installing.total > 0 ? installing.done : undefined"
            :max="Math.max(1, installing.total)"
          />
        </div>
        <button class="danger" @click="cancelInstall">取消安装</button>
      </template>
      <button v-else-if="loadingId" class="danger" :disabled="cancelling" @click="cancel">
        <X :size="15" />
        取消加载
      </button>
      <template v-else>
        <button :disabled="lock" @click="emit('close')">
          <ChevronLeft :size="15" />
          {{ npu ? '返回模型列表' : '模型详情' }}
        </button>
        <span class="push" />
        <button class="secondary" :disabled="lock || !prefsReady" @click="validate">
          <LoaderCircle v-if="busy === 'validate'" :size="15" class="spin" />
          检查模型与内存
        </button>
        <button class="primary" :disabled="lock || !prefsReady" @click="load">
          <Play :size="15" />
          {{ managed && runtimeItem && !runtimeItem.ready ? '安装并加载' : '加载' }}
        </button>
      </template>
    </template>
  </CatalogDialog>
</template>
<style scoped>
.adapter {
  margin: 12px 0;
}
.adapter input[type='number'] {
  width: 96px;
}
.adapter input.push {
  min-width: 120px;
}
.review {
  margin-top: 16px;
}
fieldset {
  border: 0;
  padding: 0;
  margin: 0;
}
.overview {
  margin-bottom: 20px;
}
.overview h3 {
  margin-bottom: 4px;
}
.checks {
  gap: 14px;
}
details {
  border-top: var(--cat-line);
  padding-top: 14px;
}
details .link {
  margin-top: 8px;
}
.result {
  background: var(--soft);
  padding: 14px;
  margin-top: 16px;
  border-radius: 10px;
}
.estimate {
  display: flex;
  height: 7px;
  border-radius: 4px;
  overflow: hidden;
  margin: 13px 0 9px;
  background: var(--border);
}
.estimate span {
  background: var(--accent);
}
.estimate span:nth-child(2) {
  background: #6c98cc;
}
.estimate span:nth-child(3) {
  background: #cfa36e;
}
.status {
  width: 100%;
  margin-bottom: 0;
  max-height: 130px;
  overflow: auto;
}
.status progress,
.result p {
  margin-top: 8px;
}
</style>
