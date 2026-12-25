<script setup lang="ts">
import { ref, onMounted, onBeforeUnmount, onDeactivated } from 'vue'
import { X } from 'lucide-vue-next'
import { toastHost } from '../api'
import './common.css'
const props = withDefaults(defineProps<{ title: string; width?: number; busy?: boolean }>(), { width: 540 })
const emit = defineEmits<{ close: [] }>()
const dialog = ref<HTMLDialogElement>()
function dismiss() {
  if (!props.busy) emit('close')
}
let removeHost: (() => void) | undefined
onMounted(() => {
  if (dialog.value) {
    dialog.value.showModal()
    removeHost = toastHost(dialog.value)
  }
})
onBeforeUnmount(() => {
  removeHost?.()
  dialog.value?.close()
})
onDeactivated(() => {
  removeHost?.()
  dialog.value?.close()
  emit('close')
})
</script>
<template>
  <Teleport to="body">
    <dialog
      class="sheet"
      :style="{ width: width + 'px' }"
      ref="dialog"
      :aria-label="title"
      @cancel.prevent="dismiss"
      @click.self="dismiss"
    >
      <header class="between">
        <h2 class="truncate" :title="title">{{ title }}</h2>
        <button :disabled="busy" class="icon" title="关闭" @click="dismiss"><X :size="18" /></button>
      </header>
      <div class="body"><slot /></div>
      <footer class="end" v-if="$slots.footer"><slot name="footer" /></footer>
    </dialog>
  </Teleport>
</template>
<style scoped>
.sheet {
  border: 1px solid var(--border);
  background: var(--surface);
  box-shadow: var(--shadow);
  color: var(--text);
  border-radius: 16px;
  padding: 0;
  max-height: 86vh;
  max-width: 92vw;
  overflow: hidden;
}
.sheet[open] {
  display: flex;
  flex-direction: column;
  animation: bq-pop 0.18s ease-out;
}
.sheet::backdrop {
  background: #0b201d47;
  backdrop-filter: blur(3px);
}
header {
  padding: 16px 18px 16px 24px;
  border-bottom: 1px solid var(--border);
}
.body {
  padding: 22px 24px;
  overflow: auto;
}
footer {
  background: var(--bg);
  padding: 14px 24px;
  border-top: 1px solid var(--border);
}
</style>
