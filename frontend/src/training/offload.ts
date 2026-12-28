export const layerNames = {
  gpu: '显卡驻留',
  host: '系统内存',
  copying: '复制中',
  held: '等待释放',
  disk: '磁盘',
  reading: '读取中',
  unknown: '位置未知',
}
export interface Layer {
  index: number
  state: keyof typeof layerNames
  device?: number
}
export interface LayerGroup {
  current?: number
  prefetch_depth?: number
  auto_depth?: boolean
  depth_settled?: boolean
  total_layers?: number
  pool_bytes?: number
  host_bytes?: number
  ram_bytes?: number
  pinned_bytes?: number
  disk_bytes?: number
  timing?: boolean
  positions: Layer[]
  window: Partial<
    Record<
      | 'layers'
      | 'copy_ms'
      | 'compute_ms'
      | 'copies'
      | 'stall_ms'
      | 'copy_bytes'
      | 'wire_bytes'
      | 'disk_read_bytes'
      | 'disk_wait_ms',
      number
    >
  >
}
export interface Offload {
  active: boolean
  job_id?: string
  optimizer?: boolean
  layers?: number
  ranks?: { rank: number; step: number; layers: number; optimizer: boolean; groups: LayerGroup[] }[]
}
export function timing(group: LayerGroup) {
  const w = group.window || {}
  const average = (a?: number, b?: number) => (a != null && a >= 0 && b && b > 0 ? a / b : undefined)
  if (group.timing === false) return {}
  const busy = w.stall_ms != null && w.compute_ms != null ? w.stall_ms + w.compute_ms : 0
  return {
    stall: average(w.stall_ms, busy),
    copy: average(w.copy_ms, w.copies),
    compute: average(w.compute_ms, w.layers),
  }
}
