export const audioPath = '/api/inference/audio'
export const workflows = {
  transcribe: '语音转文字',
  speak: '文字转语音',
  clone: '克隆声音',
  edit: '编辑语音',
  convert: '转换音色',
  music: '音乐与音效',
  separate: '分离音轨',
} as const
export type Workflow = keyof typeof workflows
export interface Source {
  id: string
  kind: 'input' | 'clip' | 'voice'
  name: string
  duration_s?: number
  sample_rate?: number
  transcript?: string
  language?: string
}
export type Voice = Omit<Source, 'kind'>
export interface Transcript {
  id: string
  title: string
  text: string
  source?: Source
  model: string
  duration?: number
  language?: string
  created_at: string
  approximate?: boolean
  translated?: boolean
  archived?: boolean
  segments?: { start: number; end: number; text: string; speaker?: string }[]
  speakers?: { id: string; label: string }[]
  speaker_names?: Record<string, string>
}
export interface AudioInfo {
  duration_s: number
  sample_rate: number
  channels: number
  clipped_samples: number
  integrated_lufs?: number
  true_peak_dbtp?: number
  peak_dbfs?: number
  rms_dbfs?: number
  speech_start_s?: number
  speech_end_s?: number
}
export interface TranscriptEvent {
  type: 'progress' | 'heartbeat' | 'error' | 'complete'
  message?: string
  processed_seconds?: number
  duration?: number
  text?: string
  phase?: string
  record?: Transcript
}
export const sourceRef = (source?: Source) => (source ? { [source.kind + '_id']: source.id } : undefined)
export const sourcePath = (src: Source) =>
  audioPath +
  '/' +
  { clip: 'gallery', input: 'inputs', voice: 'voices' }[src.kind] +
  '/' +
  encodeURIComponent(src.id)
export const audioTime = (s = 0) =>
  [Math.floor(s / 60), Math.floor(s % 60)].map((n) => String(n).padStart(2, '0')).join(':')

export async function readTranscript(
  stream: ReadableStream<Uint8Array>,
  onEvent: (event: TranscriptEvent) => void
) {
  const reader = stream.getReader()
  const decoder = new TextDecoder()
  let pending = ''
  try {
    while (true) {
      const { value, done } = await reader.read()
      pending += decoder.decode(value, { stream: !done })
      const lines = pending.split('\n')
      pending = done ? '' : lines.pop() || ''
      for (const line of lines) {
        if (!line.trim()) continue
        const event: TranscriptEvent = JSON.parse(line)
        if (event.type === 'error') throw new Error(event.message || '转写失败')
        if (event.type === 'heartbeat') continue
        onEvent(event)
        if (event.type === 'complete') return event
      }
      if (done) throw new Error('转写中断，可在历史中查看是否已保存。')
    }
  } finally {
    await reader.cancel().catch(() => {})
    reader.releaseLock()
  }
}
