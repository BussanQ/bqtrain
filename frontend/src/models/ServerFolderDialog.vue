<script setup lang="ts">
import { ref, onMounted, onBeforeUnmount } from 'vue'
import { X } from 'lucide-vue-next'
import './catalog.css'
import FolderBrowser from './FolderBrowser.vue'

const props = defineProps<{ title: string; finish: (path: string) => void }>()
const modal = ref<HTMLDialogElement>()
onMounted(() => modal.value?.showModal())
onBeforeUnmount(() => {
  modal.value?.close()
  props.finish('')
})
</script>
<template>
  <Teleport to="body">
    <dialog ref="modal" class="catalog" :aria-label="title" @cancel.prevent="finish('')">
      <header class="row">
        <h2 class="push">{{ title }}</h2>
        <button type="button" class="icon" aria-label="关闭" @click="finish('')"><X :size="16" /></button>
      </header>
      <FolderBrowser create @close="finish('')" @select="finish" />
    </dialog>
  </Teleport>
</template>
<style scoped>
dialog {
  margin: auto;
  padding: 18px;
  width: min(720px, 94vw);
  max-height: 92vh;
  overflow: auto;
  border-radius: 16px;
  border: var(--cat-line);
  background: var(--surface);
  box-shadow: 0 24px 64px #0002;
}
dialog::backdrop {
  background: rgb(10 16 26 / 40%);
}
header {
  margin-bottom: 10px;
}
header h2 {
  font-size: 17px;
  margin: 0;
}
</style>
