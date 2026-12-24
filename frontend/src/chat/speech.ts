import { onBeforeUnmount, onDeactivated, ref } from 'vue'
import { alertError, confirmAction, notify, request } from '../api'
import { textOf, type Message } from './protocol'
import type { Person } from './people'

export function useSpeech(person: (m: Message) => Person | undefined) {
  const voiceId = ref('')
  let active: HTMLAudioElement | undefined
  let url = ''
  let controller: AbortController | undefined
  let count = 0
  function stop() {
    count++
    controller?.abort()
    controller = undefined
    if (voiceId.value) window.speechSynthesis?.cancel()
    if (active) {
      active.onended = null
      active.pause()
      active.removeAttribute('src')
      active = undefined
    }
    if (url) URL.revokeObjectURL(url)
    url = ''
    voiceId.value = ''
  }
  async function audio(m: Message) {
    const previous = voiceId.value
    stop()
    if (previous === m.id) return
    const turn = count
    const speaker = person(m)
    const voice = speaker?.voice
    const text = textOf(m)
    if (!text) return
    if (!voice?.engine || voice.engine === 'system') {
      if (!window.speechSynthesis) {
        notify('系统朗读不可用，可在多媒体中使用语音合成。', 'info')
        return
      }
      const utterance = new SpeechSynthesisUtterance(text)
      const selected = window.speechSynthesis.getVoices().find((v) => v.voiceURI === voice?.systemVoiceURI)
      if (selected) utterance.voice = selected
      utterance.lang = selected?.lang || (/[\u3400-\u9FFF]/.test(text) ? 'zh-CN' : 'en-US')
      utterance.rate = voice?.rate ?? 1
      utterance.pitch = voice?.pitch ?? 1
      voiceId.value = m.id
      utterance.onend = utterance.onerror = () => {
        if (turn === count) voiceId.value = ''
      }
      window.speechSynthesis.speak(utterance)
      return
    }
    const remote = voice.engine === 'custom'
    if (remote) {
      if (!voice.providerId || !voice.providerModel) {
        notify('请在角色的朗读设置中选择服务商和模型。', 'info')
        return
      }
      if (
        !(await confirmAction(
          '朗读将把这条回复发送给 ' + speaker?.name + ' 配置的语音服务商。',
          '使用在线语音服务？'
        ))
      )
        return
    }
    if (turn !== count) return
    controller = new AbortController()
    voiceId.value = m.id
    try {
      const payload = {
        input: text,
        response_format: 'wav',
        speed: voice.rate,
        ...(remote
          ? {
              provider_id: voice.providerId,
              model: voice.providerModel,
              voice: voice.providerVoice,
              instructions: voice.providerInstructions,
            }
          : { model: voice.studioModel, voice: voice.studioVoiceId }),
      }
      const data = await (
        await request('/api/inference/audio/speech', payload, 'POST', {}, controller.signal)
      ).blob()
      if (turn !== count) return
      url = URL.createObjectURL(data)
      active = new Audio(url)
      active.onended = () => {
        if (turn === count) stop()
      }
      await active.play()
    } catch (e) {
      if (turn === count) {
        stop()
        alertError(e)
      }
    }
  }
  onDeactivated(stop)
  onBeforeUnmount(stop)
  return { voiceId, audio }
}
