import { computed, onBeforeUnmount, onDeactivated, ref, watch } from 'vue'
import { alertError, api, confirmAction, notify, request } from '../api'
import { audioPath } from './audio'
import { browserRecognizer, voiceOptions } from './voiceOptions'
import { useRecorder } from './recorder'
import type { Attachment, Provider } from './protocol'
import type { Chat } from './useChat'

const engines = ['transformers', 'gguf', 'audiocpp', 'mtmd'] as const
type Status = Partial<
  Record<(typeof engines)[number], { loaded_model?: string; loading?: boolean; load_id?: string }>
>
const toolURL = audioPath + '/dictation'
async function recognizeFile(file: Blob, title: string, signal?: AbortSignal) {
  const data = await api<Status>(audioPath + '/stt/status', undefined, 'GET', undefined, signal)
  const engine = engines.find((k) => data[k]?.loaded_model && !data[k]?.loading)
  if (!engine) return
  const params = new URLSearchParams({
    model: data[engine]!.loaded_model!,
    engine,
    load_id: data[engine]?.load_id || '',
    fast: 'true',
    title: title.slice(0, 200),
  })
  if (voiceOptions.language) params.set('language', voiceOptions.language)
  const response = await request(audioPath + '/transcribe/raw?' + params, file, 'POST', {}, signal)
  return (await response.json()) as { text?: string }
}

// The recognition engine must already have been selected. Dictation never
// fetches model weights or sends recordings to a fallback service.
export function useDictation(chat: Chat) {
  const running = ref('')
  const needsEngine = ref(false)
  const listening = ref(false)
  const waiting = ref(false)
  const partial = ref('')
  const elapsed = ref(0)
  let controller: AbortController | undefined
  let recognition: InstanceType<NonNullable<typeof browserRecognizer>> | undefined
  let timer = 0
  let view = 0
  const where = () => [chat.primary.thread?.id, chat.projectId, chat.temporary].join(':')
  async function insert(text: string, engine: string, signal?: AbortSignal) {
    const conversation = where()
    const result = await api<{ text: string }>(
      toolURL,
      {
        action: 'format',
        text,
        engine,
        save: voiceOptions.remember && !chat.temporary,
        temporary: chat.temporary,
        thread: chat.primary.thread?.id,
      },
      'POST',
      undefined,
      signal
    )
    if (signal?.aborted || where() !== conversation) return false
    chat.draft += (chat.draft && !chat.draft.endsWith('\n') ? '\n' : '') + result.text
    chat.focus()
    return true
  }
  async function transcribe(file: Attachment) {
    const clip = file.content.find((p) => p.type === 'audio')
    if (!clip?.audio.data || !chat.online || !chat.idle || running.value) return
    running.value = file.id
    needsEngine.value = false
    chat.pendingFiles++
    controller = new AbortController()
    const { signal } = controller
    try {
      let text = ''
      const remote = voiceOptions.recognizer === 'custom'
      if (remote) {
        const source = (
          await api<Provider[]>('/api/inference/media/providers', undefined, 'GET', undefined, signal)
        ).find((p) => p.id === voiceOptions.sttProvider)
        const model = voiceOptions.sttModel
        if (!source || !model) throw new Error('请在语音设置中重新选择转写提供商和模型。')
        if (
          !(await confirmAction('允许把此录音发送给「' + source.display_name + '」的 ' + model + ' 进行转写？')) ||
          signal.aborted
        )
          return
        text = (
          await api<{ text: string }>(
            audioPath + '/dictate',
            {
              model,
              provider_id: source.id,
              version: source.updated_at,
              language: voiceOptions.language,
              share: true,
              audio: clip.audio.data,
            },
            'POST',
            undefined,
            signal
          )
        ).text
      } else {
        const bytes = Uint8Array.from(atob(clip.audio.data), (ch) => ch.charCodeAt(0))
        const result = await recognizeFile(new Blob([bytes], { type: file.contentType }), file.name, signal)
        if (!result) {
          needsEngine.value = true
          return
        }
        text = result.text || ''
      }
      if (signal.aborted) return
      if (!text.trim()) {
        notify('未识别到语音，录音已保留。', 'info')
        return
      }
      if (await insert(text.trim(), remote ? 'custom' : 'local', signal)) {
        const i = chat.attachments.findIndex((a) => a.id === file.id)
        if (i !== -1) chat.attachments.splice(i, 1)
      }
    } catch (e) {
      if (!signal.aborted) alertError(e)
    } finally {
      if (controller?.signal === signal) controller = undefined
      running.value = ''
      chat.pendingFiles--
    }
  }
  const recorder = useRecorder(async (file) => {
    const key = where()
    const previous = new Set(chat.attachments.map((x) => x.id))
    await chat.attach([file])
    if (where() !== key || !voiceOptions.dictate) return
    const current = chat.attachments.find((x) => !previous.has(x.id) && x.name === file.name)
    if (current) await transcribe(current)
  })
  function finish() {
    const active = recognition
    recognition = undefined
    listening.value = false
    waiting.value = false
    clearInterval(timer)
    partial.value = ''
    return active
  }
  function cancel() {
    view++
    controller?.abort()
    finish()?.abort()
    recorder.cancel()
  }
  async function toggle() {
    if (listening.value) {
      recognition?.stop()
      return
    }
    if (recorder.recording.value || !voiceOptions.dictate || voiceOptions.recognizer !== 'browser')
      return recorder.toggle()
    if (!browserRecognizer) {
      notify('此浏览器不支持内置听写，请在语音设置中选用本地模型。', 'info')
      return
    }
    if (waiting.value) return
    const seq = ++view
    waiting.value = true
    try {
      if (
        !(await confirmAction('浏览器的语音识别可能把录音发送到系统或浏览器提供的云服务。继续本次听写？')) ||
        seq !== view
      )
        return
      const speech = (recognition = new browserRecognizer())
      speech.continuous = true
      speech.interimResults = true
      speech.lang = voiceOptions.language || navigator.language
      let final = ''
      speech.onresult = (e) => {
        if (seq !== view) return
        let guess = ''
        for (let i = e.resultIndex; i < e.results.length; i++) {
          const result = e.results[i]
          if (result.isFinal) final += result[0].transcript
          else guess += result[0].transcript
        }
        partial.value = final + guess
      }
      speech.onerror = (e) => {
        if (seq !== view) return
        if (e.error !== 'aborted') notify('浏览器听写未完成，' + e.error, 'error')
        cancel()
      }
      speech.onend = () => {
        if (seq !== view) return
        const text = (final || partial.value).trim()
        finish()
        if (!text) return
        controller = new AbortController()
        const { signal } = controller
        chat.pendingFiles++
        void insert(text, 'browser', signal)
          .catch((e) => {
            if (!signal.aborted) alertError(e)
          })
          .finally(() => {
            chat.pendingFiles--
            if (controller?.signal === signal) controller = undefined
          })
      }
      speech.start()
      listening.value = true
      elapsed.value = 0
      timer = window.setInterval(() => {
        if (++elapsed.value >= 300) speech.stop()
      }, 1000)
    } catch (e) {
      cancel()
      alertError(e)
    } finally {
      if (seq === view) waiting.value = false
    }
  }
  const recording = computed(() => listening.value || recorder.recording.value)
  const seconds = computed(() => (listening.value ? elapsed.value : recorder.seconds.value))
  const requesting = computed(() => waiting.value || recorder.requesting.value)
  const hide = () => {
    if (document.hidden && recording.value) {
      cancel()
      notify('离开窗口后已停止麦克风。', 'info')
    }
  }
  document.addEventListener('visibilitychange', hide)
  onBeforeUnmount(() => {
    document.removeEventListener('visibilitychange', hide)
    cancel()
  })
  onDeactivated(cancel)
  watch(where, cancel)
  watch(
    () => chat.attachments,
    () => {
      needsEngine.value = false
    }
  )
  return { running, partial, needsEngine, transcribe, cancel, recording, seconds, toggle, requesting }
}

export async function transcribeLocalFile(file: File, signal?: AbortSignal) {
  const result = await recognizeFile(file, file.name, signal)
  if (!result) throw new Error('请先在多媒体中加载本机语音转写模型')
  if (!result.text?.trim()) throw new Error('未能识别到语音')
  const data = await api<{ text: string }>(
    toolURL,
    { action: 'format', engine: 'local', text: result.text, save: voiceOptions.remember },
    'POST',
    undefined,
    signal
  )
  return data.text
}
