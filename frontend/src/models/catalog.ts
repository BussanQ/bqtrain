import { formattedDate } from '../formatting.ts'
// Data contracts follow the local model catalog. All identifiers are opaque
// except a repo ID explicitly typed for a public online lookup.
export type Kind = 'models' | 'datasets'
export type TransferMode = 'auto' | 'http' | 'xet'
export type TransferState = 'idle' | 'running' | 'cancelling' | 'cancelled' | 'complete' | 'error'
export interface DownloadInput {
  repo_id: string
  hub_source?: string
  revision?: string
  transport_mode?: TransferMode
  gguf_variant?: string
  engram_precision?: string
  download_dir?: string
  update_cache_path?: string
  files?: string[]
  scope_id?: string
}
export interface DownloadJob {
  retries?: number
  mirror?: boolean
  input: DownloadInput
  state: TransferState
  generation: number
  transport?: string
  error?: string
  bytes: number
  total: number
  speed?: number
  measured?: number
  note?: string
  attempt?: number
  resumed?: boolean
  attached?: boolean
  owner?: string
  activeFiles?: boolean
  pending?: boolean
}
export interface TransferOptions {
  native_models?: boolean
  mode: TransferMode
  xet_available: boolean
  xet_unavailable_reason?: string
  auto_resolves_to: string
  auto_reason?: string
}
export interface HubRecord {
  sha?: string
  nativeSource?: string
  id: string
  author?: string
  modelId?: string
  likes?: number
  downloads?: number
  lastModified?: string
  createdAt?: string
  library_name?: string
  pipeline_tag?: string
  tags?: string[]
  gated?: boolean | string
  private?: boolean
  usedStorage?: number
  description?: string
  safetensors?: { total?: number }
  siblings?: { rfilename: string; size?: number }[]
}
export interface LocalModel {
  id: string
  path: string
  inventory_id?: string
  load_id?: string
  model_id?: string
  display_name: string
  source: string
  size_bytes?: number
  active_cache?: boolean
  updated_at?: number
  model_format: string
  runtime?: string
  context_estimated?: boolean
  context_length?: number
  engine_reason?: string
  engine?: string
  artifact_kind?: string
  task?: string
  format_variant?: string
  base_model?: string
  adapter_type?: string
  training_method?: string
  partial?: boolean
  partial_resumable?: boolean
  companion_prefetch?: boolean
  capabilities?: {
    can_chat?: boolean
    can_train?: boolean
    can_delete?: boolean
    can_download?: boolean
    requires_variant?: boolean
    supports_vision?: boolean
    quantized?: boolean
    tools?: boolean
    template_tools?: boolean
    train_block_reason?: string
  }
  cache_path?: string
  cache_ref?: string
}
export interface CachedModel extends Omit<LocalModel, 'id' | 'source' | 'display_name' | 'path'> {
  repo_id: string
  path?: string
  last_modified?: number
  library_name?: string
  pipeline_tag?: string
}
export interface ModelInfo {
  name: string
  repo?: string
  local?: LocalModel
  remote?: HubRecord
}
export interface Variant {
  quant: string
  display_label?: string
  filename: string
  size_bytes: number
  download_size_bytes?: number
  estimated_resident_gb?: number
  lookup_table_bytes?: number
  pending_drafter_filename?: string
  pending_drafter_size_bytes?: number
  downloaded?: boolean
  update_available?: boolean
  cache_ref?: string
  cache_path?: string
  partial?: boolean
  partial_resumable?: boolean
  download_remaining_bytes?: number
  cleanable?: boolean
  engram_precision?: string
  engram_ready?: string[]
}
export interface Variants {
  variants: Variant[]
  default_variant?: string
  loadable_variants?: string[]
  loadable?: boolean
  resolved_locally?: boolean
  variant_format?: string
  has_vision?: boolean
  engram_supported?: boolean
  engram_tables?: { precision: string; size_bytes: number; downloaded: boolean; deletable?: boolean }[]
}
export interface LocalDataset {
  id: string
  source: 'recipe' | 'upload' | 'cache'
  label: string
  path: string
  rows?: number
  updated_at?: number
  metadata?: { columns?: string[]; actual_num_records?: number; target_num_records?: number }
  size_bytes?: number
  cache_path?: string
  load_cache_path?: string
  partial?: boolean
  partial_resumable?: boolean
  processed_cache?: boolean
}
export function datasetExtensions(native: boolean) {
  const standard = ['.csv', '.json', '.jsonl', '.parquet']
  return native ? [...standard, '.tsv', '.txt', '.arrow'] : standard
}
export const datasetTypeLabel = (native: boolean) =>
  native ? 'JSON、JSONL、CSV、TSV、TXT、Parquet 和 Arrow' : 'JSON、JSONL、CSV 和 Parquet'
export interface DatasetInfo {
  name: string
  id: string
  local?: LocalDataset
  remote?: HubRecord
}
export interface Format {
  detected_format: string
  resolved_path?: string
  total_rows?: number
  requires_manual_mapping: boolean
  is_image?: boolean
  is_audio?: boolean
  columns: string[]
  preview_samples?: Sample[]
  suggested_mapping?: Record<string, string>
  warning?: string
}
export type Sample = Record<string, unknown>
export const tasks: Record<string, string> = {
  'text-generation': '文本生成',
  'image-text-to-text': '视觉语言',
  'text-to-image': '文生图',
  'image-to-image': '图像处理',
  'automatic-speech-recognition': '语音识别',
  'text-to-speech': '语音合成',
  'text-to-audio': '音频生成',
  'feature-extraction': '特征提取',
  'sentence-similarity': '语义相似度',
  'text-classification': '文本分类',
  'text-to-video': '视频生成',
  'image-to-video': '图生视频',
  'question-answering': '问答',
  translation: '翻译',
  summarization: '摘要',
  'any-to-any': '多模态',
}
export const sources: Record<string, string> = {
  hf_cache: 'Hub 缓存',
  models_dir: '模型目录',
  lmstudio: 'LM Studio',
  omlx: 'oMLX',
  ollama: 'Ollama',
  hermes: 'Hermes',
  custom: '自定义目录',
  bqtrain: '微调与导出',
  upload: '本地上传',
  recipe: '数据配方',
  cache: 'Hub 缓存',
}
export const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e))
export const taskName = (task?: string) => (task ? tasks[task] || task : '')
export const fmtCount = (n?: number) =>
  n == null
    ? '—'
    : n >= 1e9
      ? short(n / 1e9) + 'B'
      : n >= 1e6
        ? short(n / 1e6) + 'M'
        : n >= 1e3
          ? short(n / 1e3) + 'k'
          : String(n)
const short = (n: number) => Number(n.toFixed(1)).toString()
export function size(bytes?: number): string {
  if (bytes == null || !Number.isFinite(bytes) || bytes < 0) return '—'
  if (!bytes) return '0 B'
  const index = Math.max(0, Math.min(4, Math.floor(Math.log(bytes) / Math.log(1024))))
  const n = bytes / 1024 ** index
  return Number(n.toFixed(n >= 10 || !index ? 0 : 2)) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB'][index]
}
export function when(value?: string | number, time = false) {
  if (!value) return '—'
  const d = new Date(typeof value === 'number' && value < 1e12 ? value * 1000 : value)
  if (!Number.isFinite(d.getTime())) return '—'
  return formattedDate(d, {
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    ...(time ? { hour: '2-digit', minute: '2-digit' } : {}),
  })
}
export const query = (values: Record<string, unknown>): string => {
  const p = new URLSearchParams()
  for (const [k, v] of Object.entries(values)) if (v !== undefined && v !== '' && v != null) p.set(k, String(v))
  return p.toString()
}
export function repoId(raw: string): string {
  let id = raw.trim()
  if (id.startsWith('https://')) {
    try {
      const url = new URL(id)
      if (
        url.username ||
        url.password ||
        url.port ||
        !['huggingface.co', 'hf.co', 'modelscope.cn', 'www.modelscope.cn'].includes(url.hostname)
      )
        return ''
      const path = url.pathname.split('/').filter(Boolean)
      if (['datasets', 'models'].includes(path[0])) path.shift()
      id = path.slice(0, 2).join('/')
    } catch {
      return ''
    }
  }
  if (id.length > 193 || id.includes('..') || id.includes('--')) return ''
  return /^[\w][\w.-]*\/[\w][\w.-]*$/.test(id) && !/[.-](?:\/|$)/.test(id) ? id : ''
}
export const isGGUF = (m: ModelInfo) =>
  m.local?.model_format
    ? m.local.model_format === 'gguf'
    : m.remote?.tags?.includes('gguf') || /(?:^|[-_.\/])gguf(?:$|[-_.])/i.test(m.repo || m.name)
export const localKey = (m: LocalModel) => m.inventory_id || JSON.stringify([m.source, m.id, m.path])
export const modelPath = (m: ModelInfo) => m.local?.load_id || m.local?.id || m.repo || m.name
export const modelCache = (m: LocalModel) =>
  m.cache_path || m.cache_ref || (m.source === 'hf_cache' ? m.path : undefined)
export const jobKey = (input: DownloadInput) => JSON.stringify([input.repo_id, transferVariant(input)])
export const activeJob = (job: DownloadJob) => job.state === 'running' || job.state === 'cancelling'
export function mergeInventory(rows: LocalModel[], caches: CachedModel[]): LocalModel[] {
  // Preserve distinct files and distinct roots of a repo. Never transfer a
  // delete/cache handle between two copies merely sharing a repository name.
  const merged = new Map<string, LocalModel>()
  for (const row of rows) merged.set(localKey(row), row)
  for (const cache of caches) {
    const cachePath = cache.cache_path || cache.cache_ref
    const match =
      (cache.inventory_id && merged.get(cache.inventory_id)) ||
      [...merged.values()].find(
        (row) =>
          row.source === 'hf_cache' &&
          (!cache.inventory_id || !row.inventory_id || row.inventory_id === cache.inventory_id) &&
          row.model_id === cache.repo_id &&
          cachePath &&
          (cachePath === modelCache(row) ||
            (row.load_id === cache.load_id && row.path.startsWith(cachePath + '/')))
      )
    if (match) {
      merged.set(localKey(match), {
        ...match,
        cache_path: cache.cache_path,
        cache_ref: cache.cache_ref,
        size_bytes: cache.size_bytes || match.size_bytes,
        partial: cache.partial ?? match.partial,
        partial_resumable: cache.partial_resumable ?? match.partial_resumable,
        updated_at: cache.last_modified || match.updated_at,
        load_id: cache.load_id || match.load_id,
        task: match.task || cache.task || cache.pipeline_tag,
      })
      continue
    }
    const row: LocalModel = {
      ...cache,
      // The native inventory supplies the actual checkpoint directory for
      // training separately from the cache handle used by updates/deletion.
      path: cache.path && cache.path === cache.load_id ? cache.path : cachePath || '',
      id: cache.repo_id,
      model_id: cache.repo_id,
      display_name: cache.repo_id,
      source: 'hf_cache',
      updated_at: cache.last_modified,
      task: cache.task || cache.pipeline_tag,
    }
    merged.set(localKey(row), row)
  }
  return Array.from(merged.values())
}
export function selectedVariant(response: Variants, hint?: string): string {
  const valid = response.variants.filter((v) => !v.cleanable)
  return (
    valid.find((v) => v.quant === hint)?.quant ??
    valid.find((v) => v.downloaded && v.quant === response.default_variant)?.quant ??
    valid.find((v) => v.downloaded)?.quant ??
    valid.find((v) => v.quant === response.default_variant)?.quant ??
    valid[0]?.quant ??
    ''
  )
}
export function datasetTrainParams(dataset: DatasetInfo, subset = '', split = '', format?: Format) {
  const params: Record<string, string> = { dataset: dataset.id }
  if (subset) params.subset = subset
  if (split) params.train_split = split
  if (dataset.local?.source === 'cache') {
    const path = dataset.local.load_cache_path || dataset.local.cache_path
    if (path) params.dataset_local_path = path
  }
  if (format?.is_image) params.mode = 'vision'
  else if (format?.is_audio) params.mode = 'audio'
  if (format?.suggested_mapping && Object.keys(format.suggested_mapping).length)
    params.mapping = JSON.stringify(format.suggested_mapping)
  return params
}

export const transferVariant = (input: DownloadInput) =>
  input.gguf_variant || (input.scope_id && '@' + input.scope_id) || ''
export function transferEndpoints(kind: Kind, input: DownloadInput, total: number) {
  const base = kind === 'models' ? '/api/hub' : '/api/hub/datasets'
  const { repo_id, gguf_variant, engram_precision, scope_id } = input
  const status = base + '/download-status?' + query({ repo_id, gguf_variant: transferVariant(input) })
  // The worker uses a synthetic @scope variant to identify a subset of files.
  // Snapshot progress would also count unrelated weights in the same cache.
  const progress = scope_id
    ? scope_id === 'mlx'
      ? '/api/models/download-progress?' + query({ repo_id, mlx_load: true })
      : undefined
    : base +
      (gguf_variant ? '/gguf-download-progress?' : '/download-progress?') +
      query({ repo_id, variant: gguf_variant, engram_precision, expected_bytes: total })
  return { status, progress }
}
export interface HiddenModels {
  needles: string[]
  exact_ids: string[]
  exact_paths: string[]
}
export function infrastructure(row: LocalModel, rules?: HiddenModels) {
  if (!rules) return false
  const ids = [row.id, row.model_id, row.load_id].filter((x): x is string => !!x).map((x) => x.toLowerCase())
  const path = (row.path || '').toLowerCase()
  return (
    ids.some((id) => rules.exact_ids?.includes(id)) ||
    rules.exact_paths?.includes(path) ||
    rules.needles?.some((n) => [...ids, path].some((s) => s.includes(n.toLowerCase())))
  )
}
