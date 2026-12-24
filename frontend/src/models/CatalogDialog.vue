<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, onActivated, onDeactivated, ref } from 'vue'
import { X } from 'lucide-vue-next'
import './catalog.css'

const props = withDefaults(defineProps<{ title: string; width?: number; locked?: boolean }>(), { width: 720 })
const emit = defineEmits<{ close: [] }>()
const panel = ref<HTMLElement>()
const active = ref(true)
onActivated(() => {
  active.value = true
})
onDeactivated(() => {
  active.value = false
})
let last: HTMLElement | null = null
function requestClose() {
  if (!props.locked) emit('close')
}
function key(event: KeyboardEvent) {
  if (event.key === 'Escape') {
    event.stopPropagation()
    requestClose()
  }
  if (event.key !== 'Tab' || !panel.value) return
  const focusable = [
    ...panel.value.querySelectorAll<HTMLElement>(
      'button, input, a[href], select, textarea, summary, [tabindex="0"]'
    ),
  ].filter((e) => !e.matches(':disabled') && e.getClientRects().length)
  const first = focusable[0],
    end = focusable[focusable.length - 1]
  if (!first) {
    event.preventDefault()
    return
  }
  if (
    (event.shiftKey && (event.target === first || event.target === panel.value)) ||
    (!event.shiftKey && event.target === end)
  ) {
    event.preventDefault()
    ;(event.shiftKey ? end : first).focus()
  }
}
onMounted(async () => {
  last = document.activeElement as HTMLElement | null
  await nextTick()
  panel.value?.focus()
})
onBeforeUnmount(() => {
  if (last?.isConnected) last.focus()
})
</script>
<template>
  <Teleport to="body">
    <div v-if="active" class="catalog dialog-back" @click.self="requestClose">
      <div
        ref="panel"
        role="dialog"
        aria-modal="true"
        :aria-label="title"
        tabindex="-1"
        class="dialog-body"
        :style="{ maxWidth: width + 'px' }"
        @keydown="key"
      >
        <header>
          <h2 class="truncate" :title="title">{{ title }}</h2>
          <slot name="header" />
          <button
            type="button"
            class="icon"
            aria-label="关闭"
            title="关闭"
            :disabled="locked"
            @click="requestClose"
          >
            <X :size="18" />
          </button>
        </header>
        <div class="dialog-content"><slot /></div>
        <footer v-if="$slots.footer"><slot name="footer" /></footer>
      </div>
    </div>
  </Teleport>
</template>
<style scoped>
.dialog-back {
  position: fixed;
  inset: 0;
  z-index: 42;
  background: rgb(11 22 20 / 0.32);
  display: grid;
  place-items: center;
  padding: 30px;
  -webkit-app-region: no-drag;
}
.dialog-body {
  width: 100%;
  max-height: calc(100dvh - 60px);
  background: var(--surface);
  box-shadow: 0 20px 90px rgb(0 0 0 / 0.19);
  border: var(--cat-line);
  border-radius: 16px;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  outline: none;
}
header,
footer {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 15px 22px;
}
header {
  border-bottom: var(--cat-line);
}
header h2 {
  flex: 1;
}
.dialog-content {
  padding: 20px 22px;
  overflow: auto;
  overscroll-behavior: contain;
}
footer {
  border-top: var(--cat-line);
  justify-content: flex-end;
  flex-wrap: wrap;
}
</style>
