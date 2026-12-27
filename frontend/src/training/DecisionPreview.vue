<script setup lang="ts">
import { onBeforeUnmount, onDeactivated, ref, watch } from 'vue'
import { FlaskConical, LoaderCircle } from 'lucide-vue-next'
import { api } from '../api'
import { message } from './session'

const props = defineProps<{ job: string }>()
const state = ref('{"object":"晴朗的天空"}')
const instructions = ref('物体是什么颜色？')
const criteria = ref('{"blue":"蓝色","red":"红色"}')
const result = ref<{ choice: string; probabilities: Record<string, number> }>()
const error = ref('')
const busy = ref(false)
let request: AbortController | undefined
function stop() {
  request?.abort()
  request = undefined
  busy.value = false
}
watch([state, instructions, criteria], () => {
  error.value = ''
  result.value = undefined
})
onBeforeUnmount(stop)
onDeactivated(stop)
async function score() {
  const active = new AbortController()
  request = active
  busy.value = true
  error.value = ''
  result.value = undefined
  try {
    const payload = {
      job_id: props.job,
      state: JSON.parse(state.value),
      instructions: instructions.value,
      criteria: JSON.parse(criteria.value),
    }
    const response = await api<{ choice: string; probabilities: Record<string, number> }>(
      '/api/train/decision/score',
      payload,
      'POST',
      undefined,
      active.signal
    )
    if (request === active) result.value = response
  } catch (e) {
    if (request === active) error.value = e instanceof SyntaxError ? '状态和选项应为 JSON 对象。' : message(e)
  } finally {
    if (request === active) stop()
  }
}
</script>

<template>
  <details class="panel ft-column">
    <summary>试用 Clef 决策模型</summary>
    <div class="ft-column">
      <p class="ft-note">一次选择题测试会临时加载本机模型，结束后释放。选项按未经校准的模型分数排序。</p>
      <label class="ft-label">
        状态（JSON）
        <textarea v-model="state" :disabled="busy" rows="2" />
      </label>
      <label class="ft-label">
        问题
        <input v-model.trim="instructions" :disabled="busy" />
      </label>
      <label class="ft-label">
        选项及说明（JSON）
        <textarea v-model="criteria" :disabled="busy" rows="3" />
      </label>
      <p v-if="error" class="ft-error">{{ error }}</p>
      <div class="ft-row">
        <button v-if="busy" class="secondary" @click="stop">
          <LoaderCircle :size="15" class="ft-spin" />
          取消
        </button>
        <button v-else class="primary" @click="score" :disabled="!state || !instructions || !criteria">
          <FlaskConical :size="15" />
          本机评分
        </button>
        <b v-if="result">模型选择 {{ result.choice }}</b>
      </div>
      <dl v-if="result" class="ft-values">
        <template
          v-for="[name, prob] in Object.entries(result.probabilities).sort((a, b) => b[1] - a[1])"
          :key="name"
        >
          <dt>{{ name }}</dt>
          <dd>{{ (prob * 100).toFixed(2) }}%</dd>
        </template>
      </dl>
    </div>
  </details>
</template>
