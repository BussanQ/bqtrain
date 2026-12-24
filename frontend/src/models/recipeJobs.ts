import { computed, onBeforeUnmount, ref } from 'vue'
import { ApiError, api, confirmAction, notify, stream } from '../api'
import { errorText } from './catalog'
import { prefix, type Config, type RecipeRecord } from './recipe'

export interface Execution extends Config {
  id: string
  jobId: string
  recipeId: string
  createdAt: number
  status: string
  execution_type?: 'preview' | 'full'
  artifact_path?: string
  analysis?: Config
}
export interface LogLine {
  ts?: number
  message: string
}
export const terminal = (status: string) => ['completed', 'error', 'cancelled'].includes(status)
export const stateNames: Record<string, string> = {
  created: '已创建',
  pending: '等待中',
  active: '生成中',
  completed: '已完成',
  error: '失败',
  cancelling: '正在取消',
  cancelled: '已取消',
}
export const jobPath = (id: string) => prefix + '/jobs/' + encodeURIComponent(id)
export const executionPath = (id: string) => prefix + '/recipes/' + encodeURIComponent(id) + '/executions'
export function normalizeExecution(raw: Config): Execution {
  return {
    ...raw,
    id: raw.id || raw.job_id,
    jobId: raw.jobId || raw.job_id || raw.id,
    recipeId: raw.recipeId || '',
    status: raw.status || 'pending',
    execution_type: raw.execution_type || raw.executionType,
    artifact_path: raw.artifact_path || raw.artifactPath,
    createdAt: raw.createdAt || (raw.started_at ? Math.floor(raw.started_at * 1000) : Date.now()),
  }
}

// Studio retains a single job in memory. Only associate it with a saved recipe
// through the exact job ID, never through edit order or the current selection.
export function useRecipeJobs() {
  const live = ref<Execution>()
  const visible = ref(false)
  const historical = ref<Execution>()
  const logs = ref<LogLine[]>([])
  const warning = ref('')
  const current = computed(() => historical.value ?? live.value)
  const running = computed(() => !!live.value && !terminal(live.value.status))
  let timer: number | undefined, controller: AbortController | undefined
  let generation = 0,
    disposed = false,
    recovering = false

  function stop() {
    generation++
    controller?.abort()
    controller = undefined
    window.clearTimeout(timer)
  }
  onBeforeUnmount(() => {
    disposed = true
    stop()
  })

  async function persist(item: Execution) {
    if (!item.recipeId || !item.bqTrain) return
    const record = { ...item, executionType: item.execution_type, artifactPath: item.artifact_path }
    // Persist summaries only. Source rows, generated samples and server output
    // are read on demand, so large jobs never turn into large history writes.
    if (record.analysis) record.analysis = { ...record.analysis, column_profiles: undefined }
    try {
      await api(executionPath(item.recipeId) + '/' + encodeURIComponent(item.id), record, 'PUT')
    } catch (e) {
      if (!disposed) notify('运行记录未保存。' + errorText(e), 'error')
    }
  }
  function subscribe(item: Execution, token: number) {
    if (controller || token !== generation || terminal(item.status)) return
    const c = new AbortController()
    controller = c
    stream(
      jobPath(item.jobId) + '/events?after=' + (item.lastEventId || 0),
      {},
      (raw) => {
        if (token !== generation) return
        try {
          const event = JSON.parse(raw)
          if (typeof event.seq === 'number') item.lastEventId = Math.max(item.lastEventId || 0, event.seq)
          const message = event.message || event.error || event.line
          if (typeof message === 'string' && message.trim()) {
            logs.value.push({ ts: event.ts, message: message.slice(0, 4000) })
            if (logs.value.length > 300) logs.value.shift()
          }
        } catch {
          /* Structured snapshots remain authoritative. */
        }
      },
      c.signal
    )
      .catch(() => {})
      .finally(() => {
        if (controller === c) controller = undefined
      })
  }
  async function poll(token: number) {
    const item = live.value
    if (!item || token !== generation) return
    try {
      const snapshot = await api<Config>(jobPath(item.jobId) + '/status')
      if (token !== generation) return
      warning.value = ''
      Object.assign(item, snapshot)
      if (terminal(item.status)) {
        controller?.abort()
        if (item.has_analysis && !item.analysis) {
          try {
            item.analysis = await api(jobPath(item.jobId) + '/analysis')
          } catch {}
        }
        await persist(item)
        if (token === generation && !visible.value)
          notify('数据配方' + (stateNames[item.status] || item.status), item.status === 'error' ? 'error' : 'info')
        return
      }
      subscribe(item, token)
    } catch (e) {
      if (token !== generation) return
      if (e instanceof ApiError && e.status === 404) {
        stop()
        warning.value = 'Studio 已不再保留此任务。请查看数据集或运行记录。'
        if (visible.value && !historical.value) historical.value = item
        live.value = undefined
        return
      }
      warning.value = errorText(e) + '，正在重试。'
    }
    if (token === generation) timer = window.setTimeout(() => poll(token), warning.value ? 5000 : 1250)
  }
  function attach(item: Execution) {
    stop()
    logs.value = []
    warning.value = ''
    live.value = item
    if (!terminal(item.status)) {
      subscribe(live.value, generation)
      void poll(generation)
    }
  }
  async function recover(openId = '') {
    if (disposed || recovering) return
    if (running.value) {
      if (openId) show()
      return
    }
    const token = generation
    recovering = true
    try {
      const snap = await api<Config>(prefix + '/jobs/current')
      if (token !== generation || disposed) return
      const current = normalizeExecution(snap)
      const match = live.value?.jobId === current.jobId
      if (!match) attach(current)
      else Object.assign(live.value!, snap)
      if (openId && current.jobId === openId) show()
      else if (openId) notify('此任务已结束，请在配方的运行记录中查看。', 'info')
    } catch (e) {
      if (token !== generation) return
      if (e instanceof ApiError && e.status === 404) {
        if (openId) notify('未找到当前配方任务。', 'info')
      } else warning.value = errorText(e)
    } finally {
      recovering = false
    }
  }
  async function start(record: RecipeRecord) {
    if (running.value) throw Error('另一个配方正在运行。')
    const payload = record.payload
    const { job_id } = await api<{ job_id: string }>(prefix + '/jobs', {
      recipe: payload.recipe,
      run: { ...payload.run, run_name: payload.run.run_name || record.name },
    })
    const item = normalizeExecution({
      job_id,
      recipeId: record.id,
      bqTrain: true,
      recipeName: record.name,
      status: 'created',
      execution_type: payload.run.execution_type,
      rows: payload.run.rows,
    })
    void persist(item)
    if (disposed) return
    attach(item)
    show()
  }
  async function cancel() {
    const item = live.value
    if (!item || terminal(item.status) || item.status === 'cancelling') return
    if (!(await confirmAction('取消当前生成任务？已经完成的批次可能保留在工作区。', '取消任务'))) return
    const snapshot = await api<Config>(jobPath(item.jobId) + '/cancel', {})
    if (!terminal(item.status)) Object.assign(item, snapshot)
  }
  async function history(recipeID: string) {
    const response = await api<{ executions: Config[] }>(executionPath(recipeID))
    return response.executions.map((raw) => {
      const item = normalizeExecution(raw)
      const l = live.value
      if (l?.jobId === item.jobId) {
        if (!l.recipeId) {
          l.recipeId = item.recipeId
          l.recipeName = item.recipeName
          l.id = item.id
          l.bqTrain = item.bqTrain
          l.analysis ??= item.analysis
          if (terminal(l.status) && !terminal(item.status)) void persist(l)
        }
        return l
      }
      return item
    })
  }
  function show(item?: Execution) {
    historical.value = item && item.jobId !== live.value?.jobId ? item : undefined
    visible.value = !!current.value
  }
  return { live, visible, current, historical, logs, warning, running, recover, start, cancel, history, show }
}
