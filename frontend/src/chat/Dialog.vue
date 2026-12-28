<script setup lang="ts">
import { onActivated, onDeactivated, onBeforeUnmount, onMounted, ref } from 'vue'
import { X } from 'lucide-vue-next'

const props = withDefaults(
  defineProps<{ title: string; width?: number; drawer?: boolean; embedded?: boolean }>(),
  { width: 540 }
)
const emit = defineEmits<{ close: [] }>()
const pane = ref<HTMLElement>()
const visible = ref(true)
onActivated(() => (visible.value = true))
onDeactivated(() => (visible.value = false))
let original: HTMLElement | null

function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape' && !e.defaultPrevented) {
    e.stopPropagation()
    emit('close')
  }
  if (e.key !== 'Tab') return
  const targets = Array.from(
    pane.value?.querySelectorAll<HTMLElement>(
      'button:not([disabled]),input:not([disabled]),textarea,select,a[href],[tabindex="0"]'
    ) || []
  ).filter((t) => t.offsetParent)
  if (!targets.length) return
  if (e.shiftKey && document.activeElement === targets[0]) {
    e.preventDefault()
    targets.at(-1)?.focus()
  } else if (!e.shiftKey && document.activeElement === targets.at(-1)) {
    e.preventDefault()
    targets[0].focus()
  }
}
// An async action can disable its focused button and move focus to the
// document. Keep Escape working for the topmost open dialog in that case.
function bodyKey(e: KeyboardEvent) {
  if (
    e.key === 'Escape' &&
    e.target === document.body &&
    visible.value &&
    pane.value &&
    Array.from(document.querySelectorAll('[role="dialog"]')).at(-1) === pane.value
  )
    onKey(e)
}
onMounted(() => {
  if (props.embedded) return
  document.addEventListener('keydown', bodyKey)
  original = document.activeElement as HTMLElement | null
  const first = pane.value?.querySelector<HTMLElement>('[autofocus]')
  ;(first || pane.value)?.focus({ preventScroll: true })
})
onBeforeUnmount(() => {
  document.removeEventListener('keydown', bodyKey)
  original?.focus({ preventScroll: true })
})
</script>

<template>
  <div v-if="embedded" class="embedded">
    <slot />
    <footer v-if="$slots.footer"><slot name="footer" /></footer>
  </div>
  <Teleport v-else to="body">
    <div v-if="visible" class="shade" :class="{ drawer }" @click.self="emit('close')" @keydown="onKey">
      <section
        ref="pane"
        role="dialog"
        aria-modal="true"
        :aria-label="title"
        tabindex="-1"
        :style="{ width: width + 'px' }"
      >
        <header>
          <h2>{{ title }}</h2>
          <button class="icon" aria-label="关闭" title="关闭 (Esc)" @click="emit('close')">
            <X :size="17" />
          </button>
        </header>
        <div class="dialog-body"><slot /></div>
        <footer v-if="$slots.footer"><slot name="footer" /></footer>
      </section>
    </div>
  </Teleport>
</template>

<style scoped>
.embedded {
  min-width: 0;
  overflow-wrap: anywhere;
}
.embedded footer {
  flex-wrap: wrap;
  padding: 14px 0;
}
.shade {
  position: fixed;
  z-index: 120;
  inset: 0;
  display: grid;
  place-items: center;
  padding: 24px;
  background: rgb(12 27 26 / 25%);
  backdrop-filter: blur(3px);
  -webkit-app-region: no-drag;
}
section {
  outline: none;
  max-width: 100%;
  max-height: min(92dvh, calc(100dvh - 48px));
  border-radius: 17px;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  color: var(--text);
  background: var(--surface);
  box-shadow: 0 18px 80px rgb(10 30 28 / 16%);
  border: 1px solid var(--border);
  animation: bq-pop 0.18s ease-out;
}
header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 15px 18px 13px 22px;
  border-bottom: 1px solid var(--border);
  flex: none;
}
.dialog-body {
  padding: 18px 22px;
  overflow-y: auto;
  min-height: 0;
  flex: 1 1 auto;
  overscroll-behavior: contain;
}
footer {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  border-top: 1px solid var(--border);
  padding: 14px 22px;
  flex: none;
}
.drawer {
  padding: 0;
  justify-items: end;
}
.drawer section {
  animation-name: bq-slide;
  border-radius: 0;
  height: 100dvh;
  max-height: 100dvh;
  border-width: 0 0 0 1px;
}
</style>
