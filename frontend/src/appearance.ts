import { computed, reactive, ref, shallowRef, watchEffect } from 'vue'
import { api, blob, blobURL, connected, engine } from './api'
import { dark, prefs } from './preferences'
import { user, browserMode } from './web'
import { seasonPacks, packFor, type Season } from './seasons.ts'
import './appearance.css'

export type FontRole = 'ui_font' | 'heading_font' | 'chat_font' | 'code_font'
export type ColorKey =
  'light_accent' | 'dark_accent' | 'light_background' | 'dark_background' | 'light_foreground' | 'dark_foreground'
export type Appearance = {
  theme: 'system' | 'light' | 'dark'
  accent: string
  width: 'standard' | 'wide' | 'full'
  attachments: 'auto' | 'list' | 'chips'
  compact: boolean
  line_numbers: boolean
  wrap: boolean
  ligatures: boolean
  smooth: boolean
  outline: boolean
  reduced_motion: boolean
  pointer: boolean
  scale: number
  size: number
  chat_size: number
  code_size: number
  contrast: number
  opacity: number
  blur: number
  glass: number
  background: boolean
  background_fit: 'cover' | 'contain' | 'tile'
  seasonal: boolean
  season_pack: Season | 'auto'
  season_greeting: boolean
  season_snow: boolean
  season_embers: boolean
  season_lights: boolean
  season_frost: boolean
  season_link: boolean
  sidebar_custom: boolean
  sidebar: string[]
  menu_custom: boolean
  menu: string[]
} & Record<FontRole | ColorKey, string>
export type Asset = { id: string; name: string; kind: 'font' | 'background'; bytes: number; media: string }
export type AppearanceState = {
  defaults: Appearance
  revision: string
  settings: Appearance
  assets: Asset[]
  undo: boolean
}
export const stylePath = '/api/settings/appearance'
const initial = (): Appearance => ({
  theme: prefs.theme,
  accent: prefs.accent,
  compact: prefs.compact,
  width: 'standard',
  attachments: 'auto',
  line_numbers: false,
  wrap: false,
  ligatures: true,
  smooth: true,
  outline: false,
  reduced_motion: false,
  pointer: true,
  scale: 100,
  size: 14,
  chat_size: 15,
  code_size: 14,
  contrast: 100,
  opacity: 22,
  blur: 0,
  glass: 0,
  background: false,
  background_fit: 'cover',
  seasonal: false,
  season_pack: 'auto',
  season_greeting: true,
  season_snow: true,
  season_embers: false,
  season_lights: true,
  season_frost: true,
  season_link: true,
  sidebar_custom: false,
  sidebar: [],
  menu_custom: false,
  menu: [],
  ui_font: 'default',
  heading_font: 'default',
  chat_font: 'default',
  code_font: 'default',
  light_accent: '',
  dark_accent: '',
  light_background: '',
  dark_background: '',
  light_foreground: '',
  dark_foreground: '',
})
export const appearance = reactive<Appearance>(initial())
export const calendarDay = shallowRef(new Date())
export const season = computed(() =>
  appearance.seasonal ? packFor(appearance.season_pack, calendarDay.value) : undefined
)
export const seasonColors = computed(() => (season.value ? seasonPacks[season.value] : undefined))
export function watchSeason() {
  let timer: ReturnType<typeof setTimeout>
  function update() {
    clearTimeout(timer)
    const now = new Date()
    if (now.toDateString() !== calendarDay.value.toDateString()) calendarDay.value = now
    const next = new Date(now)
    next.setHours(24, 0, 0, 20)
    timer = setTimeout(update, Math.max(50, next.getTime() - now.getTime()))
  }
  document.addEventListener('visibilitychange', update)
  update()
  return () => {
    clearTimeout(timer)
    document.removeEventListener('visibilitychange', update)
  }
}
export const savedStyle = shallowRef<AppearanceState>()
export const assets = computed(() => savedStyle.value?.assets || [])
export const backdrop = computed(() => assets.value.find((a) => a.kind === 'background'))
export const assetURL = (key: string) => blobURL(stylePath + '/asset?id=' + encodeURIComponent(key))
export const fontError = ref('')
const fonts = new Map<string, FontFace>()
const builtins: Record<string, string> = {
  system: 'system-ui',
  serif: 'ui-serif,Georgia,serif',
  sans: 'ui-sans-serif,Arial,sans-serif',
  mono: 'ui-monospace,Menlo,Consolas,monospace',
}
const useFont = (id: string) => {
  if (id.startsWith('device:')) return JSON.stringify(id.slice(7))
  if (builtins[id]) return builtins[id]
  return id === 'default' ? '' : '"BQ-' + id.replace('asset:', '') + '"'
}
export const copyStyle = (value: Appearance) => JSON.parse(JSON.stringify(value)) as Appearance
let loadSequence = 0
function clearFonts() {
  for (const font of fonts.values()) document.fonts.delete(font)
  fonts.clear()
}
export function resetLive() {
  const record = savedStyle.value
  Object.assign(appearance, record ? copyStyle(record.settings) : initial())
}
export function clearAppearance() {
  loadSequence++
  savedStyle.value = undefined
  clearFonts()
  resetLive()
}
export function acceptStyle(data: AppearanceState) {
  if (!data.revision)
    data.settings = { ...data.settings, theme: prefs.theme, accent: prefs.accent, compact: prefs.compact }
  savedStyle.value = data
  resetLive()
  prefs.theme = appearance.theme
  prefs.accent = appearance.accent
  prefs.compact = appearance.compact
}
export async function refreshAppearance() {
  const n = ++loadSequence
  const data = await api<AppearanceState>(stylePath)
  if (n === loadSequence) acceptStyle(data)
}
export async function saveAppearance(settings: Partial<Appearance> = appearance) {
  const seq = ++loadSequence
  const data = await api<AppearanceState>(
    stylePath,
    { revision: savedStyle.value?.revision || '', settings: { ...savedStyle.value?.settings, ...settings } },
    'PUT'
  )
  if (seq === loadSequence) acceptStyle(data)
}
export async function quickStyle(values: Partial<Appearance>) {
  if (!savedStyle.value) await refreshAppearance()
  await saveAppearance(values)
}
export function styleSession() {
  return (
    (connected() && !engine.value?.ownerLocked ? engine.value?.base : '') +
    '-' +
    (browserMode ? user.value?.id : '')
  )
}
export const activeDark = computed(() =>
  appearance.theme === 'system' ? dark.value : appearance.theme === 'dark'
)
watchEffect((clean) => {
  let current = true
  clean(() => (current = false))
  const selected = [appearance.ui_font, appearance.heading_font, appearance.chat_font, appearance.code_font]
  const desired = new Set(
    selected
      .filter((id) => id.startsWith('asset:') || ['go', 'gomono', 'gobold'].includes(id))
      .map((id) => id.replace('asset:', ''))
  )
  for (const [id, font] of fonts)
    if (!desired.has(id)) {
      document.fonts.delete(font)
      fonts.delete(id)
    }
  fontError.value = ''
  if (!connected()) return
  for (const id of desired) {
    if (fonts.has(id)) continue
    void blob(stylePath + '/asset?id=' + encodeURIComponent(id))
      .then(async (b) => {
        const font = await new FontFace('BQ-' + id, await b.arrayBuffer()).load()
        if (!current) return
        document.fonts.add(font)
        fonts.set(id, font)
      })
      .catch(() => {
        if (current) fontError.value = '所选字体载入失败，已回退至系统字体'
      })
  }
})
const textColor = (hex: string) => {
  const values = [1, 3, 5]
    .map((n) => parseInt(hex.slice(n, n + 2), 16) / 255)
    .map((f) => (f <= 0.04045 ? f / 12.92 : ((f + 0.055) / 1.055) ** 2.4))
  return 0.2126 * values[0] + 0.7152 * values[1] + 0.0722 * values[2] > 0.179 ? '#141513' : '#ffffff'
}
watchEffect(() => {
  // Retain the quick controls on the general settings page before login.
  const style = appearance,
    root = document.documentElement
  const isDark = activeDark.value
  const colors = seasonColors.value
  const accent = colors ? (isDark ? colors.dark : colors.light) : isDark ? style.dark_accent : style.light_accent
  root.classList.toggle('bq-frost', !!colors && style.season_frost)
  const foreground = isDark ? style.dark_foreground : style.light_foreground
  const background = isDark ? style.dark_background : style.light_background
  root.dataset.theme = isDark ? 'dark' : 'light'
  root.dataset.accent = style.accent
  root.classList.toggle('compact', style.compact)
  root.dataset.attachments = style.attachments
  root.dataset.width = style.width
  for (const k of [
    'smooth',
    'outline',
    'reduced_motion',
    'pointer',
    'line_numbers',
    'wrap',
    'ligatures',
    'seasonal',
  ] as const)
    root.classList.toggle('bq-' + k, style[k])
  root.classList.toggle('bq-glass', style.glass > 0)
  const set = (k: string, v: string) =>
    v ? root.style.setProperty('--' + k, v) : root.style.removeProperty('--' + k)
  set('accent', accent)
  set('on-accent', accent ? textColor(accent) : '')
  set('accent-hover', accent ? 'color-mix(in srgb,var(--accent),var(--text) 12%)' : '')
  set('tint', accent || foreground || background ? 'color-mix(in srgb,var(--accent) 13%,var(--bg))' : '')
  set('bg', background)
  set('text', foreground)
  for (const [key, percent] of Object.entries({ surface: 2, soft: 5, hover: 10, nav: 4 })) {
    set(key, background ? 'color-mix(in srgb,var(--text) ' + percent + '%,var(--bg))' : '')
  }
  const custom = foreground || background || style.contrast !== 100
  for (const [key, p] of Object.entries({ muted: 62, border: 14, 'border-strong': 24 })) {
    set(
      key,
      custom ? 'color-mix(in srgb,var(--text) ' + Math.round((p * style.contrast) / 100) + '%,var(--bg))' : ''
    )
  }
  root.style.fontSize = style.size + 'px'
  root.style.fontFamily = useFont(style.ui_font)
  set('mono', useFont(style.code_font))
  set('heading-font', useFont(style.heading_font))
  set('chat-font', useFont(style.chat_font))
  set('chat-size', style.chat_size + 'px')
  set('code-size', style.code_size + 'px')
  set('glass-opacity', String(100 - style.glass) + '%')
  set('bq-zoom', String(style.scale / 100))
  const hasImage = style.background && backdrop.value && connected()
  root.classList.toggle('bq-background', !!hasImage)
  set('chat-image', hasImage ? 'url(' + JSON.stringify(assetURL(backdrop.value!.id)) + ')' : '')
  set('image-size', style.background_fit === 'tile' ? 'auto' : style.background_fit)
  set('repeat', style.background_fit === 'tile' ? 'repeat' : 'no-repeat')
  set('opacity', String(style.opacity / 100))
  set('blur', style.blur + 'px')
})
