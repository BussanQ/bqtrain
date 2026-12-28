import { shallowRef } from 'vue'
import { engine, navigate, route } from '../api'
import { user, restricted } from '../web'

type Source = { x: number; y: number; parent: HTMLElement | null }
export type FileLocator = { thread: string; project?: string; path: string }
export type FileTarget = {
  name: string
  url: string
  size?: number
  contentType?: string
  locator?: FileLocator
  preview?: () => void
}
export type Target = Source & ({ type: 'link'; url: string } | { type: 'file'; file: FileTarget })
export const resourceMenu = shallowRef<Target>()
function point(e: MouseEvent) {
  const parent = e.target instanceof Element ? e.target.closest<HTMLElement>('button,a,[tabindex]') : null
  const anchor = parent?.getBoundingClientRect()
  e.preventDefault()
  e.stopPropagation()
  return { parent, x: e.clientX || anchor?.left || 16, y: e.clientY || anchor?.bottom || 16 }
}
export function linkActions(e: MouseEvent, url?: string) {
  if (!url) url = (e.target as Element).closest('a')?.getAttribute('href') || ''
  if (url.length > 8192 || !/^https?:\/\//i.test(url)) return
  try {
    const u = new URL(url)
    if (u.username || u.password || !u.hostname) return
    resourceMenu.value = { ...point(e), type: 'link', url: u.href }
  } catch {
    return
  }
}
export function fileActions(e: MouseEvent, file: FileTarget) {
  if (!file.url.startsWith('/api/')) return
  resourceMenu.value = { ...point(e), type: 'file', file }
}
export const resourceScope = () =>
  JSON.stringify([
    engine.value?.base,
    engine.value?.ownerLocked,
    engine.value?.phase,
    user.value?.id,
    restricted.value,
  ])
let draftFile: { id: string; scope: string; file: File; route: number } | undefined
export function resetResourceMenu(resetDraft = false) {
  resourceMenu.value = undefined
  if (resetDraft || draftFile?.route !== route.key) draftFile = undefined
}
export function chatWithFile(file: File) {
  const id = crypto.randomUUID?.() || String(Date.now())
  draftFile = { id, scope: resourceScope(), file, route: route.key + 1 }
  navigate('chat', { new: '1', asset: id })
}
// Only an in-memory user action can populate a draft. Never fetch a path
// supplied in the address bar, on a different host or from route history.
export function takeChatFile(id: string) {
  const entry = draftFile
  if (!entry || entry.id !== id) return
  draftFile = undefined
  if (resourceScope() === entry.scope && route.key === entry.route) return entry.file
}
