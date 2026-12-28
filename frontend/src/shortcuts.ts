import { label as translateUI } from './words'
import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, shallowRef } from 'vue'
import { api, engine } from './api'
import { browserMode } from './web'
import { formatStroke, keyStroke } from './keyNames'

export type Command = { id: string; group: string; label: string; keys: string[]; defaults: string[] }
type Commands = { commands: Command[]; revision: string }
const config = shallowRef<Commands>()
export const commands = computed(() => config.value?.commands || [])
export const macKeys = computed(() =>
  browserMode ? /Mac|iPhone|iPad/i.test(navigator.platform) : engine.value?.platform === 'darwin'
)
export const displayKey = (key: string) => formatStroke(key, macKeys.value)
const path = () =>
  '/api/settings/shortcuts?client=' + (browserMode ? 'web' : 'desktop') + (macKeys.value ? '-mac' : '')
let epoch = 0
export function clearCommands() {
  epoch++
  config.value = undefined
}
export async function refreshCommands() {
  const seq = ++epoch
  const result = await api<Commands>(path())
  if (seq === epoch) config.value = result
}
export async function writeCommand(action: string, keys?: string[]) {
  const seq = ++epoch
  const body = {
    action,
    keys,
    reset: keys === undefined,
    reset_all: !action,
    revision: config.value?.revision || '',
  }
  const data = await api<Commands>(path(), body, 'PUT')
  if (seq === epoch) config.value = data
}
const index = computed(() => {
  const result = new Map<string, string>()
  for (const action of commands.value) for (const key of action.keys) result.set(key, action.id)
  if (!config.value) {
    result.set('Mod+K', 'openCommandPalette')
    result.set('Mod+B', 'toggleSidebar')
    result.set('Enter', 'sendMessage')
    result.set('Mod+F', 'findInPage')
    result.set('Escape', 'stopGeneration')
    if (!browserMode) result.set('Mod+N', 'newChat')
  }
  return result
})
export function shortcutKeys(id: string) {
  return (
    commands.value.find((command) => command.id === id)?.keys ||
    (!config.value && id === 'sendMessage' ? ['Enter'] : [])
  )
}
export function shortcutTitle(id: string, title: string) {
  const first = shortcutKeys(id)[0]
  const text = translateUI(title)
  return first ? text + ' (' + displayKey(first) + ')' : text
}
export function stroke(e: KeyboardEvent, recording = false) {
  const key = keyStroke(e, macKeys.value)
  // Original BQTrain shortcuts accepted Control on a Mac as well as Command.
  // Explicit Control bindings take precedence over this compatibility fallback.
  if (!recording && macKeys.value && key.startsWith('Ctrl+') && !index.value.has(key))
    return key.replace(/^Ctrl\+/, 'Mod+')
  return key
}
export function shortcutFor(e: KeyboardEvent) {
  return index.value.get(stroke(e)) || ''
}
type Handler = (id: string, event: KeyboardEvent) => boolean
const handlers = new Set<Handler>()
export function useCommands(callback: Handler) {
  const activate = () => {
    handlers.add(callback)
  }
  const remove = () => {
    handlers.delete(callback)
  }
  onMounted(activate)
  onActivated(activate)
  onDeactivated(remove)
  onBeforeUnmount(remove)
}
export function dispatchCommand(id: string, event: KeyboardEvent) {
  for (const callback of [...handlers].reverse()) if (callback(id, event)) return true
  return false
}
export const captureKeys = shallowRef<(key: string, event: KeyboardEvent) => void>()
export function editable(e: KeyboardEvent) {
  return !!(e.target as HTMLElement)?.closest?.('input,textarea,select,[contenteditable=true]')
}
