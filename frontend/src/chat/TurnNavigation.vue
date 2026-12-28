<script setup lang="ts">
import { computed, ref } from 'vue'
import { Bookmark } from 'lucide-vue-next'
import { textOf, type Message } from './protocol'
import { label } from '../language'
const { items, temporary, active } = defineProps<{ items: Message[]; temporary: boolean; active: string }>()
const emit = defineEmits<{ jump: [id: string]; bookmark: [message: Message] }>()
const turns = computed(() => items.filter((m) => m.role === 'user'))
const preview = ref<Message>()
const anchor = ref<HTMLElement>()
const top = ref(0)
function show(m: Message, e: Event) {
  preview.value = m
  const rect = anchor.value?.getBoundingClientRect()
  const spot = (e.currentTarget as HTMLElement).getBoundingClientRect()
  if (rect) top.value = Math.max(0, Math.min(rect.height - 148, spot.top - rect.top - 22))
}
function blur(e: FocusEvent) {
  if (!anchor.value?.contains(e.relatedTarget as Node)) preview.value = undefined
}
function title(m: Message) {
  return (textOf(m) || m.attachments?.[0]?.name || label('附件')).slice(0, 250)
}
</script>
<template>
  <nav
    v-if="turns.length > 3"
    class="turn-nav"
    ref="anchor"
    aria-label="轮次导航"
    @mouseleave="preview = undefined"
    @focusout="blur"
    @keydown.esc.stop="preview = undefined"
  >
    <div class="rail" @scroll.passive="preview = undefined">
      <button
        v-for="(m, i) in turns"
        :key="m.id"
        type="button"
        :aria-label="i + 1 + ' · ' + title(m)"
        :aria-current="active === m.id"
        :class="{ marked: m.metadata?.bookmark }"
        @click="emit('jump', m.id)"
        @mouseenter="show(m, $event)"
        @focus="show(m, $event)"
      >
        <Bookmark v-if="m.metadata?.bookmark" :size="12" fill="currentColor" />
        <i v-else />
      </button>
    </div>
    <div v-if="preview" class="turn-peek" :style="{ top: top + 'px' }">
      <div>
        <button type="button" @click="emit('jump', preview.id)">{{ title(preview) }}</button>
        <button
          v-if="!temporary"
          type="button"
          class="icon"
          :title="preview.metadata?.bookmark ? '取消书签' : '添加书签'"
          @click="emit('bookmark', preview)"
        >
          <Bookmark :size="15" :fill="preview.metadata?.bookmark ? 'currentColor' : 'none'" />
        </button>
      </div>
    </div>
  </nav>
</template>
<style scoped>
.turn-nav {
  position: absolute;
  left: 0;
  top: 6%;
  bottom: 6%;
  width: 25px;
  display: flex;
  align-items: center;
  z-index: 3;
  pointer-events: none;
}
.rail {
  max-height: 100%;
  overflow-y: auto;
  overscroll-behavior: contain;
  pointer-events: auto;
  scrollbar-width: none;
}
.rail button {
  padding: 0;
  border-radius: 5px;
  width: 24px;
  height: 17px;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--muted);
}
.rail button i {
  width: 9px;
  height: 3px;
  background: currentColor;
  opacity: 0.44;
  border-radius: 4px;
}
.rail button:hover,
.rail button:focus,
.rail button.marked,
.rail button[aria-current='true'] {
  color: var(--accent);
}
.rail button:hover i,
.rail button[aria-current='true'] i {
  opacity: 1;
  width: 15px;
}
.turn-peek {
  position: absolute;
  left: 22px;
  pointer-events: auto;
  max-width: min(295px, 60vw);
  width: clamp(170px, 30vw, 295px);
  padding: 0 6px;
}
.turn-peek > div {
  display: flex;
  align-items: flex-start;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 12px;
  padding: 7px;
  box-shadow: 0 6px 24px #0002;
}
.turn-peek button:first-child {
  flex: 1;
  display: -webkit-box;
  -webkit-line-clamp: 5;
  -webkit-box-orient: vertical;
  overflow: hidden;
  text-align: left;
  overflow-wrap: anywhere;
  font-size: 12px;
  line-height: 1.55;
}
</style>
