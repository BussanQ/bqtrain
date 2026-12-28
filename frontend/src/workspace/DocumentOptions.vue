<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { api } from '../api'
defineProps<{ folder?: boolean }>()
const ocr = defineModel<boolean>('ocr', { required: true }),
  language = defineModel<string>('language', { required: true }),
  model = defineModel<string>('model', { default: '' })
const engine = ref<{ available: boolean; engine: string; languages: string[]; pdf: boolean }>(),
  vision = ref<string[]>([])
async function refresh() {
  try {
    const data = await api('/api/rag/ocr')
    engine.value = data.ocr
    vision.value = data.models || []
    if (!vision.value.includes(model.value)) model.value = ''
  } catch {
    engine.value = undefined
  }
}
onMounted(refresh)
</script>
<template>
  <div class="options">
    <label>
      <input type="checkbox" v-model="ocr" :disabled="!engine?.available" />
      文字识别
    </label>
    <select v-if="ocr" v-model="language" aria-label="OCR 识别语言">
      <option value="">自动识别</option>
      <option v-for="lang in engine?.languages" :key="lang">{{ lang }}</option>
    </select>
    <span v-if="engine?.available && ocr">
      {{ engine.engine === 'vision' ? '系统 Vision' : 'Tesseract' }} ·
      {{ engine.pdf ? '图片与扫描 PDF' : '仅图片，扫描 PDF 需要 Poppler' }}
    </span>
    <span v-if="engine && !engine.available">可安装本机 Tesseract 和对应语言包后刷新</span>
    <label v-if="!folder">
      图片描述
      <select v-model="model" :title="vision.length ? '使用已加载的视觉模型' : '请先加载本机视觉模型'">
        <option value="">{{ vision.length ? '关闭' : '无本机视觉模型' }}</option>
        <option v-for="item in vision" :value="item" :key="item">{{ item }}</option>
      </select>
    </label>
    <button type="button" @click="refresh">检查能力</button>
  </div>
</template>
<style scoped>
.options,
.options label {
  display: flex;
  gap: 8px;
  align-items: center;
  flex-wrap: wrap;
  font-size: 12px;
  color: var(--muted);
}
.options {
  padding: 6px 0;
}
.options select {
  max-width: 200px;
}
</style>
