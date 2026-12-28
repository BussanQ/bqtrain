<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, onMounted, ref } from 'vue'
import { Check, FileText, LoaderCircle, RefreshCw, Trash2, Upload, X } from 'lucide-vue-next'
import { api, confirmAction, nativeOwner, notify, pick, upload } from '../api'
import CatalogDialog from './CatalogDialog.vue'
import DocumentOptions from '../workspace/DocumentOptions.vue'
const ocr = ref(false),
  ocrLanguage = ref(''),
  visionModel = ref('')
import RecipeJson from './RecipeJson.vue'
import SamplesTable from './SamplesTable.vue'
import { errorText, repoId, size, type Format, type LocalDataset, type Sample } from './catalog'
import { clone, fieldList, prefix, seedPath, uniqueID, type Config, type RecipePayload } from './recipe'

interface Doc {
  file_id: string
  filename: string
  size_bytes: number
  status: string
  error?: string
}
interface Inspection {
  resolved_path: string
  resolved_paths?: string[]
  columns: string[]
  preview_rows: Sample[]
  total_rows?: number
}
const props = defineProps<{ payload: RecipePayload }>()
const emit = defineEmits<{ close: []; save: [config: Config | undefined, ui: Config] }>()
const existing = props.payload.recipe.seed_config,
  ui = props.payload.ui
const config = ref<Config>(
  clone(existing || { source: { seed_type: 'local', path: '' }, sampling_strategy: 'ordered' })
)
const source = computed(() => config.value.source)
const kind = computed(() => source.value.seed_type)
const docType = computed(() => kind.value === 'unstructured')
const hasSource = computed(() =>
  kind.value === 'github_repo'
    ? source.value.repos?.length && source.value.item_types?.length
    : docType.value
      ? source.value.paths?.length || source.value.path
      : source.value.path || !Object.hasOwn(kinds, kind.value)
)
const kinds: Record<string, string> = {
  local: '本地数据集',
  hf: 'Hugging Face',
  unstructured: '文档切片',
  github_repo: 'GitHub',
}
const docs = ref<Doc[]>(clone(Array.isArray(ui.seed_documents) ? ui.seed_documents : []))
const newlyUploaded = new Set<string>()
const blockId = /^[a-f0-9]{32}$/.test(ui.seed_block_id) ? ui.seed_block_id : uniqueID().replaceAll('-', '')
const local = ref<LocalDataset[]>([])
const dataset = ref<string>(ui.seed_dataset_name || '')
const subset = ref<string>(ui.seed_subset || '')
const split = ref<string>(ui.seed_split || 'train')
const rows = ref<Sample[]>([])
const fields = ref<string[]>([...(ui.seed_columns || [])])
const githubFields = [
  'item_type',
  'repo',
  'number',
  'title',
  'body',
  'state',
  'author',
  'created_at',
  'closed_at',
  'url',
  'labels',
  'comments',
]
const seedDrop = props.payload.recipe.processors.find(
  (p) => p.name === 'drop_seed_columns' && p.processor_type === 'drop_columns'
)
const omitted = ref<string[]>(Array.isArray(seedDrop?.column_names) ? [...seedDrop.column_names] : [])
const total = ref<number>()
const error = ref('')
const notice = ref('')
const busy = ref('')
const chooser = ref<HTMLInputElement>()
const form = ref<HTMLFormElement>()
const mode = computed(() =>
  config.value.selection_strategy?.start != null
    ? 'range'
    : config.value.selection_strategy?.index != null
      ? 'partition'
      : 'all'
)
function selection(value: string) {
  config.value.selection_strategy =
    value === 'range' ? { start: 0, end: 99 } : value === 'partition' ? { index: 0, num_partitions: 2 } : undefined
}
function reset(clearPath = true) {
  total.value = undefined
  error.value = ''
  fields.value = []
  rows.value = []
  if (clearPath && kind.value === 'hf') source.value.path = ''
  if (clearPath && docType.value && docs.value.length) source.value.paths = []
}
function change(value: string) {
  const defaults: Record<string, Config> = {
    local: { path: '' },
    hf: { path: '' },
    unstructured: { paths: [], chunk_size: 1200, chunk_overlap: 100 },
    github_repo: {
      repos: [],
      item_types: ['issues', 'pulls'],
      limit: 100,
      include_comments: true,
      max_comments_per_item: 30,
    },
  }
  config.value.source = { seed_type: value, ...defaults[value] }
  reset()
  if (value === 'unstructured') fields.value = ['chunk_text', 'source_file']
  omitted.value = []
  if (value === 'github_repo') {
    fields.value = githubFields
    void checkToken()
  }
}
async function chooseSeed() {
  try {
    const path = await pick('dataset')
    if (!path) return
    source.value.path = path
    reset()
    await inspect()
  } catch (e) {
    error.value = errorText(e)
  }
}
async function getLocal() {
  try {
    local.value = (await api<{ datasets: LocalDataset[] }>('/api/hub/datasets/local')).datasets
  } catch (e) {
    notice.value = errorText(e)
  }
}
async function checkToken() {
  try {
    const res = await api<{ has_token: boolean }>(prefix + '/seed/github/env-token')
    notice.value = res.has_token
      ? '已检测到运行环境中的 GitHub 凭据。'
      : '可通过 GH_TOKEN 或 GITHUB_TOKEN 配置凭据。'
  } catch (e) {
    notice.value = errorText(e)
  }
}
async function inspect() {
  if (busy.value) return
  busy.value = '读取样例'
  reset(false)
  try {
    if (kind.value === 'local') {
      const path = String(source.value.path).trim()
      if (!path) throw Error('请选择数据集或输入工作区可读取的路径。')
      const res = await api<Format>('/api/hub/datasets/check-format', {
        dataset_name: path.replace(/\/\*\.parquet$/, ''),
      })
      fields.value = res.columns || []
      rows.value = res.preview_samples || []
      total.value = res.total_rows
      source.value.path = seedPath(path)
    } else {
      let res: Inspection
      if (kind.value === 'hf') {
        const id = repoId(dataset.value) || dataset.value.trim()
        if (!id) throw Error('请填写数据集 ID。')
        res = await api<Inspection>(prefix + '/seed/inspect', {
          dataset_name: id,
          subset: subset.value || undefined,
          split: split.value || 'train',
          preview_size: 10,
        })
        dataset.value = id
        source.value.path = res.resolved_path
      } else if (docType.value) {
        if (!docs.value.length) throw Error('请添加文档。')
        if (source.value.chunk_size <= source.value.chunk_overlap) throw Error('重叠长度应小于分块长度。')
        res = await api<Inspection>(prefix + '/seed/inspect-upload', {
          block_id: blockId,
          file_ids: docs.value.map((d) => d.file_id),
          file_names: docs.value.map((d) => d.filename),
          preview_size: 10,
          unstructured_chunk_size: source.value.chunk_size,
          unstructured_chunk_overlap: source.value.chunk_overlap,
        })
        source.value.paths = res.resolved_paths || [res.resolved_path]
      } else return
      fields.value = res.columns
      rows.value = res.preview_rows
      total.value = res.total_rows
    }
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = ''
  }
}
async function addFiles(input: HTMLInputElement) {
  if (!input.files?.length || busy.value) return
  const files = Array.from(input.files)
  input.value = ''
  busy.value = '正在上传'
  error.value = ''
  const errors: string[] = []
  for (const file of files) {
    try {
      const data = new FormData()
      data.set('file', file)
      busy.value = '上传 ' + file.name
      if (docType.value) {
        if (
          !docs.value.length &&
          source.value.paths?.length &&
          !(await confirmAction('当前配方使用已有文档路径。上传后将改用新文档，原文件保留。'))
        )
          break
        data.set('block_id', blockId)
        data.set('ocr', String(ocr.value))
        data.set('ocr_language', ocrLanguage.value)
        if (visionModel.value) {
          data.set('caption', 'true')
          data.set('vision_model', visionModel.value)
        }
        const res = await upload<Doc>(prefix + '/seed/upload-unstructured-file', data)
        if (res.status !== 'ok') throw Error(res.error || '文档解析失败')
        newlyUploaded.add(res.file_id)
        docs.value.push(res)
        reset()
      } else {
        const res = await upload<{ stored_path: string }>('/api/hub/datasets/upload', data)
        source.value.path = res.stored_path
        await getLocal()
      }
    } catch (e) {
      errors.push(file.name + ' · ' + errorText(e))
    }
  }
  busy.value = ''
  if (files.length > errors.length && (docs.value.length || !docType.value)) await inspect()
  if (errors.length) error.value = [...errors, error.value].filter(Boolean).join('\n')
}
async function unlink(doc: Doc) {
  if (
    !(await confirmAction(
      '从配方中移除 ' +
        doc.filename +
        '？' +
        (newlyUploaded.has(doc.file_id) ? '本次上传的临时文件也会删除。' : '其他配方仍可引用该文件。')
    ))
  )
    return
  if (newlyUploaded.has(doc.file_id)) await discard(doc.file_id)
  docs.value = docs.value.filter((d) => d.file_id !== doc.file_id)
  source.value.paths = []
  reset()
  if (docs.value.length) await inspect()
}
async function discard(id: string) {
  if (!newlyUploaded.delete(id)) return
  try {
    await api(prefix + '/seed/unstructured-file/' + blockId + '/' + encodeURIComponent(id), undefined, 'DELETE')
  } catch (e) {
    notify('临时文档清理失败。' + errorText(e), 'error')
  }
}
function clearFiles() {
  for (const id of [...newlyUploaded]) void discard(id)
}
function cancel() {
  clearFiles()
  emit('close')
}
async function remove() {
  if (!(await confirmAction('移除种子后，引用这些字段的生成列需要重新编辑。继续吗？'))) return
  clearFiles()
  emit('save', undefined, {})
}
function apply() {
  if (!form.value?.reportValidity() || !hasSource.value) return
  if (kind.value === 'local') source.value.path = seedPath(source.value.path.trim())
  const update: Config = {
    seed_source_type: kind.value,
    seed_columns: fields.value,
    seed_drop_columns: omitted.value.filter((c) => !fields.value.length || fields.value.includes(c)),
  }
  if (kind.value === 'hf')
    Object.assign(update, { seed_dataset_name: dataset.value, seed_split: split.value, seed_subset: subset.value })
  if (docType.value && docs.value.length)
    Object.assign(update, { seed_documents: docs.value, seed_block_id: blockId })
  else clearFiles()
  emit('save', clone(config.value), clone(update))
}
onMounted(() => {
  getLocal()
  if (kind.value === 'github_repo') {
    fields.value = githubFields
    void checkToken()
  }
})
</script>
<template>
  <CatalogDialog title="种子数据" :width="780" :locked="!!busy" @close="cancel">
    <form class="stack" ref="form" @submit.prevent="apply">
      <div class="tabs">
        <button
          v-for="(label, k) in kinds"
          type="button"
          :class="{ chosen: kind === k }"
          :disabled="!!busy"
          :key="k"
          @click="kind !== k && change(k)"
        >
          {{ translateUI(label) }}
        </button>
      </div>
      <div v-if="kind === 'local'" class="stack">
        <label class="field">
          工作区数据集
          <select
            :value="source.path"
            :disabled="!!busy"
            @change="
              ($event) => {
                source.path = ($event.target as HTMLSelectElement).value
                reset()
                source.path && inspect()
              }
            "
          >
            <option value="">请选择，或在下方输入路径</option>
            <option v-for="d in local" :key="d.id" :value="seedPath(d.path)">{{ d.label }}</option>
          </select>
        </label>
        <label class="field">
          工作区可读取的文件路径
          <input
            required
            :disabled="!!busy"
            v-model="source.path"
            @input="reset()"
            :placeholder="
              nativeOwner()
                ? '已授权的 JSONL、CSV、JSON、TSV、TXT、Parquet 或 Arrow'
                : 'JSONL、CSV、JSON 或 Parquet'
            "
          />
        </label>
      </div>
      <template v-else-if="kind === 'hf'">
        <label class="field">
          数据集 ID
          <input v-model="dataset" :disabled="!!busy" @input="reset()" placeholder="组织名/数据集名" />
        </label>
        <div class="fields">
          <label class="field">
            子集
            <input v-model="subset" :disabled="!!busy" @input="reset()" placeholder="默认" />
          </label>
          <label class="field">
            分割
            <input v-model="split" :disabled="!!busy" @input="reset()" placeholder="train" />
          </label>
        </div>
        <p v-if="source.path" class="path">{{ source.path }}</p>
        <p v-else class="hint">
          点击「读取样例」连接数据集并解析实际文件路径。权限受限时，请在设置中配置 Hugging Face 令牌。
        </p>
      </template>
      <template v-else-if="docType">
        <DocumentOptions v-model:ocr="ocr" v-model:language="ocrLanguage" v-model:model="visionModel" />
        <div class="fields">
          <label class="field">
            分块长度
            <input
              required
              min="1"
              max="20000"
              type="number"
              :disabled="!!busy"
              v-model.number="source.chunk_size"
              @input="reset()"
            />
          </label>
          <label class="field">
            重叠长度
            <input
              required
              min="0"
              :max="Math.max(source.chunk_size - 1, 0)"
              type="number"
              :disabled="!!busy"
              v-model.number="source.chunk_overlap"
              @input="reset()"
            />
          </label>
        </div>
        <div v-for="d in docs" :key="d.file_id" class="row">
          <FileText :size="15" />
          <span class="truncate push">{{ d.filename }}</span>
          <span class="hint">{{ size(d.size_bytes) }}</span>
          <button type="button" class="icon" :disabled="!!busy" aria-label="移除文档" @click="unlink(d)">
            <X :size="15" />
          </button>
        </div>
        <div v-if="!docs.length && source.paths?.length" class="path">{{ source.paths.join(' · ') }}</div>
        <p class="hint">支持 PDF、Markdown、纯文本等文档。按分块长度切片后，每行保留文本和源文件名。</p>
      </template>
      <template v-else-if="kind === 'github_repo'">
        <label class="field">
          仓库，每行一个
          <textarea
            rows="3"
            required
            placeholder="owner/repo"
            :value="source.repos?.join?.('\n')"
            @change="source.repos = fieldList(($event.target as HTMLTextAreaElement).value)"
          />
        </label>
        <div class="wrap-row">
          <label
            v-for="(label, k) in { issues: '议题', pulls: '拉取请求', commits: '提交' }"
            :key="k"
            class="check"
          >
            <input v-model="source.item_types" type="checkbox" :value="k" />
            {{ translateUI(label) }}
          </label>
          <label class="check">
            <input v-model="source.include_comments" type="checkbox" />
            包括评论
          </label>
        </div>
        <div class="fields">
          <label class="field">
            每个仓库每类最多条数
            <input required type="number" min="1" max="5000" v-model.number="source.limit" />
          </label>
          <label v-if="source.include_comments" class="field">
            每条最多评论数
            <input required type="number" min="0" max="200" v-model.number="source.max_comments_per_item" />
          </label>
        </div>
        <p class="hint">启动任务时才会访问 GitHub。{{ translateUI(notice) }}</p>
      </template>
      <RecipeJson v-else label="数据来源" v-model="config.source" />
      <p v-if="kind === 'local' && nativeOwner()" class="hint">
        本机文件的读取授权只在本次应用运行期间有效。要在重启后继续使用，请上传到数据集。
      </p>
      <div v-if="['local', 'unstructured', 'hf'].includes(kind)" class="wrap-row">
        <template v-if="kind !== 'hf'">
          <input
            hidden
            type="file"
            :multiple="docType"
            :accept="
              docType
                ? undefined
                : nativeOwner()
                  ? '.json,.csv,.jsonl,.parquet,.tsv,.txt,.arrow'
                  : '.json,.csv,.jsonl,.parquet'
            "
            ref="chooser"
            @change="addFiles($event.target as HTMLInputElement)"
          />
          <button
            v-if="nativeOwner() && !docType"
            class="secondary"
            type="button"
            :disabled="!!busy"
            @click="chooseSeed"
          >
            选择本机文件
          </button>
          <button class="secondary" type="button" :disabled="!!busy" @click="chooser?.click()">
            <Upload :size="15" />
            {{ docType ? '添加文档' : '上传到数据集' }}
          </button>
        </template>
        <button class="secondary" type="button" :disabled="!!busy || (docType && !docs.length)" @click="inspect">
          <LoaderCircle v-if="busy" class="spin" :size="15" />
          <RefreshCw v-else :size="15" />
          {{ busy || '读取样例' }}
        </button>
        <span v-if="total != null" class="hint">共 {{ total.toLocaleString() }} 行</span>
      </div>
      <div v-if="error" class="error-box">{{ translateUI(error) }}</div>
      <SamplesTable v-if="rows.length" :rows="rows" :columns="fields" />
      <div v-else-if="fields.length" class="wrap-row">
        <span v-for="c in fields" :key="c" class="pill">{{ c }}</span>
      </div>
      <details v-if="fields.length">
        <summary>从最终数据移除种子列 · 已选 {{ omitted.length }}</summary>
        <p class="hint">这些列仍可用于模板、校验和结构转换。此处修改会同步到后处理。</p>
        <div class="wrap-row">
          <label v-for="key in fields" :key="key" class="check">
            <input v-model="omitted" type="checkbox" :value="key" />
            {{ key }}
          </label>
        </div>
        <div class="wrap-row">
          <button type="button" @click="omitted = [...fields]">全部移除</button>
          <button type="button" @click="omitted = []">全部保留</button>
        </div>
      </details>
      <div class="fields selection">
        <label class="field">
          采样方式
          <select v-model="config.sampling_strategy">
            <option value="ordered">按顺序</option>
            <option value="shuffle">随机打乱</option>
          </select>
        </label>
        <label class="field">
          数据范围
          <select :value="mode" @change="selection(($event.target as HTMLSelectElement).value)">
            <option value="all">全部</option>
            <option value="range">指定行号</option>
            <option value="partition">按分区</option>
          </select>
        </label>
        <template v-if="mode === 'range'">
          <label class="field">
            起始索引（从 0 开始）
            <input type="number" min="0" required v-model.number="config.selection_strategy.start" />
          </label>
          <label class="field">
            结束索引（含）
            <input
              type="number"
              :min="config.selection_strategy.start"
              required
              v-model.number="config.selection_strategy.end"
            />
          </label>
        </template>
        <template v-if="mode === 'partition'">
          <label class="field">
            分区数
            <input type="number" min="1" required v-model.number="config.selection_strategy.num_partitions" />
          </label>
          <label class="field">
            分区索引（从 0 开始）
            <input
              type="number"
              min="0"
              :max="config.selection_strategy.num_partitions - 1"
              required
              v-model.number="config.selection_strategy.index"
            />
          </label>
        </template>
      </div>
    </form>
    <template #footer>
      <button v-if="existing" class="danger" :disabled="!!busy" @click="remove">
        <Trash2 :size="15" />
        移除种子
      </button>
      <span class="push" />
      <button :disabled="!!busy" @click="cancel">取消</button>
      <button class="primary" :disabled="!!busy || !hasSource" @click="apply">
        <Check :size="15" />
        应用种子
      </button>
    </template>
  </CatalogDialog>
</template>
<style scoped>
.tabs {
  margin: -6px 0 0;
}
.selection {
  border-top: var(--cat-line);
  padding-top: 16px;
}
.error-box {
  white-space: pre-wrap;
}
</style>
