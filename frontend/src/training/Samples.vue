<script setup lang="ts">
import SharePreview from './SharePreview.vue'
import { computed, ref } from 'vue'
import { Download, GalleryHorizontalEnd } from 'lucide-vue-next'
import { blobURL, download } from '../api'
import type { Sample } from './metrics'
import { shortName } from './config'
const props = defineProps<{ samples: Sample[]; id: string }>()
const chosen = ref('')
const current = computed(() => props.samples.find((s) => s.path === chosen.value) || props.samples.at(-1))
const path = (s: Sample) =>
  '/api/train/diffusion/runs/' + encodeURIComponent(props.id) + '/sample?path=' + encodeURIComponent(s.path)
</script>
<template>
  <section v-if="current" class="panel ft-column">
    <div class="ft-split">
      <h3 class="ft-caption">
        <GalleryHorizontalEnd :size="17" />
        训练样张
      </h3>
      <div class="ft-row">
        <span class="ft-note">第 {{ current.step }} 步 · 种子 {{ current.seed ?? '—' }}</span>
        <SharePreview :run="id" :sample="current.path" />
        <button class="icon" title="保存样张" @click="download(path(current), shortName(current.path))">
          <Download :size="16" />
        </button>
      </div>
    </div>
    <video
      v-if="current.path.endsWith('.mp4')"
      :key="current.path"
      :src="blobURL(path(current))"
      controls
      muted
      playsinline
      class="sample"
    />
    <img v-else :src="blobURL(path(current))" :alt="current.prompt || '训练样张'" class="sample" />
    <p class="ft-note">{{ current.prompt }}</p>
    <div class="strip">
      <button
        v-for="s in samples"
        :key="s.path"
        :class="{ selected: s.path === current.path }"
        :title="s.prompt"
        @click="chosen = s.path"
      >
        <video v-if="s.path.endsWith('.mp4')" :src="blobURL(path(s))" muted preload="metadata" />
        <img v-else :src="blobURL(path(s))" :alt="s.prompt" loading="lazy" />
        <span>{{ s.step }}</span>
      </button>
    </div>
  </section>
</template>
<style scoped>
.sample {
  max-height: 380px;
  object-fit: contain;
  border-radius: 8px;
  background: var(--soft);
}
.strip {
  display: flex;
  gap: 8px;
  overflow: auto;
}
.strip button {
  padding: 3px;
  flex-direction: column;
  gap: 2px;
  font-size: 11px;
  border: 1px solid transparent;
}
.strip button.selected {
  border-color: var(--accent);
}
.strip video,
.strip img {
  width: 64px;
  height: 64px;
  object-fit: cover;
  border-radius: 6px;
}
</style>
