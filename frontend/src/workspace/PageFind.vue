<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ChevronUp, ChevronDown, X } from 'lucide-vue-next'
const { pane } = defineProps<{ pane?: HTMLElement }>()
const emit = defineEmits<{ close: [] }>()
const field = ref<HTMLInputElement>()
const query = ref(''),
  count = ref(0),
  current = ref(-1)
let matches: Range[] = []
const supported = typeof Highlight !== 'undefined' && typeof CSS !== 'undefined' && !!CSS.highlights
function clear() {
  if (supported) {
    CSS.highlights.delete('page-matches')
    CSS.highlights.delete('page-current')
  } else {
    const selection = window.getSelection()
    if (selection?.rangeCount && matches.includes(selection.getRangeAt(0))) selection.removeAllRanges()
  }
  matches = []
}
function go(delta = 1) {
  if (!matches.length) return
  current.value = (current.value + delta + matches.length) % matches.length
  const match = matches[current.value]
  const element = match.startContainer.parentElement
  if (supported) CSS.highlights.set('page-current', new Highlight(match))
  else {
    const active = getSelection()
    active?.removeAllRanges()
    active?.addRange(match)
  }
  element?.scrollIntoView({ block: 'center', inline: 'nearest' })
}
function collect() {
  clear()
  count.value = 0
  current.value = -1
  const search = query.value.trim().toLowerCase()
  if (!pane || !search) return
  const walker = document.createTreeWalker(pane, NodeFilter.SHOW_TEXT)
  let node: Node | null
  while ((node = walker.nextNode()) && matches.length < 1500) {
    const element = node.parentElement
    if (
      !element ||
      element.closest('textarea,input,select,script,style,[aria-hidden=true]') ||
      !element.getClientRects().length
    )
      continue
    const text = node.textContent?.toLowerCase() || ''
    let pos = 0
    while ((pos = text.indexOf(search, pos)) >= 0 && matches.length < 1500) {
      if (pos + search.length > (node.textContent?.length || 0)) break
      const range = new Range()
      range.setStart(node, pos)
      range.setEnd(node, pos + search.length)
      matches.push(range)
      pos += search.length
    }
  }
  count.value = matches.length
  if (supported) CSS.highlights.set('page-matches', new Highlight(...matches))
  go()
}
watch(query, collect)
onMounted(() => field.value?.focus())
onBeforeUnmount(clear)
</script>
<template>
  <div class="page-find row" @keydown.esc.prevent.stop="emit('close')">
    <input
      ref="field"
      aria-label="查找页面文字"
      type="search"
      v-model="query"
      placeholder="查找页面文字"
      @keydown.enter.prevent="go($event.shiftKey ? -1 : 1)"
    />
    <span>{{ current + 1 }} / {{ count }}{{ count === 1500 ? '+' : '' }}</span>
    <button class="icon" title="上一个匹配" :disabled="!count" @click="go(-1)"><ChevronUp :size="15" /></button>
    <button class="icon" title="下一个匹配" :disabled="!count" @click="go()"><ChevronDown :size="15" /></button>
    <button class="icon" title="结束查找" @click="emit('close')"><X :size="15" /></button>
  </div>
</template>
<style>
.page-find {
  position: absolute;
  right: 16px;
  top: 55px;
  z-index: 110;
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: 12px;
  background: var(--surface);
  box-shadow: var(--shadow);
  max-width: 95vw;
}
.page-find input {
  width: 184px;
  min-width: 60px;
}
.page-find span {
  font-size: 12px;
  white-space: nowrap;
}
::highlight(page-matches) {
  background: #f7de85;
  color: #232122;
}
::highlight(page-current) {
  background: #ec9c47;
  color: #191208;
}
</style>
