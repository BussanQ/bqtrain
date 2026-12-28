<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { isPreference, isRL, type TrainForm } from './config'
import { fmt } from './metrics'
import { message } from './session'

const props = defineProps<{ form: TrainForm; rows?: number; parallel: number }>()
defineEmits<{ inspect: [] }>()
const f = computed(() => props.form)
const p = computed(() => f.value.p)
type Guide = {
  batch: number
  rows: number
  validation_rows: number
  pass_steps: number
  suggested: number
  reason: 'pass' | 'floor' | 'cap'
}
const guidance = ref<Guide>(),
  error = ref('')
const canGuide = computed(() => !f.value.resume && !p.value.dataset_streaming && f.value.source !== 's3')
const params = computed(() => {
  const [form, inputs] = [f.value, p.value]
  if (
    !canGuide.value ||
    !props.rows ||
    !inputs.batch_size ||
    !inputs.gradient_accumulation_steps ||
    !props.parallel
  )
    return
  return {
    rows: props.rows,
    batch_size: inputs.batch_size,
    accumulation: inputs.gradient_accumulation_steps,
    data_parallel: props.parallel,
    slice_start: inputs.dataset_slice_start ?? null,
    slice_end: inputs.dataset_slice_end ?? null,
    generations: form.objective === 'grpo' ? form.grpo.num_generations : 1,
    holdout:
      !!inputs.eval_steps &&
      !isPreference(form.objective) &&
      !(form.source === 'hub' ? inputs.eval_split : inputs.local_eval_datasets.length),
  }
})
watch(
  params,
  (value, _, cancel) => {
    guidance.value = undefined
    error.value = ''
    if (!value) return
    let current = true
    const timer = setTimeout(async () => {
      try {
        const result = await api<Guide>('/api/train/step-guidance', value)
        if (current) guidance.value = result
      } catch (e) {
        if (current) error.value = message(e)
      }
    }, 160)
    cancel(() => {
      current = false
      clearTimeout(timer)
    })
  },
  { immediate: true }
)
</script>
<template>
  <div v-if="canGuide" class="ft-note step-guide" aria-live="polite">
    <template v-if="guidance">
      <div class="ft-split">
        <span>
          训练样本 {{ fmt(guidance.rows) }} 行 · 每步 {{ fmt(guidance.batch) }} 行 · 每轮约
          {{ fmt(guidance.pass_steps) }} 步
        </span>
        <button
          v-if="f.bySteps && p.max_steps !== guidance.suggested"
          type="button"
          class="secondary"
          @click="p.max_steps = guidance.suggested"
        >
          采用建议步数 {{ fmt(guidance.suggested) }}
        </button>
      </div>
      <span v-if="guidance.validation_rows">已预留 {{ fmt(guidance.validation_rows) }} 行用于验证。</span>
      <span v-if="!f.bySteps && p.num_epochs > 0">
        预计总步数 {{ fmt(Math.ceil(guidance.pass_steps * p.num_epochs)) }}。
      </span>
      <span v-else-if="guidance.reason === 'floor'">数据较少，建议的 30 步会重复使用样本。请留意验证损失。</span>
      <span v-else-if="guidance.reason === 'cap'">首次运行建议先训练 3,000 步，只覆盖部分数据。</span>
      <span v-if="f.mode === 'text' && !isRL(f.objective) && p.packing">
        序列打包会合并短样本，实际步数可能更少。
      </span>
    </template>
    <span v-else-if="error" class="ft-warn">{{ error }}</span>
    <div v-else-if="!rows" class="ft-split">
      <span>获取训练数据行数后，可估算每轮步数。</span>
      <button type="button" class="ft-link" @click="$emit('inspect')">返回检查格式</button>
    </div>
  </div>
</template>
<style scoped>
.step-guide:empty {
  display: none;
}
.step-guide .ft-split {
  gap: 8px;
  flex-wrap: wrap;
}
</style>
