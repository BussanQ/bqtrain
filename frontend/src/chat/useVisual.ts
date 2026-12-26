import { computed, onActivated, onBeforeUnmount, onDeactivated, reactive, ref, watch } from 'vue'
import { api, confirmAction, nativeOwner, notify, route } from '../api'
import { bytes, humanError, newID, type Provider } from './protocol'
import {
  extraOptions,
  mediaPath,
  phaseLabels,
  type CatalogItem,
  type MediaRecord,
  type Plan,
  type Progress,
  type QueueJob,
  type RenderStatus,
} from './media'

const delay = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))
interface MediaProvider extends Provider {
  image_models?: string[]
  video_models?: string[]
  has_image_catalog?: boolean
  has_video_catalog?: boolean
  loopback?: boolean
}
interface Adapter {
  id: string
  display_name: string
  families?: string[]
  weight_default?: number
}
const extras = {
  load: [
    'text_encoder_file',
    'vae_file',
    'family_override',
    'speed_mode',
    'text_encoder_quant',
    'transformer_quant',
    'attention_backend',
    'int8_attention',
    'transformer_cache',
    'transformer_cache_threshold',
    'gpu_ids',
    'h3_task',
    'base_repo',
    'local_files_only',
    'lora_fuse',
    'transformer_quant_fast_accum',
    'transformer_prequant_path',
  ],
  image: [
    'prompts',
    'seeds',
    'enhance_prompt',
    'upscale',
    'reference_resolution',
    'localized_edit',
    'clip_skip',
    'cfg_rescale',
    'variation_seed',
    'variation_strength',
    'cfg_interval_end',
    'shift',
    'base_shift',
    'max_shift',
    'mask_blur',
    'inpaint_only_masked',
    'inpaint_padding',
    'detailer',
    'upscale_model',
    'xy',
    'prompt_weighting',
  ],
  video: [
    'draft_decode',
    'guidance_2',
    'continuation_keep',
    'flow_shift',
    'audio_flow_shift',
    'reference_image_size',
  ],
}

export function useVisual(kind: 'image' | 'video') {
  const native = nativeOwner()
  const supported = native
    ? {
        load: ['text_encoder_file', 'text_encoder_type', 'vae_file', 'clip_l_file'],
        image: ['prompts', 'seeds', 'clip_skip', 'cfg_rescale'],
        video: ['flow_shift', 'audio_flow_shift'],
      }
    : extras
  const video = kind === 'video'
  const root = mediaPath(kind)
  const engine = ref<'auto' | 'sd_cpp' | 'diffusers'>('auto')
  const model = ref('')
  const file = ref('')
  const status = ref<RenderStatus>({ loaded: false })
  const progress = ref<Progress>({})
  const task = ref<'' | 'plan' | 'load' | 'unload' | 'generate' | 'queue'>('')
  const loadId = ref('')
  const videoId = ref('')
  const seconds = ref<number>()
  const generationId = ref('')
  let loadControl: AbortController | undefined
  const failed = ref('')
  const memory = ref('auto')
  const extraLoad = ref('')
  const extraGenerate = ref('')
  const providers = ref<MediaProvider[]>([])
  const providerId = ref('')
  const provider = computed(() => providers.value.find((p) => p.id === providerId.value))
  const online = computed(() => native && !!providerId.value)
  const mediaKey = video ? 'video_models' : 'image_models'
  const providerModels = computed(() => provider.value?.[mediaKey] || [])
  const hasCatalog = computed(() => video ? provider.value?.has_video_catalog : provider.value?.has_image_catalog)
  const readingModels = ref(false)
  const catalog = ref<CatalogItem[]>([])
  const prompt = ref('')
  const negative = ref('')
  const width = ref(video ? undefined : 1024)
  const height = ref(video ? undefined : 1024)
  const frames = ref<number>()
  const fps = ref<number>()
  const steps = ref<number>()
  const guidance = ref<number>()
  const seed = ref(-1)
  const batch = ref(1)
  const sampler = ref('default')
  const schedule = ref('')
  const strength = ref(0.75)
  const workflow = ref('')
  const hires = ref(false)
  const scale = ref(1.5)
  const denoise = ref(0.5)
  const controlId = ref('')
  const controlType = ref('canny')
  const controlStrength = ref(1)
  const preview = ref(true)
  const loras = ref<{ id: string; weight: number }[]>([])
  const adapters = ref<Adapter[]>([])
  const controlnets = ref<Adapter[]>([])
  const references = reactive<{
    first: string
    last: string
    control: string
    continuation: string
    images: string[]
    videos: string[]
    audios: string[]
  }>({
    first: '',
    last: '',
    control: '',
    continuation: '',
    images: [],
    videos: [],
    audios: [],
  })
  const results = ref<MediaRecord[]>([])
  const queue = ref<QueueJob[]>([])
  const revision = ref(0)
  const stopping = ref(false)
  const plan = ref<Plan>()
  const family = computed(
    () =>
      catalog.value.find((c) => c.id === model.value)?.family ||
      (status.value.loaded ? status.value.family : undefined)
  )
  const picked = computed(() => catalog.value.find((c) => c.id === model.value))
  const residents = computed(() => [status.value.display_repo_id, status.value.repo_id].filter(Boolean))
  const canGenerate = computed(
    () => !!(model.value && (provider.value || (status.value.loaded && residents.value.includes(model.value))))
  )
  const working = computed(() => !!task.value)
  const fraction = computed(() => {
    const p = progress.value
    const total = p.expected_bytes ?? p.bytes_total
    const done = p.downloaded_bytes ?? p.bytes_downloaded
    return total && done ? Math.min(1, done / total) : p.fraction || 0
  })
  const activity = computed(() => {
    if (stopping.value) return '正在停止'
    if (progress.value.phase) return phaseLabels[progress.value.phase] || progress.value.phase
    return {
      plan: '检查依赖文件',
      load: '加载模型',
      generate: '正在生成',
      unload: '正在卸载',
      queue: '正在排队',
      '': '',
    }[task.value]
  })
  let visible = true
  let destroyed = false
  let pollTimer: ReturnType<typeof setTimeout> | undefined
  let queueTimer: ReturnType<typeof setTimeout> | undefined
  let sequence = 0
  let queueSequence = 0

  async function sync(settings = false) {
    const response = await api<RenderStatus>(root + '/status')
    status.value = response
    if (!model.value && response.loaded && !providerId.value)
      model.value = response.display_repo_id || response.repo_id || ''
    if (settings && response.loaded && !online.value) {
      const d = response.defaults || response.generation_defaults
      steps.value = d?.steps
      guidance.value = d?.guidance
      frames.value = response.defaults?.num_frames
      fps.value = response.defaults?.fps
      const dimensions = response.defaults?.default_resolution
      if (dimensions?.length === 2) [width.value, height.value] = dimensions
    }
  }

  async function refreshQueue() {
    const seq = ++queueSequence
    clearTimeout(queueTimer)
    try {
      const data = await api<{ jobs: QueueJob[] }>(root + '/queue')
      if (seq !== queueSequence || destroyed) return
      if (
        queue.value.some(
          (j) =>
            ['queued', 'running', 'starting'].includes(j.status) &&
            !data.jobs.some(
              (k) =>
                (k.id || k.video_id) === (j.id || j.video_id) &&
                ['queued', 'running', 'starting'].includes(k.status)
            )
        )
      )
        revision.value++
      queue.value = data.jobs
    } catch (err) {
      if (!destroyed && seq === queueSequence) notify(humanError(err), 'error')
    } finally {
      if (
        !destroyed &&
        visible &&
        seq === queueSequence &&
        queue.value.some((j) => ['queued', 'running', 'starting'].includes(j.status))
      )
        queueTimer = setTimeout(refreshQueue, 1700)
    }
  }

  async function queueAction(job: QueueJob, index?: number) {
    const id = job.id || job.video_id
    if (!id) return
    try {
      if (video && !native) await api(root + '/generate/cancel', { video_id: id })
      else
        await api(
          root + '/queue/' + encodeURIComponent(id) + (index === undefined ? '/cancel' : '/move'),
          index === undefined ? {} : { index }
        )
      await refreshQueue()
    } catch (e) {
      notify(humanError(e), 'error')
    }
  }

  async function initialise() {
    const ticket = ++sequence
    const params = route.params
    if (route.page !== 'media') return
    if (!working.value && (params.type || 'image') === kind) {
      if (params.model) {
        model.value = params.model
        file.value = params.gguf_filename || ''
        providerId.value = params.provider || ''
      }
      if (params.provider) providerId.value = params.provider
      if (params.prompt) prompt.value = params.prompt
      if (params.lora) loras.value = [{ id: params.lora, weight: 1 }]
      else if (params.model) loras.value = []
    }
    try {
      const [list, sources] = await Promise.all([
        api<{ models: CatalogItem[] }>('/api/inference/media/catalog'),
        api<MediaProvider[]>(native ? '/api/inference/media/providers' : '/api/providers/').catch(() => []),
        sync(!working.value && !model.value),
        refreshQueue(),
      ])
      if (destroyed || ticket !== sequence) return
      catalog.value = list.models.filter((m) => m.kind === kind)
      const previous = providerModels.value
      providers.value = sources.filter((p) => p.is_enabled && (!native || p.native))
      if (online.value && !working.value && provider.value && (params.type || 'image') === kind) {
        const removed = previous.includes(model.value) && !providerModels.value.includes(model.value)
        if (!model.value || (hasCatalog.value && removed && !params.model))
          model.value = providerModels.value[0] || ''
        void readLocalModels()
      }
    } catch (e) {
      failed.value = humanError(e)
    }
  }
  let familySeq = 0
  watch(
    family,
    async (pick) => {
      const ticket = ++familySeq
      const filter = pick ? '?family=' + encodeURIComponent(pick) : ''
      const [l, c] = await Promise.allSettled([
        api('/api/models/diffusion-loras' + filter),
        video ? Promise.resolve(null) : api('/api/models/diffusion-controlnets' + filter),
      ])
      if (ticket !== familySeq) return
      adapters.value = l.status === 'fulfilled' ? l.value?.loras || [] : []
      controlnets.value = c.status === 'fulfilled' ? c.value?.controlnets || [] : []
    },
    { immediate: true }
  )
  watch(
    () => route.key,
    () => {
      void initialise()
    },
    { immediate: true }
  )
  onActivated(() => {
    if (!visible) {
      visible = true
      void sync().catch((e) => (failed.value = humanError(e)))
      void refreshQueue()
    }
  })
  onDeactivated(() => {
    visible = false
    clearTimeout(queueTimer)
  })
  onBeforeUnmount(() => {
    destroyed = true
    sequence++
    loadControl?.abort()
    clearTimeout(pollTimer)
    clearTimeout(queueTimer)
  })
  watch([model, file, engine, extraLoad, memory, providerId], () => {
    plan.value = undefined
    failed.value = ''
  })

  // Older local providers may only have chat models saved. Discover media
  // on selection without writing settings or overriding an explicit deselection.
  let modelRequest = 0
  async function readLocalModels() {
    const ticket = ++modelRequest
    readingModels.value = false
    const source = provider.value
    if (!source?.loopback || providerModels.value.length || hasCatalog.value) return
    readingModels.value = true
    try {
      const data = await api('/api/providers/models', { provider_id: source.id, include_media_models: true })
      if (destroyed || ticket !== modelRequest || source !== provider.value) return
      source[mediaKey] = data[mediaKey] || []
      if (!model.value && !working.value) model.value = providerModels.value[0] || ''
      if (data.media_warning) failed.value = data.media_warning
    } catch (error) {
      if (ticket === modelRequest && source === provider.value) failed.value = humanError(error)
    } finally {
      if (ticket === modelRequest) readingModels.value = false
    }
  }

  function switchProvider() {
    model.value = providerId.value ? providerModels.value[0] || '' : status.value.repo_id || ''
    if (!native) return
    void readLocalModels()
    file.value = ''
    if (video) {
      if (providerId.value) {
        width.value = undefined
        height.value = undefined
      } else {
        const defaults = status.value.defaults
        if (defaults?.default_resolution) [width.value, height.value] = defaults.default_resolution
        frames.value = defaults?.num_frames
        fps.value = defaults?.fps
      }
    }
  }
  function loadPayload() {
    const selected = file.value.trim()
    return {
      model_path: model.value.trim(),
      memory_mode: memory.value,
      engine: video ? undefined : engine.value,
      gguf_filename: selected || undefined,
      model_kind: selected ? (/\.gguf$/i.test(selected) ? 'gguf' : 'single_file') : undefined,
      loras: video && loras.value.length ? loras.value : undefined,
      ...extraOptions(extraLoad.value, supported.load),
    }
  }
  async function check() {
    if (!model.value.trim() || working.value) return
    task.value = 'plan'
    failed.value = ''
    try {
      plan.value = await api<Plan>(root + '/download-plan', loadPayload())
    } catch (e) {
      failed.value = humanError(e)
    } finally {
      task.value = ''
    }
  }
  async function load() {
    if (!model.value.trim() || working.value) return
    task.value = 'load'
    failed.value = ''
    progress.value = {}
    const token = (loadId.value = newID())
    try {
      const params = loadPayload()
      let download: { download?: boolean; revision?: string; hub_source?: string; download_files?: string[] } = {}
      if (native) {
        loadControl = new AbortController()
        const current = (plan.value = await api<Plan>(
          root + '/download-plan',
          params,
          'POST',
          undefined,
          loadControl.signal
        ))
        if (current.incompatible_reason || current.plan_failed)
          throw new Error(current.incompatible_reason || '无法确定所需文件。')
        if (current.total_bytes) {
          const files = current.entries.flatMap((e) => e.files || [])
          if (
            !(await confirmAction(
              '需要下载 ' + bytes(current.total_bytes) + ' 的模型文件。继续下载？\n' + files.join('、')
            ))
          )
            return
          download = {
            download: true,
            revision: current.revision,
            hub_source: current.hub_source,
            download_files: files,
          }
        }
        if (destroyed || stopping.value) return
        const poll = async () => {
          const value = await api<Progress>(root + '/load-progress').catch(() => undefined)
          if (destroyed || loadId.value !== token || stopping.value) return
          if (value && value.phase !== 'ready') progress.value = value
          pollTimer = setTimeout(poll, 800)
        }
        pollTimer = setTimeout(poll, 420)
      }
      const result = await api<RenderStatus>(
        root + '/load',
        { ...params, ...download, load_token: token },
        'POST',
        undefined,
        loadControl?.signal
      )
      if (destroyed) return
      status.value = result
      let empty = 0
      while (!result.loaded && !destroyed && !stopping.value) {
        await delay(850)
        if (destroyed) return
        const p = await api<Progress>(root + '/load-progress')
        progress.value = p
        if (p.phase === 'error' || p.error) throw new Error(p.error || '加载失败')
        if (p.phase === 'ready') break
        if (!p.phase) {
          await sync()
          if (status.value.loaded) break
          if (++empty > 4) throw new Error('加载进程已结束，但未检测到常驻模型。')
        } else empty = 0
      }
      await sync(true)
      if (status.value.loaded && !stopping.value) {
        model.value = status.value.display_repo_id || status.value.repo_id || model.value
        if (native) plan.value = undefined
        notify(native ? '已选用模型，生成时启动引擎' : '模型已加载')
      }
    } catch (e) {
      if (!stopping.value) failed.value = humanError(e)
    } finally {
      clearTimeout(pollTimer)
      loadControl = undefined
      task.value = ''
      loadId.value = ''
      stopping.value = false
      progress.value = {}
    }
  }

  async function unload() {
    if (
      working.value ||
      !(await confirmAction(
        (native ? '取消选用 ' : '从内存卸载 ') + (status.value.display_repo_id || status.value.repo_id) + '？'
      ))
    )
      return
    task.value = 'unload'
    failed.value = ''
    try {
      await api(root + '/unload', {
        expected_load_id: status.value.resident_load_id || status.value.load_id || undefined,
      })
      await sync()
    } catch (e) {
      failed.value = humanError(e)
    } finally {
      task.value = ''
    }
  }

  function payload() {
    if (!prompt.value.trim()) throw new Error('请输入提示词。')
    if ((width.value && !height.value) || (height.value && !width.value)) throw new Error('请同时设置宽度和高度。')
    const src = references
    if (online.value) {
      if (!provider.value) throw new Error('请重新选择可用的媒体提供商。')
      if (video && (src.last || src.videos.length || src.audios.length || src.continuation || src.images.length))
        throw new Error('在线视频仅支持首帧，请先移除其他参考素材。')
      if (!video && src.last && !src.first) throw new Error('请选择蒙版对应的原图。')
      if (src.control) throw new Error('在线图片不支持 ControlNet，请先移除控制图。')
      return {
        prompt: prompt.value.trim(),
        provider_id: providerId.value,
        model: model.value,
        width: width.value || undefined,
        height: height.value || undefined,
        first_frame: (video && src.first) || undefined,
        seconds: (video && seconds.value) || undefined,
        batch_size: video ? undefined : batch.value,
        init_image: (!video && src.first) || undefined,
        mask_image: (!video && src.last) || undefined,
        reference_images: !video && src.images.length ? src.images : undefined,
      }
    }
    const common = {
      expected_load_id: native ? status.value.load_id : undefined,
      prompt: prompt.value.trim(),
      negative_prompt: negative.value.trim() || undefined,
      width: width.value || undefined,
      height: height.value || undefined,
      steps: steps.value || undefined,
      guidance: typeof guidance.value === 'number' ? guidance.value : undefined,
      seed: typeof seed.value === 'number' ? seed.value : -1,
      live_preview: preview.value,
      reference_images: src.images.length ? src.images : undefined,
      ...extraOptions(extraGenerate.value, supported[kind]),
    }
    if (video)
      return {
        ...common,
        num_frames: frames.value || undefined,
        fps: fps.value || undefined,
        first_frame: src.first || undefined,
        last_frame: src.last || undefined,
        continuation_video: src.continuation || undefined,
        reference_videos: src.videos.length ? src.videos.map((video) => ({ video })) : undefined,
        reference_audios: src.audios.length ? src.audios : undefined,
      }
    if (src.last && !src.first) throw new Error('请先选择一张原图，再添加蒙版。')
    if (src.control && !controlId.value) throw new Error('请选择 ControlNet 模型。')
    return {
      ...common,
      batch_size: batch.value,
      init_image: src.first || undefined,
      mask_image: src.last || undefined,
      strength: src.first && !workflow.value ? strength.value : undefined,
      workflow: workflow.value || undefined,
      sampler: sampler.value === 'default' ? undefined : sampler.value,
      schedule_type: schedule.value || undefined,
      hires: hires.value ? { scale: scale.value, denoise: denoise.value } : undefined,
      loras: loras.value.length ? loras.value : undefined,
      controlnet: src.control
        ? {
            id: controlId.value,
            image: src.control,
            control_type: controlType.value,
            strength: controlStrength.value,
          }
        : undefined,
      provider_id: providerId.value || undefined,
      model: providerId.value ? model.value : undefined,
    }
  }
  async function generate(enqueue = false) {
    if (working.value || !canGenerate.value) return
    progress.value = {}
    failed.value = ''
    task.value = enqueue ? 'queue' : 'generate'
    try {
      const id = (generationId.value = native ? newID() : '')
      const data = { ...payload(), cancel_id: id || undefined }
      if (enqueue) {
        await api(root + '/queue', data)
        notify('已添加到生成队列')
        await refreshQueue()
        return
      }
      if (video) {
        const started = await api<{ video_id: string; status: string; video?: MediaRecord }>(
          root + '/generate',
          data
        )
        if (started.video) {
          results.value = [started.video]
          return
        }
        if (!started.video_id) throw new Error('运行环境没有返回视频任务编号。')
        videoId.value = started.video_id
        if (started.status === 'queued') await refreshQueue()
        while (!destroyed && !stopping.value) {
          await delay(1200)
          if (destroyed || stopping.value) break
          const poll = await api<Progress>(
            root +
              '/generate-progress?video_id=' +
              encodeURIComponent(started.video_id) +
              '&preview=' +
              preview.value
          )
          if (poll.video_id && poll.video_id !== started.video_id) continue
          progress.value = poll
          if (poll.error) throw new Error(poll.error)
          if (poll.video) {
            results.value = [poll.video]
            break
          }
          if (['cancelled', 'error', 'failed'].includes(poll.phase || '')) throw new Error('视频任务已停止。')
          if (!poll.active) {
            await refreshQueue()
            const row = queue.value.find((j) => j.video_id === started.video_id)
            if (row?.status === 'failed' || row?.status === 'cancelled')
              throw new Error(row.error || '视频任务已停止。')
            if (!row && !poll.phase) throw new Error('无法定位该视频任务，请刷新生成记录。')
          }
        }
      } else {
        const progressCheck = async () => {
          try {
            const p = await api<Progress>(
              root +
                '/generate-progress?preview=' +
                preview.value +
                (id ? '&cancel_id=' + encodeURIComponent(id) : '')
            )
            if (task.value === 'generate' && generationId.value === id) progress.value = p
          } catch {
            /* Direct response carries actual generation errors. */
          }
          if (!destroyed && task.value === 'generate' && generationId.value === id)
            pollTimer = setTimeout(progressCheck, 950)
        }
        pollTimer = setTimeout(progressCheck, 650)
        const generated = await api<{ images: MediaRecord[]; grid?: MediaRecord }>(root + '/generate', data)
        results.value = generated.grid ? [generated.grid, ...generated.images] : generated.images
      }
      if (!stopping.value) notify('生成完成')
    } catch (e) {
      if (!stopping.value) failed.value = humanError(e)
    } finally {
      clearTimeout(pollTimer)
      progress.value = {}
      task.value = ''
      videoId.value = ''
      generationId.value = ''
      if (native && !destroyed) void refreshQueue()
      stopping.value = false
      revision.value++
      if (!destroyed) void sync().catch((e) => (failed.value = humanError(e)))
    }
  }
  async function cancel() {
    if (stopping.value) return
    stopping.value = true
    try {
      if (task.value === 'load' && loadId.value) {
        if (native) loadControl?.abort()
        else await api(root + '/unload', { expected_load_id: loadId.value })
      } else if (task.value === 'generate') {
        if (video && !videoId.value) {
          stopping.value = false
          return
        }
        const result = await api(
          root + '/generate/cancel' + (providerId.value ? '?target=connection' : ''),
          video ? { video_id: videoId.value } : native ? { cancel_id: generationId.value } : {}
        )
        if (!result.cancelled) stopping.value = false
      }
    } catch (e) {
      stopping.value = false
      notify(humanError(e), 'error')
    }
  }
  function reuse(record: MediaRecord) {
    prompt.value = record.prompt
    negative.value = record.negative_prompt || ''
    width.value = record.width
    height.value = record.height
    steps.value = record.steps
    guidance.value = record.guidance
    frames.value = record.num_frames
    fps.value = record.fps
    seed.value = record.seed ?? -1
    sampler.value = record.sampler || 'default'
    schedule.value = record.schedule_type || ''
    if (!status.value.loaded) model.value = record.model
    notify('已复用提示词和主要参数')
  }
  return reactive({
    native,
    online,
    seconds,
    switchProvider,
    engine,
    model,
    file,
    status,
    progress,
    task,
    loadId,
    videoId,
    failed,
    memory,
    extraLoad,
    extraGenerate,
    providers,
    providerId,
    provider,
    providerModels,
    readingModels,
    readLocalModels,
    catalog,
    prompt,
    negative,
    width,
    height,
    frames,
    fps,
    steps,
    guidance,
    seed,
    batch,
    sampler,
    schedule,
    strength,
    workflow,
    hires,
    scale,
    denoise,
    controlId,
    controlType,
    controlStrength,
    preview,
    loras,
    adapters,
    controlnets,
    references,
    results,
    queue,
    revision,
    stopping,
    plan,
    family,
    picked,
    canGenerate,
    working,
    fraction,
    activity,
    sync,
    refreshQueue,
    queueAction,
    check,
    load,
    unload,
    generate,
    cancel,
    reuse,
    advanced: { load: supported.load, generate: supported[kind] },
  })
}
