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
export function plot(readings: Reading[], end: number, minutes: number) {
  const span = minutes * 60000
  const bins = new Map<number, number>()
  for (const { time, value } of readings) {
    if (!Number.isFinite(value) || time < end - span || time > end) continue
    const x = Math.round((187 * (time - end + span)) / span)
    bins.set(x, Math.max(0, bins.get(x) ?? 0, Math.min(100, value)))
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
