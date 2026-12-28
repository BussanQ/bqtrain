import { computed, onActivated, onBeforeUnmount, onDeactivated, reactive, ref, watch } from 'vue'
import { alertError, api, confirmAction, notify, request, route } from '../api'
import { bytes, humanError, newID, type Provider } from './protocol'
import {
  audioPath as root,
  readTranscript,
  sourceRef,
  workflows,
  type Workflow,
  type Source,
  type Transcript,
  type Voice,
} from './audio'
import { extraOptions, mediaLoopback, phaseLabels, type CatalogItem, type MediaRecord, type Plan } from './media'

interface SttEngine {
  loaded_model?: string
  variants?: Record<string, string[]>
  downloaded_variants?: Record<string, string[]>
  gguf_variant?: string
  context_length?: number
  load_id?: string
  default_device?: string
  available: boolean
  translate?: boolean
  custom_repo?: boolean
  device?: string
  models: string[]
  downloaded_models?: string[]
  default_model?: string
  download?: {
    downloading: boolean
    model?: string
    bytes_done?: number
    bytes_total?: number
    error?: string
    cancelled?: boolean
    download_id?: string
  }
}
interface SpeechStatus {
  loaded?: boolean
  model_identifier?: string
  active_model?: string
  audio_type?: string
  is_audio?: boolean
  audio_workflows?: string[]
  audio_options?: { variant?: string; voices?: string[] }
  device?: string
  available?: boolean
  load_id?: string
}
interface AudioResult {
  clips: { id: string; role: string; duration_s: number; sample_rate: number }[]
  model: string
  audio?: { format: string; data: string }
  warnings?: string[]
  ignored_options?: string[]
}
type SttEngineName = 'transformers' | 'gguf' | 'mtmd' | 'audiocpp'
type Operation = 'load' | 'download' | 'run' | 'plan' | 'unload' | 'fetch' | ''
const enc = encodeURIComponent
const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms))
const optionalNumber = (n: number | undefined) => (typeof n === 'number' && Number.isFinite(n) ? n : undefined)

export function useAudio() {
  const workflow = ref<Workflow>('transcribe')
  const stt = computed(() => workflow.value === 'transcribe')
  const music = computed(() => workflow.value === 'music')
  const tts = computed(() => ['clone', 'speak'].includes(workflow.value))
  const engines = ref<Partial<Record<SttEngineName, SttEngine>>>({})
  const diarization = ref<{ available: boolean; downloaded: boolean }>({ available: false, downloaded: false })
  const translateSpeech = ref(false)
  const engine = ref<SttEngineName>('gguf')
  const current = computed(() => engines.value[engine.value])
  const status = ref<SpeechStatus>({})
  const catalog = ref<CatalogItem[]>([])
  const voices = ref<Voice[]>([])
  const sources = ref<Provider[]>([])
  const taskProvider = computed(() => !stt.value && workflow.value !== 'speak')
  const providers = computed(() => (taskProvider.value ? sources.value.filter(mediaLoopback) : sources.value))
  const providerId = ref('')
  const provider = computed(() => providers.value.find((p) => p.id === providerId.value))
  const systemVoices = ref<{ id: string; name: string }[]>([])
  const systemVoice = ref('')
  const useTaskAudio = ref(false)
  const selectedSpeech = ref('')
  const selectedRow = computed(() =>
    !providerId.value && !stt.value ? catalog.value.find((item) => item.id === selectedSpeech.value) : undefined
  )
  const requiresText = computed(
    () =>
      !['transcribe', 'convert', 'separate'].includes(workflow.value) &&
      !(workflow.value === 'edit' && ['dots_tts', 'firered_audio'].includes(selectedRow.value?.family || ''))
  )
  const systemSpeech = computed(() => selectedRow.value?.family === 'say' && workflow.value === 'speak')
  const localAudio = computed(() => !providerId.value && !stt.value && !systemSpeech.value)
  const offersTaskAudio = computed(
    () => workflow.value === 'speak' && !!provider.value && mediaLoopback(provider.value)
  )
  const audioCpp = computed(
    () => localAudio.value || taskProvider.value || (offersTaskAudio.value && useTaskAudio.value)
  )
  const advanced = audioCpp
  const remoteModels = ref<string[]>([])
  const remoteVoices = ref<{ id: string; name: string }[]>([])
  const remoteVoice = ref('')
  const selectedStt = ref('')
  const remoteModel = ref('')
  const selected = computed({
    get: () => (providerId.value ? remoteModel.value : stt.value ? selectedStt.value : selectedSpeech.value),
    set: (v) => {
      if (providerId.value) remoteModel.value = v
      else if (stt.value) selectedStt.value = v
      else selectedSpeech.value = v
    },
  })
  const activeSpeech = computed(() =>
    status.value.is_audio ? status.value.model_identifier || status.value.active_model || '' : ''
  )
  const active = computed(() => (stt.value ? current.value?.loaded_model : activeSpeech.value))
  const models = computed(() => {
    if (providerId.value) return Array.from(new Set([...remoteModels.value, ...(provider.value?.models || [])]))
    const task = stt.value ? 'asr' : music.value ? 'music' : workflow.value === 'separate' ? 'sep' : 'tts'
    const rows = catalog.value
      .filter((x) => x.workflows?.includes(workflow.value) || (!x.workflows?.length && x.task === task))
      .map((x) => x.id)
    return Array.from(
      new Set(stt.value ? [...(current.value?.models || []), ...(current.value?.downloaded_models || [])] : rows)
    )
  })
  const device = ref('default')
  const variant = ref('')
  const contextLength = ref(0)
  const variants = computed(
    () => (stt.value ? current.value?.variants?.[selected.value] : selectedRow.value?.variants) || []
  )
  const quant = computed(() => variant.value || variants.value[0] || '')
  const downloaded = computed(() => {
    if (variants.value.length) {
      const cached = stt.value
        ? current.value?.downloaded_variants?.[selected.value]
        : selectedRow.value?.downloaded_variants
      return !!cached?.includes(quant.value)
    }
    return stt.value
      ? !!current.value?.downloaded_models?.includes(selected.value)
      : !!selectedRow.value?.downloaded
  })
  const matches = computed(() => {
    if (systemSpeech.value) return true
    if (active.value !== selected.value || !selected.value) return false
    if (stt.value) {
      const deviceName = device.value === 'default' ? current.value?.default_device : device.value
      return (
        current.value?.device === deviceName &&
        (!variants.value.length ||
          quant.value.toLowerCase() === (current.value?.gguf_variant || variants.value[0]).toLowerCase()) &&
        (engine.value !== 'mtmd' || current.value?.context_length === (contextLength.value || 4096))
      )
    }
    return (
      (device.value === 'default' ? 'auto' : device.value) === status.value.device &&
      quant.value === status.value.audio_options?.variant &&
      !!status.value.audio_workflows?.includes(workflow.value)
    )
  })
  const language = ref('')
  const title = ref('')
  const speakers = ref(false)
  const timestamps = ref(false)
  const accent = ref('')
  const source = ref<Source>()
  const reference = ref<Source>()
  const emotion = ref<Source>()
  const referenceText = ref('')
  const text = ref('')
  const instructions = ref('')
  const options = ref('')
  const speed = ref<number>()
  const seed = ref<number>()
  const maxTokens = ref<number>()
  const song = reactive({
    mode: 'song',
    lyrics: '',
    duration: 30,
    instrumental: false,
    variations: 1,
    action: 'repaint',
    start: 0,
    end: 5,
    strength: 0.65,
    extend: 10,
  })
  const conversion = reactive({ mode: 'speech', pitch: 0, auto: false, style: 'source', voice: '' })
  const edit = reactive({ mode: 'words', markup: '', delivery: '', pitch: undefined as number | undefined })
  const needsSource = computed(
    () =>
      stt.value ||
      ['edit', 'convert', 'separate'].includes(workflow.value) ||
      (music.value && song.mode === 'edit')
  )
  const transferring = reactive({ source: false, reference: false, emotion: false })
  const inputBusy = computed(() => Object.values(transferring).some(Boolean))
  const working = ref<Operation>('')
  const problem = ref('')
  const notice = ref('')
  const stopping = ref(false)
  const stage = ref('')
  const percentage = ref(0)
  const revision = ref(0)
  const result = ref<AudioResult>()
  const transcript = ref<Transcript>()
  const partial = ref('')
  const plan = ref<Plan>()
  const nativeProgress = ref<SttEngine['download']>()
  const download = computed(() => nativeProgress.value ?? current.value?.download)
  const progress = computed(() => {
    const d = download.value
    if (working.value === 'download' && d?.bytes_total && d.bytes_done) return d.bytes_done / d.bytes_total
    return percentage.value
  })
  const activity = computed(() =>
    stopping.value
      ? '正在停止'
      : stage.value ||
        {
          load: '正在加载',
          download: '正在下载',
          run: stt.value ? '正在转写' : '正在生成',
          plan: '计算文件大小',
          unload: '正在卸载',
          fetch: '更新列表',
          '': '',
        }[working.value]
  )
  const ready = computed(
    () =>
      !inputBusy.value &&
      !working.value &&
      !!selected.value.trim() &&
      (!providerId.value || !!provider.value) &&
      (!!providerId.value || matches.value) &&
      (!requiresText.value || !!text.value.trim()) &&
      (workflow.value !== 'edit' || selectedRow.value?.family !== 'dots_tts' || !!edit.markup.trim()) &&
      (workflow.value !== 'edit' ||
        selectedRow.value?.family !== 'firered_audio' ||
        edit.mode === 'delivery' ||
        !!edit.delivery.trim()) &&
      (!needsSource.value || !!source.value) &&
      (workflow.value !== 'clone' || !!reference.value) &&
      (workflow.value !== 'convert' || !!reference.value || !!conversion.voice)
  )
  let ticket = 0
  let disposed = false
  let visible = true
  let operationId = ''
  let controller: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined

  async function updateStatus() {
    const [recognition, main] = await Promise.allSettled([
      api<Partial<Record<SttEngineName, SttEngine>>>(root + '/stt/status'),
      api<SpeechStatus>(root + '/status'),
    ])
    if (disposed) return
    const first = !selectedStt.value
    if (main.status === 'fulfilled') {
      status.value = main.value
      if (!selectedSpeech.value && activeSpeech.value) selectedSpeech.value = activeSpeech.value
    }
    if (recognition.status === 'fulfilled') {
      const data = recognition.value as typeof engines.value & {
        active_engine?: SttEngineName
        diarization?: typeof diarization.value
      }
      engines.value = data
      if (data.diarization) diarization.value = data.diarization
      if (!selectedStt.value) {
        const selected =
          data.active_engine ||
          (['gguf', 'transformers', 'audiocpp', 'mtmd'] as const).find((k) => data[k]?.available)
        if (selected) engine.value = selected
      }
      if (!selectedStt.value)
        selectedStt.value =
          current.value?.loaded_model || current.value?.default_model || current.value?.models?.[0] || ''
    } else if (stt.value) throw recognition.reason
    if (main.status === 'rejected' && !stt.value) throw main.reason
    if (first) restoreSelection()
  }
  async function refreshVoices() {
    try {
      voices.value = (await api<{ voices: Voice[] }>(root + '/voices')).voices
    } catch (e) {
      alertError(e)
    }
  }
  async function enter() {
    if (route.page !== 'media') return
    const seq = ++ticket
    const params = route.params
    try {
      const [available, data, system] = await Promise.all([
        api<Provider[]>('/api/inference/media/providers').catch(() => []),
        api<{ models: CatalogItem[] }>(root + '/catalog').catch(() => ({ models: [] })),
        api<{ id: string; name: string }[]>(root + '/system-voices').catch(() => []),
        updateStatus(),
        refreshVoices(),
      ])
      if (seq !== ticket || disposed) return
      sources.value = available.filter((p) => p.is_enabled && p.native)
      catalog.value = data.models
      systemVoices.value = system
      if (!selectedSpeech.value) selectedSpeech.value = data.models.find((v) => v.family === 'say')?.id || ''
      if (!stt.value) chooseSpeech()
      if (!working.value && params.type === 'audio' && (params.model || params.workflow || params.provider)) {
        const item = catalog.value.find((m) => m.id === params.model)
        const task = item?.task
        workflow.value = Object.hasOwn(workflows, params.workflow)
          ? (params.workflow as Workflow)
          : task === 'music'
            ? 'music'
            : task === 'asr'
              ? 'transcribe'
              : task === 'sep'
                ? 'separate'
                : (item?.workflows?.[0] as Workflow) || 'speak'
        if (task === 'asr' && item) engine.value = item.engine === 'audiocpp' ? 'audiocpp' : 'gguf'
        providerId.value = params.provider || ''
        if (params.model) selected.value = params.model
        variant.value = params.gguf_variant || ''
        if (params.prompt) text.value = params.prompt
        if (params.input && params.workflow === 'transcribe') {
          source.value = { id: params.input, kind: 'input', name: params.name || '视频音频.wav' }
        }
      }
    } catch (e) {
      if (seq === ticket) problem.value = humanError(e)
    }
  }
  watch(() => route.key, enter, { immediate: true })
  onActivated(() => {
    if (!visible) {
      visible = true
      void updateStatus().catch(alertError)
    }
  })
  onDeactivated(() => {
    visible = false
  })
  onBeforeUnmount(() => {
    disposed = true
    ticket++
    controller?.abort()
    clearTimeout(timer)
  })
  watch(
    workflow,
    () => {
      providerId.value = ''
      if (!stt.value) chooseSpeech()
      restoreSelection()
      referenceText.value = reference.value?.transcript || ''
      problem.value = ''
      notice.value = ''
    },
    { flush: 'sync' }
  )
  watch(
    providerId,
    () => {
      useTaskAudio.value = false
      remoteModel.value = ''
      remoteVoice.value = ''
      remoteModels.value = []
      remoteVoices.value = []
    },
    { flush: 'sync' }
  )
  watch(
    engine,
    () => {
      variant.value = ''
      translateSpeech.value = false
      if (device.value === 'gpu' && engine.value !== 'transformers') device.value = 'default'
      selectedStt.value =
        current.value?.loaded_model || current.value?.default_model || current.value?.models?.[0] || ''
    },
    { flush: 'sync' }
  )
  function chooseSpeech() {
    const choices = models.value
    if (activeSpeech.value && choices.includes(activeSpeech.value)) selectedSpeech.value = activeSpeech.value
    else if (!choices.includes(selectedSpeech.value)) selectedSpeech.value = choices[0] || ''
  }
  function restoreSelection() {
    const same = active.value === selected.value
    const v = same ? (stt.value ? current.value?.gguf_variant : status.value.audio_options?.variant) : undefined
    variant.value = v && variants.value.includes(v) && v !== variants.value[0] ? v : ''
    if (stt.value) {
      contextLength.value = same && current.value?.context_length !== 4096 ? current.value?.context_length || 0 : 0
      if (same && current.value?.device)
        device.value = current.value.default_device === current.value.device ? 'default' : current.value.device
    } else {
      device.value = (same ? status.value.device : undefined) || 'auto'
    }
  }
  watch(
    [selected, engine],
    () => {
      restoreSelection()
      if (providerId.value) return
      remoteVoice.value = ''
      if (!stt.value) {
        conversion.voice = ''
        conversion.style = 'source'
        conversion.mode = 'speech'
        conversion.auto = false
        conversion.pitch = 0
        edit.mode = 'words'
        if (selectedRow.value?.family === 'stable_audio') {
          song.action = 'inpaint'
          song.mode = selected.value.endsWith('-sfx') ? 'sfx' : 'song'
        }
        if (selectedRow.value?.family === 'ace_step') {
          song.action = 'repaint'
          song.mode = 'song'
        }
      }
    },
    { flush: 'sync' }
  )
  watch(reference, (src) => {
    referenceText.value = src?.transcript || ''
  })
  watch([selected, device, variant, contextLength], () => {
    plan.value = undefined
    problem.value = ''
    notice.value = ''
  })

  function sttPayload() {
    return {
      model: selected.value.trim(),
      engine: engine.value,
      load_token: operationId,
      device: device.value,
      gguf_variant: variant.value.trim() || undefined,
      context_length: contextLength.value || 0,
    }
  }
  function loadPayload() {
    return {
      model_path: selected.value.trim(),
      gguf_variant: variant.value.trim() || undefined,
      device: device.value,
      load_token: operationId,
      use_saved_settings: true,
    }
  }
  async function perform(name: Operation, fn: () => Promise<void>) {
    if (working.value) return
    problem.value = ''
    notice.value = ''
    working.value = name
    stage.value = ''
    percentage.value = 0
    stopping.value = false
    operationId = newID()
    try {
      await fn()
    } catch (e) {
      if (!stopping.value) problem.value = humanError(e)
    } finally {
      if (stopping.value) notice.value = '请求已停止'
      clearTimeout(timer)
      working.value = ''
      operationId = ''
      stage.value = ''
      controller = undefined
      stopping.value = false
      percentage.value = 0
      if (!disposed && name !== 'download') void updateStatus().catch(alertError)
    }
  }
  function fetchProvider(listVoices = false) {
    if (!provider.value) return
    return perform('fetch', async () => {
      const path = '/api/providers/' + enc(providerId.value)
      if (listVoices) remoteVoices.value = await api(path + '/voices?model=' + enc(selected.value))
      else remoteModels.value = (await api<{ id: string }[]>(path + '/speech-models')).map((m) => m.id)
      notify('列表已更新')
    })
  }
  function check() {
    if (!selected.value || providerId.value) return
    if (!stt.value)
      return perform('plan', async () => {
        plan.value = await api<Plan>(root + '/download-plan', loadPayload())
      })
    return transfer(false)
  }
  function transfer(diar: boolean) {
    return perform('download', async () => {
      const payload = diar ? { engine: 'diarization' as const, model: 'sortformer' } : sttPayload()
      operationId = ''
      controller = new AbortController()
      const currentPlan = await api<Plan & { repo_id: string; files: string[] }>(
        root + '/stt/download',
        { ...payload, preview: true },
        'POST',
        undefined,
        controller.signal
      )
      if (
        stopping.value ||
        !(await confirmAction(
          '从 ' +
            currentPlan.repo_id +
            ' 获取 ' +
            currentPlan.files.length +
            ' 个转写文件，最多下载 ' +
            bytes(currentPlan.total_bytes) +
            '。继续？',
          '下载转写模型'
        )) ||
        stopping.value
      )
        return
      controller = undefined
      const data = await api(root + '/stt/download', {
        ...payload,
        hub_source: currentPlan.hub_source,
        revision: currentPlan.revision,
      })
      operationId = data.download_id || ''
      if (stopping.value) {
        await api(root + '/stt/download/cancel', { ...payload, download_id: operationId || undefined })
        return
      }
      if (data.native_models) {
        try {
          nativeProgress.value = data
          while (!disposed && !stopping.value && nativeProgress.value?.downloading) {
            await wait(1050)
            if (disposed || stopping.value) return
            nativeProgress.value = await api(root + '/stt/download-status?download_id=' + enc(operationId))
          }
          if (nativeProgress.value?.error) throw new Error(nativeProgress.value.error)
          if (!disposed && !stopping.value && !nativeProgress.value?.cancelled) {
            if (payload.engine === 'diarization') {
              await updateStatus()
              notify('说话人模型已下载')
              return
            }
            await updateStatus()
            notify('转写模型已下载')
          }
        } finally {
          nativeProgress.value = undefined
        }
        return
      }
      do {
        await wait(1050)
        if (disposed || stopping.value) return
        await updateStatus()
        if (download.value?.error) throw new Error(download.value.error)
        if (download.value?.cancelled) return
      } while (download.value?.downloading)
      notify('转写模型已下载')
    })
  }
  function load() {
    if (!selected.value || providerId.value) return
    return perform('load', async () => {
      if (stt.value) {
        controller = new AbortController()
        await request(root + '/stt/load', sttPayload(), 'POST', {}, controller.signal).then((r) => r.text())
      } else {
        const id = operationId
        const params = loadPayload()
        controller = new AbortController()
        const { signal } = controller
        const next = (plan.value = await api<Plan>(root + '/download-plan', params, 'POST', undefined, signal))
        if (next.incompatible_reason || next.plan_failed)
          throw new Error(next.incompatible_reason || '无法获取音频模型文件清单')
        const files = next.entries.flatMap((e) => e.files || [])
        if (
          files.length &&
          !(await confirmAction(
            '从 ' +
              next.entries[0].repo_id +
              ' 下载 ' +
              bytes(next.total_bytes) +
              ' 模型文件？\n' +
              files[0] +
              (files.length > 1 ? '\n另含 ' + (files.length - 1) + ' 个配套文件。' : ''),
            '下载音频模型'
          ))
        )
          return
        if (signal.aborted || disposed || stopping.value) return
        async function poll() {
          try {
            const p = await api(root + '/load-progress')
            if (id !== operationId || disposed) return
            stage.value = phaseLabels[p.phase] || p.phase || ''
            percentage.value =
              p.fraction || (p.expected_bytes ? Math.min(1, p.downloaded_bytes / p.expected_bytes) : 0)
          } catch {
            /* The load response contains any terminal failure. */
          }
          if (id === operationId && !disposed) timer = setTimeout(poll, 950)
        }
        timer = setTimeout(poll, 700)
        const loaded = await api(
          root + '/load',
          {
            ...params,
            download: !!files.length,
            revision: next.revision,
            hub_source: next.hub_source,
            download_files: files,
          },
          'POST',
          undefined,
          signal
        )
        plan.value = undefined
        if (files.length) catalog.value = (await api<{ models: CatalogItem[] }>(root + '/catalog')).models
        if (loaded?.status === 'error') throw new Error(loaded.message || '加载失败')
      }
      if (!stopping.value) {
        await updateStatus()
        notify('已选用模型')
      }
    })
  }
  async function unload() {
    const id = active.value
    if (!id || !(await confirmAction('取消选用 ' + id + '？'))) return
    return perform('unload', async () => {
      if (stt.value)
        await api(
          root +
            '/stt/unload?engine=' +
            enc(engine.value) +
            '&model=' +
            enc(id) +
            '&load_id=' +
            enc(current.value?.load_id || ''),
          undefined,
          'POST'
        )
      else await api(root + '/unload', { model_path: id, load_id: status.value.load_id })
    })
  }
  async function stop() {
    if (!working.value || stopping.value) return
    stopping.value = true
    try {
      if (controller) controller.abort()
      if (working.value === 'load' && !stt.value && !controller)
        await api(root + '/unload', { model_path: selected.value, cancel_load_request_id: operationId })
      else if (working.value === 'download' && operationId)
        await api(root + '/stt/download/cancel', { ...sttPayload(), download_id: operationId || undefined })
      else if (working.value === 'run' && !controller) await api(root + '/cancel', { cancel_id: operationId })
    } catch (e) {
      stopping.value = false
      alertError(e)
    }
  }
  async function transcribe() {
    if (!source.value) return
    transcript.value = undefined
    partial.value = ''
    controller = new AbortController()
    const payload = {
      source: sourceRef(source.value),
      model: selected.value.trim(),
      language: language.value.trim() || undefined,
      title: title.value.trim() || undefined,
      timestamps: timestamps.value,
      speakers: speakers.value,
      translate: translateSpeech.value && !!(providerId.value || current.value?.translate),
      speaker_accent: accent.value.trim() || undefined,
      ...(providerId.value
        ? { provider_id: providerId.value }
        : {
            engine: engine.value,
            device: device.value,
            context_length: contextLength.value || 0,
            load_id: current.value?.load_id,
          }),
    }
    const response = await request(
      root + '/transcribe/source',
      payload,
      'POST',
      { Accept: 'application/x-ndjson' },
      controller.signal
    )
    if (!response.body) throw new Error('转写未返回数据流。')
    const complete = await readTranscript(response.body, (event) => {
      if (event.text != null) partial.value = event.text
      if (event.phase)
        stage.value =
          (
            {
              transcribing: '正在转写',
              diarizing: '正在区分说话人',
              downloading_aligner: '下载时间轴模型',
            } as Record<string, string>
          )[event.phase] ||
          phaseLabels[event.phase] ||
          event.phase
      if (event.duration && event.processed_seconds) percentage.value = event.processed_seconds / event.duration
    })
    if (complete.record?.id) transcript.value = complete.record
    else if (!partial.value.trim()) notice.value = '未检测到可转写的语音。'
    else notice.value = '转写结果未存入历史，可复制或导出文本。'
    revision.value++
  }
  function generatePayload() {
    const flow = workflow.value
    const common = {
      model: selected.value.trim(),
      workflow: flow,
      cancel_id: operationId,
      text: requiresText.value ? text.value.trim() : undefined,
    }
    const speech = {
      instructions:
        !localAudio.value || ['qwen3_tts', 'voxcpm2', 'firered_audio'].includes(selectedRow.value?.family || '')
          ? instructions.value.trim() || undefined
          : undefined,
      speed: optionalNumber(speed.value),
    }
    if (systemSpeech.value)
      return { ...common, speed: optionalNumber(speed.value), voice: systemVoice.value || undefined }
    if (providerId.value && !audioCpp.value)
      return {
        ...common,
        ...speech,
        voice: remoteVoice.value.trim() || undefined,
        provider_id: providerId.value,
        version: provider.value?.updated_at,
      }
    const hints = options.value.trim() ? extraOptions(options.value) : undefined
    if (hints && Object.values(hints).some((v) => v !== null && typeof v === 'object'))
      throw new Error('每个音频参数须为数字、文本或布尔值。')
    const local = {
      ...common,
      ...(providerId.value
        ? { provider_id: providerId.value, audio_cpp: true, version: provider.value?.updated_at }
        : { load_id: status.value.load_id }),
      seed: optionalNumber(seed.value),
      options: hints,
    }
    const from = sourceRef(source.value)
    const ref = localAudio.value && flow === 'speak' ? undefined : sourceRef(reference.value)
    const reference_text = referenceText.value.trim() || undefined
    if (flow === 'separate') return { ...local, inputs: { source: from } }
    if (flow === 'convert')
      return {
        ...local,
        inputs: { source: from, target: conversion.voice ? undefined : ref, source_text: reference_text },
        convert: {
          mode: conversion.mode,
          pitch: conversion.auto ? undefined : optionalNumber(conversion.pitch),
          pitch_auto: conversion.auto,
          style: conversion.style,
          voice: conversion.voice || undefined,
        },
      }
    if (flow === 'edit')
      return {
        ...local,
        inputs: { source: from, reference_text },
        max_tokens: optionalNumber(maxTokens.value),
        edit:
          edit.mode === 'words'
            ? {
                mode: edit.mode,
                markup:
                  !localAudio.value || selectedRow.value?.family === 'dots_tts'
                    ? edit.markup.trim() || undefined
                    : undefined,
                instructions:
                  (!localAudio.value || selectedRow.value?.family === 'firered_audio') && edit.delivery.trim()
                    ? edit.delivery
                        .split('\n')
                        .map((s) => s.trim())
                        .filter(Boolean)
                    : undefined,
              }
            : { mode: edit.mode, speed: optionalNumber(speed.value), pitch_steps: optionalNumber(edit.pitch) },
      }
    if (flow === 'music') {
      const range = ['repaint', 'inpaint'].includes(song.action)
      const extend = ['extend', 'continue'].includes(song.action)
      if (song.mode === 'edit' && range && song.end <= song.start) throw new Error('结束时间应大于开始时间。')
      return {
        ...local,
        mode: song.mode,
        variations: song.variations,
        lyrics:
          selectedRow.value?.family !== 'stable_audio' && song.mode === 'song' && !song.instrumental
            ? song.lyrics.trim() || undefined
            : undefined,
        instrumental: song.mode === 'song' && song.instrumental,
        duration_s: song.mode !== 'edit' ? optionalNumber(song.duration) : undefined,
        inputs: song.mode === 'edit' ? { source: from } : undefined,
        edit:
          song.mode === 'edit'
            ? {
                action: song.action,
                strength: extend ? undefined : optionalNumber(song.strength),
                ranges: range ? [{ start_s: song.start, end_s: song.end }] : undefined,
                extend_s: extend ? song.extend : undefined,
              }
            : undefined,
      }
    }
    return {
      ...local,
      ...speech,
      voice: audioCpp.value && flow === 'speak' ? remoteVoice.value.trim() || undefined : undefined,
      language: language.value.trim() || undefined,
      max_tokens: optionalNumber(maxTokens.value),
      inputs: {
        reference: ref,
        reference_text: ref ? reference_text : undefined,
        emotion: localAudio.value ? undefined : sourceRef(emotion.value),
      },
    }
  }
  async function generate() {
    result.value = undefined
    controller = new AbortController()
    const response = await api<AudioResult>(root + '/run', generatePayload(), 'POST', undefined, controller.signal)
    if (stopping.value) return
    result.value = response
    notice.value = [
      ...(response.warnings || []),
      response.ignored_options?.length ? '模型忽略了 ' + response.ignored_options.join('、') : '',
    ]
      .filter(Boolean)
      .join('\n')
    revision.value++
    notify('音频生成完成')
  }
  function submit() {
    if (ready.value) return perform('run', stt.value ? transcribe : generate)
  }
  function removed(ids: string[]) {
    if (result.value) {
      result.value.clips = result.value.clips.filter((c) => !ids.includes(c.id))
      if (!result.value.clips.length) result.value = undefined
    }
    for (const slot of [source, reference, emotion]) {
      if (slot.value?.kind === 'clip' && ids.includes(slot.value.id)) slot.value = undefined
    }
  }
  function useClip(item: MediaRecord) {
    if (working.value) return
    const s: Source = { id: item.id, kind: 'clip', name: item.prompt || item.id, duration_s: item.duration_s }
    if (workflow.value === 'speak' && (!providerId.value || !audioCpp.value)) workflow.value = 'clone'
    if (tts.value || (workflow.value === 'convert' && source.value)) reference.value = s
    else {
      if (music.value) song.mode = 'edit'
      source.value = s
    }
    notify('已采用该音频')
  }
  function reuse(item: MediaRecord) {
    if (working.value) return
    if (item.workflow && Object.hasOwn(workflows, item.workflow)) workflow.value = item.workflow as Workflow
    text.value = item.prompt || ''
    if (item.model && !providerId.value && models.value.includes(item.model)) selectedSpeech.value = item.model
    if (systemSpeech.value && typeof item.settings?.voice === 'string') systemVoice.value = item.settings.voice
    if (item.settings?.instructions) instructions.value = String(item.settings.instructions)
    if (typeof item.settings?.speed === 'number') speed.value = item.settings.speed
    seed.value = item.seed
    notify('已复用音频参数')
  }

  return reactive({
    localAudio,
    variants,
    downloaded,
    matches,
    systemVoice,
    systemVoices,
    systemSpeech,
    offersTaskAudio,
    useTaskAudio,
    audioCpp,
    advanced,
    workflow,
    stt,
    music,
    tts,
    requiresText,
    engines,
    engine,
    current,
    status,
    catalog,
    voices,
    providers,
    providerId,
    provider,
    remoteVoices,
    remoteVoice,
    selected,
    active,
    models,
    device,
    variant,
    contextLength,
    language,
    title,
    speakers,
    diarization,
    translateSpeech,
    downloadDiarization: () => transfer(true),
    timestamps,
    accent,
    source,
    reference,
    emotion,
    referenceText,
    text,
    instructions,
    options,
    speed,
    seed,
    maxTokens,
    song,
    conversion,
    edit,
    needsSource,
    transferring,
    inputBusy,
    working,
    problem,
    notice,
    stopping,
    revision,
    result,
    transcript,
    partial,
    plan,
    progress,
    activity,
    ready,
    refreshVoices,
    updateStatus,
    fetchProvider,
    check,
    load,
    unload,
    stop,
    submit,
    useClip,
    removed,
    reuse,
  })
}
