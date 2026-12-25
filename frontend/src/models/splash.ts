import { api } from '../api'
import { size } from './catalog'

export interface SplashPreview {
  family: string
  draft_repo: string
  draft_path: string
  draft_source?: string
  draft_endpoint?: string
  draft_bytes: number
  splash_download?: string
  splash_version?: string
  splash_source?: string
  splash_path?: string
  splash_reason?: string
}

export function previewSplash(body: object, signal?: AbortSignal) {
  return api<SplashPreview>('/api/inference/splash-preview', { ...body, engine: 'splash' }, 'POST', undefined, signal)
}

export function draftNotice(p: SplashPreview) {
  if (p.draft_path) return p.family + ' · 已找到本地 DFlash2 草稿 ' + p.draft_path
  const source = p.draft_source === 'modelscope' ? 'ModelScope' : 'Hugging Face'
  return p.family + ' · 加载时将从 ' + source + '（' + p.draft_endpoint + '）自动下载 ' + p.draft_repo +
    '，预计 ' + size(p.draft_bytes) + '。以来源清单为准，仓库不可用时不会自动切源。'
}
