import { computed, ref, watch } from 'vue'
import {
  Activity,
  FileStack,
  FlaskConical,
  GitCompare,
  Globe,
  ListChecks,
  MessageCircle,
  SlidersHorizontal,
} from 'lucide-vue-next'
import { accountKey, restricted, user } from '../web'
import { panel as browserPanel, openPanel, closePanel } from './browser'
import type { Chat } from './useChat'
export const surfaces = [
  { id: 'side', name: '旁聊', icon: MessageCircle },
  { id: 'plan', name: '待办', icon: ListChecks },
  { id: 'activity', name: '步骤', icon: Activity },
  { id: 'files', name: '文件', icon: FileStack },
  { id: 'edits', name: '变更', icon: GitCompare },
  { id: 'research', name: '研究', icon: FlaskConical },
  { id: 'settings', name: '运行设置', icon: SlidersHorizontal },
  { id: 'browser', name: '浏览器', icon: Globe },
] as const
export type Surface = (typeof surfaces)[number]['id']
function saved() {
  try {
    return JSON.parse(localStorage.getItem(accountKey('chat-surfaces')) || '{}') || {}
  } catch {
    return {}
  }
}
export function useSurfaces(chat: Chat) {
  const old = saved()
  const allowed = computed(() =>
    surfaces.filter((item) => {
      if (item.id === 'settings') return true
      if (chat.temporary || chat.compare || chat.projectGrant) return false
      if (['edits', 'browser', 'research'].includes(item.id) && (restricted.value || user.value?.owner === false))
        return false
      return !(restricted.value && item.id === 'files')
    })
  )
  const tab = ref<Surface>(allowed.value.find((x) => x.id === old.tab)?.id || 'side')
  const pins = ref<Surface[]>(
    Array.isArray(old.pins)
      ? old.pins.filter((id: string) => surfaces.some((t) => t.id === id))
      : ['side', 'plan', 'files']
  )
  const width = ref<number>(Number.isFinite(old.width) ? Math.min(850, Math.max(328, old.width)) : 398)
  const visible = ref(false)
  function close() {
    visible.value = false
  }
  function open(id?: Surface) {
    const item = allowed.value.find((x) => x.id === (id || tab.value)) || (!id && allowed.value[0])
    if (!item) return
    if (item.id === 'browser') {
      close()
      void openPanel()
      return
    }
    if (browserPanel.visible) closePanel()
    tab.value = item.id
    if (item.id === 'settings') void chat.resources()
    visible.value = true
  }
  function toggle() {
    if (visible.value) close()
    else open()
  }
  function pin(id: Surface) {
    if (pins.value.includes(id)) pins.value = pins.value.filter((x) => x !== id)
    else pins.value.push(id)
  }
  watch(
    [tab, width, pins],
    () => {
      try {
        localStorage.setItem(
          accountKey('chat-surfaces'),
          JSON.stringify({ tab: tab.value, width: width.value, pins: pins.value })
        )
      } catch {}
    },
    { deep: true }
  )
  watch([allowed, () => browserPanel.visible], () => {
    if (browserPanel.visible || !allowed.value.some((x) => x.id === tab.value)) close()
  })
  return { allowed, tab, pins, width, visible, open, toggle, close, pin }
}
