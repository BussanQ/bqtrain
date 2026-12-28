import { label, locale } from './language'
import { navigate } from './api'
type Notice = 'reply' | 'completed' | 'failed'
export async function requestNotices() {
  const app = window.go?.main.App
  const available = app?.RequestNotices || typeof Notification !== 'undefined'
  if (!available) throw new Error(label('此环境不能显示系统通知。'))
  const approved = app?.RequestNotices
    ? await app.RequestNotices()
    : (Notification.permission === 'default'
        ? await Notification.requestPermission()
        : Notification.permission) === 'granted'
  if (!approved) throw new Error(label('通知权限未开启，请在浏览器或系统设置中允许通知。'))
}
export function sendNotice(kind: Notice, id: string, media = false) {
  if (!document.hidden && document.hasFocus()) return
  const app = window.go?.main.App
  if (app?.NotifyActivity) {
    void app.NotifyActivity(kind, locale.value).catch(() => {})
    return
  }
  try {
    if (typeof Notification === 'undefined' || Notification.permission !== 'granted') return
    const body =
      kind === 'reply'
        ? label('回复已完成')
        : kind === 'failed'
          ? label('训练失败，请查看训练记录')
          : label('训练已完成')
    const notice = new Notification('BQTrain', { body, tag: 'bq-' + kind + '-' + id })
    notice.onclick = () => {
      window.focus()
      notice.close()
      if (kind !== 'reply') navigate('runs', { run: id, mode: media ? 'diffusion' : 'text' })
    }
  } catch {}
}
