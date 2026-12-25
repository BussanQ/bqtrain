<script setup lang="ts">
import { computed, ref, onActivated, onMounted, watch } from 'vue'
import {
  Archive,
  ArrowDownToLine,
  Box,
  ChevronRight,
  CircleAlert,
  Cpu,
  FolderOpen,
  FolderPlus,
  Globe2,
  HardDrive,
  History,
  LoaderCircle,
  MessageSquare,
  Pin,
  PinOff,
  Plus,
  RefreshCw,
  Search,
  Unplug,
} from 'lucide-vue-next'
import { api, confirmAction, engine, navigate, notify, pick, route, studioConnected } from '../api'
import {
  errorText,
  infrastructure,
  localKey,
  mergeInventory,
  modelPath,
  size,
  sources,
  taskName,
  when,
  type CachedModel,
  type HubRecord,
  type HiddenModels,
  type LocalModel,
  type ModelInfo,
} from './catalog'
import { useTransfers } from './transfers'
import ModelDialog from './ModelDialog.vue'
import HubSearch from './HubSearch.vue'
import Downloads from './Downloads.vue'
import Engines from './Engines.vue'
import ScanFolders from './ScanFolders.vue'
import './catalog.css'

type Tab = 'local' | 'discover' | 'downloads' | 'engines'
interface Resident {
  id: string
  display_name?: string
  primary?: boolean
  quant?: string
  context_length?: number
  task?: string
}
interface LocalList {
  models: LocalModel[]
  models_dir: string
  hf_cache_dir?: string
  lmstudio_dirs?: string[]
  ollama_dirs?: string[]
  hermes_dirs?: string[]
}
const tabs = [
  { id: 'local' as const, label: '本地模型', icon: HardDrive },
  { id: 'discover' as const, label: '在线目录', icon: Globe2 },
  { id: 'downloads' as const, label: '下载', icon: ArrowDownToLine },
  { id: 'engines' as const, label: '推理引擎', icon: Cpu },
]
const tab = ref<Tab>('local')
const rows = ref<LocalModel[]>([])
const dirs = ref<string[]>([])
const loaded = ref<Resident[]>([])
const source = ref('')
const format = ref('')
const search = ref('')
const discovery = ref('')
const rules = ref<HiddenModels>()
const showSystem = ref(false)
const systemRows = computed(() => new Set(rows.value.filter((r) => infrastructure(r, rules.value)).map(localKey)))
const order = ref('date')
const onlyPinned = ref(false)
const pinned = ref<string[]>([])
const pinning = ref(false)
const selected = ref<ModelInfo>()
const folderDialog = ref(false)
const busy = ref(false)
const error = ref('')
const unloading = ref('')
const count = ref(40)
const queue = useTransfers('models', refresh)
const working = queue.working
const sourceOptions = computed(() => [...new Set(rows.value.map((row) => row.source))])
const formats = computed(() => [...new Set(rows.value.map((row) => row.model_format))])
const footprint = computed(() => rows.value.reduce((result, row) => result + (row.size_bytes || 0), 0))
const installed = computed(
  () => new Set(rows.value.filter((row) => !row.partial).map((row) => (row.model_id || row.id).toLowerCase()))
)
function pinnedId(row: LocalModel) {
  return row.load_id || row.id
}
function isPinned(row: LocalModel) {
  return pinned.value.includes(pinnedId(row))
}
const filtered = computed(() => {
  const needle = search.value.trim().toLowerCase()
  return rows.value
    .filter(
      (row) =>
        (showSystem.value || !systemRows.value.has(localKey(row))) &&
        (!onlyPinned.value || isPinned(row)) &&
        (!source.value || row.source === source.value) &&
        (!format.value || row.model_format === format.value) &&
        (!needle ||
          [
            row.display_name,
            row.model_id,
            row.id,
            row.path,
            row.task,
            row.model_format,
            row.base_model,
            taskName(row.task),
          ].some((v) => v?.toLowerCase().includes(needle)))
    )
    .sort(
      (a, b) =>
        Number(isPinned(b)) - Number(isPinned(a)) ||
        (order.value === 'size'
          ? (b.size_bytes || 0) - (a.size_bytes || 0)
          : order.value === 'name'
            ? a.display_name.localeCompare(b.display_name)
            : (b.updated_at || 0) - (a.updated_at || 0))
    )
})
const clearFilters = () => {
  onlyPinned.value = false
  search.value = source.value = format.value = ''
}
watch([source, format, search, order, onlyPinned, showSystem], () => (count.value = 40))
function showLocal(row: LocalModel) {
  selected.value = { name: row.display_name, repo: row.model_id, local: row }
}
function showRemote(remote: HubRecord) {
  selected.value = { name: remote.id, repo: remote.id, remote }
}
function quickChat(row: LocalModel) {
  if (
    row.partial ||
    row.capabilities?.requires_variant ||
    row.task?.includes('image') ||
    row.task?.includes('audio') ||
    row.task?.includes('video')
  ) {
    showLocal(row)
    return
  }
  const params: Record<string, string> = { model: modelPath({ name: row.display_name, local: row }), new: '1' }
  if (row.model_format === 'adapter') params.is_lora = '1'
  navigate('chat', params)
}
let ticket = 0
async function refresh() {
  const version = ++ticket
  busy.value = true
  error.value = ''
  const warnings: string[] = []
  async function read<T>(name: string, url: string) {
    try {
      return await api<T>(url)
    } catch (e) {
      warnings.push(name + ' · ' + errorText(e))
      return undefined
    }
  }
  const [local, trained, gguf, cached, residents, pins, hidden] = await Promise.all([
    read<LocalList>('本地文件', '/api/hub/local'),
    read<LocalList>('微调与导出', '/api/hub/unsloth-models'),
    read<{ cached: CachedModel[]; scan_confirmed?: boolean }>('量化缓存', '/api/hub/cached-gguf'),
    read<{ cached: CachedModel[]; scan_confirmed?: boolean }>('权重缓存', '/api/hub/cached-models'),
    read<{ data: Resident[] }>('已加载模型', '/api/inference/loaded-models'),
    read<{ pinned?: string[] }>('已置顶', '/api/settings/pinned-models'),
    api<HiddenModels>('/api/hub/hidden-models').catch(() => undefined),
  ])
  if (version !== ticket) return
  if (gguf?.scan_confirmed === false || cached?.scan_confirmed === false)
    warnings.push('未能读取全部缓存，请检查目录访问权限。')
  if (local || trained || gguf || cached) {
    rows.value = mergeInventory(
      [...(local?.models || []), ...(trained?.models || [])],
      [...(gguf?.cached || []), ...(cached?.cached || [])]
    )
    if (!formats.value.includes(format.value)) format.value = ''
    if (!sourceOptions.value.includes(source.value)) source.value = ''
  }
  if (local)
    dirs.value = [
      local.models_dir,
      local.hf_cache_dir,
      ...(local.lmstudio_dirs || []),
      ...(local.ollama_dirs || []),
      ...(local.hermes_dirs || []),
    ].filter((dir): dir is string => !!dir)
  rules.value = hidden
  showSystem.value = showSystem.value || (systemRows.value.size === rows.value.length && rows.value.length > 0)
  loaded.value = residents?.data || []
  if (!pinning.value && pins) pinned.value = pins.pinned || []
  error.value = warnings.join(' · ')
  busy.value = false
}
async function togglePin(row: LocalModel) {
  pinning.value = true
  try {
    const key = pinnedId(row)
    const current = (await api<{ pinned?: string[] }>('/api/settings/pinned-models')).pinned || []
    const next = current.includes(key) ? current.filter((v) => v !== key) : [key, ...current]
    pinned.value = (await api('/api/settings/pinned-models', { pinned: next }, 'PUT')).pinned || []
  } catch (e) {
    notify(errorText(e), 'error')
  } finally {
    pinning.value = false
  }
}
async function unload(row: Resident) {
  if (!(await confirmAction('将 ' + row.id + ' 从内存卸载？不会删除磁盘上的文件。', '卸载模型'))) return
  unloading.value = row.id
  try {
    await api('/api/inference/unload', { model_path: row.id })
    notify('模型已卸载。')
    await refresh()
  } catch (e) {
    notify(errorText(e), 'error')
  } finally {
    unloading.value = ''
  }
}
async function add() {
  if (engine.value?.config.remote || engine.value?.platform === 'windows') {
    folderDialog.value = true
    return
  }
  try {
    const file = await pick('file', '将本地模型添加到扫描范围')
    if (!file) return
    await api('/api/hub/scan-folders', { path: file, recursive: false })
    clearFilters()
    tab.value = 'local'
    await refresh()
    notify('扫描范围已更新。')
  } catch (e) {
    notify(errorText(e), 'error')
  }
}
function fromRoute() {
  if (route.page !== 'models') return
  selected.value = undefined
  const query = route.params.model || route.params.search
  const localQuery = /^(?:[./~]|ref:|[A-Za-z]:)/.test(query || '')
  discovery.value = localQuery ? '' : query || ''
  tab.value = tabs.find((t) => t.id === route.params.tab)?.id || (query && !localQuery ? 'discover' : 'local')
  if (tab.value === 'local') {
    clearFilters()
    search.value = query || ''
  }
}
watch(() => route.key, fromRoute)
watch(studioConnected, () => {
  if (route.page === 'models') void refresh()
})
let seen = false
onMounted(() => {
  fromRoute()
  void refresh()
})
onActivated(() => {
  if (seen) void refresh()
  seen = true
})
</script>
<template>
  <div class="page catalog">
    <header class="page-head">
      <div>
        <h1>模型库</h1>
        <p class="subtitle">
          {{
            rows.length
              ? rows.length + ' 个本地模型 · 文件大小合计 ' + size(footprint)
              : '查找、下载和管理本机可用的模型'
          }}
        </p>
      </div>
      <div class="row">
        <button class="secondary" @click="folderDialog = true">
          <FolderOpen :size="16" />
          扫描目录
        </button>
        <button class="primary" @click="add">
          <Plus :size="16" />
          添加模型文件
        </button>
      </div>
    </header>
    <nav class="tabs" aria-label="模型库">
      <button v-for="item in tabs" :key="item.id" :class="{ chosen: tab === item.id }" @click="tab = item.id">
        <component :is="item.icon" :size="16" />
        {{ item.label }}
        <em v-if="item.id === 'downloads' && working.length">{{ working.length }}</em>
      </button>
    </nav>
    <template v-if="tab === 'local'">
      <div v-if="loaded.length" class="residents">
        <div v-for="row in loaded" :key="row.id" class="row running">
          <span class="dot" />
          <span>{{ row.primary ? '主模型' : '已加载' }}</span>
          <b class="truncate" :title="row.id">{{ row.display_name || row.id }}</b>
          <span v-if="row.quant" class="pill positive">{{ row.quant }}</span>
          <span v-if="row.context_length" class="hint">{{ row.context_length.toLocaleString() }} 上下文</span>
          <span class="push" />
          <button
            class="link"
            @click="navigate('chat', { model: row.id, new: '1', gguf_variant: row.quant || '' })"
          >
            对话
          </button>
          <button
            class="icon"
            :disabled="!!unloading"
            title="从内存卸载"
            aria-label="从内存卸载"
            @click="unload(row)"
          >
            <LoaderCircle v-if="unloading === row.id" class="spin" :size="16" />
            <Unplug v-else :size="16" />
          </button>
        </div>
      </div>
      <div class="tools">
        <label class="search-field">
          <Search :size="16" />
          <input type="search" placeholder="搜索名称、任务或路径" aria-label="搜索本地模型" v-model="search" />
        </label>
        <select v-model="source" aria-label="来源">
          <option value="">全部来源</option>
          <option v-for="v in sourceOptions" :key="v" :value="v">{{ sources[v] || v }}</option>
        </select>
        <select v-model="format" aria-label="格式">
          <option value="">全部格式</option>
          <option v-for="v in formats" :key="v" :value="v">{{ v.toUpperCase() }}</option>
        </select>
        <select v-model="order" aria-label="排序">
          <option value="date">最近更新</option>
          <option value="size">文件大小</option>
          <option value="name">名称排序</option>
        </select>
        <label v-if="systemRows.size" class="check">
          <input type="checkbox" v-model="showSystem" />
          系统模型
        </label>
        <button
          class="icon"
          title="仅显示置顶模型"
          aria-label="仅显示置顶模型"
          :aria-pressed="onlyPinned"
          :class="{ pinned: onlyPinned }"
          @click="onlyPinned = !onlyPinned"
        >
          <Pin :size="16" :fill="onlyPinned ? 'currentColor' : 'none'" />
        </button>
        <button class="icon" title="重新扫描" aria-label="重新扫描" :disabled="busy" @click="refresh">
          <RefreshCw :class="{ spin: busy }" :size="16" />
        </button>
      </div>
      <div v-if="error" class="error-box">
        <CircleAlert :size="15" />
        <span class="push">{{ error }}</span>
        <button class="link" @click="refresh">重试</button>
      </div>
      <div class="cat-table">
        <div v-if="busy && !rows.length" class="empty">
          <LoaderCircle class="spin ok" :size="26" />
          <p>正在扫描本机模型…</p>
        </div>
        <div v-else-if="!filtered.length" class="empty">
          <span class="empty-mark"><Archive :size="23" /></span>
          <h3>{{ rows.length ? '没有匹配的模型' : '尚未找到本地模型' }}</h3>
          <p>
            {{
              rows.length
                ? '试试其他关键词，或放宽筛选范围。'
                : '添加已有权重的目录，或从在线目录选择一个模型下载。'
            }}
          </p>
          <div class="row">
            <button v-if="rows.length" class="secondary" @click="clearFilters">清除筛选</button>
            <button v-else class="secondary" @click="folderDialog = true">
              <FolderPlus :size="15" />
              添加目录
            </button>
            <button class="primary" @click="tab = 'discover'">
              浏览在线目录
              <ChevronRight :size="15" />
            </button>
          </div>
        </div>
        <div v-for="row in filtered.slice(0, count)" :key="localKey(row)" class="entry" @dblclick="showLocal(row)">
          <span class="mark"><component :is="row.source === 'unsloth' ? History : Box" :size="18" /></span>
          <div class="push">
            <button class="title" @click="showLocal(row)" :title="row.path">{{ row.display_name }}</button>
            <div class="meta">
              <span class="pill">{{ row.model_format.toUpperCase() }}</span>
              <span v-if="row.engine" :title="row.engine_reason">{{ row.engine }}</span>
              <span v-if="row.context_length">上下文 {{ row.context_estimated ? '约' : '' }}{{ row.context_length.toLocaleString() }}</span>
              <span v-if="systemRows.has(localKey(row))" class="pill">系统模型</span>
              <span v-if="row.partial" class="pill pending">
                {{ row.companion_prefetch ? '依赖文件' : '部分下载' }}
              </span>
              <span v-if="row.source === 'hf_cache' && row.active_cache === false" :title="row.path">
                其他 Hub 缓存
              </span>
              <span v-else>{{ sources[row.source] || row.source }}</span>
              <span v-if="row.task">{{ taskName(row.task) }}</span>
              <span v-if="row.format_variant">{{ row.format_variant }}</span>
            </div>
          </div>
          <div class="stamp">
            <div>{{ row.size_bytes ? size(row.size_bytes) : '—' }}</div>
            <span class="hint">{{ when(row.updated_at) }}</span>
          </div>
          <div class="actions">
            <button
              class="icon"
              :disabled="pinning"
              :class="{ pinned: isPinned(row) }"
              :aria-label="isPinned(row) ? '取消置顶' : '置顶模型'"
              :title="isPinned(row) ? '取消置顶' : '置顶模型'"
              @click="togglePin(row)"
            >
              <PinOff v-if="isPinned(row)" :size="15" />
              <Pin v-else :size="15" />
            </button>
            <button
              class="secondary"
              v-if="
                row.capabilities?.can_chat &&
                !row.partial &&
                !/^(text-to-|image-to-|audio-to-|automatic-speech)/.test(row.task || '')
              "
              @click="quickChat(row)"
            >
              <MessageSquare :size="14" />
              对话
            </button>
            <button
              class="secondary"
              v-else-if="row.capabilities?.can_train && !row.partial"
              @click="navigate('train', { model: pinnedId(row), model_format: row.model_format })"
            >
              训练
            </button>
            <button v-else class="secondary" @click="showLocal(row)">详情</button>
            <button class="icon" title="模型详情" :aria-label="'查看 ' + row.display_name" @click="showLocal(row)">
              <ChevronRight :size="17" />
            </button>
          </div>
        </div>
      </div>
      <div class="bottom" v-if="filtered.length">
        <span class="hint">共 {{ filtered.length }} 个模型</span>
        <button v-if="filtered.length > count" class="secondary" @click="count += 40">加载更多</button>
      </div>
    </template>
    <HubSearch
      v-else-if="tab === 'discover'"
      kind="models"
      :installed="installed"
      :initial-query="discovery"
      @select="showRemote"
    />
    <Downloads v-else-if="tab === 'downloads'" :queue="queue" />
    <Engines v-else-if="route.page === 'models'"
      :key="[engine?.base, engine?.pid, engine?.managedLogin, engine?.ownerLocked, engine?.studioLogin, engine?.studioStopping].join()"
      @changed="refresh" />
    <ModelDialog
      v-if="selected"
      :model="selected"
      @preferences="refresh"
      :queue="queue"
      @close="selected = undefined"
      @changed="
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
    <ScanFolders v-if="folderDialog" :roots="dirs" @changed="refresh" @close="folderDialog = false" />
  </div>
</template>
<style scoped>
.actions .secondary {
  width: 69px;
}
.stamp {
  font-size: 13px;
  text-align: right;
  width: 85px;
  line-height: 1.7;
  font-variant-numeric: tabular-nums;
}
.pinned {
  background: var(--tint);
  color: var(--accent);
}
.residents {
  display: grid;
  gap: 6px;
  margin-bottom: 16px;
}
.running {
  border-radius: 10px;
  padding: 7px 11px 7px 16px;
  background: var(--tint);
  font-size: 13px;
}
.running b {
  flex-shrink: 1;
  font-weight: 600;
}
.running > span:not(.push),
.running > button {
  flex-shrink: 0;
}
.dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--accent);
}
.bottom {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-top: 13px;
}
@container (max-width:790px) {
  .stamp {
    width: auto;
  }
  .stamp .hint {
    display: none;
  }
}
</style>
