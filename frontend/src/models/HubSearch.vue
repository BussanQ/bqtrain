<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, watch } from 'vue'
import {
  ArrowRight,
  Box,
  Database,
  Download,
  Heart,
  Search,
  Filter,
  AlertTriangle,
  LockKeyhole,
  LoaderCircle,
  RotateCw,
} from 'lucide-vue-next'
import { useCapacity } from './useCapacity'
import { fitsRepo } from './capacity'
import { chatDisplay } from '../chat/conversation'
import { navigate } from '../api'
import { errorText, fmtCount, repoId, taskName, tasks, type HubRecord, type Kind } from './catalog'
import { hubSource, searchHub, type HubSource } from './hub'

const props = defineProps<{ kind: Kind; installed?: Set<string>; initialQuery?: string }>()
const emit = defineEmits<{ select: [record: HubRecord] }>()
const isModels = computed(() => props.kind === 'models')
const source = ref<HubSource>()
const records = ref<HubRecord[]>([])
const capacity = useCapacity()
const matching = computed(() =>
  isModels.value && chatDisplay.fitOnly ? records.value.filter((r) => fitsRepo(capacity.value, r)) : records.value
)
const search = ref(props.initialQuery || '')
const author = ref('')
const task = ref('')
const filter = ref('')
const selectedSort = ref('')
const canRank = computed(() => isModels.value && !!search.value.trim())
const sort = computed({
  get: () => selectedSort.value || (canRank.value ? 'relevance' : 'downloads'),
  set: (value: string) => (selectedSort.value = value === 'relevance' ? '' : value),
})
const page = ref(1)
const cursor = ref('')
let active = true
const more = ref(false)
const busy = ref(false)
const error = ref('')
const showFilters = ref(false)
const direct = computed(() => repoId(search.value))
const excluded = new Set(['safetensors', 'transformers', 'license:apache-2.0', 'license:mit', 'region:us', 'en'])
const datasetFilters: Record<string, string> = {
  'task_categories:text-generation': '文本生成',
  'task_categories:question-answering': '问答',
  'task_categories:image-classification': '图像分类',
  'task_categories:automatic-speech-recognition': '语音识别',
  'task_categories:translation': '翻译',
  'task_categories:text-classification': '文本分类',
  'format:parquet': 'Parquet',
  'format:json': 'JSON',
  'format:csv': 'CSV',
  'language:zh': '中文',
  'language:en': '英文',
}
const modelFilters: Record<string, string> = {
  gguf: 'GGUF',
  mlx: 'MLX',
  safetensors: 'Safetensors',
  peft: 'LoRA / PEFT',
  diffusers: 'Diffusers',
  transformers: 'Transformers',
  unsloth: 'Unsloth',
  zh: '中文',
}
function tags(item: HubRecord) {
  return [
    item.pipeline_tag && translateUI(taskName(item.pipeline_tag)),
    item.library_name,
    ...(item.tags || []).filter(
      (tag) =>
        !excluded.has(tag) &&
        tag !== item.pipeline_tag &&
        !tag.startsWith('base_model:') &&
        !tag.startsWith('arxiv:')
    ),
  ]
    .filter((tag, i, arr) => !!tag && arr.indexOf(tag) === i)
    .slice(0, 4)
}
function resetFilters() {
  task.value = filter.value = author.value = ''
  selectedSort.value = ''
  fetchPage()
}
let controller: AbortController | undefined
let timer: number | undefined
function resetPage() {
  page.value = 1
  cursor.value = ''
  more.value = false
  records.value = []
}
async function fetchPage(append = false) {
  if (!active) return
  clearTimeout(timer)
  controller?.abort()
  const request = new AbortController()
  controller = request
  error.value = ''
  busy.value = true
  if (!append) resetPage()
  if ([search.value, author.value].some((s) => /^(?:[./~]|ref:|[A-Za-z]:[\\/])/.test(s.trim()))) {
    busy.value = false
    error.value = '在线目录只接受仓库名和检索词。请在本地页面添加文件。'
    return
  }
  let timedOut = false
  const timeout = window.setTimeout(() => {
    timedOut = true
    request.abort()
  }, 25000)
  try {
    const endpoint = await hubSource(request.signal)
    if (request.signal.aborted) return
    // A source change between pages invalidates both the cursor and the rows.
    if (append && (source.value?.base !== endpoint.base || source.value.name !== endpoint.name)) {
      resetPage()
      append = false
    }
    source.value = endpoint
    const opts = {
      search: direct.value || search.value,
      author: author.value,
      task: task.value,
      filter: filter.value,
      sort: sort.value,
      page: page.value,
      cursor: cursor.value,
    }
    const result = await searchHub(endpoint, props.kind, opts, request.signal)
    if (request.signal.aborted) return
    const previous = records.value.length
    const merged = append ? [...records.value, ...result.records] : result.records
    records.value = [...new Map(merged.map((r) => [r.id, r])).values()]
    // A native filtered page can be empty while Link advances past it.
    const advancing = endpoint.native && endpoint.modelScope && result.page > opts.page
    more.value = result.more && (!append || advancing || !!result.cursor || records.value.length > previous)
    page.value = result.page
    cursor.value = result.cursor
  } catch (e) {
    if (!request.signal.aborted) error.value = translateUI('目录查询失败。') + errorText(e)
  } finally {
    clearTimeout(timeout)
    if (controller === request && timedOut) error.value = '请求超时，请重试或切换仓库源。'
    if (controller === request) busy.value = false
  }
}
watch(
  () => props.initialQuery,
  (value) => {
    search.value = value || ''
  }
)
watch(
  [search, author],
  () => {
    if (!active) return
    clearTimeout(timer)
    controller?.abort()
    busy.value = true
    timer = window.setTimeout(() => fetchPage(), 450)
  },
  // Resetting the filters immediately fetches and clears this debounce.
  { flush: 'sync' }
)
function submit() {
  if (direct.value) emit('select', records.value.find((r) => r.id === direct.value) || { id: direct.value })
  else fetchPage()
}
onMounted(() => fetchPage())
function stop() {
  active = false
  clearTimeout(timer)
  controller?.abort()
}
onDeactivated(stop)
onActivated(() => {
  if (!active) {
    active = true
    fetchPage()
  }
})
onBeforeUnmount(stop)
</script>
<template>
  <section>
    <form class="tools" @submit.prevent="submit">
      <label class="search-field">
        <Search :size="16" />
        <input
          type="search"
          v-model="search"
          :aria-label="isModels ? '搜索模型' : '搜索数据集'"
          :placeholder="isModels ? '搜索模型，或输入作者/模型名' : '搜索数据集，或输入作者/数据集名'"
        />
      </label>
      <button v-if="direct" class="primary" type="submit">
        打开仓库
        <ArrowRight :size="15" />
      </button>
      <select v-model="sort" aria-label="排序" @change="fetchPage()">
        <option v-if="canRank" value="relevance">相关度</option>
        <option value="downloads">下载最多</option>
        <option value="likes">收藏最多</option>
        <option value="lastModified">最近更新</option>
        <option value="createdAt">最近发布</option>
        <option value="trendingScore">趋势</option>
      </select>
      <button
        type="button"
        class="secondary"
        :class="{ ok: showFilters || !!filter || !!author || !!task }"
        :aria-expanded="showFilters"
        @click="showFilters = !showFilters"
      >
        <Filter :size="14" />
        筛选
      </button>
      <button
        type="button"
        class="icon"
        aria-label="刷新目录"
        title="刷新目录"
        :disabled="busy"
        @click="fetchPage()"
      >
        <RotateCw :size="16" :class="{ spin: busy }" />
      </button>
    </form>
    <div v-if="showFilters" class="tools">
      <label v-if="isModels" class="row">
        <input v-model="chatDisplay.fitOnly" type="checkbox" />
        隐藏已知超出容量的模型
      </label>
      <select v-if="isModels" v-model="task" aria-label="任务类型" @change="fetchPage()">
        <option value="">全部任务</option>
        <option v-for="(label, value) in tasks" :key="value" :value="value">{{ translateUI(label) }}</option>
      </select>
      <select v-model="filter" aria-label="标签" @change="fetchPage()">
        <option value="">全部标签</option>
        <option v-for="(label, value) in isModels ? modelFilters : datasetFilters" :key="value" :value="value">
          {{ translateUI(label) }}
        </option>
      </select>
      <label class="search-field">
        <input type="search" v-model="author" aria-label="作者或组织" placeholder="按作者或组织筛选" />
      </label>
      <button type="button" @click="resetFilters">重置</button>
    </div>
    <div class="wrap-row provenance">
      <span class="hint">
        {{ source?.name || 'Hub' }} ·
        {{ records.length ? '已显示 ' + records.length + ' 个仓库' : busy ? '正在获取目录' : '仓库目录' }}
      </span>
      <button class="link" @click="navigate('settings', { tab: 'hub' })">下载源设置</button>
    </div>
    <div v-if="error" class="error-box">
      <AlertTriangle :size="16" />
      <span class="push">{{ translateUI(error) }}</span>
      <button class="link" @click="fetchPage()">重试</button>
    </div>
    <div v-if="busy && !records.length" class="empty">
      <LoaderCircle :size="24" class="spin ok" />
      <p>正在检索{{ source?.name ? ' ' + source.name : '' }}…</p>
    </div>
    <div v-else-if="!error && !records.length" class="empty panel">
      <div class="empty-mark"><Search :size="21" /></div>
      <h3>没有匹配的仓库</h3>
      <p>调整筛选条件，或在搜索框中输入完整仓库 ID。</p>
      <button class="secondary" @click="resetFilters">清除筛选</button>
    </div>
    <div v-else class="results">
      <button v-if="matching.length < records.length" @click="chatDisplay.fitOnly = false">
        已按设备容量隐藏 {{ records.length - matching.length }} 个仓库 · 全部显示
      </button>
      <button class="repo" v-for="item in matching" :key="item.id" :title="item.id" @click="emit('select', item)">
        <span class="repo-top">
          <span class="mark"><component :is="isModels ? Box : Database" :size="18" /></span>
          <span class="push">
            <span class="meta truncate">{{ item.author || item.id.split('/')[0] }}</span>
            <strong class="truncate">{{ item.id.split('/').at(-1) }}</strong>
          </span>
          <LockKeyhole v-if="item.gated || item.private" :size="14" class="muted" title="需要访问授权" />
          <ArrowRight class="arrow" :size="16" />
        </span>
        <span class="chips">
          <span v-if="installed?.has(item.id.toLowerCase())" class="pill positive">已在本地</span>
          <span v-for="tag in tags(item)" :key="tag" class="pill">{{ tag }}</span>
        </span>
        <span class="meta">
          <span title="近 30 天下载量">
            <Download :size="13" />
            {{ fmtCount(item.downloads) }}
          </span>
          <span title="收藏数">
            <Heart :size="13" />
            {{ fmtCount(item.likes) }}
          </span>
          <span v-if="item.safetensors?.total">{{ fmtCount(item.safetensors.total) }} 参数</span>
          <span class="push" />
          <span v-if="item.lastModified">{{ item.lastModified.slice(0, 10) }}</span>
        </span>
      </button>
    </div>
    <div v-if="more" class="more">
      <button class="secondary" :disabled="busy" @click="fetchPage(true)">
        <LoaderCircle v-if="busy" :size="15" class="spin" />
        加载更多
      </button>
    </div>
  </section>
</template>
<style scoped>
.provenance {
  justify-content: space-between;
  margin: 0 0 13px;
}
.results {
  display: grid;
  gap: 12px;
  grid-template-columns: repeat(auto-fill, minmax(min(330px, 100%), 1fr));
}
.repo {
  text-align: left;
  align-items: stretch;
  flex-direction: column;
  gap: 15px;
  background: var(--surface);
  border: var(--cat-line);
  border-radius: 12px;
  padding: 17px;
}
.repo:hover {
  background: var(--surface);
  border-color: var(--accent);
}
.repo-top {
  display: flex;
  align-items: center;
  gap: 11px;
  overflow: hidden;
}
.repo-top .meta {
  display: block;
  margin-bottom: 4px;
}
.repo-top strong {
  display: block;
  font-size: 14px;
  font-weight: 600;
}
.arrow {
  color: var(--muted);
}
.repo:hover .arrow {
  color: var(--accent);
  transform: translateX(2px);
}
.chips {
  display: flex;
  align-items: center;
  gap: 6px;
  height: 22px;
  overflow: hidden;
}
.chips .pill {
  flex-shrink: 0;
}
.more {
  text-align: center;
  margin: 18px auto;
}
</style>
