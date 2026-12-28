<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, watch } from 'vue'
import {
  ArrowDownToLine,
  ArrowLeft,
  ArrowUpRight,
  Braces,
  Check,
  ChevronRight,
  CircleAlert,
  CodeXml,
  Copy,
  Cpu,
  Database,
  FilePlus2,
  FileText,
  GitBranch,
  History,
  List,
  ListChecks,
  LoaderCircle,
  MessagesSquare,
  Play,
  Plus,
  Redo2,
  RefreshCw,
  Replace,
  Rows3,
  Save,
  Search,
  Shuffle,
  SquareFunction,
  StickyNote,
  Trash2,
  Undo2,
  Upload,
  Workflow,
} from 'lucide-vue-next'
import { ApiError, api, confirmAction, nativeOwner, notify, route, saveText } from '../api'
import { errorText, when } from './catalog'
import {
  clone,
  configProblem,
  dependencies,
  hasLiteralSecret,
  networkNotice,
  newRecord,
  normalizePayload,
  placeNode,
  prefix,
  recipeGraph,
  remapColumn,
  seedPayload,
  serializeGraph,
  templatePayload,
  templates,
  uniqueID,
  uniqueName,
  type Block,
  type Column,
  type Config,
  type Point,
  type Processor,
  type Recipe,
  type RecipePayload,
  type RecipeProblem,
  type RecipeRecord,
} from './recipe'
import { stateNames, terminal, useRecipeJobs, type Execution } from './recipeJobs'
import CatalogDialog from './CatalogDialog.vue'
import RecipeCanvas from './RecipeCanvas.vue'
import RecipeColumn from './RecipeColumn.vue'
import RecipeJob from './RecipeJob.vue'
import RecipeJson from './RecipeJson.vue'
import RecipeModels from './RecipeModels.vue'
import { useRecipeLaunch } from './recipeLaunch'
import RecipeProcessors from './RecipeProcessors.vue'
import RecipeRunSetup from './RecipeRunSetup.vue'
import RecipeSeed from './RecipeSeed.vue'
import './catalog.css'

type Panel = '' | 'note' | 'seed' | 'column' | 'models' | 'processors' | 'code' | 'run' | 'history'
const icons: Record<string, any> = {
  math: SquareFunction,
  dialog: MessagesSquare,
  summary: FileText,
  code: CodeXml,
  grade: ListChecks,
  sample: Shuffle,
}
const base = prefix + '/recipes'
const library = ref<RecipeRecord[]>([])
const editor = ref<RecipeRecord>()
const lastSaved = ref('')
const query = ref('')
const loading = ref(false)
const busy = ref(false)
const panel = ref<Panel>('')
const list = ref(false)
const columnIndex = ref(-1)
const modelIndex = ref(0)
const note = ref({ id: '', name: '', markdown: '' })
function editNote(block?: Block) {
  const node = block && payload.value?.ui.nodes[block.index]
  note.value = { id: node?.id || '', name: String(node?.name || ''), markdown: String(node?.markdown || '') }
  open('note')
}
function applyNote(remove = false) {
  const value = note.value
  apply((p) => {
    const prev = p.ui.nodes.find((n) => n.id === value.id)
    if (remove) p.ui.nodes = p.ui.nodes.filter((n) => n.id !== value.id)
    else if (prev) Object.assign(prev, value)
    else
      p.ui.nodes.push({
        ...value,
        id: 'note_' + uniqueID(),
        node_type: 'markdown_note',
        width: 400,
        x: 0,
        y: 0,
        note_color: '#FFF1C2',
        note_opacity: 35,
        bq_auto: true,
      })
  })
}
const columnInput = ref('')
const json = ref<Config>({})
const jsonForm = ref<HTMLFormElement>()
const mode = ref<'preview' | 'full'>('preview')
const error = ref('')
const libraryError = ref('')
const validation = ref<RecipeProblem[]>([])
const validState = ref('')
const undoList = ref<RecipePayload[]>([])
const redoList = ref<RecipePayload[]>([])
const chooser = ref<HTMLInputElement>()
const history = ref<Execution[]>([])
const loadingHistory = ref(false)
const jobs = useRecipeJobs()
const launch = useRecipeLaunch()
const { live, current, historical, logs, visible, running, warning } = jobs
const records = computed(() =>
  library.value.filter((r) => r.name.toLocaleLowerCase().includes(query.value.toLocaleLowerCase().trim()))
)
const payload = computed(() => editor.value?.payload)
const recipe = computed(() => payload.value?.recipe)
const dirty = computed(() => !!editor.value && JSON.stringify(editor.value) !== lastSaved.value)
const attributes = computed(() => validation.value.map((e) => e.path || '').filter(Boolean))
const recent = computed(() => live.value && (running.value || live.value.recipeId === editor.value?.id))
const graph = computed(() => (payload.value ? recipeGraph(payload.value) : []))
const outputCount = computed(() => recipe.value?.columns.filter((c) => !c.drop).length || 0)
const summary = (r: RecipeRecord) => r.payload?.recipe?.columns?.length ?? 0
let active = true,
  loadedKey = -1,
  refreshToken = 0

async function refresh() {
  const token = ++refreshToken
  loading.value = true
  libraryError.value = ''
  try {
    const { recipes } = await api<{ recipes: RecipeRecord[] }>(base)
    if (token === refreshToken) library.value = recipes.sort((a, b) => b.updatedAt - a.updatedAt)
  } catch (e) {
    if (token === refreshToken) libraryError.value = errorText(e)
  } finally {
    if (token === refreshToken) loading.value = false
  }
}
function reset() {
  panel.value = ''
  error.value = ''
  validState.value = ''
  validation.value = []
}
function startEdit(record: RecipeRecord) {
  try {
    const data = { ...record, payload: normalizePayload(record.payload) }
    editor.value = data
    lastSaved.value = JSON.stringify(data)
    undoList.value = []
    redoList.value = []
    reset()
    list.value = false
  } catch (e) {
    notify(errorText(e), 'error')
  }
}
function create(id = 'blank') {
  const name = templates.find((t) => t.id === id)?.name || '未命名配方'
  startEdit(newRecord(name, templatePayload(id)))
  if (id === 'summary') open('seed')
}
async function openRecord(r: RecipeRecord) {
  if (busy.value) return
  busy.value = true
  try {
    startEdit(await api(base + '/' + encodeURIComponent(r.id)))
  } catch (e) {
    notify(errorText(e), 'error')
    refresh()
  } finally {
    busy.value = false
  }
}
async function leave() {
  if (busy.value) return false
  if (dirty.value && !(await confirmAction('当前配方仍有未保存的更改。放弃更改并离开？', '放弃编辑'))) return false
  reset()
  editor.value = undefined
  return true
}
async function removeRecipe(record: RecipeRecord) {
  if (!(await confirmAction('删除配方「' + record.name + '」及其运行记录？已生成的数据集保留。', '删除配方')))
    return
  try {
    await api(base + '/' + encodeURIComponent(record.id), undefined, 'DELETE')
    library.value = library.value.filter((r) => r.id !== record.id)
    if (live.value?.recipeId === record.id) live.value = undefined
    notify('配方已删除。')
  } catch (e) {
    notify(errorText(e), 'error')
  }
}
function duplicateRecord(r: RecipeRecord) {
  startEdit(newRecord(r.name + ' 副本', r.payload))
}
function outputConfig() {
  if (!editor.value) return
  try {
    if (hasLiteralSecret(editor.value.payload)) throw Error('请先移除配方中的明文密钥。')
    const filename =
      editor.value.name
        .trim()
        .replace(/[\\/:*?"<>|]/g, '_')
        .slice(0, 100) || 'recipe'
    saveText(filename + '.json', JSON.stringify(serializeGraph(editor.value.payload), null, 2)).catch((e) =>
      notify(errorText(e), 'error')
    )
  } catch (e) {
    notify(errorText(e), 'error')
  }
}
async function importCollection(raw: Config) {
  const recipes = raw.recipes.map((entry: RecipeRecord) => {
    if (typeof entry?.id !== 'string' || !entry.id || entry.id.length > 128 || /^\.{1,2}$|[\\/]/.test(entry.id))
      throw Error('配方集合包含无效标识。')
    const data = normalizePayload(entry.payload)
    if (hasLiteralSecret(data)) throw Error('请移除配方集合中的明文密钥。')
    return { ...entry, payload: data }
  })
  const ids = new Set(recipes.map((r: RecipeRecord) => r.id))
  const executions = Array.isArray(raw.executions)
    ? raw.executions.filter((r: Config) => ids.has(r?.recipeId))
    : []
  if (!recipes.length) throw Error('文件中没有配方。')
  if (hasLiteralSecret(executions)) throw Error('请移除运行记录中的明文密钥。')
  if (
    !(await confirmAction(
      '导入 ' +
        recipes.length +
        ' 份配方和 ' +
        executions.length +
        ' 条运行记录？已存在的记录将跳过。运行前请核对服务端点和 MCP 命令。',
      '导入配方集合'
    ))
  )
    return
  const result = await api<{ recipes: number; executions: number }>(base + '/import', { recipes, executions })
  notify('已导入 ' + result.recipes + ' 份配方和 ' + result.executions + ' 条运行记录。')
  await refresh()
}
async function loadFile(input: HTMLInputElement) {
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  try {
    const raw = JSON.parse((await file.text()).replace(/^\uFEFF/, ''))
    if (Array.isArray(raw?.recipes)) {
      await importCollection(raw)
      return
    }
    const p = normalizePayload(raw)
    const name = typeof raw.name === 'string' ? raw.name : file.name.replace(/\.json$/i, '')
    if (!(await leave())) return
    startEdit(newRecord(name, p))
    if (hasLiteralSecret(p) || networkNotice(p.recipe))
      notify('配方包含外部连接或敏感配置。请先检查 JSON 再运行。', 'info')
  } catch (e) {
    notify('无法导入。' + errorText(e), 'error')
  }
}
function open(value: Panel) {
  if (busy.value) return
  panel.value = value
  error.value = ''
  if (value === 'code' && payload.value) json.value = serializeGraph(payload.value)
  if (value === 'history') readHistory()
}
function edit(block: Block) {
  if (block.kind === 'note') editNote(block)
  else if (block.kind === 'seed') open('seed')
  else if (block.kind === 'processor') open('processors')
  else if (block.kind === 'model') {
    modelIndex.value = block.index
    open('models')
  } else column(block.index)
}
function column(index = -1, input = '') {
  columnIndex.value = index
  columnInput.value = input
  open('column')
}
function apply(fn: (p: RecipePayload) => void) {
  if (!editor.value || busy.value) return
  const old = editor.value.payload
  const next = clone(old)
  fn(next)
  const ids = (p: RecipePayload) => [
    ...recipeGraph(p).map((b) => b.id),
    ...p.recipe.model_providers.map((s) => s.name),
  ]
  const nextIDs = new Set(ids(next))
  const removed = ids(old).filter((id) => !nextIDs.has(id))
  next.ui.nodes = next.ui.nodes.filter((n) => !removed.includes(n.id))
  next.ui.edges = next.ui.edges.filter((e) => !removed.includes(e.from) && !removed.includes(e.to))
  if (JSON.stringify(old) !== JSON.stringify(next)) {
    undoList.value.push(old)
    if (undoList.value.length > 40) undoList.value.shift()
    redoList.value = []
    editor.value.payload = next
  }
  reset()
}
function undo(redo = false) {
  const source = redo ? redoList.value : undoList.value
  if (!editor.value || busy.value || !source.length) return
  const dest = redo ? undoList.value : redoList.value
  dest.push(editor.value.payload)
  editor.value.payload = source.pop()!
  reset()
}
function applyJSON() {
  if (!jsonForm.value?.reportValidity()) return
  try {
    const value = normalizePayload(json.value)
    apply((p) => {
      p.recipe = value.recipe
      p.run = value.run
      p.ui = value.ui
    })
  } catch (e) {
    error.value = errorText(e)
  }
}
function saveSeed(config: Config | undefined, ui: Config) {
  apply((p) => {
    if (config) p.recipe.seed_config = config
    else delete p.recipe.seed_config
    for (const key of Object.keys(p.ui)) if (key.startsWith('seed_')) delete p.ui[key]
    const { seed_drop_columns = [], ...rest } = ui
    Object.assign(p.ui, rest)
    const idx = p.recipe.processors.findIndex(
      (item) => item.name === 'drop_seed_columns' && item.processor_type === 'drop_columns'
    )
    if (idx >= 0 && !seed_drop_columns.length) p.recipe.processors.splice(idx, 1)
    else if (idx >= 0) p.recipe.processors[idx].column_names = seed_drop_columns
    else if (seed_drop_columns.length) {
      p.recipe.processors.push({
        name: 'drop_seed_columns',
        processor_type: 'drop_columns',
        column_names: seed_drop_columns,
      })
    }
  })
}
function saveModels(value: Recipe) {
  apply((p) => {
    p.recipe = value
  })
}
function saveProcessors(items: Processor[]) {
  apply((p) => {
    p.recipe.processors = items
  })
}
function saveColumn(item: Column, duplicate = false) {
  apply((p) => {
    const i = columnIndex.value
    if (duplicate)
      item.name = uniqueName(item.name + '_copy', [
        ...recipeGraph(p).map((b) => b.id),
        ...(p.ui.seed_columns || []),
      ])
    if (i < 0 || duplicate) p.recipe.columns.push(item)
    else {
      const old = p.recipe.columns[i].name
      p.recipe.columns[i] = item
      if (old !== item.name) remapColumn(p, old, item.name)
    }
  })
}
async function removeColumn() {
  const i = columnIndex.value
  const r = recipe.value
  if (!r) return
  const name = r.columns[i].name
  const refs = [...r.columns, ...r.processors].filter((c) => dependencies(c, [name]).length).map((c) => c.name)
  if (
    refs.length &&
    !(await confirmAction(
      refs.join('、') + ' 正在引用 ' + name + '。删除后需要手动更新这些引用。继续吗？',
      '删除列'
    ))
  )
    return
  apply((p) => {
    p.recipe.columns.splice(i, 1)
  })
}
function move(b: Block, point: Point) {
  apply((p) => placeNode(p, b, point))
}
function arrange() {
  apply((p) => {
    const ids = new Set(recipeGraph(p).map((b) => b.id))
    p.ui.nodes = p.ui.nodes.filter((n) => n.node_type === 'markdown_note' || !ids.has(n.id))
    for (const n of p.ui.nodes) if (n.node_type === 'markdown_note') n.bq_auto = true
  })
}
function connect(input: string, target: Block) {
  if (target.kind !== 'column') return
  const item = recipe.value?.columns[target.index]
  if (!item || input === item.name || dependencies(item, [input]).length) return
  const add = '{{ ' + input + ' }}'
  const field =
    item.column_type === 'expression'
      ? 'expr'
      : item.column_type.startsWith('llm-') || item.column_type === 'image'
        ? 'prompt'
        : ''
  if (!field && !['embedding', 'validation'].includes(item.column_type)) {
    notify('将引用拖到表达式、模型或校验列。', 'info')
    return
  }
  const pending = [input],
    seen = new Set<string>()
  while (pending.length) {
    const key = pending.pop()!
    if (key === item.name) {
      notify('这条连线会产生循环引用。', 'error')
      return
    }
    if (!seen.has(key)) pending.push(...(graph.value.find((b) => b.id === key)?.inputs || []))
    seen.add(key)
  }
  apply((p) => {
    const col = p.recipe.columns[target.index]
    if (field) col[field] = [col[field], add].filter(Boolean).join(' ')
    else if (col.column_type === 'embedding') col.target_column = input
    else col.target_columns = [...new Set([...(col.target_columns || []), input])]
  })
}
async function save(copy = false) {
  const current = editor.value
  if (!current) return
  if (!current.name.trim()) throw Error('请输入配方名称。')
  if (hasLiteralSecret(current.payload)) throw Error('请先移除明文密钥。模型服务可用 api_key_env 指定环境变量。')
  if (!copy && !dirty.value && current.updatedAt) return current
  const record = copy ? newRecord(current.name.trim() + ' 副本', current.payload) : current
  const result = await api<RecipeRecord>(
    base + '/' + encodeURIComponent(record.id),
    {
      ...record,
      payload: serializeGraph(record.payload),
      name: record.name.trim(),
      baseUpdatedAt: record.updatedAt || undefined,
      updatedAt: Math.max(Date.now(), record.updatedAt + 1),
    },
    'PUT'
  )
  const data = { ...result, payload: normalizePayload(result.payload) }
  library.value = [data, ...library.value.filter((r) => r.id !== data.id)]
  editor.value = data
  lastSaved.value = JSON.stringify(data)
  return data
}
function setError(e: unknown) {
  if (e instanceof ApiError && [409, 410].includes(e.status))
    error.value = '此配方已在其他窗口修改或删除。可用「保存副本」保留当前更改。'
  else error.value = errorText(e)
}
async function saveNow(copy = false) {
  if (busy.value || !editor.value) return
  busy.value = true
  error.value = ''
  try {
    await save(copy)
    notify(copy ? '副本已保存。' : '配方已保存。')
  } catch (e) {
    setError(e)
  } finally {
    busy.value = false
  }
}
async function validate(input: RecipePayload, starting = false) {
  validState.value = ''
  validation.value = []
  const msg = configProblem(input)
  if (msg) throw Error(msg)
  if (hasLiteralSecret(input)) throw Error('请移除明文密钥后继续。')
  const notice = networkNotice(input.recipe)
  if (
    notice &&
    (nativeOwner() ? starting : !starting || input.recipe.mcp_providers.some((p) => p.provider_type === 'stdio'))
  ) {
    if (
      !(await confirmAction(
        '配方包含以下连接。只在确认来源可信后继续。\n\n' + notice,
        starting ? '运行配方' : '校验配方'
      ))
    )
      return false
  }
  const res = await api<{ valid: boolean; errors: RecipeProblem[]; raw_detail?: string }>(prefix + '/validate', {
    recipe: input.recipe,
    run: input.run,
  })
  if (!res.valid) {
    validation.value = res.errors.length ? res.errors : [{ message: res.raw_detail || '配方校验失败。' }]
    if (starting) error.value = validation.value.map((m) => m.message).join(' · ')
    return false
  }
  validState.value = res.raw_detail || '配方校验通过'
  return true
}
async function check() {
  if (!payload.value || busy.value) return
  busy.value = true
  error.value = ''
  try {
    await validate(payload.value)
  } catch (e) {
    setError(e)
  } finally {
    busy.value = false
  }
}
function setup(modeName: 'preview' | 'full') {
  mode.value = modeName
  open('run')
}
async function run(config: Config) {
  const p = payload.value
  if (!p || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const value = { ...p, run: config as RecipePayload['run'] }
    if (!(await validate(value, true))) return
    if (!(await launch.prepare(value.recipe))) return
    p.run = value.run
    const saved = await save()
    if (saved) {
      await jobs.start(saved)
      panel.value = ''
    }
  } catch (e) {
    setError(e)
  } finally {
    busy.value = false
  }
}
async function readHistory() {
  const id = editor.value?.id
  if (!id) return
  loadingHistory.value = true
  history.value = []
  try {
    history.value = await jobs.history(id)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    loadingHistory.value = false
  }
}
function selectJob(item?: Execution) {
  panel.value = ''
  jobs.show(item)
}
function jobCancel() {
  jobs.cancel().catch((e) => notify(errorText(e), 'error'))
}
async function fromRoute() {
  if (!active || route.page !== 'recipes' || route.key === loadedKey) return
  loadedKey = route.key
  const params = route.params
  if (!editor.value) refresh()
  await jobs.recover(params.job || '')
  if (route.key !== loadedKey || route.page !== 'recipes' || busy.value) return
  if (params.dataset && (await leave())) {
    const value = seedPayload(params)
    startEdit(newRecord((params.title || '数据集') + ' · 扩展', value))
    if (params.seed === 'hf' || !value.ui.seed_columns?.length) open('seed')
  } else if (params.recipe && (await leave())) {
    const item = library.value.find((r) => r.id === params.recipe)
    if (item) openRecord(item)
  }
}
function shortcuts(event: KeyboardEvent) {
  if (
    !active ||
    route.page !== 'recipes' ||
    !editor.value ||
    panel.value ||
    visible.value ||
    busy.value ||
    !(event.metaKey || event.ctrlKey)
  )
    return
  if (event.key.toLowerCase() === 's') {
    event.preventDefault()
    saveNow(event.shiftKey)
  }
  if (
    event.key.toLowerCase() === 'z' &&
    !(event.target as HTMLElement)?.matches('input,textarea,[contenteditable]')
  ) {
    event.preventDefault()
    undo(event.shiftKey)
  }
}
watch(() => route.key, fromRoute)
onMounted(() => {
  window.addEventListener('keydown', shortcuts)
  fromRoute()
})
onActivated(() => {
  active = true
  fromRoute()
})
onDeactivated(() => {
  active = false
})
onBeforeUnmount(() => window.removeEventListener('keydown', shortcuts))
</script>
<template>
  <div v-if="!editor" class="page catalog">
    <div class="page-head">
      <div>
        <h1>数据配方</h1>
        <p class="subtitle">用采样、表达式或模型生成数据，预览结果后保存为训练集。</p>
      </div>
      <div class="row">
        <input
          hidden
          ref="chooser"
          type="file"
          accept=".json,application/json"
          @change="loadFile($event.target as HTMLInputElement)"
        />
        <button class="secondary" @click="chooser?.click()">
          <Upload :size="15" />
          导入 JSON
        </button>
        <button class="primary" @click="create()">
          <Plus :size="16" />
          新建配方
        </button>
      </div>
    </div>
    <button v-if="recent && live" class="running" @click="selectJob()">
      <LoaderCircle class="spin" :size="16" />
      {{ live.recipeName || '配方任务' }} · {{ translateUI(stateNames[live.status]) }}
      <span class="push" />
      查看进度
      <ChevronRight :size="16" />
    </button>
    <div v-if="libraryError || warning" class="error-box">{{ libraryError || warning }}</div>
    <div class="section-title"><h2>从模板开始</h2></div>
    <div class="templates">
      <button v-for="t in templates" :key="t.id" class="panel" @click="create(t.id)">
        <span class="row">
          <span class="mark"><component :is="icons[t.id]" :size="18" /></span>
          <strong>{{ translateUI(t.name) }}</strong>
          <span class="push" />
          <ArrowUpRight class="muted" :size="15" />
        </span>
        <span class="description">{{ translateUI(t.desc) }}</span>
        <span class="meta">
          {{ translateUI(t.tag) }} · {{ templatePayload(t.id).recipe.columns.length }} 个生成列
        </span>
      </button>
    </div>
    <div class="section-title row">
      <h2>我的配方</h2>
      <span class="pill">{{ library.length }}</span>
      <span class="push" />
      <label class="search-field">
        <Search :size="15" />
        <input type="search" v-model="query" placeholder="搜索配方" />
      </label>
      <button class="icon" title="刷新配方" :disabled="loading" @click="refresh">
        <RefreshCw :size="16" :class="{ spin: loading }" />
      </button>
    </div>
    <div v-if="records.length" class="cat-table">
      <div v-for="r in records" :key="r.id" class="entry">
        <span class="mark"><Workflow :size="17" /></span>
        <div class="push">
          <button class="title" @click="openRecord(r)">{{ r.name }}</button>
          <div class="meta">
            <span>{{ summary(r) }} 个生成列</span>
            <span>更新于 {{ when(r.updatedAt, true) }}</span>
          </div>
        </div>
        <div class="actions">
          <button class="icon" title="复制为新配方" @click="duplicateRecord(r)"><Copy :size="15" /></button>
          <button
            class="icon danger"
            title="删除配方"
            :disabled="running && live?.recipeId === r.id"
            @click="removeRecipe(r)"
          >
            <Trash2 :size="15" />
          </button>
          <button class="secondary" @click="openRecord(r)">
            编辑
            <ChevronRight :size="14" />
          </button>
        </div>
      </div>
    </div>
    <div v-else class="library-empty row">
      <span class="mark"><FilePlus2 :size="18" /></span>
      <div class="push">
        <h3>{{ loading ? '正在加载配方' : query ? '没有匹配的配方' : '还没有保存的配方' }}</h3>
        <p v-if="!loading" class="hint">
          {{ query ? '换一个关键词试试。' : '先用口算练习试跑一次，无需下载模型。' }}
        </p>
      </div>
      <button v-if="!loading && !query" class="secondary" @click="create('math')">
        试用口算模板
        <ChevronRight :size="15" />
      </button>
    </div>
  </div>
  <div v-else-if="payload && recipe" class="catalog designer">
    <div class="row headline">
      <button class="icon" title="返回配方列表" aria-label="返回配方列表" :disabled="busy" @click="leave">
        <ArrowLeft :size="18" />
      </button>
      <input
        type="text"
        class="name push"
        aria-label="配方名称"
        v-model="editor.name"
        :disabled="busy"
        placeholder="输入配方名称"
      />
      <span v-if="dirty || !editor.updatedAt" class="hint unsaved">未保存</span>
      <button class="icon" title="保存副本" aria-label="保存副本" :disabled="busy" @click="saveNow(true)">
        <Copy :size="16" />
      </button>
      <button class="icon" title="导出 JSON" aria-label="导出 JSON" :disabled="busy" @click="outputConfig">
        <ArrowDownToLine :size="16" />
      </button>
      <button
        class="icon"
        title="运行记录"
        aria-label="运行记录"
        :disabled="!editor.updatedAt || busy"
        @click="open('history')"
      >
        <History :size="17" />
      </button>
      <button class="secondary" :disabled="busy" @click="saveNow()">
        <Save :size="15" />
        保存
      </button>
      <button class="secondary" :disabled="busy" @click="check">
        <LoaderCircle v-if="busy" class="spin" :size="15" />
        <Check v-else :size="15" />
        校验
      </button>
      <button class="secondary" :disabled="busy || running" @click="setup('preview')">
        <Rows3 :size="15" />
        预览
      </button>
      <button class="primary" :disabled="busy || running" @click="setup('full')">
        <Play :size="14" />
        生成
      </button>
    </div>
    <div class="wrap-row controls">
      <button class="insert" :disabled="busy" @click="column()">
        <Plus :size="16" />
        添加列
      </button>
      <button :disabled="busy" @click="open('seed')">
        <Database :size="15" />
        种子数据
        <span v-if="recipe.seed_config" class="dot" />
      </button>
      <button
        :disabled="busy"
        @click="
          () => {
            modelIndex = 0
            open('models')
          }
        "
      >
        <Cpu :size="15" />
        模型与工具
        <span v-if="recipe.model_configs.length" class="qty">{{ recipe.model_configs.length }}</span>
      </button>
      <button :disabled="busy" @click="open('processors')">
        <Replace :size="15" />
        后处理
      </button>
      <button :disabled="busy" @click="open('code')">
        <Braces :size="15" />
        JSON
      </button>
      <button class="icon" :disabled="busy" @click="editNote()" title="添加注释" aria-label="添加注释">
        <StickyNote :size="15" />
      </button>
      <span class="push" />
      <button class="icon" title="撤销" aria-label="撤销" :disabled="!undoList.length || busy" @click="undo()">
        <Undo2 :size="15" />
      </button>
      <button class="icon" title="重做" aria-label="重做" :disabled="!redoList.length || busy" @click="undo(true)">
        <Redo2 :size="15" />
      </button>
      <span class="divider" />
      <button class="icon" :class="{ insert: !list }" title="画布视图" aria-label="画布视图" @click="list = false">
        <GitBranch :size="16" />
      </button>
      <button class="icon" :class="{ insert: list }" title="列表视图" aria-label="列表视图" @click="list = true">
        <List :size="16" />
      </button>
    </div>
    <div v-if="!panel && error" class="error-box">
      <CircleAlert :size="16" />
      {{ translateUI(error) }}
    </div>
    <div v-if="validation.length" class="issues error-box">
      <p v-for="(v, i) in validation" :key="i">
        <b v-if="v.path">{{ v.path }} ·</b>
        {{ v.message }}
      </p>
    </div>
    <button v-if="recent && live" class="running" @click="selectJob()">
      <LoaderCircle v-if="running" class="spin" :size="16" />
      <Check v-else :size="16" />
      {{ live.recipeName || '当前任务' }} · {{ translateUI(stateNames[live.status] || live.status) }}
      <span v-if="running && live.progress?.percent != null">{{ Number(live.progress.percent).toFixed(1) }}%</span>
      <span v-else-if="live.dataset_rows != null">{{ live.dataset_rows }} 行</span>
      <span class="push" />
      {{ running ? '查看进度' : '查看结果' }}
      <ChevronRight :size="16" />
    </button>
    <RecipeCanvas
      v-if="!list"
      :payload="payload"
      :highlights="attributes"
      @edit="edit"
      @insert="column(-1, $event)"
      @move="move"
      @arrange="arrange"
      @connect="connect"
    />
    <div v-else class="cat-table nodes">
      <div v-for="b in graph" :key="b.kind + '-' + b.index" class="entry">
        <span class="pill" :class="{ positive: b.kind === 'column' }">{{ translateUI(b.title) }}</span>
        <div class="push">
          <button class="title" @click="edit(b)">{{ b.detail }}</button>
          <p class="hint truncate">{{ b.description }}</p>
        </div>
        <div v-if="b.inputs.length" class="meta">
          <span v-for="n in b.inputs.slice(0, 3)" :key="n" class="pill">{{ n }}</span>
        </div>
        <button @click="edit(b)">
          编辑
          <ChevronRight :size="15" />
        </button>
      </div>
      <div v-if="!graph.length" class="empty">
        <Workflow :size="24" />
        <p>尚未添加生成列。</p>
        <button class="secondary" @click="column()">添加第一列</button>
      </div>
    </div>
    <div class="row status">
      <span class="hint">{{ recipe.columns.length }} 个生成列 · 保留 {{ outputCount }} 列</span>
      <span class="push" />
      <span v-if="validState" class="hint ok">{{ validState }}</span>
      <span v-if="editor.updatedAt && !dirty" class="hint">已保存 {{ when(editor.updatedAt, true) }}</span>
      <span v-else class="hint">⌘ S 保存</span>
    </div>
    <RecipeSeed v-if="panel === 'seed'" :payload="payload" @close="open('')" @save="saveSeed" />
    <RecipeModels
      v-else-if="panel === 'models'"
      :recipe="recipe"
      :index="modelIndex"
      @close="open('')"
      @save="saveModels"
    />
    <RecipeColumn
      v-else-if="panel === 'column'"
      :payload="payload"
      :index="columnIndex"
      :input="columnInput"
      @save="saveColumn"
      @duplicate="saveColumn($event, true)"
      @close="open('')"
      @remove="removeColumn"
    />
    <RecipeProcessors
      v-else-if="panel === 'processors'"
      :payload="payload"
      @close="open('')"
      @save="saveProcessors"
    />
    <RecipeRunSetup
      v-else-if="panel === 'run'"
      :mode="mode"
      :name="editor.name"
      :payload="payload"
      :busy="busy"
      :loading="launch.local.loading"
      @cancel-load="launch.local.cancelLoad"
      :error="error"
      @close="open('')"
      @start="run"
    />
    <CatalogDialog v-else-if="panel === 'note'" title="画布注释" :width="540" @close="open('')">
      <div class="stack">
        <label class="field">
          标题
          <input v-model.trim="note.name" placeholder="注释" />
        </label>
        <label class="field">
          内容
          <textarea rows="8" v-model="note.markdown" placeholder="记录数据来源、字段含义或运行建议" />
        </label>
        <p class="hint">注释只保存在画布中，不参与生成。</p>
      </div>
      <template #footer>
        <button v-if="note.id" class="danger" @click="applyNote(true)">
          <Trash2 :size="15" />
          删除注释
        </button>
        <span class="push" />
        <button @click="open('')">取消</button>
        <button class="primary" :disabled="!note.name && !note.markdown.trim()" @click="applyNote()">
          保存注释
        </button>
      </template>
    </CatalogDialog>
    <CatalogDialog v-else-if="panel === 'code'" title="编辑配方 JSON" :width="780" @close="open('')">
      <form ref="jsonForm" class="stack" @submit.prevent="applyJSON">
        <p class="hint">
          支持 BQTrain 配方与 Data Designer 配置。导入第三方文件时，请检查数据来源、服务端点和 MCP 命令。
        </p>
        <RecipeJson :rows="22" v-model="json" />
        <div v-if="error" class="error-box">{{ translateUI(error) }}</div>
      </form>
      <template #footer>
        <button @click="open('')">取消</button>
        <button class="primary" @click="applyJSON">应用 JSON</button>
      </template>
    </CatalogDialog>
    <CatalogDialog v-else-if="panel === 'history'" title="运行记录" @close="open('')">
      <div v-if="error" class="error-box">{{ translateUI(error) }}</div>
      <div v-if="history.length" class="cat-table">
        <div class="entry" v-for="h in history" :key="h.id">
          <span class="mark">
            <Rows3 v-if="h.execution_type === 'preview'" :size="16" />
            <Database v-else :size="16" />
          </span>
          <div class="push">
            <h3>{{ h.execution_type === 'preview' ? '预览' : '生成' }} · {{ when(h.createdAt, true) }}</h3>
            <div class="meta">
              <span>
                {{
                  !terminal(h.status) && live?.jobId !== h.jobId
                    ? '状态未知'
                    : translateUI(stateNames[h.status] || h.status)
                }}
              </span>
              <span v-if="h.dataset_rows || h.rows">{{ h.dataset_rows || h.rows }} 行</span>
            </div>
          </div>
          <button class="secondary" @click="selectJob(h)">
            查看
            <ChevronRight :size="15" />
          </button>
        </div>
      </div>
      <p v-else class="hint">{{ loadingHistory ? '正在读取记录…' : '还没有运行记录。' }}</p>
    </CatalogDialog>
  </div>
  <RecipeJob
    v-if="visible && current"
    :key="current.jobId"
    :job="current"
    :live="!historical"
    :logs="logs"
    :warning="historical ? '' : warning"
    @close="visible = false"
    @cancel="jobCancel"
  />
</template>
<style scoped>
.section-title {
  margin: 26px 0 13px;
}
.section-title h2 {
  font-size: 16px;
}
.section-title .search-field {
  max-width: 250px;
}
.templates {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
}
.templates button {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  text-align: left;
  gap: 11px;
  border-radius: 12px;
  padding: 16px;
  transition: border-color 0.15s;
}
.templates button:hover {
  border-color: var(--accent);
  background: var(--surface);
}
.templates .row {
  gap: 10px;
}
.templates strong {
  font-size: 15px;
}
.templates .description {
  font-size: 13px;
  line-height: 1.6;
  color: var(--muted);
  flex: 1;
}
.templates .meta {
  font-size: 12px;
}
.library-empty {
  border: 1px dashed var(--border);
  border-radius: 12px;
  background: var(--surface);
  padding: 21px;
  gap: 14px;
}
.library-empty p {
  margin-top: 4px;
}
.running {
  display: flex;
  width: 100%;
  background: var(--tint);
  border: 1px solid color-mix(in srgb, var(--accent) 15%, var(--border));
  color: var(--accent);
  font-size: 13px;
  margin-bottom: 12px;
  overflow-wrap: anywhere;
}
.running:hover {
  border-color: var(--accent);
}
.designer {
  height: 100%;
  min-height: 555px;
  display: flex;
  flex-direction: column;
  padding: 18px 24px 12px;
}
.headline {
  gap: 6px;
  margin-bottom: 13px;
}
.headline .name {
  font-size: 18px;
  font-weight: 600;
  border: 1px solid transparent;
  background: transparent;
  min-width: 90px;
  padding: 6px 7px;
}
.headline .name:hover {
  border-color: var(--border);
}
.headline .name:focus {
  background: var(--surface);
  border-color: var(--accent);
}
.headline button {
  font-size: 13px;
  flex-shrink: 0;
}
.controls {
  gap: 3px;
  margin-bottom: 11px;
}
.controls button {
  padding: 7px 9px;
  font-size: 13px;
  white-space: nowrap;
}
.controls .icon {
  padding: 0;
}
.controls .insert {
  background: var(--tint);
  color: var(--accent);
}
.dot {
  width: 6px;
  height: 6px;
  background: var(--accent);
  border-radius: 50%;
}
.qty {
  font: 11px var(--mono);
  color: var(--accent);
}
.divider {
  height: 16px;
  width: 1px;
  background: var(--border);
  margin: 0 5px;
}
.status {
  padding: 9px 1px 0;
}
.issues {
  display: grid;
  gap: 3px;
  max-height: 110px;
  overflow: auto;
}
.nodes {
  overflow: auto;
  flex: 1;
}
.nodes .meta {
  max-width: 35%;
}
@container (max-width:870px) {
  .designer {
    padding: 13px 16px 10px;
  }
  .headline button:not(.icon) {
    padding: 7px 8px;
  }
  .headline {
    gap: 3px;
  }
  .headline .name {
    font-size: 16px;
  }
  .unsaved {
    display: none;
  }
  .controls button:not(.icon) {
    padding: 6px 7px;
  }
  .templates button {
    padding: 13px;
  }
}
@container (max-width:740px) {
  .templates {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .headline {
    flex-wrap: wrap;
  }
  .controls .push {
    display: none;
  }
}
</style>
