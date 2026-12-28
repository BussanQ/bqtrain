<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { ChevronDown, Sun, Moon } from 'lucide-vue-next'
import { navigate, alertError } from '../api'
import { signOut } from '../web'
import { activeDark, quickStyle } from '../appearance'
import { personalItems, personalTitles } from '../navigation'
import { label } from '../language'
const open = ref(false)
const host = ref<HTMLElement>()
function click(id: string) {
  open.value = false
  if (id === 'theme') void quickStyle({ theme: activeDark.value ? 'light' : 'dark' }).catch(alertError)
  else if (id === 'logout') void signOut().catch(alertError)
  else navigate('settings', id === 'settings' ? {} : { tab: id })
}
function outside(e: Event) {
  if (!host.value?.contains(e.target as Node)) open.value = false
}
onMounted(() => document.addEventListener('pointerdown', outside))
onBeforeUnmount(() => document.removeEventListener('pointerdown', outside))
</script>
<template>
  <div class="personal-menu" ref="host" @keydown.esc.stop="open = false" v-if="personalItems.length">
    <button class="icon" title="个人菜单" aria-label="个人菜单" :aria-expanded="open" @click="open = !open">
      <ChevronDown :size="14" />
    </button>
    <div v-if="open" class="items stack">
      <button v-for="id in personalItems" :key="id" @click="click(id)">
        <component v-if="id === 'theme'" :is="activeDark ? Sun : Moon" :size="14" />
        {{ id === 'theme' ? (activeDark ? '切换浅色模式' : '切换深色模式') : label(personalTitles[id]) }}
      </button>
    </div>
  </div>
</template>
<style scoped>
.personal-menu {
  position: relative;
  -webkit-app-region: no-drag;
  margin-inline-start: -7px;
}
.items {
  position: absolute;
  z-index: 125;
  inset-inline-end: 0;
  top: 36px;
  min-width: 190px;
  max-width: 265px;
  border-radius: 12px;
  box-shadow: var(--shadow);
  border: 1px solid var(--border);
  background: var(--surface);
  padding: 8px;
  gap: 3px;
}
.items button {
  padding: 9px 12px;
  justify-content: flex-start;
  font-size: 13px;
  text-align: start;
  white-space: normal;
}
</style>
