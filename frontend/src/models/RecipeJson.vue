<script setup lang="ts">
import { label as translateUI } from '../words'
import { ref, watch } from 'vue'
const props = defineProps<{ modelValue: unknown; rows?: number; label?: string }>()
const emit = defineEmits<{ 'update:modelValue': [value: any] }>()
const text = ref(''),
  problem = ref('')
watch(
  () => props.modelValue,
  (v) => {
    if (!problem.value && text.value) {
      try {
        if (JSON.stringify(JSON.parse(text.value)) === JSON.stringify(v)) return
      } catch {}
    }
    text.value = JSON.stringify(v, null, 2)
    problem.value = ''
  },
  { immediate: true, deep: true }
)
function change(el: HTMLTextAreaElement) {
  try {
    const value = JSON.parse(el.value)
    if (value === null || typeof value !== 'object') throw Error('此处需要 JSON 对象或数组。')
    if (Array.isArray(value) !== Array.isArray(props.modelValue))
      throw Error(Array.isArray(props.modelValue) ? '此处需要数组。' : '此处需要 JSON 对象。')
    problem.value = ''
    emit('update:modelValue', value)
  } catch (e) {
    problem.value = (e as Error).message
  }
  el.setCustomValidity(problem.value)
}
</script>
<template>
  <label class="field json-field">
    <span v-if="label">{{ label }}</span>
    <textarea
      spellcheck="false"
      :rows="rows || 8"
      :aria-label="label || 'JSON'"
      v-model="text"
      @input="change($event.target as HTMLTextAreaElement)"
    />
    <span v-if="problem" class="bad">{{ translateUI(problem) }}</span>
  </label>
</template>
<style scoped>
.json-field textarea {
  font: 12px/1.55 var(--mono);
  tab-size: 2;
  resize: vertical;
  min-height: 80px;
}
.json-field .bad {
  font-size: 12px;
  overflow-wrap: anywhere;
}
</style>
