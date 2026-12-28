import { ref, reactive, watch } from 'vue'
import { accountKey } from './web'
import { locale } from './language'
import { configureDisplay } from './formatting'

// Computed from the live monitor position. Never persist this per-window value.
export const toastCorner = ref<'above' | 'left' | ''>('')
export const displayDefaults = {
  trainingNotifications: false,
  zone: '',
  cycle: 'system' as '12' | '24' | 'system',
  fahrenheit: false,
  refresh: 2.5,
  minutes: 5,
  extraMinutes: 0,
  floating: false,
  autoOpen: false,
  detailed: true,
  processes: true,
  models: false,
  modelCard: false,
  left: -1,
  top: -1,
  width: 0,
  height: 0,
  collapsed: false,
}
const key = accountKey('workspace-display')
const current = { ...displayDefaults }
try {
  const saved = JSON.parse(localStorage.getItem(key) || '{}')
  for (const k of Object.keys(current) as (keyof typeof current)[]) {
    const v = saved?.[k]
    if (typeof v === typeof current[k] && (typeof v !== 'number' || Number.isFinite(v)))
      Object.assign(current, { [k]: v })
  }
  if (!['system', '12', '24'].includes(current.cycle)) current.cycle = 'system'
  if (![1, 2.5, 5, 10, 30].includes(current.refresh)) current.refresh = 2.5
  if (!Number.isInteger(current.extraMinutes) || current.extraMinutes < 0 || current.extraMinutes > 120)
    current.extraMinutes = 0
  if (!current.minutes || ![1, 5, 15, current.extraMinutes].includes(current.minutes)) current.minutes = 5
  if (current.zone) new Intl.DateTimeFormat('en', { timeZone: current.zone })
} catch {
  current.zone = ''
}
export const display = reactive(current)
configureDisplay(() => ({
  locale: locale.value,
  zone: display.zone,
  cycle: display.cycle,
  fahrenheit: display.fahrenheit,
}))
watch(display, (value) => {
  try {
    localStorage.setItem(key, JSON.stringify(value))
  } catch {}
})
