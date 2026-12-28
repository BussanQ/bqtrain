import { reactive, computed, nextTick } from 'vue'
import { chatDisplay } from './conversation'
import { api, external as openExternal, notify, confirmAction, alertError } from '../api'
import { accountKey, user, restricted } from '../web'

type Tab = { id: string; url: string; title: string; width: number; height: number }
type LogLine = { kind: string; text: string; site?: string; line?: number; column?: number }
type Frame = {
  console?: {
    lines: LogLine[]
    errors: number
    blocked: number
    external: boolean
    discarded: number
    requests: number
    bytes: number
  }
  tabs: Tab[]
  id: string
  title: string
  image: string
  url: string
  back: boolean
  forward: boolean
  width: number
  height: number
}
type Link = { kind: 'history' | 'bookmark'; title: string; url: string; visited: number; folder: string }
type Options = {
  links: 'panel' | 'external'
  search: 'bing' | 'google' | 'duckduckgo' | 'baidu'
  toolbar: boolean
  newTab: boolean
  history: boolean
  agent: boolean
}
type Prefs = { options: Options; entries: Link[]; tools: boolean }
const defaults: Options = {
  links: 'external',
  search: 'bing',
  toolbar: true,
  newTab: true,
  history: true,
  agent: false,
}
export const browserEnabled = computed(() => !restricted.value && user.value?.owner !== false)
export const panel = reactive({
  resources: false,
  visible: false,
  preview: false,
  tabs: [] as Tab[],
  id: '',
  frame: undefined as Frame | undefined,
  address: '',
  draft: '',
  language: '',
  previewID: '',
  section: '' as '' | 'bookmarks' | 'history' | 'settings' | 'source' | 'site',
  prefs: { options: defaults, entries: [], tools: false } as Prefs,
  busy: false,
  problem: '',
  site: undefined as { cookies: number; origin: string } | undefined,
  available: true,
  full: false,
})
const endpoint = () => (panel.preview ? '/api/browser/preview' : '/api/browser/tab')
let epoch = 0
let actions: Promise<unknown> = Promise.resolve()
const size = () => (panel.full ? { width: 1280, height: 820 } : { width: 860, height: 900 })
export async function data(body?: object) {
  const result = await api<Prefs>('/api/browser/data', body)
  panel.prefs = result
  try {
    localStorage.setItem(accountKey('chat-links'), result.options.links)
  } catch {}
}
export async function openPanel(url = '') {
  if (!browserEnabled.value) return
  const seq = ++epoch
  panel.visible = true
  panel.preview = false
  panel.section = ''
  panel.problem = ''
  panel.frame = undefined
  try {
    const [state] = await Promise.all([api<{ tabs: Tab[]; available: boolean }>(endpoint()), data()])
    if (seq !== epoch) return
    panel.tabs = state.tabs
    panel.available = state.available
    if (!state.tabs.some((t) => t.id === panel.id)) panel.id = state.tabs.at(-1)?.id || ''
    panel.address = url || state.tabs.find((t) => t.id === panel.id)?.url || ''
    if (url) await navigateBrowser(url, true)
    else if (panel.id) await act('frame')
  } catch (e) {
    panel.problem = String(e)
  }
}
export async function link(url: string) {
  let internal = false
  try {
    internal = localStorage.getItem(accountKey('chat-links')) === 'panel'
  } catch {}
  if (internal && browserEnabled.value) return openPanel(url)
  return openExternal(url)
}
export function openPreview(source: string, language: string) {
  if (!source.trim()) return
  closePanel()
  panel.preview = true
  panel.resources = chatDisplay.previewResources && browserEnabled.value
  panel.visible = true
  panel.frame = undefined
  panel.draft = source
  panel.language = language
  panel.previewID = ''
  panel.problem = ''
  panel.section = 'source'
}
export function closePanel() {
  ++epoch
  panel.visible = false
  panel.busy = false
  panel.frame = undefined
  if (panel.preview && panel.previewID)
    void api('/api/browser/preview', { action: 'close', id: panel.previewID }).catch(() => {})
  panel.previewID = panel.draft = panel.language = ''
}
export function act(action: string, args: Record<string, unknown> = {}) {
  const seq = epoch
  const apiPath = endpoint()
  const exec = async () => {
    if (seq !== epoch || !panel.visible) return
    const id = panel.preview ? panel.previewID : panel.id
    if (!id && !['open', 'grant', 'state', 'shutdown'].includes(action)) return
    try {
      if (action !== 'frame') {
        panel.problem = ''
        panel.busy = true
      }
      const frame = await api<Frame>(apiPath, { action, id, ...args })
      if (seq !== epoch) {
        if (apiPath.endsWith('/preview') && frame.id)
          void api(apiPath, { action: 'close', id: frame.id }).catch(() => {})
        return
      }
      if (!panel.preview && frame.tabs) panel.tabs = frame.tabs
      if (frame.image) {
        const changed = panel.frame?.url !== frame.url || panel.frame.id !== frame.id
        panel.frame = frame
        if (panel.preview) panel.previewID = frame.id
        else {
          panel.id = frame.id
          if (changed || ['open', 'navigate', 'back', 'forward'].includes(action)) panel.address = frame.url
        }
      }
      if (action === 'shutdown') resetBrowserTabs()
      if (action === 'close' || action === 'shutdown') {
        panel.frame = undefined
        if (panel.preview) panel.previewID = ''
        else {
          panel.id = panel.tabs.at(-1)?.id || ''
          panel.address = panel.tabs.at(-1)?.url || ''
        }
      }
      if (action === 'open' && args.language) panel.section = ''
      return frame
    } catch (e) {
      if (seq === epoch) panel.problem = e instanceof Error ? e.message : String(e)
    } finally {
      if (seq === epoch) panel.busy = false
    }
  }
  const task = actions.then(exec, exec)
  actions = task
  return task
}
export async function runPreview(resources = panel.resources) {
  if (panel.busy || !panel.preview) return
  const seq = epoch,
    source = panel.draft
  const online = resources && browserEnabled.value
  if (
    online &&
    !(await confirmAction(
      '页面脚本能通过公网资源请求发送页面内容，并加载第三方代码。请只对已检查且可信的代码启用。本次授权在重新运行或关闭预览时失效。',
      '本次预览允许外部资源？'
    ))
  )
    return
  if (seq !== epoch || source !== panel.draft) return
  if (panel.previewID && !(await act('close'))) return
  if (seq !== epoch) return
  panel.resources = online
  panel.section = ''
  if (
    !(await act('open', {
      source,
      language: panel.language,
      confirm: true,
      external_assets: online,
      confirm_resources: online,
      ...size(),
    })) &&
    seq === epoch
  )
    panel.section = 'source'
}
export async function navigateBrowser(value: string, newTab = false) {
  const input = value.trim()
  if (!input) return
  const urls = {
    bing: 'https://www.bing.com/search?q=',
    google: 'https://www.google.com/search?q=',
    duckduckgo: 'https://duckduckgo.com/?q=',
    baidu: 'https://www.baidu.com/s?wd=',
  }
  const addr = /^https?:\/\//i.test(input)
    ? input
    : /^(?:localhost|[\w.-]+\.[\w-]+|\[[0-9a-f:]+\])(:\d+)?(\/\S*)?$/i.test(input)
      ? 'https://' + input
      : /^[a-z]+:/i.test(input)
        ? ''
        : urls[panel.prefs.options.search] + encodeURIComponent(input)
  if (!addr) {
    notify('仅支持 HTTP 和 HTTPS 网页。', 'error')
    return
  }
  panel.address = addr
  panel.section = ''
  await act(!panel.id || newTab ? 'open' : 'navigate', { url: addr, ...size() })
}
export async function allowSite() {
  const url = panel.address
  let host = ''
  try {
    host = new URL(url).host
  } catch {
    return
  }
  if (
    !(await confirmAction(
      '允许浏览器访问 ' + host + ' 15 分钟。其他标签页和嵌入资源也能访问此地址。',
      '允许访问局域网？'
    ))
  )
    return
  if (await act('grant', { url, confirm: true })) await navigateBrowser(url)
}
export async function selectTab(id: string) {
  panel.id = id
  panel.frame = undefined
  panel.section = ''
  await act('frame')
}
const recentlyClosed: string[] = []
export function resetBrowserTabs() {
  recentlyClosed.length = 0
}
export async function tabCommand(restore = false) {
  if (!browserEnabled.value) return
  if (!panel.visible || panel.preview) await openPanel()
  panel.section = ''
  if (restore) {
    const url = recentlyClosed.at(-1)
    if (!url) {
      notify('没有可以恢复的标签页', 'info')
      return
    }
    if (await act('open', { url, ...size() })) recentlyClosed.pop()
  } else await act('open', size())
}
export async function closeTab(id: string) {
  const previous = panel.id
  const url = panel.tabs.find((t) => t.id === id)?.url
  const result = await act('close', { id })
  if (result && url && /^https?:\/\//i.test(url) && !panel.preview) {
    recentlyClosed.push(url)
    if (recentlyClosed.length > 16) recentlyClosed.shift()
  }
  if (panel.tabs.length) await selectTab(previous !== id ? previous : panel.id)
}
export async function changeView() {
  panel.full = !panel.full
  await nextTick()
  if (panel.frame) await act('resize', size())
}
export async function bookmark() {
  const f = panel.frame
  if (f?.url)
    try {
      await data({ action: 'add', url: f.url, title: f.title })
      notify('已保存网页书签')
    } catch (e) {
      alertError(e)
    }
}
export async function settings() {
  try {
    const opts = panel.prefs.options
    if (
      opts.agent &&
      !(await confirmAction('启用后，仍需在本轮选择浏览器工具并逐次允许访问网页。', '允许对话调用浏览器？'))
    )
      return
    await data({ action: 'settings', options: opts, confirm: opts.agent })
    notify('已保存浏览器偏好')
    panel.section = ''
  } catch (e) {
    alertError(e)
  }
}
let refreshing = false
export function reloadFrame() {
  if (
    !refreshing &&
    panel.visible &&
    panel.frame &&
    !panel.busy &&
    !panel.section &&
    !panel.problem &&
    !document.hidden
  ) {
    refreshing = true
    void act('frame').finally(() => {
      refreshing = false
    })
  }
}
