<script setup lang="ts" generic="T extends Record<string, unknown>">
import { label as translateUI } from '../words'
type Field = [
  key: keyof T & string,
  label: string,
  min?: number,
  max?: number,
  step?: number | 'any',
  hint?: string,
]
defineProps<{ target: T; fields: Field[] }>()
</script>
<template>
  <label v-for="[k, title, min, max, step, hint] in fields" :key="k" class="ft-label">
    {{ translateUI(title) }}
    <input
      v-model.number="target[k]"
      type="number"
      :name="k"
      :min="min"
      :max="max"
      :step="step ?? 1"
      :placeholder="hint ?? (target[k] == null ? '自动' : '')"
    />
  </label>
</template>
