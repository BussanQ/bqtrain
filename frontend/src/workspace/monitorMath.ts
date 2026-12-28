export type Reading = { time: number; value: number }
export type ResidentRow = {
  id: string
  name: string
  engine: string
  pid: number
  context: number
  active: number
  estimated: number
  stopping: boolean
  instance?: string
  chat_id?: string
  quant?: string
  model_format?: string
  api_loaded?: boolean
}
export type Bounds = { x: number; y: number; w: number; h: number }
export const residentKey = (m: ResidentRow) => m.instance || JSON.stringify([m.id, m.pid, m.quant])
const clamp = (v: number, min: number, max: number) => Math.max(min, Math.min(max, v))
export function fitPanel(edge: string, box: Bounds, dx: number, dy: number, vw: number, vh: number) {
  const right = Math.max(8, vw - 8),
    bottom = Math.max(8, vh - 8)
  const minWidth = Math.min(240, right - 8),
    minHeight = Math.min(94, bottom - 8)
  let { x, y, w, h } = box
  w = clamp(w, minWidth, right - 8)
  h = clamp(h, 0, bottom - 8)
  x = clamp(x, 8, right - w)
  y = clamp(y, 8, bottom - h)
  if (!edge) return { x: clamp(x + dx, 8, right - w), y: clamp(y + dy, 8, bottom - h), w, h }
  if (edge.includes('e')) w = clamp(w + dx, minWidth, right - x)
  if (edge.includes('s')) h = clamp(h + dy, Math.min(minHeight, bottom - y), bottom - y)
  if (edge.includes('w')) {
    const next = clamp(x + dx, 8, x + w - minWidth)
    w += x - next
    x = next
  }
  if (edge.includes('n')) {
    const next = clamp(y + dy, 8, y + h - Math.min(h, minHeight))
    h += y - next
    y = next
  }
  return { x, y, w, h }
}
export type ProcessUsage = { pid: number; name: string; rss_bytes: number; threads: number; cpu_percent: number }

// Position points by timestamp. Keep the largest value in each horizontal
// bin so a short-lived peak is still visible at long ranges.
export function plot(readings: Reading[], end: number, minutes: number, scale = 100) {
  const span = minutes * 60000
  const bins = new Map<number, number>()
  for (const { time, value } of readings) {
    if (!Number.isFinite(value) || time < end - span || time > end) continue
    const x = Math.round((187 * (time - end + span)) / span)
    bins.set(x, Math.max(0, bins.get(x) ?? 0, Math.min(100, (value / scale) * 100)))
  }
  return Array.from(bins, ([x, v]) => x + ',' + (44 - 0.4 * v).toFixed(2)).join(' ')
}
export function processShare(
  total: number,
  used: number,
  processes: ProcessUsage[],
  models: ResidentRow[],
  split: boolean
) {
  if (!total || !Number.isFinite(total + used) || used < 0) return []
  const map = new Map<number, number>()
  for (const p of processes) if (Number.isFinite(p.rss_bytes) && p.rss_bytes > 0) map.set(p.pid, p.rss_bytes)
  const rows: { name: string; size: number; kind: 'model' | 'app' | 'other' | 'free' }[] = []
  let remaining = Math.min(total, used)
  if (split)
    for (const model of models) {
      const n = Math.min(map.get(model.pid) || 0, remaining)
      if (!n) continue
      map.delete(model.pid)
      rows.push({ name: model.name, kind: 'model', size: n })
      remaining -= n
    }
  const app = Math.min(
    remaining,
    Array.from(map.values()).reduce((s, n) => s + n, 0)
  )
  rows.push(
    { name: 'BQTrain', kind: 'app', size: app },
    { name: '其他应用', kind: 'other', size: remaining - app },
    { name: '空闲', kind: 'free', size: Math.max(0, total - used) }
  )
  return rows.filter((p) => p.size > 0).map((p) => ({ ...p, percent: (100 * p.size) / total }))
}

type GPUSample = {
  device_backend?: string
  sampled_at?: number
  gpu?: { sampled_at?: number; devices?: Record<string, unknown>[] }
}

function metric(n: unknown, max = Number.MAX_SAFE_INTEGER) {
  return typeof n === 'number' && n >= 0 && n <= max ? n : undefined
}
function gibibytes(bytes: unknown) {
  const n = metric(bytes)
  return n != null && Number.isSafeInteger(n) ? n / 2 ** 30 : undefined
}

// Compare timestamps from the same server. A remote clock need not match
// the browser's. Older servers may have only the outer sample timestamp.
export function gpuReadings(system?: GPUSample, failed = false) {
  const gpu = system?.gpu
  if (!Array.isArray(gpu?.devices)) return []
  const at = metric(gpu.sampled_at)
  const now = metric(system?.sampled_at)
  const expired = gpu.sampled_at !== undefined && (!at || !now || now < at || now - at > 5000)
  return gpu.devices
    .filter((g) => g && typeof g === 'object')
    .map((g, i) => {
      const index = metric(g.index) ?? i
      const name = typeof g.name === 'string' && g.name ? g.name : 'GPU ' + index
      const shared = g.shared_memory === true || system?.device_backend === 'mlx'
      const current = expired || failed ? {} : g
      // Legacy shared devices reported host RAM in vram_* fields. Never use
      // those fields for a shared device, even when newer counters are absent.
      const capacity = g.vram_total_gb ?? g.memory_total_gb
      const total = shared ? undefined : metric(capacity) || undefined
      const limit = capacity == null ? undefined : (total ?? -1)
      const used = shared ? gibibytes(current.gpu_memory_in_use_bytes) : metric(current.vram_used_gb, limit)
      return {
        index,
        name,
        shared,
        time: at ?? now,
        utilization: metric(current.gpu_utilization_pct, 100),
        used,
        total,
        free: shared ? undefined : metric(current.vram_free_gb, limit),
        percent: total && used != null ? (used / total) * 100 : undefined,
        allocated: shared ? gibibytes(current.gpu_memory_allocated_bytes) : undefined,
        budget: shared ? gibibytes(g.metal_recommended_working_set_bytes) || undefined : undefined,
        temperature: metric(current.temperature_c),
        power: metric(current.power_draw_w),
      }
    })
}

export function gpuMemory(n?: number) {
  if (n == null || metric(n) == null) return '—'
  return (n > 0 && n < 0.01 ? '<0.01' : n.toFixed(2)) + ' GiB'
}
