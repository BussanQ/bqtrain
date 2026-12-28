<script setup lang="ts">
import { nextTick, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, watch } from 'vue'
import { Copy, MessageCircle, Quote } from 'lucide-vue-next'
import { copy, route } from '../api'
import type { Chat } from './useChat'

const { chat } = defineProps<{ chat: Chat }>()
const emit = defineEmits<{ side: [] }>()
const text = ref(''),
  side = ref(false)
const toolbar = ref<HTMLElement>()
const style = ref<Record<string, string>>({})
let active = false,
  raf = 0
function hide() {
  cancelAnimationFrame(raf)
  text.value = ''
}
function root(node: Node) {
  const el = node instanceof Element ? node : node.parentElement
  if (!el || el.closest('button,input,textarea,[contenteditable],summary,dialog')) return null
  return el.closest(
    '.chat-stage .timeline article[data-turn] .markdown,.chat-stage .timeline article[data-turn] .bubble,.chat-stage .discussion .turn .markdown'
  )
}
function inspect() {
  const selection = window.getSelection()
  if (
    !active ||
    chat.panel ||
    route.page !== 'chat' ||
    !selection ||
    selection.isCollapsed ||
    selection.rangeCount !== 1
  )
    return hide()
  const range = selection.getRangeAt(0)
  const el = root(range.startContainer)
  if (!el || el !== root(range.endContainer)) return hide()
  const rect = range.getBoundingClientRect()
  if (!rect.width || !rect.height || rect.bottom < 0 || rect.top > innerHeight) return hide()
  const clean = range.cloneContents()
  for (const item of clean.querySelectorAll('button,.code-head,[aria-hidden=true]')) item.remove()
  text.value = clean.querySelector('.snippet') ? clean.textContent?.trim() || '' : selection.toString().trim()
  side.value = !!el.closest('.discussion')
  if (!text.value) return
  void nextTick(() => {
    const box = toolbar.value
    if (!box) return
    const left = Math.min(innerWidth - box.offsetWidth - 10, rect.left + (rect.width - box.offsetWidth) / 2)
    const top = rect.top > box.offsetHeight + 14 ? rect.top - box.offsetHeight - 8 : rect.bottom + 8
    style.value = {
      left: Math.max(10, left) + 'px',
      top: Math.min(top, innerHeight - box.offsetHeight - 10) + 'px',
    }
  })
}
function refresh() {
  cancelAnimationFrame(raf)
  raf = requestAnimationFrame(inspect)
}
function act(action: 'quote' | 'copy' | 'side') {
  const raw = text.value
  if (!raw) return
  if (action === 'quote') chat.addQuote(raw)
  if (action === 'copy') void copy(raw)
  if (action === 'side' && chat.primary.thread) {
    chat.sideSelection = { thread: chat.primary.thread.id, text: raw }
    emit('side')
  }
  window.getSelection()?.removeAllRanges()
  hide()
}
function key(e: KeyboardEvent) {
  if (!text.value) return
  if (e.key === 'Escape') {
    e.preventDefault()
    hide()
  } else if (e.key === 'Tab' && !e.shiftKey && !toolbar.value?.contains(document.activeElement)) {
    e.preventDefault()
    toolbar.value?.querySelector<HTMLButtonElement>('button:enabled')?.focus()
  }
}
function mount() {
  if (active) return
  active = true
  document.addEventListener('selectionchange', refresh)
  document.addEventListener('scroll', refresh, true)
  window.addEventListener('resize', refresh)
  window.addEventListener('keydown', key, true)
}
function unmount() {
  active = false
  hide()
  document.removeEventListener('selectionchange', refresh)
  document.removeEventListener('scroll', refresh, true)
  window.removeEventListener('resize', refresh)
  window.removeEventListener('keydown', key, true)
}
watch([() => route.key, () => chat.primary.thread?.id, () => chat.panel], hide)
onMounted(mount)
onActivated(mount)
onDeactivated(unmount)
onBeforeUnmount(unmount)
</script>
<template>
  <Teleport to="body">
    <div
      v-if="text"
      role="toolbar"
      aria-label="所选文本操作"
      class="selection"
      ref="toolbar"
      :style="style"
      @mousedown.prevent
    >
      <button type="button" @click="act('quote')" :disabled="chat.preparing">
        <Quote :size="15" />
        {{ side ? '添加到主对话' : '添加到对话' }}
      </button>
      <button
        v-if="!side && !chat.compare && !chat.temporary && chat.primary.thread && !chat.projectGrant"
        type="button"
        @click="act('side')"
      >
        <MessageCircle :size="15" />
        在旁聊中提问
      </button>
      <button type="button" title="复制所选文本" @click="act('copy')"><Copy :size="14" /></button>
    </div>
  </Teleport>
</template>
<style scoped>
.selection {
  position: fixed;
  display: flex;
  align-items: center;
  padding: 4px;
  gap: 2px;
  z-index: 55;
  max-width: calc(100vw - 20px);
  background: var(--surface);
  color: var(--text);
  border: 1px solid var(--border);
  box-shadow: var(--shadow);
  border-radius: 12px;
}
button {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 7px 9px;
  font-size: 13px;
  line-height: 1.4;
  white-space: normal;
  text-align: start;
}
</style>
