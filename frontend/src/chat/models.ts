import { computed, ref, watch, onBeforeUnmount } from 'vue'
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
  return model?.engine === 'splash' && !model.provider && !!engine.value && !engine.value.config.remote &&
    (!studioConnected() || (!!engine.value.managedLogin && !engine.value.config.studioInference))
}

export function useModels() {
  let splashRequest: AbortController | undefined
  function abandonSplash() {
    if (!splashRequest) return
    if (loading.value) loading.value.stopping = true
    splashRequest.abort()
  }
  onBeforeUnmount(abandonSplash)
  watch([() => route.key, () => engine.value?.base], abandonSplash)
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
    async function prepareStudio() {
      job.waiting = true
      job.phase = '等待确认'
      const ready = await ensureModelStudio(
        '加载此模型',
        () => !job.stopping && route.key === page && engine.value?.base === base,
        () => { job.phase = '正在启动 Studio' }
      )
      job.waiting = false
      job.phase = '正在加载'
      return ready
    }
    let timer: ReturnType<typeof setTimeout> | undefined
    async function progress() {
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
    async function submit() {
      timer = setTimeout(progress, 700)
      return api('/api/inference/load', {
        model_path: model.id,
        gguf_variant: model.quant,
        is_lora: model.isLora,
        load_request_id: id,
        use_saved_settings: true,
        engine: model.engine === 'splash' ? 'splash' : undefined,
        splash_download: download,
        expected_resident: expected,
        alongside: alongside && local.value.some((m) => m.loaded),
      }, 'POST', undefined, splashRequest?.signal).finally(() => clearTimeout(timer))
    }
    try {
      if (localSplash(model)) {
        job.waiting = true
        job.phase = '检查 Splash 和草稿'
        splashRequest = new AbortController()
        const plan = await previewSplash({ model_path: model.id, gguf_variant: model.quant, use_saved_settings: true }, splashRequest.signal)
        if (plan.splash_reason) throw new Error(plan.splash_reason)
        if (job.stopping || route.key !== page || engine.value?.base !== base) return false
        download = plan.splash_download
        if (download && !(await confirmAction(draftNotice(plan), '确认加载 Splash'))) return false
        if (job.stopping || route.key !== page || engine.value?.base !== base || !localSplash(model)) return false
        job.waiting = false
        job.phase = '正在加载'
      }
      const offline = !engine.value?.config.remote && !studioConnected()
      const needsStudio = model.isGGUF === false && model.engine !== 'mlx-lm' && model.engine !== 'splash'
      if (offline && needsStudio && !(await prepareStudio())) return false
      let result
      try {
        result = await submit()
      } catch (err) {
        // Manual IDs and restored conversations can lack catalog metadata.
        // Only the local gateway can say that a load was never forwarded.
        if (!offline || needsStudio || model.engine === 'splash' || !(err instanceof ApiError)) throw err
        if (err.status !== 503 || err.detail?.code !== 'model_requires_studio') throw err
        if (!(await prepareStudio())) return false
        result = await submit()
      }
      if (result?.status === 'error') throw new Error(result.message || '模型未成功加载')
      if (!loading.value?.stopping) notify('已加载 ' + model.name, 'success')
      return !loading.value?.stopping
    } catch (err) {
      if (!loading.value?.stopping) notify(humanError(err), 'error')
      return false
    } finally {
      clearTimeout(timer)
      splashRequest = undefined
      loading.value = undefined
      await refresh()
    }
  }

  async function cancelLoad() {
    const active = loading.value
    if (!active || active.stopping) return
    active.stopping = true
    if (active.waiting) { splashRequest?.abort(); return }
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
