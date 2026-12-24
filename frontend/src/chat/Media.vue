<script setup lang="ts">
import { ref, watch } from 'vue'
import { AudioLines, Image, Video, Box, WandSparkles } from 'lucide-vue-next'
import { navigate, route } from '../api'
import { type Medium } from './media'
import VisualStudio from './VisualStudio.vue'
import AudioStudio from './AudioStudio.vue'
import Restyle from './Restyle.vue'

const kind = ref<Medium | 'restyle'>('image')
const tabs = [
  { id: 'image', name: '图片', icon: Image },
  { id: 'video', name: '视频', icon: Video },
  { id: 'restyle', name: '风格迁移', icon: WandSparkles },
  { id: 'audio', name: '音频', icon: AudioLines },
] as const
watch(
  () => route.key,
  () => {
    if (route.page !== 'media') return
    const value = tabs.find((t) => t.id === route.params.type)
    kind.value = value?.id || 'image'
  },
  { immediate: true }
)
</script>
<template>
  <div class="media page">
    <div class="page-head">
      <h1>多媒体</h1>
      <button class="secondary" @click="navigate('models')">
        <Box :size="15" />
        模型库
      </button>
    </div>
    <nav class="tabs" aria-label="媒体类型">
      <button
        v-for="t in tabs"
        :key="t.id"
        :class="{ current: kind === t.id }"
        :aria-pressed="kind === t.id"
        @click="kind !== t.id && navigate('media', { type: t.id })"
      >
        <component :is="t.icon" :size="16" />
        {{ t.name }}
      </button>
    </nav>
    <KeepAlive>
      <AudioStudio v-if="kind === 'audio'" />
      <Restyle v-else-if="kind === 'restyle'" />
      <VisualStudio v-else :key="kind" :kind="kind" />
    </KeepAlive>
  </div>
</template>
<style scoped>
.media {
  max-width: 1540px;
}
.tabs {
  display: flex;
  gap: 16px;
  border-bottom: 1px solid var(--border);
  margin-bottom: 20px;
}
.tabs button {
  position: relative;
  color: var(--muted);
  padding: 8px 9px 13px;
  font-weight: 500;
}
.tabs .current {
  color: var(--accent);
}
.tabs .current::after {
  content: '';
  position: absolute;
  left: 2px;
  right: 2px;
  bottom: -1px;
  height: 2px;
  background: currentColor;
  border-radius: 2px;
}
.media :deep(.studio) {
  display: grid;
  grid-template-columns: minmax(310px, 36%) minmax(0, 1fr);
  gap: 20px;
  align-items: start;
}
.media :deep(.controls) {
  display: grid;
  gap: 15px;
  min-width: 0;
  font-size: 13px;
}
.media :deep(.controls fieldset) {
  padding: 0;
  border: none;
  margin: 0;
  min-width: 0;
  display: grid;
  gap: 14px;
}
.media :deep(.controls .field) {
  display: grid;
  gap: 7px;
  min-width: 0;
  color: var(--text);
}
.media :deep(.controls .columns) {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.media :deep(.controls small),
.media :deep(.hint) {
  line-height: 1.55;
  color: var(--muted);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.media :deep(.controls .button-row) {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.media :deep(.controls button) {
  font-size: 13px;
}
.media :deep(.controls textarea) {
  line-height: 1.65;
}
.media :deep(.controls select) {
  text-overflow: ellipsis;
}
.media :deep(.controls details) {
  border-top: 1px solid var(--border);
  padding-top: 12px;
}
.media :deep(.controls summary) {
  cursor: pointer;
  font-weight: 550;
  color: var(--text);
  font-size: 13px;
}
.media :deep(.controls details[open] summary) {
  margin-bottom: 14px;
}
.media :deep(.controls .submit) {
  padding: 10px 12px;
  font-size: 14px;
  flex: 1;
}
.media :deep(.viewer) {
  display: grid;
  min-width: 0;
  gap: 20px;
  align-content: start;
}
.media :deep(.output) {
  min-height: 294px;
  display: grid;
  align-content: center;
  justify-items: center;
  gap: 13px;
  text-align: center;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 14px;
  padding: 22px;
  overflow: hidden;
  color: var(--muted);
}
.media :deep(.output h3) {
  font-size: 15px;
  color: var(--text);
  font-weight: 550;
  overflow-wrap: anywhere;
}
.media :deep(.output p) {
  max-width: 400px;
  font-size: 13px;
  overflow-wrap: anywhere;
}
.media :deep(.output progress) {
  width: min(320px, 100%);
  height: 6px;
}
.media :deep(.output .empty-icon) {
  background: var(--soft);
  display: grid;
  place-items: center;
  width: 54px;
  height: 54px;
  border-radius: 16px;
  color: var(--accent);
}
.media :deep(.issue) {
  color: var(--danger);
  overflow-wrap: anywhere;
  white-space: pre-wrap;
  padding: 12px 14px;
  background: color-mix(in srgb, var(--danger) 6%, var(--surface));
  font-size: 13px;
  border-radius: 10px;
  user-select: text;
}
@container (max-width:850px) {
  .media :deep(.studio) {
    grid-template-columns: minmax(285px, 42%) minmax(0, 1fr);
    gap: 14px;
  }
  .media :deep(.controls) {
    padding: 16px;
  }
}
@container (max-width:655px) {
  .media :deep(.studio) {
    grid-template-columns: 1fr;
  }
}
</style>
