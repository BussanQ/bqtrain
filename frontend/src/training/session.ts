import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, shallowRef, watch } from 'vue'
import { alertError, api, confirmAction, engine, notify, route, stream } from '../api'
import { type Capability, type Hardware, type Health, type TrainForm, trainPayload } from './config'
import { type Live, type MediaLive, type Progress, fmt } from './metrics'
import { type DeviceFeatures, discreteDevice, trainingBackend, cpuOptimizer } from './resources'
import { runSummary } from './validation'

interface StartResult {
  job_id: string
  status: string
  message?: string
  error?: string
}
interface RequestState {
  job_id: string
  state: 'pending' | 'accepted' | 'rejected'
  message: string
  error?: string
}
interface HardwareSummary {
  device_backend: string
  gpu?: { gpu_name: string; vram_free_gb: number }
}
export const enc = encodeURIComponent
export const message = (e: unknown) => (e instanceof Error ? e.message : String(e))

export function useTraining() {
  const health = ref<Health>()
  const capability = ref<Capability>()
  const hardware = ref<Hardware>()
  const summary = ref<HardwareSummary>()
  const features = shallowRef<DeviceFeatures>()
  const device = computed(
    () => capability.value?.device || summary.value?.device_backend || hardware.value?.backend || ''
  )
  const llm = shallowRef<Live>()
  const media = shallowRef<MediaLive>()
  const progress = shallowRef<Progress>()
  const offload = shallowRef<Record<string, unknown>>()
  const showing = ref<'language' | 'media' | ''>('')
  const pending = ref(false)
  const pendingID = ref('')
  const stopping = ref('')
  const saving = ref(false)
  const error = ref('')
  const connection = ref('')
  const history = ref<string[]>([])
  const mediaActive = computed(() => !!media.value?.active)
  const llmActive = computed(
    () => !!llm.value?.is_training_running || llm.value?.start_request_state === 'pending'
  )
  const active = computed(() => mediaActive.value || llmActive.value || pending.value)
  const monitorMedia = computed(() => showing.value === 'media')
  const job = computed(() => (monitorMedia.value ? media.value?.job_id : llm.value?.job_id))
  const phase = computed(() => (monitorMedia.value ? media.value?.status : llm.value?.phase))
  const snapshot = computed(() => (monitorMedia.value ? media.value : llm.value))
  const point = computed<Progress | undefined>(() => {
    if (monitorMedia.value) return media.value
    const stored = llm.value?.details
    const last = progress.value
    if (!last || !llmActive.value || (stored && stored.step > last.step)) return stored
    return { ...stored, ...last }
  })
  const lastKind = ref<'language' | 'media' | ''>('')
  let timer: ReturnType<typeof setTimeout> | undefined
  let sse: AbortController | undefined
  let sseJob = ''
  let generation = 0,
    statusTicket = 0,
    hardwareTicket = 0
  let live = false
  let seen = ''
  let lastMessage = '',
    lastPhaseMessage = ''
  let lastStep = -1
  let lastGpuPoll = 0
  const current = (g: number) => live && g === generation
  function record(text: string) {
    if (!text || text === lastMessage) return
    lastMessage = text
    history.value = [...history.value.slice(-149), new Date().toLocaleTimeString('zh-CN') + '   ' + text]
  }
  function syncStream(jobId: string) {
    if (sseJob === jobId) return
    sse?.abort()
    sseJob = jobId
    if (!jobId) return
    const controller = new AbortController()
    sse = controller
    void stream(
      '/api/train/progress?expected_job_id=' + enc(jobId),
      {},
      (raw, event) => {
        if (controller.signal.aborted || !['progress', 'heartbeat', 'complete'].includes(event)) return
        const data: Progress = JSON.parse(raw)
        if (data.job_id !== llm.value?.job_id || data.step < 0) return
        if (!progress.value || data.step >= progress.value.step) progress.value = data
        if (event === 'complete') void refresh()
      },
      controller.signal
    )
      .catch(() => {
        // Polling always remains authoritative, including behind a buffering proxy.
      })
      .finally(() => {
        if (sse === controller) sseJob = ''
      })
  }
  async function refresh() {
    if (!live) return
    const t = ++statusTicket
    const g = generation
    const [a, b] = await Promise.allSettled([
      api<Live>('/api/train/status'),
      api<MediaLive>('/api/train/diffusion/status'),
    ])
    if (!current(g) || t !== statusTicket) return
    if (a.status === 'fulfilled') llm.value = a.value
    if (b.status === 'fulfilled') media.value = b.value
    connection.value =
      a.status === 'rejected' ? message(a.reason) : b.status === 'rejected' ? message(b.reason) : ''
    if (llmActive.value || mediaActive.value) {
      showing.value = mediaActive.value ? 'media' : 'language'
      lastKind.value = showing.value
    }
    if (!lastKind.value && !active.value) {
      if (llm.value?.job_id && llm.value.phase !== 'idle') lastKind.value = 'language'
      else if (media.value?.job_id && media.value.status !== 'idle') lastKind.value = 'media'
    }
    if (job.value && job.value !== seen) {
      seen = job.value
      lastMessage = ''
      lastPhaseMessage = ''
      lastStep = -1
      progress.value = undefined
      history.value = []
      offload.value = undefined
    }
    if (stopping.value && (!active.value || (job.value && job.value !== stopping.value))) {
      stopping.value = ''
      saving.value = false
    }
    const status = monitorMedia.value ? media.value : llm.value
    if (active.value && status?.stopping && job.value) {
      stopping.value = job.value
      saving.value = !!status.save_requested
    }
    syncStream(llmActive.value && llm.value?.is_training_running ? llm.value.job_id : '')
    if (showing.value) {
      if (snapshot.value?.message && snapshot.value.message !== lastPhaseMessage) {
        lastPhaseMessage = snapshot.value.message
        record(lastPhaseMessage)
      }
      const step = point.value?.step
      if (step && lastStep !== step) {
        lastStep = step
        record(
          'Step ' +
            step +
            '  ·  Loss ' +
            fmt(point.value?.loss, 6) +
            '  ·  LR ' +
            fmt(point.value?.learning_rate, 8)
        )
      }
    }
  }
  async function detect(force = false) {
    const g = generation
    const t = ++hardwareTicket
    if (!live) return
    const valid = () => current(g) && t === hardwareTicket
    try {
      if (!health.value || health.value.hardware_detecting || force) {
        const result = await api<Health>('/api/health?detect_hardware=true')
        if (!valid()) return
        health.value = result
      }
    } catch {
      /* Retry at the next hardware poll. */
    }
    if (!valid()) return
    await Promise.allSettled([
      api<Hardware>(discreteDevice(device.value) ? '/api/train/hardware/visible' : '/api/train/hardware').then(
        (v) => {
          if (valid()) hardware.value = v
        }
      ),
      api<HardwareSummary>('/api/system/hardware').then((v) => {
        if (valid()) summary.value = v
      }),
      !capability.value || force || health.value?.hardware_detecting
        ? api<Capability>('/api/train/parallel/capabilities').then((v) => {
            if (valid()) capability.value = v
          })
        : null,
      llmActive.value
        ? api<Record<string, unknown>>('/api/train/offload').then((v) => {
            if (valid()) offload.value = v
          })
        : null,
    ])
    if (
      valid() &&
      discreteDevice(device.value) &&
      (!features.value || features.value.lora_precision_support === null || force)
    ) {
      try {
        const res = await api<DeviceFeatures>('/api/system')
        if (valid())
          features.value = {
            lora_precision_support: res.lora_precision_support,
            int8_full_finetuning: res.int8_full_finetuning,
          }
      } catch {
        /* Optional device-specific precision gates. */
      }
    }
  }
  async function poll(g: number) {
    if (!current(g)) return
    if (Date.now() - lastGpuPoll > (active.value ? 4000 : 10000) || health.value?.hardware_detecting) {
      lastGpuPoll = Date.now()
      void detect()
    }
    await refresh()
    if (current(g))
      timer = setTimeout(() => void poll(g), active.value || health.value?.hardware_detecting ? 2200 : 6500)
  }
  function enter() {
    if (live || !engine.value?.base || route.page !== 'train') return
    live = true
    lastGpuPoll = 0
    void poll(++generation)
  }
  function leave() {
    live = false
    generation++
    clearTimeout(timer)
    syncStream('')
  }
  onMounted(enter)
  onActivated(enter)
  onDeactivated(leave)
  onBeforeUnmount(leave)
  watch(
    () => engine.value?.base,
    () => {
      leave()
      health.value = undefined
      capability.value = undefined
      hardware.value = undefined
      summary.value = undefined
      features.value = undefined
      llm.value = undefined
      media.value = undefined
      progress.value = undefined
      showing.value = ''
      error.value = ''
      seen = ''
      lastKind.value = ''
      pendingID.value = ''
      pending.value = false
      stopping.value = ''
      history.value = []
      enter()
    }
  )
  async function acknowledge(id: string) {
    if (id) await api('/api/train/start-requests/' + enc(id) + '/acknowledge', {}).catch(() => {})
  }
  async function start(form: TrainForm) {
    if (active.value) return
    const isMedia = form.mode === 'diffusion'
    const payload = trainPayload(form, true)
    // Detach reactive arrays before the confirmation dialog opens.
    const body = JSON.parse(JSON.stringify(payload))
    const backend = trainingBackend(form, device.value)
    const torchCPU = !isMedia && backend === 'cpu'
    if (torchCPU) {
      body.load_in_4bit = false
      body.optim = cpuOptimizer(body.optim)
    }
    const base = engine.value?.base
    const warning = [
      runSummary(form),
      body.parallel_mode === 'ddp' ? 'DDP 将为每个进程加载完整基座，请检查可用内存。' : '',
      'Go 将启动独立计算进程，并按需下载模型和数据集。已驻留的推理模型仍会占用内存。',
      torchCPU
        ? '此任务使用 CPU 和 ' + body.optim + ' 训练，模型将按非量化精度加载。'
        : '计算后端 · ' + backend.toUpperCase(),
      form.p.enable_wandb && !isMedia ? '已启用 W&B，训练信息将发送至外部服务。' : '',
      form.source === 's3' && !isMedia ? '将使用已配置的 S3 访问权限读取数据。' : '',
    ]
      .filter(Boolean)
      .join('\n')
    if (!(await confirmAction(warning, form.resume ? '从检查点恢复训练？' : '开始训练？'))) return
    if (base !== engine.value?.base || active.value || !live) return
    error.value = ''
    pending.value = true
    try {
      const exp = await api<{ is_export_active: boolean; current_checkpoint?: string; run?: { phase: string } }>(
        '/api/export/status'
      )
      if (exp.is_export_active || ['loading', 'exporting'].includes(exp.run?.phase || ''))
        throw new Error('正在导出模型。请等待导出完成，避免训练释放导出进程。')
      if (!live || base !== engine.value?.base) return
      pendingID.value = body.start_request_id || ''
      let res: StartResult
      try {
        res = await api<StartResult>(isMedia ? '/api/train/diffusion/start' : '/api/train/start', body)
      } catch (e) {
        if (!body.start_request_id || base !== engine.value?.base) throw e
        const state = await api<RequestState>('/api/train/start-requests/' + enc(body.start_request_id)).catch(
          () => null
        )
        if (!state || state.state === 'rejected') throw e
        res = { job_id: state.job_id, status: state.state, message: state.message }
      }
      if (base !== engine.value?.base) return
      if (res.status === 'error') throw new Error(res.error || res.message || '启动训练失败。')
      showing.value = isMedia ? 'media' : 'language'
      lastKind.value = showing.value
      if (!isMedia && res.status !== 'pending') void acknowledge(body.start_request_id)
      notify(res.status === 'pending' ? '已提交训练请求' : '训练任务已启动')
    } catch (e) {
      if (base !== engine.value?.base) return
      error.value = message(e)
      if (pendingID.value) void acknowledge(pendingID.value)
      alertError(e)
    } finally {
      if (base === engine.value?.base) {
        await refresh()
        pendingID.value = ''
        pending.value = false
      }
    }
  }
  async function stop(save = true) {
    const jobId = job.value
    const requestID =
      pendingID.value || (llm.value?.start_request_state === 'pending' ? llm.value.start_request_id : '')
    const isMedia = monitorMedia.value
    const base = engine.value?.base
    if ((!jobId && !requestID) || (stopping.value && (save || !saving.value))) return
    const title = requestID ? '取消本次启动请求？' : save ? '停止训练并保存？' : '停止训练且不另存当前进度？'
    if (
      !(await confirmAction(
        requestID
          ? '将取消训练准备工作。'
          : save
            ? '将在下一个安全步骤停止，等待检查点写入完成。'
            : '尚未写入的训练进度将会丢失。',
        title
      ))
    )
      return
    if (base !== engine.value?.base || jobId !== job.value) return
    saving.value = save
    stopping.value = jobId || requestID || ''
    try {
      if (requestID) {
        const res = await api<RequestState>('/api/train/start-requests/' + enc(requestID) + '/cancel', {})
        if (res.state === 'accepted') throw new Error('任务已开始，请在监控面板停止训练。')
      } else if (isMedia) {
        const now = await api<MediaLive>('/api/train/diffusion/status')
        if (!now.active || now.job_id !== jobId || engine.value?.base !== base)
          throw new Error('当前任务已变更，已取消停止操作。')
        await api('/api/train/diffusion/stop', { save, expected_job_id: jobId })
      } else await api('/api/train/stop', { save, expected_job_id: jobId })
      notify('已发送停止请求', 'info')
    } catch (e) {
      stopping.value = ''
      alertError(e)
    } finally {
      await refresh()
    }
  }
  async function clearMonitor() {
    const jobId = job.value
    const base = engine.value?.base
    if (active.value || !jobId || monitorMedia.value) return
    if (!(await confirmAction('只清空最近任务的实时监控状态，训练记录和模型文件都会保留。', '清空监控状态？')))
      return
    if (base !== engine.value?.base || active.value || job.value !== jobId) return
    try {
      const result = await api<{ status: string }>('/api/train/reset', { expected_job_id: jobId })
      if (result.status === 'ok' && job.value === jobId) {
        back()
        lastKind.value = ''
        seen = ''
        history.value = []
        progress.value = undefined
      } else notify('最近任务已变化，未清空', 'info')
    } catch (e) {
      alertError(e)
    } finally {
      await refresh()
    }
  }
  function back() {
    if (active.value) return
    showing.value = ''
    error.value = ''
  }
  return {
    health,
    capability,
    hardware,
    summary,
    features,
    device,
    llm,
    media,
    progress,
    offload,
    showing,
    active,
    pending,
    pendingID,
    stopping,
    saving,
    error,
    connection,
    history,
    monitorMedia,
    job,
    phase,
    snapshot,
    point,
    lastKind,
    refresh,
    detect,
    start,
    stop,
    back,
    clearMonitor,
  }
}
