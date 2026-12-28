import { onBeforeUnmount, onDeactivated, ref } from 'vue'
import { api, alertError, confirmAction, notify, request } from '../api'
import { voiceOptions, prepareVoice } from './voiceOptions'
import { spokenReply } from './personOptions'
import { textOf, type Message, type Provider } from './protocol'
import type { CharacterVoice, Person } from './people'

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
  async function audio(m: Message, override?: CharacterVoice & { volume?: number }) {
    const previous = voiceId.value
    stop()
    if (previous === m.id) return
    const turn = count
    const speaker = person(m)
    const voice = { ...(override || speaker?.voice || voiceOptions) }
    const volume = override?.volume ?? voiceOptions.volume
    const text = speaker ? spokenReply(textOf(m)) : textOf(m)
    if (!text) {
      notify('本条消息没有可朗读的内容', 'info')
      return
    }
    if (!voice?.engine || voice.engine === 'system') {
      if (!window.speechSynthesis) {
        notify('系统朗读不可用，可在多媒体中使用语音合成。', 'info')
        return
      }
      const utterance = new SpeechSynthesisUtterance(text)
      const selected = window.speechSynthesis.getVoices().find((v) => v.voiceURI === voice?.systemVoiceURI)
      if (selected && !selected.localService) {
        if (
          !(await confirmAction('朗读会把文本发送给系统的在线语音服务「' + selected.name + '」。继续？')) ||
          turn !== count
        )
          return
      }
      if (selected) utterance.voice = selected
      utterance.lang = selected?.lang || (/[\u3400-\u9FFF]/.test(text) ? 'zh-CN' : 'en-US')
      utterance.rate = voice?.rate ?? 1
      utterance.pitch = voice?.pitch ?? 1
      utterance.volume = volume
      voiceId.value = m.id
      utterance.onend = utterance.onerror = () => {
        if (turn === count) voiceId.value = ''
      }
      window.speechSynthesis.speak(utterance)
      return
    }
    const remote = voice.engine === 'custom'
    let source: Provider | undefined
    if (remote) {
      if (!voice.providerId || !voice.providerModel) {
        notify('请在朗读设置中选择提供商和模型。', 'info')
        return
      }
      try {
        source = (await api<Provider[]>('/api/inference/media/providers')).find((p) => p.id === voice.providerId)
      } catch (error) {
        alertError(error)
        return
      }
      if (turn !== count) return
      if (!source?.updated_at) {
        notify('语音提供商不可用，请重新选择。', 'info')
        return
      }
      if (
        !(await confirmAction(
          '朗读会把这段文本发送给「' + source.display_name + '」的 ' + voice.providerModel + '。继续？',
          '使用在线语音服务？'
        ))
      )
        return
    }
    if (turn !== count) return
    controller = new AbortController()
    voiceId.value = m.id
    try {
      if (!remote) {
        const ready = await prepareVoice(voice, controller.signal)
        if (turn !== count) return
        if (!ready) {
          stop()
          return
        }
      }
      const payload = {
        input: text,
        response_format: 'wav',
        speed: voice.rate,
        ...(remote
          ? {
              provider_id: voice.providerId,
              version: source?.updated_at,
              model: voice.providerModel,
              voice: voice.providerVoice,
              instructions: voice.providerInstructions,
            }
          : {
              model: voice.localModel,
              voice: voice.localVoiceId,
              gguf_variant: voice.localModelVariant || undefined,
              instructions: voice.providerInstructions || undefined,
            }),
      }
      const data = await (
        await request('/api/inference/audio/speech', payload, 'POST', {}, controller.signal)
      ).blob()
      if (turn !== count) return
      url = URL.createObjectURL(data)
      active = new Audio(url)
      active.volume = volume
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
  return { voiceId, audio, stop }
}
