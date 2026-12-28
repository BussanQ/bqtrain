<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref, shallowRef, watch } from 'vue'
import { Archive, ArrowDownToLine, FolderOpen, Pause, Play, RefreshCw, Trash2, Upload } from 'lucide-vue-next'
import { alertError, api, confirmAction, navigate, notify, pick } from '../api'
import { restricted, remote, user } from '../web'
import { date, useAction, useLoad } from './common'
import Sheet from './Sheet.vue'
import ArchiveSelection from '../chat/ArchiveSelection.vue'
import ChatData from './ChatData.vue'

type Source = { id: string; name: string; instructions?: string; connectors: boolean }
type Report = {
  created: number
  updated: number
  messages: number
  unchanged: number
  projects: number
  deleted: number
  connectors: number
  duplicates: number
  skipped: number
  instructions?: boolean
}
type Plan = {
  id: string
  config: {
    source: string
    directory: string
    all: boolean
    excluded?: string[]
    groups?: string[]
    threads?: string[]
    create_projects: boolean
    minutes: number
  }
  is_enabled: boolean
  last: number
  summary: Report
  error: string
}
type Sources = { sources: Source[]; plans: Plan[]; running: string; connectors: boolean }
type Thread = {
  id: string
  title: string
  project: string
  updated: number
  archived: boolean
  count: number
  model?: string
}
type Group = { id: string; name: string; count: number; instructions?: string }
type Review = {
  index: {
    root: string
    threads: Thread[]
    projects: Group[]
    instructions?: string
    warnings: string[]
    source: Source
  }
  revision: string
  connectors: {
    id: string
    name: string
    file: string
    exists: boolean
    local: boolean
    program?: string
    target?: string
    has_headers: boolean
  }[]
  memory_external: boolean
  has_instructions: boolean
}

const path = '/api/settings/imports'
const local = computed(() => !remote.value && !restricted.value && (!user.value || user.value.owner))
const info = shallowRef<Sources>()
const review = shallowRef<Review>()
const available = ref<string[]>()
const source = ref('claude')
const directory = ref('')
const readConnectors = ref(false)
const connectors = ref<string[]>([])
const instructions = ref(false)
const projectInstructions = ref(false)
const createProjects = ref(true)
const follow = ref(false)
const minutes = ref(15)
const future = ref(true)
const restore = ref(false)
const scope = ref('*')
const query = ref('')
const limit = ref(80)
const selected = ref(new Set<string>())
const groups = ref(new Set<string>())
const report = ref<Report>()
const chatData = ref<InstanceType<typeof ChatData>>()
watch(report, (current) => {
  if (current) void chatData.value?.reload()
})
const exporting = ref(false),
  trainingData = ref(false)
const { perform, busy } = useAction()
const { error, loading, reload } = useLoad(async () => {
  if (local.value) info.value = await api<Sources>(path)
}, 30000)
const blocked = computed(() => busy.value || !!info.value?.running)
const picked = computed(() => info.value?.sources.find((v) => v.id === source.value))
const index = computed(() => review.value?.index)
const rows = computed(() => index.value?.threads || [])
const sections = computed(() => {
  const items: Group[] = [...(index.value?.projects || [])]
  const count = rows.value.filter((t) => !t.project).length
  if (count) items.unshift({ id: '', name: '项目之外的对话', count })
  return items
})
const byGroup = computed(() => {
  const result = new Map<string, Thread[]>()
  for (const t of rows.value) {
    if (!result.has(t.project)) result.set(t.project, [])
    result.get(t.project)!.push(t)
  }
  return result
})
const filtered = computed(() =>
  rows.value.filter(
    (t) =>
      (scope.value === '*' || scope.value === t.project) &&
      (t.title + ' ' + (t.model || '')).toLowerCase().includes(query.value.trim().toLowerCase())
  )
)
const counters = computed(() => {
  const result = new Map<string, number>()
  for (const t of rows.value) if (selected.value.has(t.id)) result.set(t.project, (result.get(t.project) || 0) + 1)
  return result
})
const canApply = computed(
  () => !busy.value && (selected.value.size > 0 || instructions.value || connectors.value.length > 0)
)
const allFiltered = computed(
  () => filtered.value.length > 0 && filtered.value.every((t) => selected.value.has(t.id))
)
const pickedConnectors = computed(
  () => !!(readConnectors.value && picked.value?.connectors && info.value?.connectors)
)
watch([query, scope], () => (limit.value = 80))
watch(source, () => {
  readConnectors.value = false
})
function title(id: string) {
  return info.value?.sources.find((x) => x.id === id)?.name || id
}
function summary(v: Report) {
  const parts = ['新建 ' + v.created + ' 条', '更新 ' + v.updated + ' 条', '新增 ' + v.messages + ' 条消息']
  if (v.projects) parts.push('新建 ' + v.projects + ' 个项目')
  if (v.unchanged) parts.push(v.unchanged + ' 条无变化')
  if (v.deleted) parts.push('保留 ' + v.deleted + ' 条本地删除')
  if (v.instructions) parts.push('已追加全局记忆')
  if (v.connectors) parts.push('新增 ' + v.connectors + ' 个停用的连接器')
  if (v.duplicates) parts.push('跳过 ' + v.duplicates + ' 个同名连接器')
  if (v.skipped) parts.push('跳过 ' + v.skipped + ' 个无法读取的条目')
  return parts.join(' · ')
}
async function cancel() {
  try {
    await api(path + '/cancel', { confirmed: true })
    await reload()
  } catch (e) {
    alertError(e)
  }
}
function detect() {
  perform(async () => {
    available.value = (await api(path + '/detect', { confirmed: true })).available
    if (available.value?.length) {
      source.value = available.value[0]
      directory.value = ''
    }
  })
}
function choose() {
  perform(async () => {
    const dir = await pick('directory', '选择应用数据或备份根目录')
    if (dir) directory.value = dir
  })
}
function preview(plan?: Plan) {
  perform(async () => {
    if (plan) {
      source.value = plan.config.source
      directory.value = plan.config.directory
      readConnectors.value = false
    }
    const value = await api<Review>(path + '/preview', {
      source: source.value,
      directory: directory.value.trim(),
      confirmed: true,
      review_connectors: pickedConnectors.value,
    })
    const old =
      plan ||
      info.value?.plans.find((p) => p.config.source === source.value && p.config.directory === value.index.root)
    const cfg = old?.config
    query.value = ''
    scope.value = '*'
    instructions.value = false
    projectInstructions.value = false
    restore.value = false
    connectors.value = []
    follow.value = !!old?.is_enabled
    createProjects.value = cfg?.create_projects ?? true
    minutes.value = cfg?.minutes || 15
    future.value = cfg?.all ?? true
    review.value = value
    const included = new Set(cfg?.groups || []),
      excluded = new Set(cfg?.excluded || []),
      singles = new Set(cfg?.threads || [])
    groups.value = new Set(
      sections.value.filter((p) => included.has(p.id) || (future.value && !excluded.has(p.id))).map((p) => p.id)
    )
    selected.value = new Set(
      rows.value.filter((t) => groups.value.has(t.project) || singles.has(t.id)).map((t) => t.id)
    )
  })
}
function selectGroup(id: string) {
  const state = !groups.value.has(id)
  if (state) groups.value.add(id)
  else groups.value.delete(id)
  for (const t of byGroup.value.get(id) || [])
    if (state) selected.value.add(t.id)
    else selected.value.delete(t.id)
}
function selectRows(items: Thread[], state: boolean) {
  for (const t of items) {
    if (state) selected.value.add(t.id)
    else {
      selected.value.delete(t.id)
      groups.value.delete(t.project)
    }
  }
}
function apply() {
  perform(async () => {
    const count = selected.value.size
    const sync = follow.value && !!count
    const advice = [
      count ? '将处理 ' + count + ' 条对话，保留本地修改与分支。' : '',
      sync ? '启动服务时及每隔 ' + minutes.value + ' 分钟读取所选对话。' : '本次不启用定时同步。',
      instructions.value ? '将指令追加到当前全局记忆，沿用现有启用和共享设置。' : '',
      connectors.value.length ? '将复制所选连接器及其凭据，默认停用。' : '',
      restore.value ? '已删除的所选对话和消息可能被重新创建。' : '',
    ]
      .filter(Boolean)
      .join('\n')
    if (!(await confirmAction(advice, '确认导入所选内容？'))) return
    report.value = await api<Report>(path + '/apply', {
      confirmed: true,
      source: source.value,
      directory: directory.value.trim(),
      revision: review.value!.revision,
      all: future.value,
      excluded: sections.value.filter((p) => !groups.value.has(p.id)).map((p) => p.id),
      groups: [...groups.value],
      threads: rows.value.filter((t) => selected.value.has(t.id) && !groups.value.has(t.project)).map((t) => t.id),
      instructions: instructions.value,
      project_instructions: projectInstructions.value,
      create_projects: createProjects.value,
      review_connectors: pickedConnectors.value,
      connectors: connectors.value,
      sync,
      minutes: minutes.value,
      restore: restore.value,
    })
    review.value = undefined
    notify('导入完成')
    await reload()
  })
}
function update(plan: Plan, kind: 'sync' | 'toggle' | 'remove') {
  perform(async () => {
    if (
      kind === 'remove' &&
      !(await confirmAction('停止同步并移除来源记录。已导入的对话、项目、记忆和连接器会保留。', '移除同步来源？'))
    )
      return
    try {
      const body = { confirmed: true, id: plan.id, enabled: !plan.is_enabled }
      if (kind === 'sync') report.value = await api<Report>(path + '/sync', body)
      else await api(path, body, kind === 'toggle' ? 'PUT' : 'DELETE')
    } finally {
      await reload()
    }
  })
}
</script>
<template>
  <div class="stack transfer">
    <section class="panel stack">
      <div class="between">
        <h2>导入与导出</h2>
        <button v-if="local" class="icon" title="刷新来源" :disabled="loading" @click="reload">
          <RefreshCw :size="16" />
        </button>
      </div>
      <div class="tools">
        <button class="secondary" @click="navigate('chat', { import: '1' })">
          <Upload :size="15" />
          从文件或文件夹导入
        </button>
        <button
          class="secondary"
          @click="
            () => {
              trainingData = false
              exporting = true
            }
          "
        >
          <ArrowDownToLine :size="15" />
          选择导出内容
        </button>
        <button
          class="secondary"
          @click="
            () => {
              trainingData = true
              exporting = true
            }
          "
        >
          将对话用作训练数据
        </button>
      </div>
      <p class="hint">
        支持 BQTrain、ChatGPT、Claude、ShareGPT 和通用消息文件。导出前可按项目、日期和归档状态筛选。
      </p>
      <div v-if="report" role="status" class="stack result">
        <b>本次导入</b>
        <span>{{ summary(report) }}</span>
        <div class="tools">
          <button class="secondary" @click="navigate('chat', { history: '1' })">查看对话</button>
          <button @click="report = undefined">收起</button>
        </div>
      </div>
    </section>
    <ChatData ref="chatData" />
    <p v-if="error" class="error" role="alert">{{ error }}</p>
    <div v-if="blocked && !review" class="tools">
      <span>正在处理导入或同步…</span>
      <button class="secondary" @click="cancel">取消处理</button>
    </div>
    <template v-if="local && info">
      <section class="panel stack">
        <div class="between">
          <h2>从其他应用导入</h2>
          <button class="secondary" :disabled="blocked" @click="detect">检测本机目录</button>
        </div>
        <p class="info">
          检测只检查已知目录是否存在。点击扫描后才会读取所选应用的会话和指令。也可指定已复制到主机的备份目录。
        </p>
        <div v-if="available" class="tools">
          <span v-if="!available.length" class="hint">没有找到默认目录，请手动选择。</span>
          <button
            v-for="id in available"
            :key="id"
            class="secondary"
            :class="{ tinted: id === source }"
            :disabled="blocked"
            @click="
              () => {
                source = id
                directory = ''
              }
            "
          >
            {{ title(id) }}
          </button>
        </div>
        <fieldset class="stack" :disabled="blocked">
          <div class="tools">
            <select v-model="source" aria-label="来源应用">
              <option v-for="item in info.sources" :key="item.id" :value="item.id">
                {{ translateUI(item.name) }}
              </option>
            </select>
            <input
              v-model="directory"
              class="fill"
              aria-label="来源目录"
              :placeholder="source === 'bqtrain' ? translateUI('请选择备份目录') : translateUI('留空使用默认位置')"
            />
            <button class="icon" title="选择来源目录" @click="choose"><FolderOpen :size="16" /></button>
          </div>
          <label v-if="picked?.connectors && info.connectors" class="row">
            <input v-model="readConnectors" type="checkbox" />
            同时检查此来源的 MCP 服务器配置
          </label>
          <div>
            <button class="primary" :disabled="source === 'bqtrain' && !directory.trim()" @click="preview()">
              <Archive :size="15" />
              扫描并预览
            </button>
          </div>
        </fieldset>
      </section>
      <section class="panel stack">
        <h2>自动同步</h2>
        <p class="hint">
          启用后在服务启动和选定间隔同步。同步只追加会话和消息，不导入新指令或工具配置，也不会删除本地内容。
        </p>
        <p v-if="!info.plans.length" class="hint">首次导入会话后可在此调整范围。</p>
        <div v-for="p in info.plans" :key="p.id" class="plan stack">
          <div class="between">
            <b>{{ title(p.config.source) }}</b>
            <span class="badge" :class="{ tinted: p.is_enabled }">
              {{ p.is_enabled ? '每 ' + p.config.minutes + ' 分钟' : '已暂停' }}
            </span>
          </div>
          <span class="hint">{{ p.config.directory }} · 上次处理 {{ date(p.last) }}</span>
          <p v-if="p.error" class="error">{{ p.error }}</p>
          <p v-else class="hint">{{ summary(p.summary) }}</p>
          <div class="tools">
            <button class="secondary" :disabled="blocked" @click="update(p, 'toggle')">
              <component :is="p.is_enabled ? Pause : Play" :size="13" />
              {{ p.is_enabled ? '暂停同步' : '启用同步' }}
            </button>
            <button class="secondary" :disabled="blocked" @click="update(p, 'sync')">立即同步</button>
            <button :disabled="blocked" @click="preview(p)">调整范围</button>
            <button class="icon" title="移除同步来源" :disabled="blocked" @click="update(p, 'remove')">
              <Trash2 :size="15" />
            </button>
          </div>
        </div>
      </section>
    </template>
    <Sheet v-if="exporting" title="选择导出内容" :width="660" @close="exporting = false">
      <ArchiveSelection :training="trainingData" @close="exporting = false" />
    </Sheet>
    <Sheet
      v-if="review && index"
      :title="'从 ' + index.source.name + ' 导入'"
      :width="720"
      :busy="busy"
      @close="review = undefined"
    >
      <fieldset class="stack transfer" :disabled="busy">
        <p class="hint">{{ index.root }}</p>
        <details v-if="index.warnings.length">
          <summary>扫描提示 · {{ index.warnings.length }}</summary>
          <p class="hint" v-for="(warning, k) in index.warnings" :key="k">{{ warning }}</p>
        </details>
        <template v-if="rows.length">
          <h3>项目与对话</h3>
          <div class="items" v-if="sections.length">
            <label v-for="p in sections" :key="p.id" class="row">
              <input
                type="checkbox"
                :checked="groups.has(p.id)"
                :indeterminate="!groups.has(p.id) && !!counters.get(p.id)"
                @change="selectGroup(p.id)"
              />
              <b class="truncate fill">{{ p.name }}</b>
              <span>{{ counters.get(p.id) || 0 }} / {{ p.count }}</span>
            </label>
          </div>
          <div class="tools">
            <select v-model="scope" aria-label="筛选导入项目">
              <option value="*">所有分组</option>
              <option v-for="p in sections" :key="p.id" :value="p.id">{{ p.name }}</option>
            </select>
            <input v-model="query" type="search" placeholder="搜索标题或模型" />
            <button class="secondary" @click="selectRows(filtered, !allFiltered)" :disabled="!filtered.length">
              {{ allFiltered ? '取消当前选择' : '选择筛选结果' }}
            </button>
          </div>
          <div class="items threads">
            <label class="row" v-for="t in filtered.slice(0, limit)" :key="t.id">
              <input
                type="checkbox"
                :checked="selected.has(t.id)"
                @change="selectRows([t], !selected.has(t.id))"
              />
              <span class="truncate fill" :title="t.title">{{ t.title }}</span>
              <small>{{ t.archived ? '已归档 · ' : '' }}{{ t.count }} 条消息 · {{ date(t.updated) }}</small>
            </label>
            <button v-if="filtered.length > limit" @click="limit += 80">显示更多</button>
            <p v-if="!filtered.length" class="hint">没有匹配的对话</p>
          </div>
          <label class="row" v-if="index.projects.length">
            <input type="checkbox" v-model="createProjects" />
            为分组创建独立项目，不关联原始工作目录
          </label>
          <details v-if="createProjects && index.projects.some((x) => x.instructions)">
            <summary>核对原项目指令</summary>
            <template v-for="p in index.projects" :key="p.id">
              <pre v-if="p.instructions">{{ p.name + '\n' + p.instructions }}</pre>
            </template>
            <label class="row">
              <input type="checkbox" v-model="projectInstructions" />
              仅为本次新建的项目复制指令
            </label>
          </details>
          <label class="row">
            <input type="checkbox" v-model="restore" />
            恢复本地已删除的所选消息和对话
          </label>
          <div class="tools">
            <label class="row">
              <input type="checkbox" v-model="follow" />
              自动同步所选内容
            </label>
            <select v-if="follow" v-model.number="minutes" aria-label="同步间隔">
              <option v-for="n in [5, 15, 30, 60, 360, 1440]" :key="n" :value="n">每 {{ n }} 分钟</option>
            </select>
          </div>
          <label class="row" v-if="follow">
            <input type="checkbox" v-model="future" />
            包含此来源未来的新分组
          </label>
          <p class="hint">
            勾选分组会同步组内未来的对话。单独选择对话时，仅同步选中的会话。保存后会更新此目录的同步设置。
          </p>
        </template>
        <p v-else class="hint">此目录中未发现可导入的会话。</p>
        <template v-if="index.instructions">
          <h3>全局指令 · {{ index.source.instructions }}</h3>
          <pre>{{ index.instructions }}</pre>
          <label class="row">
            <input v-model="instructions" type="checkbox" :disabled="review.has_instructions" />
            {{ review.has_instructions ? '已在全局记忆中' : '追加到全局记忆，沿用当前共享设置' }}
          </label>
          <p v-if="review.memory_external" class="error">
            全局记忆目前会发送给外部模型，请确认文本中没有敏感信息。
          </p>
        </template>
        <template v-if="review.connectors.length">
          <h3>MCP 服务器</h3>
          <p class="hint">只会复制所选配置及凭据。新建后默认停用，同名项会跳过。</p>
          <label v-for="item in review.connectors" :key="item.id" class="row">
            <input type="checkbox" v-model="connectors" :value="item.id" :disabled="item.exists" />
            <b>{{ item.name }}</b>
            <span class="hint">
              {{ item.local ? item.program : item.target }} · {{ item.file
              }}{{ item.has_headers ? ' · 含请求头' : '' }}{{ item.exists ? ' · 已添加' : '' }}
            </span>
          </label>
        </template>
      </fieldset>
      <template #footer>
        <button v-if="busy" class="secondary" @click="cancel">取消处理</button>
        <button v-else @click="review = undefined">返回</button>
        <button class="primary" :disabled="!canApply" @click="apply">
          {{ busy ? '正在导入…' : '确认导入' }}{{ selected.size ? ' ' + selected.size + ' 条' : '' }}
        </button>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
.transfer {
  font-size: 13px;
}
fieldset {
  border: 0;
  padding: 0;
  margin: 0;
  min-width: 0;
}
.items {
  max-height: 155px;
  overflow: auto;
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 5px;
}
.threads {
  max-height: 245px;
}
.items label {
  padding: 8px;
  border-radius: 6px;
}
.items label:hover,
.result {
  background: var(--tint);
}
.result {
  padding: 12px;
  border-radius: 10px;
  line-height: 1.7;
}
.plan {
  border-top: 1px solid var(--border);
  padding-top: 15px;
}
pre {
  max-height: 180px;
  overflow: auto;
  background: var(--bg);
  border-radius: 8px;
  padding: 12px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
summary {
  cursor: pointer;
}
.error {
  color: var(--danger);
  overflow-wrap: anywhere;
}
</style>
