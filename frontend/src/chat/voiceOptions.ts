import { reactive, ref, watch } from 'vue'
import { api, confirmAction } from '../api'
import { bytes } from './protocol'
import type { Plan } from './media'
import { accountKey, user } from '../web'
import { audioPath } from './audio'
import type { CharacterVoice } from './people'

export type VoicePreferences = CharacterVoice & {
  button: boolean
  automatic: boolean
  volume: number
  dictate: boolean
  remember: boolean
  recognizer: 'local' | 'browser' | 'custom'
  language: string
  dictionary: { heard: string; written: string }[]
  sttProvider: string
  sttModel: string
}
export const defaultVoice = (): VoicePreferences => ({
  engine: 'system',
  rate: 1,
  pitch: 1,
  volume: 1,
  button: true,
  automatic: false,
  recognizer: 'local',
  language: '',
  dictionary: [],
  remember: false,
  dictate: false,
  sttProvider: '',
  sttModel: '',
})
export const voiceOptions = reactive<VoicePreferences>(defaultVoice())
let revision = 0
export async function refreshVoice(data?: VoicePreferences) {
  const turn = ++revision
  const result = await api<VoicePreferences>(audioPath + '/preferences', data, data ? 'PUT' : 'GET')
  if (turn !== revision) return
  for (const key of Object.keys(voiceOptions)) Reflect.deleteProperty(voiceOptions, key)
  Object.assign(voiceOptions, defaultVoice(), result)
}
export function clearVoice() {
  revision++
  for (const key of Object.keys(voiceOptions)) Reflect.deleteProperty(voiceOptions, key)
  Object.assign(voiceOptions, defaultVoice())
}
function preferredInput() {
  try {
    return localStorage.getItem(accountKey('bq-voice-input')) || ''
  } catch {
    return ''
  }
}
export const inputDevice = ref(preferredInput())
watch(
  () => user.value?.id,
  () => {
    inputDevice.value = preferredInput()
    clearVoice()
  }
)
export function changeMicrophone(value: string) {
  inputDevice.value = value
  try {
    localStorage.setItem(accountKey('bq-voice-input'), value)
  } catch {}
}
type Recognition = {
  continuous: boolean
  interimResults: boolean
  lang: string
  start(): void
  stop(): void
  abort(): void
  onerror: (e: { error: string }) => void
  onend: () => void
  onresult: (e: {
    resultIndex: number
    results: ArrayLike<{ isFinal: boolean; 0: { transcript: string } }>
  }) => void
}
type SpeechWindow = Window & {
  webkitSpeechRecognition?: new () => Recognition
  SpeechRecognition?: new () => Recognition
}
export const browserRecognizer =
  (window as SpeechWindow).SpeechRecognition || (window as SpeechWindow).webkitSpeechRecognition

export async function prepareVoice(voice: CharacterVoice, signal: AbortSignal, activate = false) {
  const id = voice.localModel
  if (!id) return true
  const payload = { model_path: id, gguf_variant: voice.localModelVariant || undefined }
  const plan = await api<Plan>(audioPath + '/download-plan', payload, 'POST', undefined, signal)
  if (plan.incompatible_reason || plan.plan_failed)
    throw new Error(plan.incompatible_reason || '无法获取音频模型文件')
  if (signal.aborted) return false
  const files = plan.entries.flatMap((item) => item.files || [])
  if (files.length) {
    if (
      !(await confirmAction(
        '下载并使用 ' + id + ' 的 ' + files.length + ' 个文件？还需下载 ' + bytes(plan.total_bytes) + '。',
        '准备本地朗读'
      ))
    )
      return false
  }
  if (signal.aborted) return false
  if (activate || files.length)
    await api(
      audioPath + (activate ? '/load' : '/prepare'),
      {
        ...payload,
        download: !!files.length,
        download_files: files,
        hub_source: plan.hub_source,
        revision: plan.revision,
      },
      'POST',
      undefined,
      signal
    )
  return !signal.aborted
}
