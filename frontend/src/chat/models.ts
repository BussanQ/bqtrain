import { computed, ref, watch, onBeforeUnmount } from 'vue'
import { localOwner, nativeInference, resolveEngine } from '../models/engineChoice'
import { previewSplash, draftNotice } from '../models/splash'
import {
  api, ApiError, confirmAction, engine, navigate, notify, route, startStudio, studioConnected, studioStarting,
} from '../api'
import {
  humanError,
  keyOf,
  modelKey,
  newID,
  parseModelKey,
  shortName,
  type Model,
  type Provider,
} from './protocol'

interface Entry {
  id: string
  display_name?: string
  loaded?: boolean
  model_format?: string
  engine?: string
  engine_reason?: string
  context_estimated?: boolean
  is_gguf?: boolean
  quant?: string
  task?: string
  capabilities?: Model['capabilities']
  context_length?: number
  max_context_length?: number
}

interface ResidentInfo {
  model_identifier?: string
  gguf_variant?: string | null
  serving?: string[]
  serving_checkpoints?: string[]
  serving_quants?: (string | null)[]
  speaks?: boolean
  is_gguf?: boolean
  chat_audio?: boolean
}
function localEntry(m: Entry, resident?: ResidentInfo): Model {
  const id = m.quant && m.id.endsWith(':' + m.quant) ? m.id.slice(0, -m.quant.length - 1) : m.id
  // Studio exposes a public model id for completions and a full checkpoint path for load/unload.
  const paths = resident?.serving_checkpoints || resident?.serving || []
  const path =
    m.loaded &&
    paths.find(
      (path, i) =>
        [path, shortName(path), resident?.serving?.[i]].includes(id) &&
        (!m.quant || !resident?.serving_quants?.[i] || resident.serving_quants[i] === m.quant)
    )
  const single = m.loaded && paths.length <= 1
  return {
    id: path || id,
    servedAs: path && path !== id ? m.id : undefined,
    name: m.display_name || shortName(id),
    loaded: !!m.loaded,
    isGGUF: m.is_gguf,
    engine: m.engine,
    engineReason: m.engine_reason,
    format: m.model_format,
    isLora: m.model_format === 'adapter',
    contextEstimated: m.context_estimated,
    quant: m.quant,
    capabilities: {
      ...m.capabilities,
      replayAudio: m.engine !== 'splash' && !!(single && (resident?.is_gguf || resident?.chat_audio)),
      speaks: !!(single && resident?.speaks),
    },
    context: m.context_length || m.max_context_length,
  }
}

// Browsing the local catalog never requires starting Python. Ask only for
// explicit operations, and never continue a pending action in another session.
export async function ensureModelStudio(
  action: '加载此模型' | '同步提供商模型' | '使用此提供商' | '深入研究' | '检索知识库',
  active: () => boolean,
  onStarting?: () => void
) {
  const state = engine.value
  if (!state || !active()) return false
  if (studioConnected()) return true
  if (state.config.remote || state.phase !== 'running' || state.ownerLocked) return false
  if (studioStarting.value || state.studioStarting || state.studioStopping) {
    notify('Studio 正在切换状态，请稍后重试。', 'info')
    return false
  }
  const page = route.key
  const current = () => active() && route.key === page && engine.value?.base === state.base
  const reason = action + '需要 Python Studio。'
  if (state.studioLogin || !state.python) {
    const setup = state.studioLogin ? '登录或重设密码' : '选择或安装 Python 解释器'
    if (await confirmAction(reason + '前往运行环境' + setup + '？', '配置 Studio') && current()) navigate('runtime')
    return false
  }
  const approved = await confirmAction(
    reason + '启动后将继续' + action + '，等待 Studio 的定时任务也可能开始。',
    '启动 Studio？'
  )
  if (!approved || !current()) return false
  onStarting?.()
  if (!(await startStudio()) || !current()) return false
  return studioConnected() && !!engine.value?.managedLogin
}

export function localSplash(model?: Model) {
  return model?.engine === 'splash' && !model.provider && nativeInference()
}

export function useModels() {
  let loadRequest: AbortController | undefined
  function abandonLoad() {
    if (!loadRequest) return
    if (loading.value) loading.value.stopping = true
    loadRequest.abort()
  }
  onBeforeUnmount(abandonLoad)
  watch([() => route.key, () => engine.value?.base], abandonLoad)
  const local = ref<Model[]>([])
  let expected: [string, string | null] | undefined
  const providers = ref<Provider[]>([])
  const scanning = ref(false)
  const loading = ref<{ model: Model; id: string; fraction: number; phase: string; waiting?: boolean; stopping?: boolean }>()
  const error = ref('')
  const choices = computed(() => [
    ...local.value,
    ...providers.value.flatMap((provider) => {
      const names = provider.models?.length ? provider.models : provider.available_models || []
      return Array.from(new Set([...names, ...(provider.manual_models || [])])).map(
        (id) => ({ id, name: id, provider }) as Model
      )
    }),
  ])
  let current: Promise<void> | undefined

  function refresh() {
    if (current) return current
    scanning.value = true
    error.value = ''
    current = Promise.allSettled([
      api<{ data: Entry[] }>('/api/inference/models'),
      api<Provider[]>('/api/providers/'),
      api<ResidentInfo>('/api/inference/status'),
    ])
      .then(([catalog, connections, active]) => {
        const status = active.status === 'fulfilled' ? active.value : undefined
        expected =
          status?.model_identifier && (status.serving?.length || 0) <= 1
            ? [status.model_identifier, status.gguf_variant ?? null]
            : undefined
        if (catalog.status === 'fulfilled') {
          const unique = new Map<string, Model>()
          for (const item of catalog.value.data || []) {
            if (item.loaded === undefined || (item.task && item.task !== 'text-generation')) continue
            const model = localEntry(item, active.status === 'fulfilled' ? active.value : undefined)
            if (!unique.get(modelKey(model))?.loaded) unique.set(modelKey(model), model)
          }
          local.value = Array.from(unique.values()).sort((a, b) => Number(b.loaded) - Number(a.loaded))
        } else error.value = humanError(catalog.reason)
        if (connections.status === 'fulfilled') providers.value = connections.value.filter((p) => p.is_enabled)
        else error.value = humanError(connections.reason)
      })
      .finally(() => {
        scanning.value = false
        current = undefined
      })
    return current
  }

  function find(id: string, quant?: string | null, isLora = false, providerId?: string) {
    const parsed = parseModelKey(id)
    const provider = providerId || parsed.providerId
    if (provider) {
      const connection = providers.value.find((p) => p.id === provider)
      if (!connection) return undefined // Never silently redirect a provider turn to a local model.
      return { id: parsed.id, name: parsed.id, provider: connection }
    }
    const match = local.value.find((m) => (m.id === id || m.servedAs === id) && (!quant || m.quant === quant))
    if (match && isLora && !match.isLora) return { ...match, isLora: true }
    return match || (id ? { id, name: shortName(id), quant: quant || undefined, isLora } : undefined)
  }

  function loaded(model?: Model) {
    return (
      !!model &&
      !model.provider &&
      local.value.some(
        (m) =>
          (m.id === model.id || m.servedAs === model.id) && (!model.quant || m.quant === model.quant) && m.loaded
      )
    )
  }

  async function load(model: Model, alongside = false) {
    if (model.provider || loaded(model)) return true
    if (loading.value) return false
    const id = newID()
    loading.value = { id, model, fraction: 0, phase: '正在加载' }
    const job = loading.value
    const page = route.key
    const base = engine.value?.base
    const native = nativeInference()
    const sameSession = () => route.key === page && engine.value?.base === base && (!native || localOwner())
    const samePage = () => sameSession() && !job.stopping && loading.value?.id === id
    async function prepareStudio() {
      job.waiting = true
      job.phase = '等待确认'
      const ready = await ensureModelStudio(
        '加载此模型',
        samePage,
        () => { job.phase = '正在启动 Studio' }
      )
      job.waiting = false
      job.phase = '正在加载'
      return ready && studioConnected()
    }
    let timer: ReturnType<typeof setTimeout> | undefined
    async function progress() {
      if (!samePage() || job.waiting) return
      try {
        const p = await api('/api/inference/load-progress')
        if (loading.value?.id !== id || job.waiting) return
        loading.value.fraction = Math.max(0, Math.min(1, p.fraction || 0))
        if (p.phase === 'downloading') loading.value.phase = '正在下载'
        if (p.phase === 'loading' || p.phase === 'loading_weights') loading.value.phase = '正在载入'
      } catch {
        /* Progress support varies by engine. The load response remains authoritative. */
      }
      if (loading.value?.id === id) timer = setTimeout(progress, 900)
    }
    let download: string | undefined
    let planned: string | undefined
    async function submit() {
      timer = setTimeout(progress, 700)
      return api('/api/inference/load', {
        model_path: model.id,
        gguf_variant: model.quant,
        is_lora: model.isLora,
        load_request_id: id,
        use_saved_settings: true,
        expected_engine: planned,
        splash_download: download,
        expected_resident: expected,
        alongside: alongside && local.value.some((m) => m.loaded),
      }, 'POST', undefined, loadRequest?.signal).finally(() => clearTimeout(timer))
    }
    try {
      if (native) {
        job.waiting = true
        job.phase = '检查引擎偏好'
        loadRequest = new AbortController()
        const decision = await resolveEngine({
          model_path: model.id, gguf_variant: model.quant, is_lora: model.isLora, use_saved_settings: true,
        }, loadRequest.signal)
        if (!samePage() || !nativeInference()) return false
        planned = decision.engine
        if (decision.engine_reason) notify(decision.engine_reason, 'info')
        job.waiting = false
        job.phase = '正在加载'
      }
      if (planned === 'splash') {
        job.waiting = true
        job.phase = '检查 Splash 和草稿'
        const plan = await previewSplash({ model_path: model.id, gguf_variant: model.quant, use_saved_settings: true }, loadRequest?.signal)
        if (plan.splash_reason) throw new Error(plan.splash_reason)
        if (!samePage()) return false
        download = plan.splash_download
        if (download && !(await confirmAction(draftNotice(plan), '确认加载 Splash'))) return false
        if (!samePage() || !nativeInference()) return false
        job.waiting = false
        job.phase = '正在加载'
      }
      // Go preserves concrete Studio backends (transformers, vllm, …).
      // Starting Studio can switch compatibility mode on without changing owners.
      const studioPlan = !!planned &&
        !['llama.cpp', 'llama_cpp', 'llama-server', 'mlx-lm', 'mlx', 'splash'].includes(planned)
      const offlineStudio = studioPlan && !studioConnected()
      if (offlineStudio && model.isGGUF === false && !(await prepareStudio())) return false
      if (!samePage() || (native && !studioPlan && !nativeInference())) return false
      let result
      try {
        result = await submit()
      } catch (err) {
        // Manual IDs and restored conversations can lack catalog metadata.
        // Only the local gateway can say that a load was never forwarded.
        if (!offlineStudio || model.isGGUF !== undefined || !(err instanceof ApiError)) throw err
        if (err.status !== 503 || err.detail?.code !== 'model_requires_studio') throw err
        if (!(await prepareStudio()) || !samePage()) return false
        result = await submit()
      }
      if (!samePage()) return false
      if (result?.status === 'error') throw new Error(result.message || '模型未成功加载')
      notify('已加载 ' + model.name, 'success')
    } catch (err) {
      if (samePage()) notify(humanError(err), 'error')
      return false
    } finally {
      clearTimeout(timer)
      loadRequest = undefined
      loading.value = undefined
      if (sameSession()) await refresh()
    }
    return sameSession() && !job.stopping
  }

  async function cancelLoad() {
    const active = loading.value
    if (!active || active.stopping) return
    active.stopping = true
    if (active.waiting) { loadRequest?.abort(); return }
    try {
      await api('/api/inference/unload', { model_path: active.model.id, cancel_load_request_id: active.id })
    } catch (err) {
      active.stopping = false
      notify(humanError(err), 'error')
    }
  }

  async function unload(model: Model) {
    if (model.provider || loading.value || !(await confirmAction('卸载 ' + model.name + ' 并释放它占用的内存？')))
      return
    try {
      await api('/api/inference/unload', { model_path: keyOf(model) })
      await refresh()
    } catch (err) {
      notify(humanError(err), 'error')
    }
  }

  return { local, providers, scanning, loading, error, choices, refresh, find, loaded, load, unload, cancelLoad }
}
