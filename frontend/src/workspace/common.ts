import { label as translateUI } from '../words'
import { formattedDate } from '../formatting.ts'
import { onActivated, onBeforeUnmount, onDeactivated, onMounted, ref } from 'vue'
import { alertError, connected } from '../api'
import './common.css'

export const esc = encodeURIComponent
export const bytes = (n: number | null | undefined) => {
  if (n == null || n < 0 || !Number.isFinite(n)) return '—'
  const i = Math.min(Math.floor(Math.log(Math.max(1, n)) / Math.log(1024)), 4)
  return (
    (n / 1024 ** i).toLocaleString('zh-CN', { maximumFractionDigits: i < 1 ? 0 : 1 }) +
    ' ' +
    ['B', 'KiB', 'MiB', 'GiB', 'TiB'][i]
  )
}
export function date(n?: number | string | null, seconds = false) {
  if (!n) return '—'
  const d = new Date(typeof n === 'number' && n < 1e11 ? n * 1000 : n)
  return Number.isNaN(d.valueOf())
    ? '—'
    : formattedDate(d, {
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        second: seconds ? '2-digit' : undefined,
      })
}
export const duration = (s?: number) =>
  s == null
    ? '—'
    : s < 1
      ? (s * 1000).toFixed(0) + ' ms'
      : s < 60
        ? s.toFixed(1) + translateUI(' 秒')
        : s < 3600
          ? Math.floor(s / 60) + translateUI(' 分 ') + Math.floor(s % 60) + translateUI(' 秒')
          : Math.floor(s / 3600) + translateUI(' 小时 ') + Math.floor((s % 3600) / 60) + translateUI(' 分')
export const id = () =>
  typeof crypto.randomUUID === 'function'
    ? crypto.randomUUID()
    : Array.from(crypto.getRandomValues(new Uint8Array(16)), (n) => n.toString(16).padStart(2, '0')).join('')
export const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e))
export function lines(s: string) {
  return [
    ...new Set(
      s
        .split(/[\n,，]/)
        .map((t) => t.trim())
        .filter(Boolean)
    ),
  ]
}
export function useLoad(fn: () => Promise<void>, period = 0) {
  const error = ref(''),
    loading = ref(false)
  let interval = 0,
    started = false
  // A mutation may finish while the initial list is still in flight. Collapse
  // overlapping refreshes into one follow-up read instead of dropping it.
  let running: Promise<void> | undefined
  let pending = false
  async function reload(): Promise<void> {
    if (!connected()) return
    if (running) {
      pending = true
      return running
    }
    loading.value = true
    running = Promise.resolve().then(async () => {
      do {
        pending = false
        try {
          await fn()
          error.value = ''
        } catch (e) {
          error.value = errorText(e)
        }
      } while (pending && started && connected())
      running = undefined
      loading.value = false
    })
    return running
  }
  function start() {
    if (started) return
    started = true
    void reload()
    if (period)
      interval = window.setInterval(() => {
        if (!document.hidden && !loading.value) void reload()
      }, period)
  }
  function stop() {
    started = false
    clearInterval(interval)
  }
  onMounted(start)
  onActivated(start)
  onDeactivated(stop)
  onBeforeUnmount(stop)
  return { reload, error, loading }
}
export function useAction() {
  const busy = ref(false)
  async function perform(fn: () => Promise<void>) {
    if (busy.value) return
    busy.value = true
    try {
      await fn()
    } catch (e) {
      alertError(e)
    } finally {
      busy.value = false
    }
  }
  return { busy, perform }
}
