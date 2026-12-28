<script setup lang="ts">
import { label as translateUI } from '../words'
import { ref, watch } from 'vue'
import { FlaskConical, Plus, X } from 'lucide-vue-next'
import { api, alertError } from '../api'
import { link as external } from './browser'
import { resumeResearch, researchBase, pathID, type Lane } from './generation'
import type { ResearchRun } from './protocol'
import SourceCitations from './SourceCitations.vue'

const props = defineProps<{ run: ResearchRun; lane: Lane }>()
const plan = ref<ResearchRun['plan']>()
const working = ref(false)
const edited = ref(false)
const status: Record<string, string> = {
  planning: '正在拟定计划',
  awaiting_approval: '请核对研究计划',
  queued: '等待研究',
  running: '正在研究',
  paused: '已暂停',
  cancelling: '正在停止',
  cancelled: '研究已停止',
  failed: '研究失败',
  completed: '研究完成',
}
watch(
  () => [props.run.id, props.run.planRevision] as const,
  () => {
    plan.value = props.run.plan ? JSON.parse(JSON.stringify(props.run.plan)) : undefined
    edited.value = false
  },
  { immediate: true }
)
async function submit(action: 'plan' | 'approve' | 'retry') {
  const r = props.run
  working.value = true
  try {
    const body =
      action === 'plan'
        ? { plan: plan.value, expectedRevision: r.planRevision }
        : action === 'approve'
          ? { planRevision: r.planRevision, planHash: r.planHash }
          : {}
    const result = await api<ResearchRun>(
      researchBase + '/' + pathID(r.id) + '/' + action,
      body,
      action === 'plan' ? 'PUT' : 'POST'
    )
    props.lane.research = result
    if (action === 'retry') void resumeResearch(props.lane, result)
  } catch (err) {
    alertError(err)
  } finally {
    working.value = false
  }
}
</script>
<template>
  <section>
    <h3 class="row">
      <FlaskConical :size="16" />
      {{ translateUI(status[run.status] || run.status) }}
    </h3>
    <p v-if="run.error" class="error">{{ run.error }}</p>
    <form
      v-if="plan && run.status === 'awaiting_approval'"
      @input="edited = true"
      @submit.prevent="submit(edited ? 'plan' : 'approve')"
    >
      <input v-model="plan.title" maxlength="200" required aria-label="计划标题" />
      <div v-for="(step, i) in plan.steps" :key="i" class="step">
        <span>{{ i + 1 }}</span>
        <input v-model="step.title" maxlength="200" required placeholder="步骤名称" />
        <button
          type="button"
          class="icon"
          :disabled="plan.steps.length === 1"
          aria-label="删除步骤"
          @click="
            () => {
              plan?.steps.splice(i, 1)
              edited = true
            }
          "
        >
          <X :size="14" />
        </button>
        <textarea v-model="step.query" maxlength="500" required placeholder="研究问题" />
      </div>
      <div class="row actions">
        <button
          type="button"
          :disabled="plan.steps.length >= (run.config?.budgets?.maxSteps || 30)"
          @click="
            () => {
              plan?.steps.push({ title: '', query: '' })
              edited = true
            }
          "
        >
          <Plus :size="14" />
          添加步骤
        </button>
        <button class="primary" :disabled="working">{{ edited ? '保存计划' : '确认并开始研究' }}</button>
      </div>
    </form>
    <details v-else-if="plan" :open="run.status === 'running'">
      <summary>{{ plan.title }}</summary>
      <ol>
        <li v-for="(step, i) in plan.steps" :key="i">
          {{ step.title }}
          <small>{{ translateUI(status[run.steps?.[i]?.status || ''] || '') }}</small>
        </li>
      </ol>
    </details>
    <small class="muted" v-if="lane.job?.messageId === run.assistantMessageId && run.status === 'running'">
      {{ translateUI(lane.job.phase) }}
    </small>
    <details v-if="run.sources?.length && run.status !== 'completed'">
      <summary>网页来源 · {{ run.sources.length }}</summary>
      <button
        v-for="source in run.sources"
        :key="source.url"
        class="web"
        :title="source.snippet"
        @click="external(source.url).catch(alertError)"
      >
        {{ source.title || source.url }}
      </button>
    </details>
    <SourceCitations
      v-if="run.documentSources?.length"
      :references="run.documentSources.map((r) => ({ ...r, text: r.snippet || '' }))"
    />
    <button
      v-if="['paused', 'failed', 'cancelled'].includes(run.status)"
      class="secondary"
      :disabled="working"
      @click="submit('retry')"
    >
      重试研究
    </button>
  </section>
</template>
<style scoped>
section {
  border: 1px solid var(--border);
  border-radius: 12px;
  background: var(--surface);
  padding: 15px;
  display: grid;
  gap: 12px;
  font-size: 13px;
}
h3 {
  color: var(--accent);
}
form {
  display: grid;
  gap: 12px;
}
.step {
  display: grid;
  grid-template-columns: 22px 1fr 32px;
  align-items: center;
  gap: 6px;
}
textarea {
  grid-column: 2;
  resize: vertical;
  min-height: 58px;
}
summary {
  cursor: pointer;
}
li {
  margin: 6px 0;
  color: var(--muted);
}
.web {
  display: flex;
  text-align: left;
  color: var(--accent);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.actions {
  justify-content: space-between;
}
.error {
  color: var(--danger);
  overflow-wrap: anywhere;
}
</style>
