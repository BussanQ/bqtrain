<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, onActivated, onMounted, ref, watch } from 'vue'
import {
  ArrowDownToLine,
  ChevronRight,
  CircleAlert,
  Database,
  FileSpreadsheet,
  FolderOpen,
  Globe2,
  LoaderCircle,
  RefreshCw,
  Search,
  TableProperties,
  Upload,
  WandSparkles,
} from 'lucide-vue-next'
import { api, nativeOwner, navigate, notify, route } from '../api'
import {
  datasetTrainParams,
  datasetTypeLabel,
  errorText,
  size,
  sources,
  when,
  type LocalDataset,
  type DatasetInfo,
  type HubRecord,
} from './catalog'
import { useTransfers } from './transfers'
import UploadDialog from './DatasetUpload.vue'
import DatasetDialog from './DatasetDialog.vue'
import HubSearch from './HubSearch.vue'
import Downloads from './Downloads.vue'
import './catalog.css'

type Tab = 'local' | 'discover' | 'downloads'
const tabs = [
  { id: 'local' as const, label: '本地数据', icon: FolderOpen },
  { id: 'discover' as const, label: '在线目录', icon: Globe2 },
  { id: 'downloads' as const, label: '下载', icon: ArrowDownToLine },
]
const discovery = ref('')
const tab = ref<Tab>('local')
const rows = ref<LocalDataset[]>([])
const scope = ref('')
const needle = ref('')
const order = ref('recent')
const count = ref(40)
const busy = ref(false)
const error = ref('')
const hovering = ref(false)
const initial = ref<File[]>()
const selected = ref<DatasetInfo>()
const queue = useTransfers('datasets', refresh)
const working = queue.working
const installed = computed(
  () => new Set(rows.value.filter((r) => r.source === 'cache' && !r.partial).map((r) => r.id.toLowerCase()))
)
const filtered = computed(() =>
  rows.value
    .filter(
      (r) =>
        (!scope.value || r.source === scope.value) &&
        (!needle.value ||
          [r.id, r.label, r.path].some((s) => s.toLowerCase().includes(needle.value.toLowerCase().trim())))
    )
    .sort((a, b) =>
      order.value === 'name'
        ? a.label.localeCompare(b.label)
        : order.value === 'rows'
          ? (b.rows || 0) - (a.rows || 0)
          : (b.updated_at || 0) - (a.updated_at || 0)
    )
)
watch([needle, scope, order], () => {
  count.value = 40
})
function reset() {
  scope.value = needle.value = ''
  order.value = 'recent'
}
const detail = (row: LocalDataset): DatasetInfo => ({
  id: row.source === 'cache' ? row.id : row.path,
  name: row.label,
  local: row,
})
function online(remote: HubRecord) {
  selected.value = { id: remote.id, name: remote.id, remote }
}
function choose(files?: FileList | null) {
  hovering.value = false
  initial.value = files ? Array.from(files) : []
}
async function completed(path?: string) {
  initial.value = undefined
  tab.value = 'local'
  reset()
  await refresh()
  if (path) {
    const row = rows.value.find((r) => r.path === path)
    if (row) selected.value = detail(row)
  }
  notify('数据集已上传。')
}
let counter = 0
async function refresh() {
  const ticket = ++counter
  busy.value = true
  error.value = ''
  const warnings: string[] = []
  const [local, downloaded] = await Promise.all([
    api<{ datasets: LocalDataset[] }>('/api/hub/datasets/local').catch((e) => {
      warnings.push('本地数据 · ' + errorText(e))
    }),
    api<{
      cached: (Omit<LocalDataset, 'source' | 'id' | 'label' | 'path'> & {
        repo_id: string
        last_modified?: number
      })[]
    }>('/api/hub/datasets/cached').catch((e) => {
      warnings.push('下载缓存 · ' + errorText(e))
    }),
  ])
  if (ticket !== counter) return
  if (local || downloaded)
    rows.value = [
      ...(local?.datasets || []),
      ...(downloaded?.cached || []).map((c) => ({
        ...c,
        source: 'cache' as const,
        id: c.repo_id,
        label: c.repo_id,
        path: c.cache_path || c.load_cache_path || '',
        updated_at: c.last_modified,
      })),
    ]
  error.value = warnings.join(' · ')
  busy.value = false
}
async function fromRoute() {
  if (route.page !== 'data') return
  selected.value = initial.value = undefined
  hovering.value = false
  reset()
  tab.value = tabs.find((t) => t.id === route.params.tab)?.id || 'local'
  discovery.value = route.params.search || ''
  const key = route.key
  await refresh()
  if (route.key !== key || route.page !== 'data') return
  const target = route.params.dataset
  if (target) {
    const row = rows.value.find(
      (r) => r.id === target || r.path === target || r.path === target.replace(/\/$/, '') + '/parquet-files'
    )
    if (row) selected.value = detail(row)
    else if (!target.startsWith('/') && !target.startsWith('ref:')) online({ id: target })
    else needle.value = target
  } else if (route.params.search) needle.value = route.params.search
}
watch(() => route.key, fromRoute)
let ready = false
onMounted(() => void fromRoute())
onActivated(() => {
  if (ready && !busy.value) void refresh()
  ready = true
})
</script>
<template>
  <div
    class="page catalog dataset-page"
    @dragover.prevent="hovering = !initial && !selected && !!$event.dataTransfer?.types.includes('Files')"
    @drop.prevent="choose($event.dataTransfer?.files)"
  >
    <div class="dropzone" v-if="hovering" @dragleave="hovering = false">
      <Upload :size="26" />
      放开以添加数据文件
    </div>
    <header class="page-head">
      <div>
        <h1>数据集</h1>
        <p class="subtitle">查看原始样本、识别训练格式或准备合成数据</p>
      </div>
      <div class="row">
        <button class="secondary" @click="navigate('recipes')">
          <WandSparkles :size="15" />
          数据配方
        </button>
        <button class="primary" @click="choose()">
          <Upload :size="15" />
          上传数据集
        </button>
      </div>
    </header>
    <nav class="tabs" aria-label="数据集">
      <button v-for="item in tabs" :key="item.id" :class="{ chosen: item.id === tab }" @click="tab = item.id">
        <component :is="item.icon" :size="15" />
        {{ translateUI(item.label) }}
        <em v-if="item.id === 'local' && rows.length">{{ rows.length }}</em>
        <em v-if="item.id === 'downloads' && working.length">{{ working.length }}</em>
      </button>
    </nav>
    <template v-if="tab === 'local'">
      <div class="tools">
        <label class="search-field">
          <Search :size="16" />
          <input type="search" v-model="needle" aria-label="搜索数据集" placeholder="按名称或路径查找" />
        </label>
        <select v-model="scope" aria-label="来源">
          <option value="">全部来源</option>
          <option value="upload">本地上传</option>
          <option value="recipe">数据配方</option>
          <option value="cache">Hub 缓存</option>
        </select>
        <select v-model="order" aria-label="排序">
          <option value="recent">最近更新</option>
          <option value="name">按名称排序</option>
          <option value="rows">已知行数</option>
        </select>
        <button class="icon" title="刷新数据" aria-label="刷新数据" :disabled="busy" @click="refresh">
          <RefreshCw :class="{ spin: busy }" :size="16" />
        </button>
      </div>
      <div v-if="error" class="error-box">
        <CircleAlert :size="16" />
        <span class="push">{{ error }}</span>
        <button class="link" @click="refresh">重试</button>
      </div>
      <div v-if="!filtered.length && !rows.length && !busy && !error" class="welcome">
        <div class="empty upload">
          <div class="empty-mark"><Upload :size="22" /></div>
          <h3>将数据文件拖到这里</h3>
          <p>
            支持 {{ translateUI(datasetTypeLabel(nativeOwner())) }}。上传后可以查看样本和字段，再选择训练格式。
          </p>
          <button class="primary" @click="choose()">选择文件</button>
        </div>
        <div class="options">
          <button class="panel" @click="tab = 'discover'">
            <span class="mark"><Globe2 :size="18" /></span>
            <span class="push">
              <b>浏览在线数据</b>
              <small>查找公开仓库，按任务和格式筛选数据集。</small>
            </span>
            <ChevronRight :size="17" />
          </button>
          <button class="panel" @click="navigate('recipes')">
            <span class="mark"><WandSparkles :size="18" /></span>
            <span class="push">
              <b>生成新数据</b>
              <small>组合种子数据、采样器和模型，创建自己的数据配方。</small>
            </span>
            <ChevronRight :size="17" />
          </button>
        </div>
      </div>
      <div v-else class="cat-table">
        <div v-if="busy && !rows.length" class="empty">
          <LoaderCircle class="spin ok" :size="26" />
          <p>正在读取数据集…</p>
        </div>
        <div v-else-if="!filtered.length" class="empty">
          <span class="empty-mark"><Search :size="19" /></span>
          <h3>没有匹配的数据集</h3>
          <button class="secondary" @click="reset">清除筛选</button>
        </div>
        <div
          v-for="row in filtered.slice(0, count)"
          class="entry"
          :key="row.id + row.path"
          @dblclick="selected = detail(row)"
        >
          <span class="mark">
            <component
              :is="row.source === 'cache' ? Database : row.source === 'recipe' ? WandSparkles : FileSpreadsheet"
              :size="18"
            />
          </span>
          <div class="push">
            <button class="title" :title="row.path" @click="selected = detail(row)">{{ row.label }}</button>
            <div class="meta">
              <span class="pill">{{ sources[row.source] }}</span>
              <span v-if="row.processed_cache" class="pill">Arrow 缓存</span>
              <span v-if="row.partial" class="pill pending">未完成</span>
              <span v-if="row.rows != null">{{ row.rows.toLocaleString() }} 行</span>
              <span v-if="row.metadata?.columns">{{ row.metadata.columns.length }} 列</span>
              <span v-if="row.size_bytes">{{ size(row.size_bytes) }}</span>
              <span v-if="row.updated_at">{{ when(row.updated_at, true) }}</span>
            </div>
          </div>
          <div class="actions">
            <button class="secondary" @click="selected = detail(row)">
              <TableProperties :size="14" />
              {{ row.partial ? '详情' : '预览' }}
            </button>
            <button v-if="!row.partial" @click="navigate('train', datasetTrainParams(detail(row)))">
              训练
              <ChevronRight :size="14" />
            </button>
          </div>
        </div>
      </div>
      <div class="bottom" v-if="filtered.length > count">
        <button class="secondary" @click="count += 40">加载更多</button>
      </div>
    </template>
    <HubSearch
      v-else-if="tab === 'discover'"
      kind="datasets"
      :initial-query="discovery"
      :installed="installed"
      @select="online"
    />
    <Downloads v-else :queue="queue" />
    <UploadDialog v-if="initial" :initial="initial" @close="initial = undefined" @done="completed" />
    <DatasetDialog
      v-if="selected"
      :dataset="selected"
      :queue="queue"
      @close="selected = undefined"
      @removed="
        () => {
          selected = undefined
          refresh()
        }
      "
      @download="
        () => {
          selected = undefined
          tab = 'downloads'
        }
      "
    />
  </div>
</template>
<style scoped>
.dataset-page {
  position: relative;
  min-height: 100%;
}
.dropzone {
  position: absolute;
  inset: 15px;
  display: flex;
  align-items: center;
  justify-content: center;
  flex-direction: column;
  gap: 12px;
  background: color-mix(in srgb, var(--tint) 90%, transparent);
  color: var(--accent);
  border: 2px dashed var(--accent);
  border-radius: 14px;
  z-index: 3;
  font-size: 16px;
}
.dropzone svg {
  pointer-events: none;
}
.welcome {
  display: grid;
  grid-template-columns: 1.2fr 1fr;
  gap: 16px;
}
.upload {
  border: 1px dashed color-mix(in srgb, var(--accent) 40%, var(--border));
  border-radius: 14px;
  background: var(--surface);
}
.upload p {
  max-width: 300px;
}
.upload button {
  margin-top: 5px;
}
.options {
  display: grid;
  gap: 13px;
}
.options button {
  text-align: left;
  justify-content: flex-start;
  gap: 13px;
  white-space: normal;
}
.options small {
  display: block;
  font-size: 13px;
  line-height: 1.6;
  margin-top: 5px;
  color: var(--muted);
}
.bottom {
  margin-top: 16px;
  text-align: center;
}
@container (max-width:760px) {
  .welcome {
    grid-template-columns: 1fr;
  }
  .options {
    grid-template-columns: 1fr 1fr;
  }
}
</style>
