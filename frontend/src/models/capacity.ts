import type { HubRecord, Variant } from './catalog'
export interface DeviceCapacity {
  ram: number
  available: number
  vram: number
  total: number
  cached?: string[]
}
export interface MemoryEstimate {
  total_bytes: number
  weights_bytes: number
  draft_bytes?: number
  kv_bytes?: number
  compute_bytes?: number
  n_ctx?: number
  kv_estimable?: boolean
  drafter_kv_unsized?: boolean
  missing_base?: boolean
}
export function fitsModel(total?: number, bytes?: number, downloaded?: boolean) {
  return downloaded || !total || !bytes || bytes <= total
}
export function fitsQuant(total: number | undefined, v: Variant) {
  return fitsModel(total, v.size_bytes || v.download_size_bytes, v.downloaded)
}
export function fitsRepo(capacity: DeviceCapacity | undefined, item: HubRecord) {
  if (!capacity?.total || capacity.cached?.includes(item.id)) return true
  // usedStorage includes history and unrelated formats. Only hide a repo
  // with known sizes when even its smallest available weight won't fit.
  const weights = (item.siblings || []).filter(
    (s) =>
      /\.(gguf|safetensors|bin|pt|pth|ckpt)$/i.test(s.rfilename) &&
      !/(?:mmproj|tokenizer|optimizer|training_args|rng_state)/i.test(s.rfilename)
  )
  return !weights.length || weights.some((s) => fitsModel(capacity.total, s.size))
}

export function modelSegments(memory: MemoryEstimate, capacity?: number) {
  const total = Math.max(memory.total_bytes || 0, memory.weights_bytes || 0)
  const draft = Math.min(Math.max(0, memory.draft_bytes || 0), memory.weights_bytes || 0)
  const main = Math.max(0, (memory.weights_bytes || 0) - draft)
  const kv = Math.max(0, memory.kv_bytes || 0)
  const overhead = Math.max(0, total - main - kv - draft)
  const scale = Math.max(1, capacity || 0, total)
  return [
    { key: 'weights', label: '权重', size: main },
    { key: 'kv', label: 'KV 缓存', size: kv },
    { key: 'draft', label: '草稿模型', size: draft },
    { key: 'other', label: '其他预留', size: overhead },
  ]
    .filter((v) => v.size > 0)
    .map((v) => ({ ...v, width: (100 * v.size) / scale }))
}
