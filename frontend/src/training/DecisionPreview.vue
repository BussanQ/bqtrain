<script setup lang="ts">
import { computed, onBeforeUnmount, onDeactivated, ref, shallowRef, watch } from 'vue'
import { Check, Copy, FlaskConical, LoaderCircle, Plus } from 'lucide-vue-next'
import { api, confirmAction, copy } from '../api'
import { diagnostic, label } from '../words'
import { dataURL } from '../chat/attachments'
import { message } from './session'
import {
  draftQuestion,
  exampleDraft,
  examples,
  exampleTitles,
  parseDraft,
  toRequest,
  type DecisionReply,
  type DecisionRequest,
  type Example,
} from './decision'
import DecisionQuestion from './DecisionQuestion.vue'
import { fmt } from './metrics'

const props = defineProps<{
  job?: string
  model?: string
  layout?: string
  endpoint?: string
  published?: boolean
  localAPI?: string
}>()
const layoutName = computed(
  () =>
    (({ laya: 'Laya', d1: 'd1', SystemOne: 'SystemOne' }) as Record<string, string>)[props.layout || ''] || 'Clef'
)
const example = ref<Example | ''>('')
const form = ref(exampleDraft('color', label))
const raw = ref('')
const jsonMode = ref(false)
const media = shallowRef<File[]>([])
const upload = ref<HTMLInputElement>()
const result = shallowRef<DecisionReply>()
const submitted = shallowRef<DecisionRequest>()
const preview = shallowRef<{ payload: Record<string, unknown>; published: boolean; curl?: string }>()
const previewText = computed(() => {
  if (!preview.value) return ''
  const payload = { ...preview.value.payload }
  for (const k of ['images', 'audio']) {
    const parts = payload[k]
    if (Array.isArray(parts)) payload[k] = parts.map((data: string) => data.split(',', 1)[0] + ',…')
  }
  return JSON.stringify(payload, null, 2)
})
const elapsed = ref(0)
const answers = computed(() => {
  const r = result.value
  if (!r) return []
  return Object.entries(r.answers || { question: r }).flatMap(([id, answer]) => {
    if (!answer || typeof answer !== 'object') return []
    const question = submitted.value?.questions[id]
    const choices = Object.entries(answer.probabilities || {})
      .filter(([, v]) => Number.isFinite(v) && v >= 0 && v <= 1)
      .sort((a, b) => b[1] - a[1])
    const max =
      question?.type === 'score' && Array.isArray(question.criteria) ? question.criteria.length - 1 : undefined
    return [{ id, answer, choices, max }]
  })
})
const error = ref('')
const task = ref<'preview' | 'run' | ''>('')
const busy = computed(() => !!task.value)
let request: AbortController | undefined
function stop() {
  request?.abort()
  request = undefined
  task.value = ''
}
function reset() {
  stop()
  error.value = ''
  preview.value = undefined
  submitted.value = undefined
  result.value = undefined
}
watch([form, raw, media, () => props.model, () => props.endpoint, () => props.job, () => props.published], reset, {
  deep: true,
  flush: 'sync',
})
onBeforeUnmount(stop)
onDeactivated(stop)
function setMedia(e: Event) {
  const input = e.target as HTMLInputElement
  media.value = Array.from(input.files || [])
}
function add() {
  let i = form.value.questions.length + 1
  while (form.value.questions.some((q) => q.id === 'q' + i)) i++
  form.value.questions.push(draftQuestion('q' + i))
}
function problem(e: unknown) {
  error.value = e instanceof SyntaxError ? label('请检查状态、问题和选项的 JSON 格式。') : diagnostic(message(e))
}
function swap(toJSON: boolean) {
  if (jsonMode.value === toJSON) return
  try {
    if (toJSON) raw.value = JSON.stringify(toRequest(form.value), null, 2)
    else form.value = parseDraft(raw.value)
    jsonMode.value = toJSON
    error.value = ''
  } catch (e) {
    problem(e)
  }
}
function loadExample() {
  if (!example.value) return
  form.value = exampleDraft(example.value, label)
  jsonMode.value = false
  raw.value = ''
  example.value = ''
  media.value = []
  if (upload.value) upload.value.value = ''
}
async function submit(operation: 'run' | 'preview') {
  if (busy.value) return
  const active = new AbortController()
  request = active
  task.value = operation
  error.value = ''
  if (operation === 'run') result.value = undefined
  try {
    const base = toRequest(jsonMode.value ? parseDraft(raw.value) : form.value)
    const files = media.value
    if (files.length > 8 || files.reduce((n, f) => n + f.size, 0) > 20 * 1024 * 1024)
      throw new Error('最多 8 个文件，合计不能超过 20 MiB')
    if (files.some((f) => !/^image\/|^audio\//.test(f.type))) throw new Error('请选择本机图片或音频文件。')
    if (
      operation === 'run' &&
      props.endpoint &&
      !(await confirmAction('将把状态、问题及选择的媒体发送至 ' + props.endpoint + '。', '允许本次外部决策？'))
    )
      return
    if (request !== active) return
    const payload = {
      model: props.model,
      job_id: props.job,
      ...base,
      images: files.some((f) => f.type.startsWith('image/'))
        ? await Promise.all(files.filter((f) => f.type.startsWith('image/')).map(dataURL))
        : undefined,
      audio: files.some((f) => f.type.startsWith('audio/'))
        ? await Promise.all(files.filter((f) => f.type.startsWith('audio/')).map(dataURL))
        : undefined,
    }
    if (request !== active) return
    if (operation === 'preview') {
      const v = await api<NonNullable<typeof preview.value>>(
        '/api/settings/systemone/preview',
        payload,
        'POST',
        {},
        active.signal
      )
      if (request === active) preview.value = v
      return
    }
    const question = base.questions.question
    const single = props.job && Object.keys(base.questions).length === 1 && question
    const body = single
      ? { ...payload, questions: undefined, ...question }
      : { ...payload, allow_external: !!props.endpoint }
    const started = performance.now()
    const response = await api<DecisionReply>(
      props.model ? '/api/inference/systemone' : '/api/train/decision/score',
      body,
      'POST',
      {},
      active.signal
    )
    if (request !== active) return
    elapsed.value = performance.now() - started
    submitted.value = base
    result.value = response
  } catch (e) {
    if (request === active) problem(e)
  } finally {
    if (request === active) stop()
  }
}
function keyboard(e: KeyboardEvent) {
  if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !e.isComposing && !e.repeat) {
    e.preventDefault()
    e.stopPropagation()
    void submit('run')
  }
}
</script>
<template>
  <details
    class="ft decision panel"
    @keydown="keyboard"
    @toggle="!($event.target as HTMLDetailsElement).open && stop()"
  >
    <summary>试用 {{ layoutName }} 决策模型</summary>
    <div class="ft-column">
      <p class="ft-note">{{ endpoint ? '外部模型 · ' + endpoint : '评分会临时加载本机权重，结束后释放。' }}</p>
      <fieldset :disabled="busy" class="ft-column">
        <div class="ft-split">
          <div class="ft-pills">
            <button type="button" :aria-pressed="!jsonMode" :class="{ active: !jsonMode }" @click="swap(false)">
              表单
            </button>
            <button type="button" :aria-pressed="jsonMode" :class="{ active: jsonMode }" @click="swap(true)">
              JSON
            </button>
          </div>
          <div class="ft-row">
            <select v-model="example" aria-label="决策示例">
              <option value="">选择示例</option>
              <option v-for="key of examples" :key="key" :value="key">{{ label(exampleTitles[key]) }}</option>
            </select>
            <button type="button" class="secondary" :disabled="!example" @click="loadExample">应用示例</button>
          </div>
        </div>
        <template v-if="jsonMode">
          <label class="ft-label">
            编辑状态与问题（JSON）
            <textarea v-model="raw" class="mono" spellcheck="false" rows="12" />
          </label>
          <p class="ft-note">编辑 state 和 questions。模型、连接权限和附件使用当前界面的选择。</p>
        </template>
        <template v-else>
          <label class="ft-check">
            <input type="checkbox" v-model="form.structured" />
            状态使用 JSON
          </label>
          <label class="ft-label">
            待判断的状态
            <textarea v-model="form.state" rows="3" :spellcheck="!form.structured" />
          </label>
          <DecisionQuestion
            v-for="(_, i) in form.questions"
            :key="i"
            v-model="form.questions[i]"
            :index="i"
            :remove="form.questions.length > 1"
            @remove="form.questions.splice(i, 1)"
          />
          <button type="button" class="ft-link" :disabled="form.questions.length >= 64" @click="add">
            <Plus :size="14" />
            添加问题
          </button>
        </template>
        <label v-if="layout !== 'laya'" class="ft-label">
          图片和音频（需模型支持）
          <input ref="upload" type="file" multiple accept="image/*,audio/*" @change="setMedia" />
        </label>
      </fieldset>
      <p v-if="error" role="alert" class="ft-error">{{ error }}</p>
      <div class="ft-wrap">
        <button type="button" v-if="busy" class="secondary" @click="stop">
          <LoaderCircle :size="15" class="ft-spin" />
          取消
        </button>
        <template v-else>
          <button type="button" class="primary" @click="submit('run')">
            <FlaskConical :size="15" />
            {{ endpoint ? '提交评分' : '本机评分' }}
          </button>
          <button type="button" class="secondary" @click="submit('preview')">预览请求</button>
          <small class="ft-note">Ctrl / ⌘ + Enter</small>
        </template>
      </div>
      <div class="ft-column" v-if="preview">
        <div class="ft-wrap">
          <button type="button" class="ft-link" @click="copy(JSON.stringify(preview.payload, null, 2))">
            <Copy :size="14" />
            复制请求体
          </button>
          <button v-if="preview.curl && published" type="button" class="ft-link" @click="copy(preview.curl)">
            <Copy :size="14" />
            复制为 cURL
          </button>
        </div>
        <p class="ft-note" v-if="preview.curl && published">
          在 Bash 或 zsh 中将 BQTRAIN_API_BASE 设为包含 /v1 的接口地址，将密钥放在 BQTRAIN_API_KEY 中。
          <code v-if="localAPI">{{ localAPI }}</code>
        </p>
        <p class="ft-note" v-else-if="!endpoint">为本机模型开放 API 后可以复制 cURL 请求。</p>
        <p class="ft-note" v-if="media.length">预览省略了媒体编码，复制时会包含所选文件的完整内容。</p>
        <pre class="ft-code">{{ previewText }}</pre>
      </div>
      <div v-if="result" class="ft-column" aria-live="polite">
        <div class="ft-split">
          <b>
            <Check :size="14" />
            决策结果
          </b>
          <small>
            {{ fmt(elapsed, 0) }} ms
            <span v-if="result.usage?.input_tokens || result.usage?.prompt_tokens">
              · {{ fmt(result.usage.input_tokens ?? result.usage.prompt_tokens) }} 输入 token
            </span>
          </small>
        </div>
        <div class="answers" v-for="{ id, answer, choices, max } in answers" :key="id">
          <span class="id">{{ id }}</span>
          <b v-if="answer.choice != null">模型选择 {{ answer.choice }}</b>
          <b v-else-if="typeof answer.score === 'number'">
            等级评分 {{ answer.score.toFixed(3) }}
            <span v-if="max !== undefined">/ {{ max }}</span>
          </b>
          <b v-else-if="typeof answer.noul === 'number'">
            {{ answer.noul >= 0.5 ? '是' : '否' }} · 为真的概率 {{ (answer.noul * 100).toFixed(2) }}%
          </b>
          <b v-else-if="answer.answer != null">{{ answer.answer }}</b>
          <div v-for="[name, prob] in choices" :key="name" class="distribution">
            <span class="truncate" :title="answer.legend?.[name] || name">
              {{ answer.legend?.[name] || name }}
            </span>
            <progress :value="prob" max="1" />
            <span>{{ (prob * 100).toFixed(2) }}%</span>
          </div>
        </div>
        <details>
          <summary>原始响应</summary>
          <pre class="ft-code">{{ JSON.stringify(result, null, 2) }}</pre>
        </details>
      </div>
    </div>
  </details>
</template>
<style scoped>
.decision {
  min-width: 0;
  font-size: 13px;
}
summary {
  cursor: pointer;
  font-weight: 550;
}
summary + .ft-column {
  margin-top: 14px;
}
fieldset {
  border: 0;
  padding: 0;
  margin: 0;
}
.ft-code {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 300px;
  overflow: auto;
}
.ft-column {
  min-width: 0;
}
select {
  min-width: 0;
  max-width: 220px;
}
.answers {
  display: grid;
  gap: 7px;
}
.id {
  color: var(--muted);
  overflow-wrap: anywhere;
}
.distribution {
  display: grid;
  grid-template-columns: minmax(42px, 1fr) minmax(50px, 2fr) 62px;
  align-items: center;
  gap: 8px;
  font-variant-numeric: tabular-nums;
}
.distribution span:last-child {
  text-align: right;
}
progress {
  width: 100%;
  height: 8px;
  accent-color: var(--accent);
}
</style>
