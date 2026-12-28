<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowDownToLine, Boxes, ChevronRight, CloudDownload, RefreshCw, Trash2 } from 'lucide-vue-next'
import { api, confirmAction, navigate, notify, route } from '../api'
import { bytes, id, useAction, useLoad } from '../workspace/common'
type Model = {
  repo_id: string
  path: string
  model_format: string
  format_variant: string
  loaded: boolean
  partial: boolean
  size_bytes: number
  name: string
  api_id?: string
}
type Download = {
  repo_id: string
  variant: string
  expected_bytes: number
  downloaded_bytes: number
  generation: number
  state: string
  error?: string
}
type Plan = { repo_id: string; revision: string; variants: { id: string; size: number }[] }
const models = ref<Model[]>([]),
  rules = ref<string[]>([]),
  jobs = ref<Download[]>([])
const repo = ref(route.params.model || ''),
  token = ref(''),
  search = ref(''),
  engine = ref('auto'),
  context = ref(4096)
const preview = ref<Plan>(),
  selection = ref('')
const visible = computed(() =>
  models.value.filter((v) => (v.repo_id + ' ' + v.name).toLowerCase().includes(search.value.trim().toLowerCase()))
)
const headers = () => (token.value ? { 'X-HF-Token': token.value } : undefined)
const { busy, perform } = useAction()
const { reload, error, loading } = useLoad(async () => {
  const [state, history] = await Promise.all([
    api('/api/account/models'),
    api('/api/hub/active-downloads?history=true'),
  ])
  models.value = state.items
  rules.value = state.rules
  jobs.value = [
    ...history.downloads,
    ...(history.history || []).filter((item: Download) => item.state === 'error'),
  ].slice(0, 12)
}, 3000)
watch([repo, token], () => {
  preview.value = undefined
})
function inspect() {
  perform(async () => {
    preview.value = undefined
    const name = repo.value.trim()
    const plan = await api<Plan>('/api/account/model-plan', { repo_id: name }, 'POST', headers())
    if (name !== repo.value) return
    selection.value = plan.variants[0]?.id || ''
    preview.value = plan
  })
}
function download() {
  const plan = preview.value
  if (!plan) return
  perform(async () => {
    await api(
      '/api/hub/download',
      { repo_id: plan.repo_id, gguf_variant: selection.value, revision: plan.revision, hub_source: 'huggingface' },
      'POST',
      headers()
    )
    preview.value = undefined
    token.value = ''
    notify('正在下载到当前账号')
    await reload()
  })
}
function cancel(row: Download) {
  perform(async () => {
    await api('/api/hub/download/cancel', {
      repo_id: row.repo_id,
      gguf_variant: row.variant,
      generation: row.generation,
    })
    await reload()
  })
}
function load(row: Model) {
  perform(async () => {
    const body = {
      model_path: row.path,
      max_seq_length: context.value,
      engine: engine.value,
      load_request_id: id(),
    }
    if (row.loaded) await api('/api/inference/unload', body)
    else await api('/api/inference/load', body)
    notify(row.loaded ? '模型已卸载' : '模型已加载，可在对话中使用')
    await reload()
  })
}
function remove(row: Model) {
  perform(async () => {
    if (
      !(await confirmAction(
        '将删除当前账号缓存中的 ' + row.repo_id + ' 及全部量化版本。已保存的训练记录仍保留。',
        '删除模型？'
      ))
    )
      return
    await api('/api/account/remove-model', { path: row.path, confirm: row.repo_id })
    await reload()
  })
}
function train(v: Model) {
  const flow = v.model_format === 'diffusers'
  navigate('train', {
    model: flow ? v.path : v.repo_id,
    model_local_path: v.path,
    mode: flow ? 'diffusion' : 'text',
    model_format: v.model_format,
    gguf_variant: v.format_variant || '',
  })
}
</script>
<template>
  <div class="workspace stack member-library">
    <div class="between">
      <h1>
        <Boxes :size="22" />
        我的模型库
      </h1>
      <button class="secondary" :disabled="loading" @click="reload">
        <RefreshCw :size="15" />
        刷新
      </button>
    </div>
    <p v-if="error" class="failure">{{ error }}</p>
    <section class="panel stack">
      <h2>
        <CloudDownload :size="17" />
        下载模型
      </h2>
      <p class="hint">下载和训练使用自己的缓存。已授权的共享模型也可在对话中直接选择。</p>
      <div v-if="rules.length" class="row">
        <span class="hint">授权范围</span>
        <button
          v-for="rule in rules"
          :key="rule"
          class="secondary"
          :disabled="!rule.includes('/')"
          @click="repo = rule.replace(/\*$/, '')"
        >
          {{ rule }}
        </button>
      </div>
      <form class="row" @submit.prevent="inspect">
        <label class="fill">
          Hugging Face 仓库
          <input required v-model.trim="repo" placeholder="组织/仓库" autocomplete="off" spellcheck="false" />
        </label>
        <label>
          临时访问令牌
          <input v-model.trim="token" type="password" placeholder="可选" autocomplete="off" />
        </label>
        <button class="secondary" :disabled="busy || !repo">检查版本</button>
      </form>
      <div v-if="preview" class="row">
        <span class="badge">版本 {{ preview.revision.slice(0, 12) }}</span>
        <select aria-label="模型版本" v-model="selection">
          <option v-for="v in preview.variants" :key="v.id" :value="v.id">
            {{ v.id || '安全权重与配置' }} · {{ bytes(v.size) }}
          </option>
        </select>
        <button class="primary" :disabled="busy" @click="download">
          <ArrowDownToLine :size="15" />
          确认下载
        </button>
      </div>
      <div v-for="job in jobs" :key="job.generation" class="stack">
        <div class="between">
          <b>{{ job.repo_id }} {{ job.variant }}</b>
          <span>{{ bytes(job.downloaded_bytes) }} / {{ bytes(job.expected_bytes) }}</span>
          <button v-if="job.state === 'running'" :disabled="busy" @click="cancel(job)">取消</button>
        </div>
        <p v-if="job.error" class="failure">{{ job.error }}</p>
        <progress v-else :value="job.downloaded_bytes" :max="job.expected_bytes || 1" />
      </div>
    </section>
    <section class="panel stack">
      <div class="between">
        <h2>账号缓存 · {{ models.length }}</h2>
        <input v-model="search" type="search" aria-label="筛选模型" placeholder="搜索仓库或文件名" />
      </div>
      <div class="row">
        <label>
          加载引擎
          <select v-model="engine">
            <option value="auto">自动选择</option>
            <option>llama.cpp</option>
            <option>mlx-lm</option>
            <option>transformers</option>
          </select>
        </label>
        <label>
          上下文长度
          <input v-model.number="context" type="number" min="256" max="1048576" step="256" />
        </label>
      </div>
      <p v-if="!visible.length" class="hint">
        {{ search ? '没有符合条件的模型' : '输入一个获授权的模型仓库，检查版本后下载。' }}
      </p>
      <div class="between model" v-for="m in visible" :key="m.path">
        <div class="fill">
          <strong>{{ m.repo_id }}</strong>
          <p class="hint">
            {{ m.model_format }} {{ m.format_variant }} · {{ bytes(m.size_bytes) }}
            {{ m.partial ? '· 文件不完整' : '' }}
          </p>
          <code v-if="m.api_id">{{ m.api_id }}</code>
        </div>
        <div class="row">
          <button
            v-if="m.model_format !== 'diffusers'"
            :disabled="busy || m.partial"
            class="secondary"
            @click="load(m)"
          >
            {{ m.loaded ? '卸载' : '加载' }}
          </button>
          <button v-if="m.loaded" class="secondary" @click="navigate('chat', { model: m.api_id || '' })">
            对话
          </button>
          <button class="secondary" :disabled="busy || m.partial" @click="train(m)">
            训练
            <ChevronRight :size="14" />
          </button>
          <button class="icon" title="删除整个仓库缓存" :disabled="m.loaded || busy" @click="remove(m)">
            <Trash2 :size="15" />
          </button>
        </div>
      </div>
    </section>
  </div>
</template>
<style scoped>
.member-library {
  max-width: 1120px;
  margin: auto;
  padding: 24px 28px;
}
h1,
h2 {
  display: flex;
  align-items: center;
  gap: 8px;
}
h1 {
  font-size: 21px;
}
form {
  align-items: end;
}
progress {
  width: 100%;
  height: 6px;
  accent-color: var(--accent);
}
.model {
  padding-block: 12px;
  border-top: 1px solid var(--line);
  overflow-wrap: anywhere;
}
.row,
.between {
  flex-wrap: wrap;
}
.fill {
  flex: 1;
  min-width: min(100%, 210px);
}
</style>
