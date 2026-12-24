import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, shallowRef, watch } from 'vue'
import { alertError, api, confirmAction, engine, notify } from '../api'
import {
  type ExportForm,
  type ExportStatus,
  type Operation,
  type Probe,
  type RunState,
  inputName,
  plan,
  requestFor,
  usesCompressor,
} from './exporting'
import { message } from './session'
import { shortName } from './config'

const active = (run?: RunState) => run?.phase === 'loading' || run?.phase === 'exporting'
type LogPage = { entries: { seq: number; stream: string; line: string }[]; cursor: number }
const statusPath = '/api/export/status'
const check = (op: Operation) => {
  if (!op.success) throw new Error(op.message || '导出失败')
  return op
}
export function useExport() {
  const status = shallowRef<ExportStatus>()
  const run = shallowRef<RunState>()
  const failure = ref('')
  const unavailable = ref('')
  const submitting = ref(false)
  const asking = ref(false)
  const stopping = ref(false)
  const cleaning = ref(false)
  const logs = ref<string[]>([])
  const logError = ref('')
  const activeId = ref('')
  const busy = computed(() => submitting.value || active(status.value?.run) || !!status.value?.is_export_active)
  const locked = computed(() => busy.value || asking.value || cleaning.value)
  const cancellable = computed(() => busy.value && !!activeId.value && status.value?.active_op_kind !== 'busy')
  let visible = false
  let ticket = 0
  let lastRunId = ''
  let cursor: number | undefined
  let timer: ReturnType<typeof setTimeout> | undefined

  function resetLogs() {
    cursor = undefined
    logs.value = []
    logError.value = ''
  }
  async function updateLogs(key: number) {
    try {
      const data = await api<LogPage>('/api/export/logs' + (cursor === undefined ? '' : '?since=' + cursor))
      if (ticket !== key || !visible) return
      logError.value = ''
      if (cursor !== undefined && cursor > data.cursor) {
        resetLogs()
        return
      }
      const extra = data.entries.filter((e) => cursor === undefined || e.seq > cursor)
      cursor = data.cursor
      if (extra.length)
        logs.value = [
          ...logs.value,
          ...extra.map((e) => e.line.replace(/\r/g, '').trimEnd()).filter(Boolean),
        ].slice(-700)
    } catch (e) {
      if (ticket === key) logError.value = message(e)
    }
  }
  async function refresh() {
    if (!visible) return
    const current = ++ticket
    clearTimeout(timer)
    try {
      const next = await api<ExportStatus>(statusPath)
      if (current !== ticket || !visible) return
      const wasBusy = busy.value
      status.value = next
      unavailable.value = ''
      if (
        next.run &&
        (next.run.id === activeId.value ||
          (!submitting.value && (active(next.run) || !run.value || run.value.id === next.run.id)))
      ) {
        if (lastRunId !== next.run.id) resetLogs()
        run.value = next.run
        lastRunId = next.run.id
        if (active(next.run)) activeId.value = next.run.id
        if (next.run.phase === 'success' && activeId.value === next.run.id) failure.value = ''
      }
      if (!busy.value && !active(run.value)) {
        stopping.value = false
        activeId.value = ''
      }
      if ((busy.value || wasBusy || cursor === undefined) && (next.is_export_active || next.run || activeId.value))
        await updateLogs(current)
    } catch (e) {
      if (ticket === current) unavailable.value = message(e)
    } finally {
      if (visible && ticket === current)
        timer = setTimeout(() => void refresh(), busy.value ? 1100 : unavailable.value ? 4500 : 13000)
    }
  }
  function enter() {
    if (!visible) {
      visible = true
      void refresh()
    }
  }
  function leave() {
    visible = false
    ticket++
    clearTimeout(timer)
  }
  onMounted(enter)
  onActivated(enter)
  onDeactivated(leave)
  onBeforeUnmount(leave)
  watch(
    () => engine.value?.base,
    () => {
      ticket++
      status.value = undefined
      run.value = undefined
      activeId.value = ''
      lastRunId = ''
      resetLogs()
      if (visible) void refresh()
    }
  )
  async function cancel() {
    const id = activeId.value
    const base = engine.value?.base
    if (!id || !cancellable.value || stopping.value) return
    if (
      !(await confirmAction('停止当前导出进程。已写出的文件可能不完整。', '停止导出？')) ||
      id !== activeId.value ||
      base !== engine.value?.base
    )
      return
    stopping.value = true
    try {
      check(await api<Operation>('/api/export/cancel', { expected_op_id: id }))
      await refresh()
    } catch (e) {
      stopping.value = false
      alertError(e)
    }
  }
  async function cleanup() {
    const path = status.value?.current_checkpoint
    const base = engine.value?.base
    if (!path || locked.value) return
    if (
      !(await confirmAction(
        '释放导出进程中的「' + shortName(path) + '」。磁盘上的模型文件会保留。',
        '释放导出内存？'
      ))
    )
      return
    cleaning.value = true
    try {
      const state = await api<ExportStatus>(statusPath)
      if (
        state.is_export_active ||
        active(state.run) ||
        state.current_checkpoint !== path ||
        base !== engine.value?.base
      )
        throw new Error('当前导出状态已变化，请重新检查')
      check(await api<Operation>('/api/export/cleanup', {}))
      notify('已释放导出内存')
    } catch (e) {
      alertError(e)
    } finally {
      cleaning.value = false
      await refresh()
    }
  }
  async function start(input: ExportForm) {
    if (locked.value) return
    const host = engine.value?.base
    const f: ExportForm = JSON.parse(JSON.stringify(input))
    const items = plan(f)
    const isText = f.source === 'text'
    const source = inputName(f)
    const push = f.push && isText
    const summary = { outputLabels: items.map((x) => x.label), model: shortName(source) }
    asking.value = true
    failure.value = ''
    let pending: RunState | undefined
    try {
      let install = false
      if (usesCompressor(f)) {
        const probe = await api<Probe>('/api/export/llm-compressor-probe')
        if (!probe.ready) {
          if (!probe.needs_consent || probe.blocked_reason || probe.offline || probe.autoinstall_disabled)
            throw new Error(probe.blocked_reason || '请先在 Python 环境中安装 llm-compressor，或改选其他精度')
          if (
            !(await confirmAction(
              (probe.install_summary ||
                '需要在 ' + probe.consent_kind + ' Python 环境安装 llm-compressor 及依赖。') +
                '\n仅对此次压缩导出授权。',
              '允许安装压缩依赖？'
            ))
          )
            return
          install = true
        }
      }
      const details = items.map((i) => i.label + ' → ' + i.path + (i.repo ? '\n发布到 ' + i.repo : '')).join('\n')
      const consent = await confirmAction(
        '来源  ' +
          source +
          '\n' +
          details +
          '\n\n请确认保存目录，已有同名文件可能被覆盖。' +
          (push
            ? '\n将上传模型到 Hugging Face，' +
              (f.private ? '新建仓库设为私有。' : '新建仓库设为公开。') +
              '已有仓库沿用原可见性。'
            : ''),
        push ? '导出并上传模型？' : '开始导出？'
      )
      if (!consent || host !== engine.value?.base) return
      const state = await api<ExportStatus>(statusPath)
      if (state.is_export_active || active(state.run) || host !== engine.value?.base)
        throw new Error('导出服务状态已变化，请稍后再试')
      const request = requestFor(f, install)
      const opId = request.kind === 'run' ? request.body.op_id : request.kind === 'base' ? request.load.op_id : ''
      activeId.value = opId
      lastRunId = opId
      submitting.value = true
      pending = {
        id: opId,
        phase: isText ? 'loading' : 'exporting',
        steps_done: 0,
        steps_total: items.length,
        outputs: [],
        summary,
      }
      run.value = pending
      resetLogs()
      clearTimeout(timer)
      timer = setTimeout(() => void refresh(), 600)
      if (request.kind === 'run') {
        const response = await api<RunState>('/api/export/run', request.body)
        if (host !== engine.value?.base) return
        run.value = response
      } else {
        let result: Operation
        if (request.kind === 'base') {
          try {
            check(await api<Operation>('/api/export/load-checkpoint', request.load))
            if (host !== engine.value?.base) return
            if (stopping.value) throw new Error('已停止导出')
            run.value = { ...pending, phase: 'exporting' }
            result = check(await api<Operation>('/api/export/export/base', request.body))
          } finally {
            if (host === engine.value?.base) {
              // A different operation may have replaced the worker while the POST was in flight.
              try {
                const now = await api<ExportStatus>(statusPath)
                if (
                  engine.value?.base === host &&
                  now.current_checkpoint === f.checkpoint.trim() &&
                  !now.is_export_active &&
                  !active(now.run) &&
                  now.last_op_id === opId
                )
                  check(await api<Operation>('/api/export/cleanup', {}))
              } catch {
                notify('导出内存未自动释放，可在导出页手动释放', 'info')
              }
            }
          }
        } else {
          result = check(
            await api<Operation>(
              request.kind === 'q4nx' ? '/api/export/convert/q4nx' : '/api/export/export/diffusion-lora',
              request.body
            )
          )
        }
        if (host !== engine.value?.base) return
        run.value = { ...pending, phase: 'success', steps_done: 1, outputs: [result.details || null] }
      }
      notify('导出完成')
    } catch (e) {
      if (host !== engine.value?.base) return
      failure.value = message(e)
      if (pending && run.value?.id === pending.id) {
        run.value = { ...run.value, phase: stopping.value ? 'cancelled' : 'error', error: failure.value }
      }
    } finally {
      asking.value = false
      submitting.value = false
      stopping.value = false
      await refresh()
    }
  }
  return {
    status,
    run,
    failure,
    unavailable,
    submitting,
    asking,
    stopping,
    cleaning,
    busy,
    locked,
    cancellable,
    logs,
    logError,
    start,
    refresh,
    cancel,
    cleanup,
  }
}
