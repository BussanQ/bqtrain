<script setup lang="ts">
import { computed, onBeforeUnmount, onDeactivated, ref, watch } from 'vue'
import { Search, LoaderCircle, LockKeyhole } from 'lucide-vue-next'
import { api } from '../api'
import { user } from '../web'
import { headers } from './config'
import { fmt } from './metrics'
import { localPath, repositoryName, type CatalogRow, type Kind, type Footprint } from './catalog'
import TrainingMemory from './TrainingMemory.vue'
const props = defineProps<{ kind: Kind; token: string; budget?: { key: keyof Footprint; limit?: number } }>()
const emit = defineEmits<{ choose: [value: CatalogRow] }>()
type Results = { rows: CatalogRow[]; mirror: boolean; token_rejected: boolean }
const models = computed(() => props.kind === 'models')
const query = ref(''),
  sort = ref('downloads'),
  result = ref<Results>(),
  busy = ref(false),
  error = ref('')
const panel = ref<HTMLDetailsElement>()
const id = computed(() => repositoryName(query.value, props.kind))
let controller: AbortController | undefined
function reset() {
  controller?.abort()
  controller = undefined
  busy.value = false
  error.value = ''
  result.value = undefined
}
watch([query, sort, () => props.token, () => props.kind], reset, { flush: 'sync' })
onDeactivated(reset)
onBeforeUnmount(reset)
function choose(row: CatalogRow) {
  if (models.value && row.format === 'peft') return
  emit('choose', row)
  if (panel.value) panel.value.open = false
}
async function find(resolve = false) {
  reset()
  const value = query.value.trim()
  if (
    (resolve && !id.value) ||
    (!id.value &&
      (localPath(value) ||
        value.startsWith('~') ||
        value.includes('://') ||
        value.includes('\\') ||
        value.includes('?') ||
        value.includes('#')))
  ) {
    error.value = '请只输入 Hub 名称或关键词，勿输入本机路径和网址'
    return
  }
  const request = new AbortController()
  controller = request
  busy.value = true
  try {
    const response = await api<Results>(
      '/api/train/catalog',
      { kind: props.kind, query: id.value || value, resolve, sort: sort.value },
      'POST',
      headers(props.token),
      request.signal
    )
    if (request.signal.aborted) return
    result.value = response
  } catch (e) {
    if (!request.signal.aborted) error.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (controller === request) busy.value = false
  }
}
</script>
<template>
  <details
    v-if="!models || !user || user.owner"
    ref="panel"
    class="ft-wide ft-detail train-hub"
    @toggle="!panel?.open && reset()"
  >
    <summary>{{ models ? '在线搜索基础模型' : '在线搜索训练数据集' }}</summary>
    <div class="ft-column">
      <div class="ft-wrap">
        <input
          type="search"
          v-model="query"
          maxlength="193"
          aria-label="搜索训练仓库"
          placeholder="名称、关键词或 Hugging Face 仓库首页"
          @keydown.enter.prevent="find()"
        />
        <select v-model="sort" aria-label="训练仓库排序">
          <option value="downloads">下载量</option>
          <option value="likes">点赞数</option>
          <option value="lastModified">最近更新</option>
          <option value="trendingScore">趋势</option>
        </select>
        <button type="button" class="secondary" :disabled="busy" @click="find()">
          <component :is="busy ? LoaderCircle : Search" :class="{ 'ft-spin': busy }" :size="14" />
          搜索仓库
        </button>
        <button type="button" v-if="id" class="ft-link" :disabled="busy" @click="find(true)">核对完整标识</button>
        <button type="button" class="ft-link" v-if="busy" @click="reset">取消</button>
      </div>
      <p v-if="error" class="ft-error">{{ error }}</p>
      <p class="ft-warn" v-if="result?.token_rejected">令牌未获接受，当前仅列出公开仓库。请检查访问令牌。</p>
      <p v-if="result?.mirror" class="ft-note">来自已配置的 Hub 镜像</p>
      <p v-if="result && !result.rows.length" class="ft-note">没有匹配的训练仓库。</p>
      <div v-if="result?.rows.length" class="ft-scroll repositories">
        <button
          type="button"
          v-for="row in result.rows"
          :key="row.id"
          :disabled="models && row.format === 'peft'"
          @click="choose(row)"
        >
          <b>
            <LockKeyhole v-if="row.private || row.gated" :size="14" />
            {{ row.id }}
          </b>
          <span class="ft-wrap">
            <small v-if="row.pipeline_tag">{{ row.pipeline_tag }}</small>
            <small v-if="row.format || row.library_name">{{ row.format || row.library_name }}</small>
            <small v-if="row.downloads != null">下载 {{ fmt(row.downloads, 0) }}</small>
            <small v-if="row.likes != null">♥ {{ fmt(row.likes, 0) }}</small>
            <small v-if="row.format === 'peft' && models">适配器不能作为基座</small>
            <small v-if="row.gated">需先获得仓库访问权</small>
            <TrainingMemory :estimate="row.memory" :budget="budget" />
          </span>
        </button>
      </div>
      <p class="ft-note">
        点击搜索才会连接已配置的 Hugging Face 源。选择结果只会填入训练配置，不会立即下载权重或数据。
      </p>
    </div>
  </details>
</template>
<style scoped>
.train-hub input {
  flex: 1 1 188px;
}
.train-hub select {
  width: auto;
  flex: 0 1 auto;
}
.repositories {
  display: grid;
  gap: 3px;
  max-height: 290px;
  overflow: auto;
}
.repositories button {
  display: grid;
  gap: 6px;
  width: 100%;
  height: auto;
  text-align: left;
  justify-content: start;
  border: 1px solid var(--line);
  padding: 9px;
  white-space: normal;
}
.repositories b {
  overflow-wrap: anywhere;
  font-weight: 550;
}
.repositories b svg {
  margin-right: 5px;
}
.repositories small {
  color: var(--muted);
}
</style>
