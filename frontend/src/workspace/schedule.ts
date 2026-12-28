import { englishUI, label } from '../words.ts'

export const frequencies = { once: '指定时间', hourly: '按小时', daily: '每天', weekly: '每周', monthly: '每月' }
export const weekdays = ['一', '二', '三', '四', '五', '六', '日']
export type Schedule = {
  kind: keyof typeof frequencies
  time?: string
  day?: number
  days?: number[]
  at?: string
  hours?: number
  every?: number
  between?: [string, string]
  start?: string
  until?: string
}

function local(d: Date) {
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
export function scheduleDraft(saved?: Schedule) {
  const now = new Date()
  const tomorrow = new Date(now)
  tomorrow.setDate(tomorrow.getDate() + 1)
  tomorrow.setHours(9, 0, 0, 0)
  return {
    kind: saved?.kind || ('daily' as Schedule['kind']),
    time: saved?.time || '09:00',
    day: saved?.day ?? 1,
    days: [...(saved?.days || (saved?.kind === 'hourly' ? [] : [1]))],
    at: saved?.at || local(tomorrow),
    hours: saved?.hours ?? 1,
    every: saved?.every ?? 1,
    limit: !!saved?.between,
    after: saved?.between?.[0] || '09:00',
    before: saved?.between?.[1] || '18:00',
    start: saved?.start || local(now).slice(0, 10),
    until: saved?.until || '',
  }
}
export function toSchedule(d: ReturnType<typeof scheduleDraft>): Schedule {
  const { kind } = d
  if (kind === 'once') return { kind, at: d.at }
  const v: Schedule = { kind }
  if (d.until) v.until = d.until
  if (kind === 'hourly') {
    v.hours = d.hours
    if (d.limit) {
      if (d.after >= d.before) throw new Error('结束时间需晚于开始时间')
      v.between = [d.after, d.before]
    }
    if (d.days.length) v.days = [...d.days].sort()
    return v
  }
  v.time = d.time
  if (d.every > 1) {
    if (d.until && d.start > d.until) throw new Error('结束日期不能早于开始日期')
    v.every = d.every
    v.start = d.start
  }
  if (kind === 'weekly') {
    if (!d.days.length) throw new Error('请至少选择一个星期日期')
    v.days = [...d.days].sort()
  }
  if (kind === 'monthly') v.day = d.day
  return v
}
export function describeSchedule(v: Schedule) {
  if (v.kind === 'once') return v.at?.replace('T', ' ')
  if (englishUI.value) {
    const days = (v.days || []).map((day) => label('周' + weekdays[day - 1])).join(', ')
    if (v.kind === 'hourly')
      return [days, v.hours === 1 ? 'Every hour' : 'Every ' + v.hours + ' hours', v.between?.join('–')]
        .filter(Boolean)
        .join(' ')
    const unit = { daily: 'days', weekly: 'weeks', monthly: 'months' }[v.kind]
    const rate = (v.every || 1) > 1 ? 'Every ' + v.every + ' ' + unit : label(frequencies[v.kind])
    return [rate, v.kind === 'monthly' ? 'on day ' + v.day : v.kind === 'weekly' ? days : '', v.time]
      .filter(Boolean)
      .join(' ')
  }
  const days = v.days?.length ? '周' + v.days.map((day) => weekdays[day - 1]).join('、') : ''
  if (v.kind === 'hourly') return [days, '每 ' + v.hours + ' 小时', v.between?.join('–')].filter(Boolean).join(' ')
  const unit = { daily: '天', weekly: '周', monthly: '月' }[v.kind]
  const rate = (v.every || 1) > 1 ? '每 ' + v.every + ' ' + unit : frequencies[v.kind]
  return [rate, v.kind === 'monthly' ? v.day + ' 日' : v.kind === 'weekly' ? days.slice(1) : '', v.time]
    .filter(Boolean)
    .join(' ')
}
