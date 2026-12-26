import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref } from 'vue'
import { api, confirmAction, notify, engine } from '../api'
import {
  activeJob,
  errorText,
  jobKey,
  transferEndpoints,
  transferVariant,
  type DownloadInput,
  type DownloadJob,
  type Kind,
  type TransferState,
} from './catalog'

interface TransferRef {
  retry_count?: number
  mirror_switched?: boolean
  download_dir?: string
  update_cache_path?: string
  revision?: string
  hub_source?: string
  downloaded_bytes?: number
  expected_bytes?: number
  error?: string
  repo_id: string
  state: TransferState
  generation: number
  variant?: string
  files?: string[]
  transport?: string
  attached?: boolean
  load_attached?: boolean
  engram_precision?: string
  owner?: string
}
interface Reading {
  downloaded_bytes: number
  expected_bytes: number
  cache_measured?: boolean
  complete_on_disk?: boolean
  progress_scope?: string
}
const prefix = (kind: Kind) => (kind === 'datasets' ? '/api/hub/datasets' : '/api/hub')

// Only adopt a job from the active account's inventory. Never store secrets,
// local paths or cross-account task history in browser storage.
export function useTransfers(kind: Kind, completed: () => void) {
  const base = prefix(kind)
  const jobs = ref<DownloadJob[]>([])
  const working = computed(() => jobs.value.filter(activeJob))
  const busy = ref(false)
  const error = ref('')
  let timer: number | undefined
  let active = false
  let nativeHistory = false
  let historyLoaded = false
  let polling = false
  let generation = 0
  async function read(job: DownloadJob) {
    const { repo_id } = job.input
    const urls = transferEndpoints(kind, job.input, job.total)
    const turn = generation
    try {
      const [state, reading] = await Promise.all([
        api<TransferRef & { attempt?: number }>(urls.status),
        urls.progress ? api<Reading>(urls.progress).catch(() => undefined) : undefined,
      ])
      const progress = reading ?? (state.downloaded_bytes != null && state.expected_bytes != null
        ? state as Reading : undefined)
      if (turn !== generation || !jobs.value.includes(job) || !active || job.pending) return
      if (state.generation !== job.generation) {
        // A restart or a newer request superseded this exact transfer. Never
        // update a replacement with progress or cancellation from its predecessor.
        job.state = state.state === 'idle' && progress?.complete_on_disk ? 'complete' : 'idle'
        job.note = ''
        completed()
        return
      }
      if (state.state === 'running' && job.state === 'cancelling') return
      if (state.attempt !== job.attempt) {
        job.speed = undefined
        job.measured = undefined
      }
      job.attempt = state.attempt
      job.retries = state.retry_count
      job.mirror = state.mirror_switched
      job.state = state.state
      job.note = !urls.progress && !progress
        ? '正在下载所选文件'
        : !progress || progress.cache_measured === false
          ? '暂时无法读取文件大小'
          : ''
      job.error = state.error
      if (state.revision) job.input.revision = state.revision
      if (state.files) job.input.files = state.files
      if (progress && progress.cache_measured !== false) {
        const now = Date.now()
        if (job.measured && progress.downloaded_bytes >= job.bytes && now > job.measured) {
          const speed = ((progress.downloaded_bytes - job.bytes) * 1000) / (now - job.measured)
          job.speed = job.speed === undefined ? speed : job.speed * 0.5 + speed * 0.5
        }
        job.measured = now
        job.bytes = progress.downloaded_bytes
        job.total = progress.expected_bytes || job.total
        job.activeFiles = progress.progress_scope === 'active_files'
        if (state.state === 'idle' && progress.complete_on_disk) job.state = 'complete'
      }
      if (!activeJob(job)) {
        if (job.state === 'complete') notify(repo_id + ' 已下载', 'success')
        if (job.state === 'error') notify(repo_id + ' 下载失败，请查看下载记录。', 'error')
        completed()
      }
    } catch (e) {
      job.note = '更新进度失败，正在重试。' + errorText(e)
    }
  }
  function schedule(ms: number) {
    clearTimeout(timer)
    if (active) timer = window.setTimeout(poll, ms)
  }
  async function poll() {
    if (polling || !active) return
    polling = true
    const turn = generation
    try {
      const history = !engine.value?.config.remote && !historyLoaded
      const data = await api<{ downloads: TransferRef[]; history?: TransferRef[]; native_models?: boolean; native_datasets?: boolean }>(
        base + '/active-downloads' + (history ? '?history=true' : '')
      )
      if (turn !== generation) return
      error.value = ''
      nativeHistory = !!(kind === 'models' ? data.native_models : data.native_datasets) && !engine.value?.config.remote
      if (nativeHistory && history) historyLoaded = true
      for (const row of [...(nativeHistory && history ? data.history || [] : []).reverse(), ...data.downloads]) {
        if (!row.repo_id) continue
        const scoped = row.variant?.startsWith('@')
        const input: DownloadInput = {
          repo_id: row.repo_id,
          ...(nativeHistory ? {
            download_dir: row.download_dir || undefined,
            update_cache_path: row.update_cache_path || undefined,
            hub_source: row.hub_source,
            revision: row.revision || undefined,
          } : {}),
          gguf_variant: scoped ? undefined : row.variant || undefined,
          scope_id: scoped ? row.variant?.slice(1) : undefined,
          files: row.files || undefined,
          engram_precision: row.engram_precision || undefined,
        }
        const key = jobKey(input)
        const prev = jobs.value.find((j) => jobKey(j.input) === key)
        if (prev && prev.generation > row.generation && nativeHistory) continue
        if (prev && prev.generation === row.generation) {
          prev.owner = row.owner
          prev.attached = row.load_attached
          prev.transport = row.transport || prev.transport
          continue
        }
        jobs.value = jobs.value.filter((j) => jobKey(j.input) !== key)
        jobs.value.unshift({
          input,
          state: row.state,
          generation: row.generation,
          transport: row.transport,
          retries: row.retry_count,
          mirror: row.mirror_switched,
          bytes: row.downloaded_bytes || 0,
          total: row.expected_bytes || 0,
          error: row.error,
          owner: row.owner,
          resumed: true,
          attached: row.load_attached,
        })
      }
      await Promise.all(working.value.map(read))
    } catch (e) {
      error.value = errorText(e)
    } finally {
      polling = false
      schedule(turn !== generation ? 0 : working.value.length ? 2000 : 8500)
    }
  }
  async function start(input: DownloadInput, total = 0): Promise<boolean> {
    if (busy.value) return false
    busy.value = true
    try {
      const result = await api<TransferRef & { accepted: boolean }>(base + '/download', input)
      if (!result.accepted && !result.attached) throw new Error('下载未启动，请稍后重新尝试。')
      jobs.value = jobs.value.filter((j) => jobKey(j.input) !== jobKey(input))
      jobs.value.unshift({
        input: { ...input, hub_source: result.hub_source || input.hub_source, revision: result.revision || input.revision },
        bytes: result.downloaded_bytes || 0,
        total: result.expected_bytes || total,
        error: result.error,
        state: result.state,
        generation: result.generation,
        transport: result.transport,
      })
      notify(result.attached ? '此任务已在下载。' : '已加入下载队列。', 'success')
      if (result.state === 'complete') completed()
      schedule(250)
      return true
    } catch (e) {
      notify(errorText(e), 'error')
      return false
    } finally {
      busy.value = false
    }
  }
  async function cancel(job: DownloadJob) {
    if (!activeJob(job) || job.pending) return
    const message =
      job.attached || job.owner === 'load'
        ? '这个任务正在为模型加载下载文件。取消可能中断加载，确定继续？'
        : '停止下载 ' + job.input.repo_id + '？部分传输方式需要从头重新下载。'
    if (!(await confirmAction(message, '取消下载'))) return
    job.pending = true
    try {
      const result = await api<{ state: TransferState }>(base + '/download/cancel', {
        repo_id: job.input.repo_id,
        gguf_variant: transferVariant(job.input) || undefined,
        generation: job.generation,
      })
      job.state = result.state
      schedule(300)
      if (!activeJob(job)) completed()
    } catch (e) {
      notify(errorText(e), 'error')
    } finally {
      job.pending = false
    }
  }
  async function clear() {
    if (nativeHistory) {
      try {
        await api(base + '/download-history', undefined, 'DELETE')
      } catch (e) {
        notify(errorText(e), 'error')
        return
      }
    }
    jobs.value = working.value
  }
  function activate() {
    if (active) return
    active = true
    void poll()
  }
  function deactivate() {
    generation++
    active = false
    historyLoaded = false
    clearTimeout(timer)
  }
  onMounted(activate)
  onActivated(activate)
  onDeactivated(deactivate)
  onBeforeUnmount(deactivate)
  return { jobs, working, start, cancel, clear, poll, busy, error }
}
export type Transfers = ReturnType<typeof useTransfers>
