<script setup lang="ts">
import { computed, ref, nextTick, onBeforeUnmount, onDeactivated, watch } from 'vue'
import { ArrowLeft, Check, ChevronRight, Ellipsis, Plus } from 'lucide-vue-next'
import { nativeOwner, route } from '../api'
import { browserMode, restricted, user } from '../web'
import { label } from '../language'
import { composerMenu as menu, menuItems, type ActionId } from './composerMenu'
import { availableSkills, type AvailableSkill } from './skills'
import type { Chat } from './useChat'
const { chat, recording } = defineProps<{ chat: Chat; recording: boolean }>()
const emit = defineEmits<{ choose: [id: ActionId]; skill: [name: string] }>()
const trigger = ref<HTMLButtonElement>(),
  popup = ref<HTMLElement>()
const open = ref(false)
const tab = ref<'main' | 'more' | 'apps' | 'skills'>('main')
const parent = ref<'main' | 'more'>('main')
const skills = ref<AvailableSkill[]>([])
const pending = ref(false)
const style = ref<Record<string, string>>({})
const owner = computed(() => nativeOwner() && !restricted.value && user.value?.owner !== false)
const idle = computed(() => chat.idle && !recording)
const interactive = computed(() => !chat.temporary && !chat.projectGrant && !chat.computerGrant)
const allowedApps = computed(() =>
  chat.mcp.filter((m) => !chat.project?.mcpServerIds || chat.project.mcpServerIds.includes(m.id))
)
function available(id: ActionId) {
  switch (id) {
    case 'library':
    case 'image':
    case 'audio':
      return !restricted.value
    case 'projectFiles':
      return !!chat.projectId && !restricted.value
    case 'context':
      return owner.value && !!chat.projectId
    case 'computer':
      return interactive.value && owner.value && !browserMode && !chat.compare && !chat.cast && !chat.research
    case 'browser':
      return interactive.value && owner.value && !chat.compare
    case 'manageSkills':
    case 'connectors':
      return owner.value
    case 'skills':
      return owner.value && interactive.value && !chat.research && !chat.cast
    case 'research':
      return interactive.value && owner.value && !chat.compare
    case 'apps':
      return owner.value && interactive.value && !chat.primary.model?.provider?.remote_tools_only
    case 'fetch':
      return interactive.value && owner.value && !chat.primary.model?.provider?.remote_tools_only
    case 'web':
    case 'code':
      return interactive.value && owner.value
    case 'tools':
    case 'rag':
      return interactive.value && !restricted.value
    case 'memory':
    case 'compare':
      return !chat.temporary
    case 'export':
      return chat.hasChat
    case 'improve':
      return !chat.projectGrant && !recording
    default:
      return true
  }
}
function enabled(id: ActionId) {
  const s = chat.settings
  switch (id) {
    case 'fetch':
      return s.toolsEnabled && s.urlFetchToolsEnabled
    case 'web':
      return s.toolsEnabled && s.webFetchToolsEnabled
    case 'code':
      return s.toolsEnabled && s.codeToolsEnabled
    case 'research':
      return chat.research
    case 'compare':
      return chat.compare
    case 'apps':
      return s.toolsEnabled && s.mcpEnabledForChat
    case 'rag':
      return s.ragEnabled
    default:
      return false
  }
}
function disabled(id: ActionId) {
  if (id === 'improve') return !idle.value || !chat.draft.trim()
  if (id === 'files' || id === 'library') return chat.research || recording || chat.attachments.length >= 12
  if (['settings', 'connectors', 'manageSkills', 'memory', 'image', 'audio'].includes(id)) return false
  return !idle.value
}
const entries = computed(() => {
  const out: { id: ActionId; heading: string }[] = []
  let heading = ''
  for (const row of menu.rows) {
    if ('section' in row) {
      heading = row.custom ? row.title : label(row.title)
      continue
    }
    if (!available(row.id) || row.hidden !== (tab.value === 'more')) continue
    out.push({ id: row.id, heading: tab.value === 'main' ? heading : '' })
    heading = ''
  }
  return out
})
const hasMore = computed(() => menu.rows.some((r) => 'id' in r && r.hidden && available(r.id)))
function position() {
  const b = trigger.value?.getBoundingClientRect()
  if (!b) return
  const width = trigger.value?.closest('.compose-box')?.clientWidth || 510
  const above = b.top - 22,
    below = window.innerHeight - b.bottom - 22
  const chosen = above >= below
  const room = Math.max(90, Math.max(above, below))
  const target = Math.min(window.innerWidth - 24, Math.max(248, (width * menu.width) / 100))
  style.value = {
    width: target + 'px',
    maxHeight: Math.min(475, room) + 'px',
    left: Math.max(12, Math.min(b.left, window.innerWidth - 12 - target)) + 'px',
    ...(chosen ? { bottom: window.innerHeight - b.top + 7 + 'px' } : { top: b.bottom + 7 + 'px' }),
  }
}
const buttons = () => Array.from(popup.value?.querySelectorAll<HTMLButtonElement>('button:not(:disabled)') || [])
function focus() {
  void nextTick(() => {
    if (popup.value) popup.value.scrollTop = 0
    buttons()[0]?.focus({ preventScroll: true })
  })
}
function close(restore = false) {
  open.value = false
  window.removeEventListener('resize', position)
  document.removeEventListener('pointerdown', outside, true)
  document.removeEventListener('focusin', outside, true)
  if (restore) trigger.value?.focus()
}
function outside(e: Event) {
  const t = e.target as Node
  if (!popup.value?.contains(t) && !trigger.value?.contains(t)) close()
}
function toggle() {
  if (open.value) {
    close(true)
    return
  }
  open.value = true
  tab.value = 'main'
  position()
  window.addEventListener('resize', position)
  document.addEventListener('pointerdown', outside, true)
  document.addEventListener('focusin', outside, true)
  focus()
}
watch(
  () => route.key,
  () => close()
)
onBeforeUnmount(() => close())
onDeactivated(() => close())
function change(next: 'more' | 'apps' | 'skills') {
  parent.value = tab.value === 'more' ? 'more' : 'main'
  tab.value = next
  focus()
}
function back() {
  tab.value = tab.value === 'more' ? 'main' : parent.value
  focus()
}
function key(e: KeyboardEvent) {
  const options = buttons(),
    index = options.indexOf(document.activeElement as HTMLButtonElement)
  if (!['Escape', 'ArrowRight', 'ArrowLeft', 'ArrowUp', 'ArrowDown', 'Home', 'End'].includes(e.key)) return
  e.stopPropagation()
  e.preventDefault()
  if (e.key === 'Escape') {
    close(true)
    return
  }
  if (e.key === 'ArrowLeft') {
    if (tab.value === 'main') close(true)
    else back()
    return
  }
  if (e.key === 'ArrowRight') {
    if (options[index]?.dataset.sub) options[index].click()
    return
  }
  const next =
    e.key === 'Home'
      ? 0
      : e.key === 'End'
        ? options.length - 1
        : (index + (e.key === 'ArrowUp' ? -1 : 1) + options.length) % options.length
  options[next]?.focus()
}
async function choose(id: ActionId) {
  if (disabled(id) || !available(id)) return
  if (id === 'apps' || id === 'skills') {
    pending.value = true
    change(id)
    try {
      if (id === 'skills') skills.value = await availableSkills(chat.projectId)
      else await chat.resources()
    } catch (e) {
      chat.report(e)
    } finally {
      pending.value = false
    }
    return
  }
  close(true)
  emit('choose', id)
}
function toggleApp(id: string) {
  if (!available('apps') || !idle.value || !allowedApps.value.some((m) => m.id === id)) return
  const s = chat.settings
  const on = s.toolsEnabled && s.mcpEnabledForChat
  const ids = new Set(on ? s.mcpChatServerIds : [])
  if (ids.has(id)) ids.delete(id)
  else ids.add(id)
  s.mcpChatServerIds = Array.from(ids)
  s.mcpEnabledForChat = ids.size > 0
  if (ids.size) {
    s.toolsEnabled = true
    s.permissionMode = 'ask'
  }
}
defineExpose({ toggle, close })
</script>
<template>
  <button
    ref="trigger"
    type="button"
    class="icon add"
    title="添加附件和工具"
    aria-label="添加附件和工具"
    :disabled="!chat.online"
    :aria-expanded="open"
    @click="toggle"
    @keydown.down.prevent="toggle"
  >
    <Plus :size="19" />
  </button>
  <Teleport to="body">
    <div
      v-if="open"
      class="add-menu"
      ref="popup"
      :style="style"
      @keydown="key"
      role="group"
      aria-label="对话快捷菜单"
      tabindex="-1"
    >
      <button v-if="tab !== 'main'" @click="back">
        <ArrowLeft :size="16" />
        返回
      </button>
      <template v-if="tab === 'main' || tab === 'more'">
        <template v-for="entry in entries" :key="entry.id">
          <b v-if="entry.heading" class="section">{{ entry.heading }}</b>
          <button
            type="button"
            :class="{ enabled: enabled(entry.id) }"
            :data-sub="['apps', 'skills'].includes(entry.id) ? entry.id : undefined"
            :disabled="disabled(entry.id)"
            :aria-label="label(menuItems[entry.id].name)"
            :title="label(menuItems[entry.id].hint)"
            @click="choose(entry.id)"
          >
            <component :is="menuItems[entry.id].icon" :size="16" />
            <span>
              {{ label(menuItems[entry.id].name) }}
              <small v-if="menu.descriptions">{{ label(menuItems[entry.id].hint) }}</small>
            </span>
            <Check v-if="enabled(entry.id)" :size="15" />
            <ChevronRight v-if="['apps', 'skills'].includes(entry.id)" :size="15" />
          </button>
        </template>
        <button v-if="tab === 'main' && hasMore" class="more" data-sub="more" @click="change('more')">
          <Ellipsis :size="16" />
          <span>更多</span>
          <ChevronRight :size="15" />
        </button>
        <button v-if="tab === 'main' && !entries.length && !hasMore" @click="choose('settings')">
          自定义菜单
        </button>
      </template>
      <p v-else-if="pending" class="hint">正在读取…</p>
      <template v-else-if="tab === 'skills'">
        <button
          v-for="skill in skills"
          :key="skill.name"
          @click="
            () => {
              close()
              emit('skill', skill.name)
            }
          "
        >
          <span>
            @{{ skill.name }}
            <small>{{ skill.description }}</small>
          </span>
        </button>
        <button @click="choose('manageSkills')">管理技能</button>
      </template>
      <template v-else-if="tab === 'apps'">
        <button
          v-for="app in allowedApps"
          :key="app.id"
          :aria-pressed="
            chat.settings.toolsEnabled &&
            chat.settings.mcpEnabledForChat &&
            chat.settings.mcpChatServerIds.includes(app.id)
          "
          @click="toggleApp(app.id)"
        >
          <span>{{ app.display_name }}</span>
          <Check
            v-if="
              chat.settings.toolsEnabled &&
              chat.settings.mcpEnabledForChat &&
              chat.settings.mcpChatServerIds.includes(app.id)
            "
            :size="15"
          />
        </button>
        <p class="hint" v-if="!allowedApps.length">没有适用于此对话的连接器。</p>
        <button @click="choose('connectors')">管理连接器</button>
      </template>
    </div>
  </Teleport>
</template>
<style scoped>
.add {
  border-radius: 50%;
  border: 1px solid var(--border);
  margin-right: 3px;
}
.add-menu {
  position: fixed;
  overflow-y: auto;
  overflow-x: hidden;
  z-index: 60;
  background: var(--surface);
  border: 1px solid var(--border);
  padding: 6px;
  border-radius: 13px;
  box-shadow: var(--shadow);
  overscroll-behavior: contain;
  scrollbar-gutter: stable;
}
.add-menu button {
  display: flex;
  align-items: center;
  text-align: left;
  white-space: normal;
  width: 100%;
  min-height: 34px;
  padding: 7px 10px;
  gap: 10px;
  justify-content: flex-start;
  font-size: 13px;
}
.add-menu button:focus-visible {
  outline: 2px solid var(--accent);
  outline-offset: -2px;
}
.add-menu button span {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}
.add-menu button.enabled {
  color: var(--accent);
}
.add-menu small,
.section {
  display: block;
  font-size: 11px;
  line-height: 1.5;
  color: var(--muted);
}
.section {
  padding: 7px 10px 3px;
  overflow-wrap: anywhere;
}
.more {
  border-top: 1px solid var(--border);
  margin-top: 4px;
}
.add-menu p {
  margin: 8px 10px;
}
</style>
