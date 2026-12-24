import { onBeforeUnmount, onDeactivated, ref, watch } from 'vue'
import { alertError, notify, request } from '../api'
import { audioPath } from './audio'
import type { Attachment } from './protocol'
import type { Chat } from './useChat'

const engines = ['transformers', 'gguf', 'audiocpp', 'mtmd'] as const
type Status = Partial<Record<(typeof engines)[number], { loaded_model?: string; loading?: boolean }>>

/** Use only a resident STT engine. Opening a chat or attaching audio must never start a download. */
export function useDictation(chat: Chat) {
  const running = ref('')
  const needsEngine = ref(false)
  let controller: AbortController | undefined
  const cancel = () => controller?.abort()
  onDeactivated(cancel)
  onBeforeUnmount(cancel)
  watch(
    () => chat.attachments,
    () => {
      needsEngine.value = false
    }
  )

  async function transcribe(file: Attachment) {
    const clip = file.content.find((p) => p.type === 'audio')
    if (!clip?.audio.data || !chat.online || !chat.idle || running.value) return
    running.value = file.id
    needsEngine.value = false
    chat.pendingFiles++
    controller = new AbortController()
    const signal = controller.signal
    try {
      const status = await request(audioPath + '/stt/status', undefined, 'GET', {}, signal)
      const data: Status = await status.json()
      const engine = engines.find((k) => data[k]?.loaded_model && !data[k]?.loading)
      if (!engine) {
        needsEngine.value = true
        return
      }
      const model = data[engine]!.loaded_model!
      const params = new URLSearchParams({ model, engine, fast: 'true', title: file.name.slice(0, 200) })
      const bytes = Uint8Array.from(atob(clip.audio.data), (c) => c.charCodeAt(0))
      const body = new Blob([bytes], { type: file.contentType })
      const response = await request(audioPath + '/transcribe/raw?' + params, body, 'POST', {}, signal)
      const result = (await response.json()) as { text?: string }
      const text = result.text?.trim()
      if (signal.aborted) return
      if (!text) {
        notify('未识别到语音，录音已保留。', 'info')
        return
      }
      const index = chat.attachments.findIndex((a) => a.id === file.id)
      if (index === -1) return
      chat.attachments.splice(index, 1)
      chat.draft += (chat.draft && !chat.draft.endsWith('\n') ? '\n' : '') + text
      chat.focus()
    } catch (error) {
      if (!signal.aborted) alertError(error)
    } finally {
      chat.pendingFiles--
      controller = undefined
      running.value = ''
    }
  }
  return { running, needsEngine, transcribe, cancel }
}
