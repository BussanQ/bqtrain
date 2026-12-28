<script setup lang="ts">
import { label as translateUI } from '../words'
import TrainingHub from './TrainingHub.vue'
import { user } from '../web'
import { repositoryName } from './catalog'
import { computed, onMounted, ref, shallowRef, watch } from 'vue'
import {
  Columns3,
  Database,
  FileSearch,
  LoaderCircle,
  Plus,
  SlidersHorizontal,
  Sparkles,
  X,
} from 'lucide-vue-next'
import { api, confirmAction, navigate, notify, canManageHost } from '../api'
import {
  dataName,
  formats,
  headers,
  isPreference,
  isRL,
  loadMapping,
  supportsRoles,
  type Json,
  type Source,
  type TrainForm,
} from './config'
import { fmt } from './metrics'
import { message } from './session'
import FilePaths from './FilePaths.vue'
import TokenPreview from './TokenPreview.vue'

interface Check {
  requires_manual_mapping: boolean
  detected_format: string
  columns: string[]
  suggested_mapping?: Record<string, string>
  preview_samples?: Json[]
  total_rows?: number
  warning?: string
  is_image?: boolean
  is_audio?: boolean
  detected_image_column?: string
  detected_text_column?: string
  detected_audio_column?: string
  detected_speaker_column?: string
}
interface Suggestion {
  success: boolean
  suggested_mapping?: Record<string, string>
  warning?: string
  system_prompt?: string
  label_mapping?: Json
  user_notification?: string
}
interface Split {
  dataset: string
  config: string
  split: string
  total_rows?: number
}
interface Cached {
  repo_id: string
  load_cache_path?: string
  cache_path?: string
  partial?: boolean
}
const props = defineProps<{ form: TrainForm }>()
const emit = defineEmits<{ rows: [count: number]; uploading: [busy: boolean] }>()
const uploading = new Set<string>()
function uploadState(target: string, busy: boolean) {
  if (busy) uploading.add(target)
  else uploading.delete(target)
  emit('uploading', uploading.size > 0)
}
function uploaded(item: { path: string; label: string; rows?: number }) {
  local.value = [item, ...local.value.filter((v) => item.path !== v.path)]
}
const f = computed(() => props.form)
const p = computed(() => f.value.p)
const objective = computed(() => f.value.objective)
const sources: Record<Source, string> = { hub: 'Hugging Face', local: '本地数据', s3: 'Amazon S3' }
const local = ref<{ label: string; path: string; rows?: number }[]>([])
const cached = ref<Cached[]>([])
const choices = ref<Split[]>([])
const selectedCached = computed(() => cached.value.find((c) => c.repo_id === p.value.hf_dataset))
const subsets = computed(() => [...new Set(choices.value.map((c) => c.config))])
const splits = computed(() => [
  ...new Set(choices.value.filter((c) => !p.value.subset || c.config === p.value.subset).map((c) => c.split)),
])
const inspected = shallowRef<Check>()
const checkBusy = ref(false)
const suggestBusy = ref(false)
const splitBusy = ref(false)
const error = ref('')
const splitError = ref('')
const addColumn = ref('')
const showMap = computed(
  () =>
    supportsRoles(f.value) && !isRL(objective.value) && objective.value !== 'cpt' && p.value.format_type !== 'raw'
)
const rowKeys = computed(() => Object.keys(inspected.value?.preview_samples?.[0] || {}))
const fields = computed(() =>
  Array.from(new Set([...(inspected.value?.columns || []), ...Object.keys(f.value.mapping)])).filter(
    (k) => !k.startsWith('__') && !['constructor', 'prototype'].includes(k)
  )
)
const roles = computed<Record<string, string>>(() => {
  if (f.value.mode === 'vision')
    return {
      image: '图像或视频',
      text: '文本',
      user: '问题',
      assistant: '回答',
      caption: '描述',
    } as Record<string, string>
  if (f.value.mode === 'audio')
    return { audio: '音频', text: '转写文本', speaker_id: '说话人', image: '附加图像' } as Record<string, string>
  if (p.value.format_type === 'alpaca')
    return { instruction: '指令', input: '输入', output: '输出' } as Record<string, string>
  return { system: '系统', user: '用户', assistant: '助手' } as Record<string, string>
})
let version = 0
function clearResult() {
  version++
  inspected.value = undefined
  error.value = ''
  checkBusy.value = false
  suggestBusy.value = false
  splitBusy.value = false
}
function resetSource() {
  loadMapping(f.value, {})
  choices.value = []
  splitError.value = ''
  p.value.subset = ''
  p.value.train_split = 'train'
  p.value.eval_split = ''
  p.value.dataset_streaming = false
  p.value.dataset_local_path = ''
  p.value.dataset_slice_start = p.value.dataset_slice_end = null
  clearResult()
}
function setRepo(value: string) {
  resetSource()
  p.value.hf_dataset = value.startsWith('https://') ? repositoryName(value, 'datasets') || value : value
  const cache = selectedCached.value
  if (cache) p.value.dataset_local_path = cache.load_cache_path || cache.cache_path || ''
}
function setTrainingFiles(value: string[]) {
  if (value[0] !== p.value.local_datasets[0]) loadMapping(f.value, {})
  p.value.local_datasets = value
}
function choose(source: Source) {
  if (source === f.value.source) return
  f.value.source = source
  resetSource()
}
watch(
  () => [
    props.form,
    dataName(f.value),
    p.value.dataset_local_path,
    p.value.subset,
    p.value.train_split,
    f.value.mode,
    p.value.dataset_streaming,
    f.value.hfToken,
  ],
  clearResult
)
const knownRows = computed(() => {
  const params = p.value
  if (f.value.source === 'local') {
    let rows = 0
    const inputs = new Set(params.local_datasets.map((x) => x.trim()).filter(Boolean))
    for (const file of inputs) {
      const known =
        local.value.find((item) => item.path === file)?.rows ??
        (file === params.local_datasets[0] ? inspected.value?.total_rows : undefined)
      if (known === undefined || !Number.isSafeInteger(known) || known < 0) return
      rows += known
    }
    return rows
  }
  if (f.value.source === 'hub' && !params.dataset_streaming) {
    const matches = choices.value.filter(
      (v) => (!params.subset || params.subset === v.config) && params.train_split === v.split
    )
    return inspected.value?.total_rows ?? (matches.length === 1 ? matches[0].total_rows : undefined)
  }
})
watch(
  () => [
    knownRows.value,
    props.form.p.train_split,
    props.form.p.subset,
    props.form.p.dataset_local_path,
    props.form.p.local_datasets.join('\0'),
  ],
  () => {
    if (knownRows.value && Number.isSafeInteger(knownRows.value)) emit('rows', knownRows.value)
  },
  { immediate: true }
)
onMounted(async () => {
  await Promise.allSettled([
    api<{ datasets: typeof local.value }>('/api/hub/datasets/local').then((r) => {
      local.value = r.datasets
    }),
    api<{ cached: Cached[] }>('/api/hub/datasets/cached').then((r) => {
      cached.value = r.cached.filter((c) => !c.partial)
    }),
  ])
})
async function queryOptions() {
  const v = version
  splitBusy.value = true
  splitError.value = ''
  const path = p.value.dataset_streaming ? '' : p.value.dataset_local_path
  try {
    const result = await api<{ splits: Split[]; repo_id?: string }>(
      '/api/hub/datasets/' + (path ? 'local' : 'hub') + '-options',
      { dataset_name: p.value.hf_dataset.trim(), local_path: path || undefined },
      'POST',
      headers(f.value.hfToken)
    )
    if (v !== version) return
    if (!path && !p.value.hf_dataset.includes('/') && result.repo_id && repositoryName(result.repo_id, 'datasets'))
      p.value.hf_dataset = result.repo_id
    choices.value = result.splits
    if (!choices.value.length) splitError.value = '没有可列出的分片，请填写分片名称。'
    else {
      if (!p.value.subset) p.value.subset = subsets.value[0]
      if (!splits.value.includes(p.value.train_split)) p.value.train_split = splits.value[0] || 'train'
      notify('已读取 ' + choices.value.length + ' 个数据分片')
    }
  } catch (e) {
    if (v === version) splitError.value = message(e)
  } finally {
    if (v === version) splitBusy.value = false
  }
}
function initialMap(r: Check) {
  const map: Record<string, string> = { ...r.suggested_mapping }
  if (r.detected_image_column) map[r.detected_image_column] = 'image'
  if (r.detected_audio_column) map[r.detected_audio_column] = 'audio'
  if (r.detected_speaker_column) map[r.detected_speaker_column] = 'speaker_id'
  if ((r.is_image || r.is_audio) && r.detected_text_column) map[r.detected_text_column] = 'text'
  return map
}
async function inspect() {
  const v = ++version
  checkBusy.value = true
  error.value = ''
  inspected.value = undefined
  const path = f.value.source === 'hub' && !p.value.dataset_streaming ? p.value.dataset_local_path : ''
  try {
    const r = await api<Check>(
      '/api/hub/datasets/check-format',
      {
        dataset_name: dataName(f.value).trim(),
        is_vlm: f.value.mode === 'vision',
        subset: f.value.source === 'hub' ? p.value.subset || undefined : undefined,
        train_split: f.value.source === 'hub' ? p.value.train_split || 'train' : 'train',
        prefer_local_cache: !!path,
        local_path: path || undefined,
      },
      'POST',
      headers(f.value.hfToken)
    )
    if (v !== version) return
    inspected.value = r
    if (showMap.value && !f.value.manualMapping && r.requires_manual_mapping) {
      loadMapping(f.value, initialMap(r))
      f.value.manualMapping = true
    }
  } catch (e) {
    if (v === version) error.value = message(e)
  } finally {
    if (v === version) checkBusy.value = false
  }
}
async function suggest() {
  const r = inspected.value
  if (!r) return
  const v = version
  if (
    !(await confirmAction(
      canManageHost()
        ? '使用最多五行样本推断列角色并替换当前映射。若没有已加载的模型，将尝试下载约 397 MB 的 Qwen3 辅助模型，在本机处理样本。'
        : '使用最多五行样本在服务端推断列角色，将替换当前映射。',
      '生成列映射？'
    )) ||
    v !== version
  )
    return
  suggestBusy.value = true
  error.value = ''
  try {
    const a = await api<Suggestion>(
      '/api/hub/datasets/ai-assist-mapping',
      {
        allow_helper: canManageHost(),
        columns: r.columns,
        samples: r.preview_samples?.slice(0, 5) || [],
        dataset_name: dataName(f.value),
        model_name: p.value.model_name.trim() || undefined,
        model_type: f.value.mode,
      },
      'POST',
      headers(f.value.hfToken)
    )
    if (v !== version) return
    if (!a.success || !a.suggested_mapping) throw new Error(a.warning || '未能推断角色，请手动设置。')
    loadMapping(f.value, {
      ...a.suggested_mapping,
      __label_mapping: a.label_mapping,
      __system_prompt: a.system_prompt,
    })
    notify(a.user_notification || a.warning || '已生成建议映射，请核对列角色。', 'info')
  } catch (e) {
    if (v === version) error.value = message(e)
  } finally {
    if (v === version) suggestBusy.value = false
  }
}
function add() {
  const k = addColumn.value.trim()
  if (!k || k.startsWith('__') || ['constructor', 'prototype'].includes(k)) return
  if (!Object.hasOwn(f.value.mapping, k)) f.value.mapping[k] = ''
  addColumn.value = ''
}
const cell = (value: unknown) =>
  (typeof value === 'string' ? value : (JSON.stringify(value) ?? '—')).slice(0, 1000)
</script>
<template>
  <section class="panel ft-main">
    <div class="ft-split">
      <h2 class="ft-caption">
        <Database :size="18" />
        训练数据
      </h2>
      <button class="ft-link" @click="navigate('data')">管理数据集</button>
    </div>
    <div class="ft-tabs stretch">
      <button v-for="(name, key) in sources" :key="key" :class="{ active: f.source === key }" @click="choose(key)">
        {{ translateUI(name) }}
      </button>
    </div>
    <template v-if="f.source === 'hub'">
      <div class="ft-label">
        <span>数据集标识</span>
        <div class="ft-row">
          <input
            :value="p.hf_dataset"
            placeholder="组织名/数据集名"
            spellcheck="false"
            list="ft-cached"
            aria-label="数据集标识"
            @input="setRepo(($event.target as HTMLInputElement).value)"
          />
          <datalist id="ft-cached"><option v-for="c in cached" :key="c.repo_id" :value="c.repo_id" /></datalist>
          <button
            class="secondary"
            :disabled="!p.hf_dataset.trim() || splitBusy || checkBusy"
            @click="queryOptions"
          >
            <LoaderCircle v-if="splitBusy" :size="15" class="ft-spin" />
            读取分片
          </button>
        </div>
      </div>
      <TrainingHub kind="datasets" :token="f.hfToken" @choose="setRepo($event.id)" />
      <div
        v-if="user && !user.owner && !p.dataset_local_path && repositoryName(p.hf_dataset, 'datasets')"
        class="ft-warn"
      >
        成员需要先将数据集下载到自己的工作区。
        <button class="ft-link" @click="navigate('data', { dataset: p.hf_dataset })">打开数据集详情</button>
      </div>
      <p v-if="splitError" class="ft-warn">{{ translateUI(splitError) }}</p>
      <div class="ft-grid">
        <label class="ft-label">
          子集
          <input v-model.trim="p.subset" list="ft-subsets" placeholder="默认" />
          <datalist id="ft-subsets">
            <option v-for="v in subsets" :key="v" :value="v" />
          </datalist>
        </label>
        <label class="ft-label">
          训练分片
          <input v-model.trim="p.train_split" list="ft-splits" placeholder="train" />
          <datalist id="ft-splits">
            <option v-for="v in splits" :key="v" :value="v" />
          </datalist>
        </label>
      </div>
      <div class="ft-wrap">
        <label v-if="!isRL(objective) && f.mode === 'text'" class="ft-check">
          <input
            v-model="p.dataset_streaming"
            type="checkbox"
            @change="p.dataset_streaming && (f.bySteps = true)"
          />
          流式加载
        </label>
        <span v-if="p.dataset_local_path && !p.dataset_streaming" class="badge" :title="p.dataset_local_path">
          读取本地缓存
        </span>
        <button
          v-if="p.dataset_local_path && !p.dataset_streaming"
          class="ft-link"
          @click="p.dataset_local_path = ''"
        >
          改用 Hub
        </button>
      </div>
      <p v-if="p.dataset_streaming" class="ft-note">流式训练从 Hub 按需读取，使用固定步数和完整序列损失。</p>
    </template>
    <FilePaths
      v-else-if="f.source === 'local'"
      :model-value="p.local_datasets"
      @update:model-value="setTrainingFiles"
      @uploaded="uploaded"
      @busy="uploadState('training', $event)"
      :options="local"
      title="训练文件"
    />
    <template v-else>
      <div class="ft-grid">
        <label class="ft-label">
          存储桶
          <input v-model.trim="f.s3.bucket" placeholder="bucket-name" />
        </label>
        <label class="ft-label">
          区域
          <input v-model.trim="f.s3.region" />
        </label>
        <label class="ft-label ft-wide">
          路径前缀或单个文件
          <input v-model.trim="f.s3.prefix" placeholder="training/" />
        </label>
        <label class="ft-check ft-wide">
          <input v-model="f.s3.use_iam_role" type="checkbox" />
          使用 IAM 角色
        </label>
        <template v-if="!f.s3.use_iam_role">
          <label class="ft-label">
            Access Key ID
            <input v-model.trim="f.s3.access_key_id" type="password" autocomplete="off" />
          </label>
          <label class="ft-label">
            Secret Access Key
            <input v-model.trim="f.s3.secret_access_key" type="password" autocomplete="off" />
          </label>
        </template>
      </div>
      <p class="ft-note">
        前缀下的同格式文件会按名称排序并下载到临时目录。密钥仅用于本次训练，预设和历史不保存密钥。
      </p>
    </template>
    <div class="ft-grid">
      <label class="ft-label">
        起始行
        <input v-model.number="p.dataset_slice_start" type="number" min="0" placeholder="从第 0 行开始" />
      </label>
      <label class="ft-label">
        结束行（含）
        <input v-model.number="p.dataset_slice_end" type="number" min="0" placeholder="至末尾" />
      </label>
    </div>
    <div v-if="!isPreference(objective)" class="ft-grid">
      <label class="ft-label">
        验证间隔（总步数比例）
        <input v-model.number="p.eval_steps" type="number" min="0" max="1" step="0.01" />
        <small>0 不验证，0.1 表示每训练 10% 验证一次。</small>
      </label>
      <label v-if="p.eval_steps > 0 && f.source === 'hub'" class="ft-label">
        验证分片
        <input v-model.trim="p.eval_split" list="ft-splits" placeholder="自动检测" />
      </label>
      <label v-if="p.eval_steps > 0 && !isRL(objective)" class="ft-label">
        早停耐心值
        <input v-model.number="p.early_stopping_patience" type="number" min="0" max="1000" />
        <small>验证损失未改善的允许次数，0 关闭。</small>
      </label>
      <div v-if="p.eval_steps > 0 && f.source === 'local'" class="ft-wide">
        <FilePaths
          v-model="p.local_eval_datasets"
          :options="local"
          title="验证文件"
          @uploaded="uploaded"
          @busy="uploadState('evaluation', $event)"
        />
      </div>
    </div>
  </section>
  <section class="panel ft-main">
    <div class="ft-split">
      <h2 class="ft-caption">
        <Columns3 :size="18" />
        格式与样本
      </h2>
      <button
        v-if="f.source !== 's3'"
        class="secondary"
        :disabled="!dataName(f).trim() || checkBusy || suggestBusy || splitBusy"
        @click="inspect"
      >
        <component :is="checkBusy ? LoaderCircle : FileSearch" :class="{ 'ft-spin': checkBusy }" :size="15" />
        {{ checkBusy ? '检查中…' : '检查格式' }}
      </button>
    </div>
    <p v-if="f.source === 'local' && ['audio', 'vision'].includes(f.mode)" class="ft-note">
      素材路径需位于数据文件所在目录或其子目录。请用「选择路径」保留关联素材。{{
        f.mode === 'vision' ? '视频使用开头最多 8 帧，需要支持视频输入的模型。' : ''
      }}
    </p>
    <p v-if="f.source === 'local' && p.local_datasets.length > 1" class="ft-note">
      格式检查和分词预览取第一个文件，训练时使用全部文件。
    </p>
    <p v-if="error" class="ft-error">{{ error }}</p>
    <template v-if="inspected">
      <div class="ft-wrap">
        <span class="badge">{{ inspected.detected_format }}</span>
        <span class="ft-note">
          {{ inspected.columns.length }} 列{{
            inspected.total_rows != null ? ' · ' + fmt(inspected.total_rows) + ' 行' : ''
          }}
        </span>
        <span v-if="inspected.is_audio || inspected.is_image" class="badge">
          {{ inspected.is_audio ? '音频' : '图像' }}
        </span>
      </div>
      <p v-if="inspected.warning" class="ft-warn">{{ translateUI(inspected.warning) }}</p>
      <p v-if="inspected.requires_manual_mapping && showMap" class="ft-warn">
        自动识别需要补充信息，请核对下方列映射。
      </p>
      <div v-if="rowKeys.length" class="ft-scroll preview">
        <table>
          <thead>
            <tr>
              <th v-for="k in rowKeys" :key="k">{{ k }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(r, i) in inspected.preview_samples" :key="i">
              <td v-for="k in rowKeys" :key="k">
                <span :title="cell(r[k])">{{ cell(r[k]) }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
    <p v-if="f.mode === 'decision' && p.decision_head" class="ft-info">
      结构化训练按 state、questions 和 gold 列读取。问题名称和答案名称应相同，选项名称需与标签一致。
    </p>
    <p v-else-if="f.mode === 'decision'" class="ft-info">
      标签分类使用 text 和 label 列。标签应为从 0 开始的整数。
    </p>
    <p v-else-if="f.mode === 'embedding'" class="ft-info">
      嵌入模型使用 MultipleNegativesRankingLoss。按顺序提供查询、正样本及可选负样本列，避免出现空白文本。
    </p>
    <p v-else-if="isRL(objective)" class="ft-note">请在训练参数中配置 {{ objective.toUpperCase() }} 使用的列。</p>
    <p v-else-if="objective === 'cpt'" class="ft-note">继续预训练按纯文本读取数据。</p>
    <label v-else class="ft-label">
      格式
      <select v-model="p.format_type">
        <option v-for="(label, key) in formats" :key="key" :value="key">{{ translateUI(label) }}</option>
      </select>
    </label>
    <template v-if="showMap">
      <div class="ft-split">
        <label class="ft-check">
          <input v-model="f.manualMapping" type="checkbox" />
          手动映射数据列
        </label>
        <div v-if="inspected" class="ft-wrap">
          <button
            v-if="Object.keys(initialMap(inspected)).length"
            class="ft-link"
            @click="loadMapping(f, initialMap(inspected))"
          >
            应用检测结果
          </button>
          <button v-if="f.mode === 'text'" class="ft-link" :disabled="suggestBusy" @click="suggest">
            <component
              :is="suggestBusy ? LoaderCircle : Sparkles"
              :class="{ 'ft-spin': suggestBusy }"
              :size="15"
            />
            AI 辅助
          </button>
        </div>
      </div>
      <template v-if="f.manualMapping">
        <div class="ft-column mappings">
          <div v-for="column in fields" :key="column" class="ft-row">
            <span class="ft-rest truncate" :title="column">{{ column }}</span>
            <select v-model="f.mapping[column]" :aria-label="column + ' 的角色'">
              <option :value="undefined" disabled>选择角色</option>
              <option value="">忽略</option>
              <option v-for="(label, role) in roles" :key="role" :value="role">
                {{ translateUI(label) }} · {{ role }}
              </option>
            </select>
            <button
              v-if="!inspected?.columns.includes(column)"
              class="icon"
              title="删除自定义列"
              @click="delete f.mapping[column]"
            >
              <X :size="15" />
            </button>
          </div>
        </div>
        <div class="ft-row">
          <input
            v-model.trim="addColumn"
            aria-label="新增数据列"
            placeholder="数据列名"
            @keydown.enter.prevent="add"
          />
          <button class="secondary" :disabled="!addColumn" @click="add">
            <Plus :size="15" />
            添加列
          </button>
        </div>
        <template v-if="f.mode === 'text'">
          <label class="ft-label">
            统一系统提示词
            <textarea v-model="f.system" placeholder="可选，放在已有系统消息之前" />
          </label>
          <details class="ft-detail">
            <summary>标签映射</summary>
            <label class="ft-label">
              标签字典（JSON）
              <textarea
                v-model="f.labels"
                class="ft-code"
                :placeholder="JSON.stringify({ label: { '0': '否', '1': '是' } })"
              />
            </label>
          </details>
        </template>
      </template>
    </template>
    <p v-if="!inspected && !f.manualMapping && showMap" class="ft-note">
      <SlidersHorizontal :size="13" />
      可先检查样本，再决定是否手动指定列角色。
    </p>
  </section>
  <TokenPreview v-if="f.mode === 'text' && !isRL(objective)" :form="f" />
</template>
<style scoped>
.mappings {
  gap: 8px;
}
.mappings select {
  max-width: 56%;
}
.preview {
  border-radius: 8px;
  border: 1px solid var(--border);
}
.preview td span {
  display: -webkit-box;
  -webkit-line-clamp: 4;
  -webkit-box-orient: vertical;
  overflow: hidden;
  min-width: 135px;
}
</style>
