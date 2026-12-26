import { reactive, ref, watchEffect, watch } from 'vue'
import { api, studioConnected, connected, engine } from './api'
type Prefs = {
  accent: 'teal' | 'ocean' | 'indigo' | 'clay'
  theme: 'light' | 'dark' | 'system'
  folded: boolean
  collapsedMenus: Record<string, boolean>
  compact: boolean
  menuBar: boolean
  landing: string
  requestStats: boolean
}
const defaults: Prefs = {
  accent: 'teal',
  theme: 'system',
  folded: false,
  collapsedMenus: { data: true, train: true },
  compact: false,
  menuBar: true,
  landing: 'chat',
  requestStats: true,
}
let saved: Partial<Prefs> = {}
try {
  saved = JSON.parse(localStorage.getItem('bq-prefs') || '{}')
} catch {}
export const prefs = reactive({
  ...defaults,
  ...saved,
  collapsedMenus: { ...defaults.collapsedMenus, ...saved?.collapsedMenus },
})
const match = window.matchMedia('(prefers-color-scheme: dark)')
export const dark = ref(match.matches)
match.addEventListener('change', (e) => (dark.value = e.matches))
watchEffect(() => {
  document.documentElement.dataset.accent = prefs.accent
  document.documentElement.dataset.theme = prefs.theme === 'system' ? (dark.value ? 'dark' : 'light') : prefs.theme
  document.documentElement.classList.toggle('compact', prefs.compact)
})
watch(prefs, (p) => localStorage.setItem('bq-prefs', JSON.stringify(p)))
type TrainingProgress = { label: string; step?: number; total_steps?: number }
export const live = reactive({
  system: null as any,
  training: null as TrainingProgress | null,
  hw: null as any,
  failed: false,
})
let reading = ''
export async function refreshLive(reload = false) {
  const base = engine.value?.base
  if (!connected() || !base || reading === base) return
  reading = base
  const studio = studioConnected()
  try {
    const [system, llm, media, hw] = await Promise.all([
      api('/api/system'),
      studio ? api('/api/train/status').catch(() => null) : null,
      studio ? api('/api/train/diffusion/status').catch(() => null) : null,
      reload || !live.hw ? api('/api/system/hardware').catch(() => null) : live.hw,
    ])
    const training = media?.active
      ? { label: '媒体训练', step: media.step, total_steps: media.total_steps }
      : llm?.is_training_running
        ? { label: '训练', step: llm.details?.step, total_steps: llm.details?.total_steps }
        : llm?.start_request_state === 'pending'
          ? { label: '训练' }
          : null
    if (engine.value?.base === base) Object.assign(live, { system, training, hw, failed: false })
  } catch {
    if (engine.value?.base === base) live.failed = true
  } finally {
    if (reading === base) reading = ''
  }
}
