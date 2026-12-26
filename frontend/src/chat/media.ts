export type Medium = 'image' | 'video' | 'audio'

export const mediaPath = (kind: Medium) => '/api/inference/' + (kind === 'image' ? 'images' : kind)
export const mediumLabel = { image: '图片', video: '视频', audio: '音频' }
export const extension = { image: '.png', video: '.mp4', audio: '.wav' }

export interface MediaRecord {
  id: string
  prompt: string
  model: string
  created_at: string
  pinned?: boolean
  archived?: boolean
  width?: number
  height?: number
  num_frames?: number
  fps?: number
  duration_s?: number
  negative_prompt?: string
  steps?: number
  guidance?: number
  seed?: number
  workflow?: string
  sampler?: string
  schedule_type?: string
  settings?: Record<string, unknown>
}
export interface CatalogItem {
  id: string
  kind: Medium
  display_name: string
  family: string
  task?: string
  size_bytes?: number
  downloaded?: boolean
  unsupported_reason?: string
  workflows?: string[]
}
export interface RenderStatus {
  loaded: boolean
  repo_id?: string
  display_repo_id?: string
  resident_load_id?: string
  load_id?: string
  family?: string
  device?: string
  engine?: string
  dtype?: string
  resident_mib?: number
  supports_guidance?: boolean
  supports_live_preview?: boolean
  supports_negative_prompt?: boolean
  supports_controlnet?: boolean
  supports_lora?: boolean
  generation_defaults?: { steps?: number; guidance?: number }
  defaults?: {
    steps?: number
    guidance?: number
    num_frames?: number
    fps?: number
    default_resolution?: number[]
    resolution_presets?: number[][]
    resolution_multiple?: number
  }
  load_notice?: string
  prompt_hint?: string
}
export interface Progress {
  phase?: string
  error?: string
  fraction?: number
  step?: number
  total_steps?: number
  eta_seconds?: number
  preview?: string
  active?: boolean
  video?: MediaRecord
  video_id?: string
  downloaded_bytes?: number
  expected_bytes?: number
  bytes_downloaded?: number
  bytes_total?: number
}
export interface QueueJob {
  id?: string
  video_id?: string
  status: string
  prompt?: string
  created_at: number
  image_ids?: string[]
  position?: number
  queue_position?: number
  error?: string
}
export interface Plan {
  revision?: string
  hub_source?: string
  entries: { repo_id: string; bytes: number; files?: string[] }[]
  total_bytes: number
  required_bytes: number
  incompatible_reason?: string
  plan_failed?: boolean
}

export const galleryPath = (kind: Medium, id: string) => mediaPath(kind) + '/gallery/' + encodeURIComponent(id)
export const assetPath = (kind: Medium, id: string) => galleryPath(kind, id) + '/file'
export const phaseLabels: Record<string, string> = {
  ready: '就绪',
  error: '错误',
  loading: '加载中',
  queued: '已排队',
  running: '正在生成',
  cancelled: '已取消',
  finalizing: '准备模型',
  saving_chat_context: '保存上下文',
  downloading: '正在下载',
  failed: '失败',
  done: '已完成',
  completed: '已完成',
  starting: '正在启动',
  preparing: '准备中',
  encoding: '编码中',
  decoding: '解码中',
  sampling: '采样中',
  denoising: '降噪中',
  generating: '正在生成',
  waiting_for_previous_load: '等待上次加载完成',
}

export function extraOptions(text: string, permitted?: string[]) {
  if (!text.trim()) return {}
  const value = JSON.parse(text)
  if (!value || Array.isArray(value) || typeof value !== 'object') throw new Error('附加参数须为 JSON 对象。')
  const unsupported = Object.keys(value).filter(
    (k) => ['prototype', '__proto__', 'constructor'].includes(k) || (permitted && !permitted.includes(k))
  )
  if (unsupported.length) throw new Error('不支持的参数 ' + unsupported.join('、'))
  return value as Record<string, unknown>
}

export function subtitleTime(value: number) {
  const total = Math.max(0, Math.round(Number(value) * 1000) || 0)
  return (
    [Math.floor(total / 3600000), Math.floor(total / 60000) % 60, Math.floor(total / 1000) % 60]
      .map((t) => String(t).padStart(2, '0'))
      .join(':') +
    ',' +
    String(total % 1000).padStart(3, '0')
  )
}

export function serializeSrt(segments: { start: number; end: number; text: string }[]) {
  return (
    segments
      .map((s, i) =>
        [String(i + 1), subtitleTime(s.start) + ' --> ' + subtitleTime(s.end), s.text.trim()].join('\n')
      )
      .join('\n\n') + '\n'
  )
}

// The Go service resolves saved addresses, then checks each connection again
// before a task is allowed to use a private temporary file.
export function mediaLoopback(p: { id: string; native?: boolean; loopback?: boolean }) {
  return !!p.native && !!p.loopback
}
