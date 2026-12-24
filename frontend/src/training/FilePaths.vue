<script setup lang="ts">
import { ref } from 'vue'
import { FolderOpen, LoaderCircle, Plus, Upload, X } from 'lucide-vue-next'
import { alertError, notify, pick, upload } from '../api'
import { type Json, unique } from './config'
const paths = defineModel<string[]>({ required: true })
defineProps<{ title: string; options: { label: string; path: string }[] }>()
const input = ref('')
const files = ref<HTMLInputElement>()
const sending = ref(false)
function add(value: string) {
  if (value.trim()) paths.value = unique([...paths.value, value])
  input.value = ''
}
async function choose() {
  try {
    const path = await pick('file', '选择数据集')
    if (path) add(path)
  } catch (e) {
    alertError(e)
  }
}
async function send() {
  const selected = Array.from(files.value?.files || [])
  if (!selected.length) return
  sending.value = true
  let count = 0
  try {
    for (const file of selected) {
      const data = new FormData()
      data.set('file', file)
      const r = await upload<Json>('/api/hub/datasets/upload', data)
      if (typeof r.stored_path === 'string') {
        add(r.stored_path)
        count++
      }
    }
  } catch (e) {
    alertError(e)
  } finally {
    if (files.value) files.value.value = ''
    sending.value = false
    if (count) notify('已添加 ' + count + ' 个数据文件')
  }
}
</script>
<template>
  <div class="paths">
    <div class="ft-split">
      <span class="ft-label">{{ title }}</span>
      <div class="ft-row">
        <button class="ft-link" @click="choose">
          <FolderOpen :size="15" />
          选择路径
        </button>
        <button class="ft-link" :disabled="sending" title="复制到后端数据集目录" @click="files?.click()">
          <component :is="sending ? LoaderCircle : Upload" :class="{ 'ft-spin': sending }" :size="15" />
          上传副本
        </button>
        <input
          ref="files"
          hidden
          multiple
          type="file"
          accept=".json,.jsonl,.csv,.tsv,.parquet,.arrow,.txt"
          @change="send"
        />
      </div>
    </div>
    <select
      v-if="options.length"
      aria-label="选择已有数据集"
      value=""
      @change="
        add(($event.target as HTMLSelectElement).value)
        ;($event.target as HTMLSelectElement).value = ''
      "
    >
      <option value="">从已上传或生成的数据中选择…</option>
      <option v-for="item in options" :key="item.path" :value="item.path">{{ item.label }}</option>
    </select>
    <div class="ft-row">
      <input
        v-model.trim="input"
        :aria-label="title + '文件路径'"
        spellcheck="false"
        placeholder="输入后端文件路径，按回车添加"
        @keydown.enter.prevent="add(input)"
      />
      <button class="secondary" :disabled="!input" @click="add(input)">
        <Plus :size="15" />
        添加
      </button>
    </div>
    <div v-for="(path, index) in paths" :key="path" class="ft-row file">
      <span class="ft-rest truncate" :title="path">{{ path }}</span>
      <button class="icon" title="从本次训练移除" @click="paths = paths.filter((_, i) => i !== index)">
        <X :size="14" />
      </button>
    </div>
  </div>
</template>
<style scoped>
.paths {
  display: grid;
  gap: 9px;
  min-width: 0;
}
.file {
  background: var(--soft);
  border-radius: 8px;
  padding: 3px 5px 3px 12px;
  font-size: 12px;
}
.file span {
  direction: rtl;
  text-align: left;
}
</style>
