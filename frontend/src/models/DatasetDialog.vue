<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ArrowDownToLine,
  ArrowUpRight,
  CircleAlert,
  Copy,
  Database,
  LoaderCircle,
  RefreshCw,
  Trash2,
  WandSparkles,
  Wrench,
} from 'lucide-vue-next'
import { api, confirmAction, copy, nativeOwner, navigate, notify } from '../api'
import {
  datasetTrainParams,
  errorText,
  fmtCount,
  repoId,
  size,
  sources,
  when,
  type DatasetInfo,
  type Format,
} from './catalog'
import { viewRepo } from './hub'
import type { Transfers } from './transfers'
import SamplesTable from './SamplesTable.vue'
import CatalogDialog from './CatalogDialog.vue'
import DownloadDialog from './DownloadDialog.vue'

interface Split {
  config: string
  split: string
}
const props = defineProps<{ dataset: DatasetInfo; queue: Transfers }>()
const emit = defineEmits<{ close: []; removed: []; download: [] }>()
const { id, name, local, remote } = props.dataset
const cached = local?.source === 'cache'
const hub = cached || !local
const cachePath = local?.load_cache_path || local?.cache_path
const info = ref<Format>()
const splitOptions = ref<Split[]>([])
const subset = ref('')
const split = ref('train')
const evalSplit = ref('')
const vision = ref(false)
const busy = ref('')
const error = ref('')
const optionError = ref('')
const request = ref(false)
const controller = new AbortController()
onBeforeUnmount(() => controller.abort())
const subsets = computed(() => [...new Set(splitOptions.value.map((o) => o.config).filter(Boolean))])
const splits = computed(() => [
  ...new Set(splitOptions.value.filter((o) => !subset.value || o.config === subset.value).map((o) => o.split)),
])
const columns = computed(() => info.value?.columns || local?.metadata?.columns || [])
const total = computed(() => info.value?.total_rows ?? local?.rows)
function resetSplit() {
  split.value = splits.value.includes('train') ? 'train' : splits.value[0] || 'train'
  evalSplit.value = ''
}
watch([split, subset, vision], () => {
  info.value = undefined
  error.value = ''
})
async function read() {
  busy.value = 'options'
  optionError.value = ''
  try {
    const response = await api<{ splits: Split[] }>(
      '/api/hub/datasets/' + (cached ? 'local-options' : 'hub-options'),
      { dataset_name: id, local_path: cachePath },
      'POST',
      undefined,
      controller.signal
    )
    splitOptions.value = response.splits
    subset.value = subsets.value.includes('default') ? 'default' : subsets.value[0] || ''
    resetSplit()
  } catch (e) {
    optionError.value = '无法列出子集，请手动填写。' + errorText(e)
  } finally {
    busy.value = ''
  }
}
async function preview() {
  if (busy.value) return
  busy.value = 'preview'
  error.value = ''
  info.value = undefined
  try {
    info.value = await api<Format>(
      '/api/hub/datasets/check-format',
      {
        dataset_name: id,
        local_path: cachePath,
        prefer_local_cache: cached,
        subset: subset.value || undefined,
        train_split: split.value || 'train',
        is_vlm: vision.value,
      },
      'POST',
      undefined,
      controller.signal
    )
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = ''
  }
}
function train() {
  const params = datasetTrainParams(props.dataset, subset.value, split.value, info.value)
  if (evalSplit.value && evalSplit.value !== split.value) params.eval_split = evalSplit.value
  if (vision.value) params.mode = 'vision'
  navigate('train', params)
}
async function recipe() {
  if (hub && nativeOwner() && !info.value?.resolved_path) {
    await preview()
    if (controller.signal.aborted || !info.value?.resolved_path) return
  }
  const params: Record<string, string> = {
    dataset: id,
    subset: subset.value,
    split: split.value,
    seed: hub ? 'hf' : 'local',
    title: name,
  }
  if (hub && info.value?.resolved_path) params.seed_path = info.value.resolved_path
  if (columns.value.length) params.columns = JSON.stringify(columns.value)
  navigate('recipes', params)
}
async function remove() {
  if (!local || local.source === 'recipe') return
  if (cached && !local.cache_path) {
    error.value = '未找到此缓存副本的位置，请重新扫描。'
    return
  }
  if (
    !(await confirmAction(
      cached
        ? '永久删除数据集 ' + name + ' 的本地缓存？\n' + local.cache_path
        : '移除工作区中的 ' + name + '？原始文件将保留。',
      '删除数据集'
    ))
  )
    return
  busy.value = 'remove'
  try {
    if (cached) await api('/api/hub/datasets/cached', { repo_id: id, cache_path: local.cache_path }, 'DELETE')
    else await api('/api/hub/datasets/local/upload', { id: local.id }, 'DELETE')
    emit('removed')
    notify('已移除数据集。')
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = ''
  }
}
onMounted(async () => {
  if (hub && !local?.partial) await read()
  if (!controller.signal.aborted && local && !local.partial) await preview()
})
</script>
<template>
  <DownloadDialog
    v-if="request"
    kind="datasets"
    :input="{ repo_id: id }"
    :queue="queue"
    @close="request = false"
    @started="emit('download')"
  />
  <CatalogDialog v-else title="数据集详情" :width="860" :locked="busy === 'remove'" @close="emit('close')">
    <div class="stack">
      <div class="row intro">
        <span class="mark"><Database :size="18" /></span>
        <div class="push">
          <h2>{{ name }}</h2>
          <div class="meta">
            <span v-if="local">{{ sources[local.source] }}</span>
            <span v-if="total != null">{{ total.toLocaleString() }} 行</span>
            <span v-if="columns.length">{{ columns.length }} 列</span>
            <span v-if="local?.size_bytes">{{ size(local.size_bytes) }}</span>
            <span v-if="remote?.downloads">{{ fmtCount(remote.downloads) }} 次下载</span>
            <span v-if="local?.updated_at || remote?.lastModified">
              更新于 {{ when(local?.updated_at || remote?.lastModified) }}
            </span>
          </div>
        </div>
        <button
          v-if="hub && repoId(id)"
          class="secondary"
          @click="viewRepo('datasets', id).catch((e) => notify(errorText(e), 'error'))"
        >
          仓库
          <ArrowUpRight :size="14" />
        </button>
      </div>
      <div v-if="local?.path" class="row location">
        <span class="path push">{{ local.path }}</span>
        <button class="icon" aria-label="复制路径" @click="copy(local.path)"><Copy :size="14" /></button>
      </div>
      <p v-if="remote?.description" class="hint">{{ remote.description.slice(0, 600) }}</p>
      <div v-if="remote?.tags?.length" class="wrap-row">
        <span class="pill" v-for="tag in remote.tags.slice(0, 8)" :key="tag">{{ tag }}</span>
      </div>
      <p v-if="optionError" class="hint">{{ optionError }}</p>
      <div v-if="hub" class="fields selector">
        <label class="field">
          配置子集
          <select v-if="subsets.length" v-model="subset" @change="resetSplit" :disabled="!!busy">
            <option v-for="v in subsets" :key="v">{{ v }}</option>
          </select>
          <input v-else v-model="subset" :disabled="!!busy" placeholder="默认" />
        </label>
        <label class="field">
          训练分割
          <select v-if="splits.length" v-model="split" :disabled="!!busy">
            <option v-for="v in splits" :key="v">{{ v }}</option>
          </select>
          <input v-else v-model="split" :disabled="!!busy" placeholder="train" />
        </label>
        <label class="field">
          评估分割
          <select v-if="splits.length" v-model="evalSplit" :disabled="!!busy">
            <option value="">不指定</option>
            <option v-for="v in splits.filter((s) => s !== split)" :key="v">{{ v }}</option>
          </select>
          <input v-else v-model="evalSplit" :disabled="!!busy" placeholder="不指定" />
        </label>
      </div>
      <div class="wrap-row">
        <h3>样本预览</h3>
        <span v-if="info" class="pill positive">{{ info.detected_format }}</span>
        <span v-if="info?.is_image" class="pill">图像</span>
        <span v-if="info?.is_audio" class="pill">音频</span>
        <span class="push" />
        <label class="check">
          <input type="checkbox" v-model="vision" :disabled="!!busy" />
          按视觉数据检查
        </label>
        <button class="secondary" :disabled="!!busy" @click="preview">
          <LoaderCircle v-if="busy" class="spin" :size="14" />
          <RefreshCw v-else :size="14" />
          {{ busy === 'options' ? '查询分割' : busy === 'preview' ? '正在检查' : info ? '重新预览' : '检查格式' }}
        </button>
      </div>
      <div v-if="error" class="error-box">
        <CircleAlert :size="16" />
        {{ error }}
      </div>
      <p v-else-if="!info && !busy && !local" class="note">
        检查格式时会读取仓库中的数据，部分数据集可能需要先下载文件。
      </p>
      <p v-if="local?.partial" class="note">该缓存尚未下载完成，预览可能只包含部分样本。</p>
      <p v-if="info?.warning" class="note">{{ info.warning }}</p>
      <p v-if="info?.requires_manual_mapping" class="hint">
        此数据集需要列映射，可前往训练页调整角色或使用 AI 辅助映射。
      </p>
      <div v-if="info?.suggested_mapping" class="wrap-row">
        <span class="hint">建议映射</span>
        <span v-for="(v, k) in info.suggested_mapping" :key="k" class="pill">{{ k }} → {{ v }}</span>
      </div>
      <SamplesTable v-if="info" :rows="info.preview_samples || []" :columns="columns" />
    </div>
    <template #footer>
      <button v-if="local && local.source !== 'recipe'" class="danger" :disabled="!!busy" @click="remove">
        <Trash2 :size="14" />
        {{ cached ? '删除缓存' : '移除副本' }}
      </button>
      <span class="push" />
      <button v-if="!local || local.partial" class="secondary" :disabled="!!busy" @click="request = true">
        <ArrowDownToLine :size="15" />
        {{ local?.partial_resumable ? '续传' : '下载' }}
      </button>
      <button class="secondary" :disabled="!!busy || local?.partial" @click="recipe">
        <WandSparkles :size="15" />
        用作配方源
      </button>
      <button class="primary" :disabled="!!busy || local?.partial" @click="train">
        <Wrench :size="15" />
        用于训练
      </button>
    </template>
  </CatalogDialog>
</template>
<style scoped>
.intro h2 {
  overflow-wrap: anywhere;
  margin-bottom: 5px;
}
.location {
  background: var(--soft);
  padding: 6px 12px;
  border-radius: 9px;
}
.fields.selector {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}
</style>
