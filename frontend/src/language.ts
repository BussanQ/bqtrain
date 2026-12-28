import { computed, ref, watch } from 'vue'
import { dictionary } from './words'
export { label } from './words'
import { accountKey, browserMode, user } from './web'

export const languages = [
  { id: 'zh-CN', name: '简体中文' },
  { id: 'en', name: 'English' },
] as const
function installed(locale: string) {
  return languages.some((row) => row.id === locale)
}
function detected() {
  for (const code of navigator.languages || [navigator.language]) {
    const lang = code.toLowerCase().split('-')[0]
    if (lang === 'zh') return 'zh-CN'
    if (lang === 'en') return 'en'
  }
  return 'zh-CN'
}
const loginLanguage = 'bq-login-language'
const languageKey = browserMode && !user.value ? loginLanguage : accountKey('language')
let saved: { id?: string; spell?: boolean; spelling?: string } = {}
try {
  const remembered = localStorage.getItem(languageKey)
  saved = JSON.parse(remembered || '{}') || {}
  // Carry only the interface language from the login page to a new account.
  // Personal choices (including spell check) stay scoped to the signed-in user.
  if (!remembered && browserMode && user.value) {
    const entry = JSON.parse(localStorage.getItem(loginLanguage) || '{}')
    if (entry?.id === 'auto' || installed(entry?.id)) saved = { id: entry.id }
  }
} catch {}
export const language = ref(saved.id && (saved.id === 'auto' || installed(saved.id)) ? saved.id : 'zh-CN')
export const spelling = ref(saved.spelling && installed(saved.spelling) ? saved.spelling : '')
export const checkSpelling = ref(saved.spell === true)
export const locale = computed(() => (language.value === 'auto' ? detected() : language.value))

let sequence = 0
async function update() {
  const id = locale.value
  const token = ++sequence
  const translations = id === 'en' ? (await import('./locales/en.json')).default : {}
  if (sequence !== token) return
  dictionary.value = translations
  const doc = document.documentElement
  doc.lang = id
  if (window.go?.main.App.SetLanguage)
    void window.go.main.App.SetLanguage(id === 'en' ? 'en' : 'zh-CN').catch(() => {})
  doc.dir = 'ltr'
  doc.spellcheck = checkSpelling.value
  try {
    localStorage.setItem(
      languageKey,
      JSON.stringify({ id: language.value, spell: checkSpelling.value, spelling: spelling.value })
    )
  } catch {}
}
export async function setupLanguage() {
  watch([language, spelling, checkSpelling], () => {
    void update().catch(() => {
      language.value = 'zh-CN'
    })
  })
  await update().catch(() => {
    language.value = 'zh-CN'
  })
}
