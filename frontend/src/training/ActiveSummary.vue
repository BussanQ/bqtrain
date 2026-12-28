<script setup lang="ts">
import { computed, ref, shallowRef, watch, defineAsyncComponent } from 'vue'
import { api, navigate } from '../api'
import { label } from '../words'
import { message } from './session'
import { chatArtifact, modelChatParams, type RunSummary } from './records'

const props = defineProps<{ job: string; media: boolean; active: boolean }>()
const DecisionPreview = defineAsyncComponent(() => import('./DecisionPreview.vue'))
const summary = shallowRef<RunSummary>(),
  failure = ref(''),
  retry = ref(0),
  preview = ref(false)
watch(
  () => [props.job, props.media, props.active, retry.value],
  async (_, __, dispose) => {
    const c = new AbortController()
    dispose(() => c.abort())
    summary.value = undefined
    failure.value = ''
    preview.value = false
    try {
      const path =
        '/api/train/' +
        (props.media ? 'diffusion/' : '') +
        'runs/' +
        encodeURIComponent(props.job) +
        '?summary_only=1'
      const result = await api<RunSummary>(path, undefined, 'GET', undefined, c.signal)
      if (!c.signal.aborted && result?.run?.id === props.job) summary.value = result
    } catch (e) {
      if (!c.signal.aborted) failure.value = message(e)
    }
  },
  { immediate: true }
)
const config = computed(() => summary.value?.config || {})
const ready = computed(() => !props.active && summary.value?.run.artifacts_available)
const artifact = computed(() => summary.value?.run.artifact_path || summary.value?.run.output_dir)
const diff = computed(() => !!chatArtifact(summary.value))
const facts = computed(() => {
  const data = config.value
  const run = summary.value?.run
  const pairs = [
    ['项目', run?.project_name],
    ['基础模型', run?.model_name],
    ['训练数据', run?.dataset_name],
    ['训练方法', data.rl_method || data.training_type || run?.family],
    ['计算后端', run?.backend],
    ['最大训练步数', data.max_steps || data.train_steps],
    ['训练轮次', data.num_epochs],
    ['每批样本数', data.batch_size || data.train_batch_size],
    ['梯度累积步数', data.gradient_accumulation_steps],
    ['学习率', data.learning_rate],
    ['优化器', data.optim],
    ['学习率调度', data.lr_scheduler_type],
    ['上下文长度', data.max_seq_length],
    ['预热步数', data.warmup_steps],
    ['预热比例', data.warmup_ratio],
    ['LoRA Rank', data.lora_r || data.lora_rank],
    ['LoRA Alpha', data.lora_alpha],
    ['LoRA Dropout', data.lora_dropout],
    ['保存间隔', data.save_steps],
    ['随机种子', data.random_seed || data.seed],
  ] as const
  return pairs.filter(([, v]) => typeof v === 'number' || (typeof v === 'string' && !!v.trim()))
})
function toChat(compare: boolean) {
  if (!summary.value) return
  const params = modelChatParams(summary.value, compare)
  if (params) navigate('chat', params)
}
</script>
<template>
  <div v-if="failure" class="ft-warn">
    {{ failure }}
    <button class="ft-link" @click="retry++">重试</button>
  </div>
  <section class="panel ft-column" v-if="summary">
    <details class="ft-detail">
      <summary>本次训练配置</summary>
      <dl class="ft-values">
        <template v-for="[key, value] in facts" :key="key">
          <dt>{{ label(key) }}</dt>
          <dd>{{ value }}</dd>
        </template>
      </dl>
    </details>
    <template v-if="ready">
      <template v-if="diff">
        <p class="ft-note">用相同的提示词对比微调前后的回答。</p>
        <button class="primary" v-if="summary.run.model_name" @click="toChat(true)">对比基座</button>
        <button class="secondary" @click="toChat(false)">试用模型</button>
      </template>
      <button
        v-else-if="config.is_embedding && artifact"
        class="secondary"
        @click="navigate('settings', { tab: 'embedding', model: artifact })"
      >
        用于知识库检索
      </button>
      <template v-else-if="config.is_decision">
        <button class="secondary" @click="preview = !preview">试用决策模型</button>
        <DecisionPreview v-if="preview" :job="job" :layout="String(config.decision_head)" />
      </template>
    </template>
  </section>
</template>
<style scoped>
dd {
  overflow-wrap: anywhere;
  text-align: right;
}
</style>
