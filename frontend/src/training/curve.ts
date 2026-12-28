import type { MetricMap, Point } from './metrics.ts'

export type Axis = { log: boolean; clip: 0 | 95 | 99 }
export type CurveSettings = {
  window: number
  smoothing: number
  raw: boolean
  smooth: boolean
  average: boolean
  loss: Axis
  grad_norm: Axis
  lr: Axis
}
export const defaultCurves = (): CurveSettings => ({
  window: 0,
  smoothing: 0.8,
  raw: true,
  smooth: false,
  average: false,
  loss: { log: false, clip: 0 },
  lr: { log: false, clip: 0 },
  grad_norm: { log: false, clip: 0 },
})
export function metricAxis(settings: CurveSettings, key: string) {
  if (key === 'lr' || key === 'grad_norm') return settings[key]
  return key === 'loss' || key.endsWith('_loss') ? settings.loss : ({ log: false, clip: 0 } as Axis)
}

// A full history snapshot overlaps the most recent status page. Prefer the
// live values at equal steps. Sparse metrics can start or end independently.
export function combineMetrics(history: MetricMap, current: MetricMap): MetricMap {
  const out: MetricMap = Object.create(null)
  for (const key of new Set([...Object.keys(history), ...Object.keys(current)])) {
    const a = history[key] || [],
      b = current[key] || []
    let i = 0,
      j = 0
    const points: Point[] = []
    while (i < a.length || j < b.length) {
      if (j >= b.length || (i < a.length && a[i][0] < b[j][0])) points.push(a[i++])
      else {
        if (i < a.length && a[i][0] === b[j][0]) i++
        points.push(b[j++])
      }
    }
    out[key] = points
  }
  return out
}

export function windowStart(data: MetricMap, other: MetricMap | undefined, n: number) {
  if (!Number.isSafeInteger(n) || n <= 0) return 0
  let last = 0
  for (const group of [data, other])
    if (group) for (const line of Object.values(group)) last = Math.max(last, line.at(-1)?.[0] ?? 0)
  return Math.max(0, last - n + 1)
}

// Smooth before trimming. Moving the viewing window cannot change the
// displayed smoothed value at a step that was visible in both windows.
export function smoothPoints(data: Point[], a: number, start: number): Point[] {
  let previous = data[0]?.[1] ?? 0
  const result: Point[] = []
  for (const [x, y] of data) {
    previous = a * previous + (1 - a) * y
    if (x >= start) result.push([x, previous])
  }
  return result
}

export function percentile(lines: Point[][], axis: Axis): number | undefined {
  if (!axis.clip) return undefined
  const values: number[] = []
  for (const line of lines)
    for (const [, y] of line) if (Number.isFinite(y) && (!axis.log || y > 0)) values.push(y)
  if (values.length < 2) return undefined
  values.sort((a, b) => a - b)
  const at = ((values.length - 1) * axis.clip) / 100,
    lo = Math.floor(at)
  return values[lo] + (at - lo) * (values[lo + 1] - values[lo])
}

export type Curve = { name: string; data: Point[]; color: number; style: 'raw' | 'ema' | 'mean'; value: number }
export function curves(key: string, sources: { name: string; data: Point[] }[], s: CurveSettings, start: number) {
  const lines: Curve[] = []
  const raw: Point[][] = []
  const loss = key === 'loss' || key.endsWith('_loss')
  for (const [index, source] of sources.entries()) {
    const visible = source.data.filter(([x]) => x >= start)
    if (!visible.length) continue
    raw.push(visible)
    const value = visible.at(-1)![1]
    const base = { name: source.name, color: index }
    if (!loss || s.raw || !s.smooth) lines.push({ ...base, data: visible, style: 'raw', value })
    if (loss && s.smooth) {
      const smoothed = smoothPoints(source.data, s.smoothing, start)
      lines.push({ ...base, data: smoothed, style: 'ema', value: smoothed.at(-1)![1] })
    }
    if (s.average) {
      const mean = visible.reduce((sum, p) => sum + p[1] / visible.length, 0)
      lines.push({
        ...base,
        data: [
          [visible[0][0], mean],
          [visible.at(-1)![0], mean],
        ],
        style: 'mean',
        value: mean,
      })
    }
  }
  const axis = metricAxis(s, key)
  const limit = percentile(raw, axis)
  let omitted = 0,
    clipped = 0,
    visible = 0
  for (const line of lines) {
    if (line.style === 'mean') continue
    for (const [, y] of line.data) {
      if (axis.log && y <= 0) {
        omitted++
        continue
      }
      visible++
      if (limit !== undefined && y > limit) clipped++
    }
  }
  return { lines, axis, limit, omitted, clipped, visible }
}
