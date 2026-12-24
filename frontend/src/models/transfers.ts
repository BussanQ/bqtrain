import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref } from 'vue'
import { api, confirmAction, notify } from '../api'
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
  let polling = false
  let generation = 0
  async function read(job: DownloadJob) {
    const { repo_id } = job.input
    const urls = transferEndpoints(kind, job.input, job.total)
    const turn = generation
    try {
      const [state, progress] = await Promise.all([
        api<{ generation: number; state: TransferState; error?: string; attempt?: number }>(urls.status),
        urls.progress ? api<Reading>(urls.progress).catch(() => undefined) : undefined,
      ])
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
      job.state = state.state
      job.note = !urls.progress
        ? '正在下载所选文件'
        : !progress || progress.cache_measured === false
          ? '暂时无法读取文件大小'
          : ''
      job.error = state.error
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
      const data = await api<{ downloads: TransferRef[] }>(base + '/active-downloads')
      if (turn !== generation) return
      error.value = ''
      for (const row of data.downloads) {
        if (!row.repo_id) continue
        const scoped = row.variant?.startsWith('@')
        const input: DownloadInput = {
          repo_id: row.repo_id,
          gguf_variant: scoped ? undefined : row.variant || undefined,
          scope_id: scoped ? row.variant?.slice(1) : undefined,
          files: row.files || undefined,
          engram_precision: row.engram_precision || undefined,
        }
        const key = jobKey(input)
        const prev = jobs.value.find((j) => jobKey(j.input) === key)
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
          bytes: 0,
          total: 0,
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
        input: { ...input },
        bytes: 0,
        total,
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
  function clear() {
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
    clearTimeout(timer)
  }
  onMounted(activate)
  onActivated(activate)
  onDeactivated(deactivate)
  onBeforeUnmount(deactivate)
  return { jobs, working, start, cancel, clear, poll, busy, error }
}
export type Transfers = ReturnType<typeof useTransfers>
