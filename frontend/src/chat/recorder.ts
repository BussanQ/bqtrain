import { onBeforeUnmount, onDeactivated, ref } from 'vue'
import { inputDevice } from './voiceOptions'
import { alertError, notify } from '../api'

export function useRecorder(consume: (file: File) => Promise<void> | void) {
  let recorder: MediaRecorder | undefined
  let tracks: MediaStreamTrack[] = []
  let timer: ReturnType<typeof setInterval> | undefined
  let epoch = 0
  const recording = ref(false)
  const requesting = ref(false)
  const seconds = ref(0)

  function end(discard = false) {
    if (discard) epoch++
    if (recorder?.state === 'recording') recorder.stop()
    recorder = undefined
    tracks.forEach((track) => track.stop())
    tracks = []
    recording.value = false
    clearInterval(timer)
  }

  async function toggle() {
    if (recording.value) {
      end()
      return
    }
    if (requesting.value) return
    if (!navigator.mediaDevices?.getUserMedia || !globalThis.MediaRecorder) {
      notify('当前环境无法直接录音，请从附件中选择音频文件。', 'info')
      return
    }
    const token = ++epoch
    requesting.value = true
    try {
      const stream = await navigator.mediaDevices.getUserMedia({
        audio: inputDevice.value ? { deviceId: { exact: inputDevice.value } } : true,
      })
      if (token !== epoch) {
        stream.getTracks().forEach((t) => t.stop())
        return
      }
      tracks = stream.getTracks()
      const mime = ['audio/mp4', 'audio/webm', 'audio/ogg'].find((type) => MediaRecorder.isTypeSupported(type))
      const capture = (recorder = new MediaRecorder(stream, mime ? { mimeType: mime } : {}))
      const chunks: Blob[] = []
      capture.ondataavailable = (e) => {
        if (e.data.size) chunks.push(e.data)
      }
      capture.onerror = () => {
        end(true)
        notify('录音失败，请重新选择麦克风。', 'error')
      }
      capture.onstop = async () => {
        if (token !== epoch || !chunks.length) return
        const type = (capture.mimeType || chunks[0].type).split(';')[0]
        const ext = type === 'audio/mp4' ? 'm4a' : type.split('/')[1] || 'webm'
        try {
          await consume(new File(chunks, '录音-' + Date.now() + '.' + ext, { type }))
        } catch (e) {
          alertError(e)
        }
      }
      for (const track of tracks)
        track.onended = () => {
          if (epoch !== token || recorder !== capture) return
          end()
          notify('麦克风已断开，录音已结束。', 'info')
        }
      capture.start()
      recording.value = true
      seconds.value = 0
      timer = setInterval(() => {
        if (++seconds.value >= 300) end()
      }, 1000)
    } catch {
      end(true)
      notify(
        inputDevice.value
          ? '所选麦克风不可用，请在语音设置中重新选择或检查权限。'
          : '无法访问麦克风，请检查系统权限或选择音频文件。',
        'error'
      )
    } finally {
      requesting.value = false
    }
  }
  onDeactivated(() => end(true))
  onBeforeUnmount(() => end(true))
  return { toggle, recording, seconds, requesting, cancel: () => end(true) }
}
