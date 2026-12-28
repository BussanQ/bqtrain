<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref, watch } from 'vue'
import { BookOpen, Braces, Download, FolderOpen, Pencil, Plus, RefreshCw, Trash2, Upload } from 'lucide-vue-next'
import { api, confirmAction, download, engine, notify } from '../api'
import { esc, useAction, useLoad } from './common'
import Blank from './Blank.vue'
import Sheet from './Sheet.vue'
interface Skill {
  name: string
  description: string
  instructions?: string
  markdown?: string
  source: string
  valid: boolean
  overridden?: boolean
  user_invocable?: boolean
  agent_invocable?: boolean
  enabled: boolean
  shadowed: boolean
  linked: boolean
  error?: string
  path?: string
  license?: string
  allowed_tools?: string
  metadata?: Record<string, string>
}
type Preview = {
  name: string
  description: string
  files: number
  scripts: number
  exists: boolean
  error?: string
}
const origins: Record<string, string> = {
  workspace: '工作区',
  agents: 'Agents',
  claude: 'Claude',
  bundled: '内置',
  project: '项目',
}
const root = '/api/skills'
const sources = ref<Record<string, boolean>>({})
const folders = ['agents', 'claude']
const list = ref<Skill[]>([]),
  search = ref(''),
  kind = ref(''),
  status = ref(''),
  project = ref(''),
  projects = ref<any[]>([])
const shown = computed(() =>
  list.value.filter(
    (x) =>
      (!kind.value || x.source === kind.value) &&
      (!status.value || (status.value === 'on' ? x.enabled : x.error || x.shadowed || !x.enabled)) &&
      (x.name + ' ' + x.description).toLowerCase().includes(search.value.toLowerCase())
  )
)
const query = computed(() => (project.value ? '?project_id=' + esc(project.value) : ''))
const { busy, perform } = useAction()
const { error, reload, loading } = useLoad(async () => {
  const [s, p, locations] = await Promise.all([
    api(root + query.value),
    api('/api/chat/projects'),
    api(root + '/config/locations'),
  ])
  sources.value = locations
  list.value = s
  projects.value = p.projects
})
watch(project, reload)
const selected = ref<Skill>(),
  mode = ref(''),
  name = ref(''),
  description = ref(''),
  instructions = ref(''),
  raw = ref('')
const path = (s: Skill) => root + '/' + esc(s.name)
const editable = (s: Skill) => s.source === 'workspace' && !s.linked && !s.shadowed
function display(s: Skill, editor = false) {
  perform(async () => {
    if (!s.valid || (!editor && s.shadowed)) {
      selected.value = s
      mode.value = 'view'
      return
    }
    selected.value = await api(path(s) + query.value)
    name.value = s.name
    description.value = s.description
    instructions.value = selected.value?.instructions || ''
    mode.value = editor ? 'edit' : 'view'
  })
}
function create() {
  selected.value = undefined
  name.value = description.value = instructions.value = ''
  mode.value = 'edit'
}
function source(s: Skill) {
  perform(async () => {
    const r = await api(path(s) + '/source?workspace=true')
    selected.value = s
    raw.value = r.content
    mode.value = 'source'
  })
}
function save() {
  perform(async () => {
    const s = selected.value
    if (mode.value === 'source' && s) await api(path(s) + '/source', { content: raw.value }, 'PUT')
    else if (s) await api(path(s), { description: description.value, instructions: instructions.value }, 'PUT')
    else await api(root, { name: name.value, description: description.value, instructions: instructions.value })
    mode.value = ''
    notify('技能已保存')
    await reload()
  })
}
function setEnabled(s: Skill, reset = false) {
  perform(async () => {
    await api(path(s) + '/enabled' + query.value, { enabled: reset ? null : !s.enabled }, 'PUT')
    await reload()
  })
}
function toggleSource(name: string) {
  perform(async () => {
    const value = !sources.value[name]
    if (
      value &&
      !(await confirmAction(
        '仅在本机读取 ~/.' + name + '/skills 下的 SKILL.md 并加入技能目录？引用时会要求确认，附带的脚本不会运行。'
      ))
    )
      return
    sources.value = await api(root + '/config/locations', { ...sources.value, [name]: value }, 'PUT')
    await reload()
  })
}
function setAll(enabled: boolean | null) {
  perform(async () => {
    if (
      !(await confirmAction(
        (enabled === null ? '重置所有技能的启用设置' : enabled ? '启用所有可用技能' : '停用所有技能') + '？'
      ))
    )
      return
    await api(root + query.value, { enabled }, 'PUT')
    await reload()
  })
}
function remove(s: Skill) {
  perform(async () => {
    if (!(await confirmAction('删除 ' + s.name + ' 的 SKILL.md 文件？此操作无法恢复。'))) return
    await api(path(s) + (s.valid ? '' : '?broken=true'), undefined, 'DELETE')
    mode.value = ''
    notify('技能已删除')
    await reload()
  })
}
const link = ref(''),
  file = ref<File>(),
  preview = ref<Preview[]>([]),
  names = ref<string[]>([]),
  replace = ref(false),
  failures = ref<any[]>([]),
  method = ref('file')
function begin() {
  mode.value = 'import'
  method.value = 'file'
  link.value = ''
  file.value = undefined
  preview.value = []
  names.value = []
  replace.value = false
  failures.value = []
}
watch([link, file, method], () => {
  preview.value = []
  names.value = []
  failures.value = []
})
function choose(e: Event) {
  file.value = (e.target as HTMLInputElement).files?.[0]
}
function inspect(dry: boolean) {
  perform(async () => {
    if (
      !dry &&
      !(await confirmAction(
        '安装选中的 ' +
          names.value.length +
          ' 个技能？' +
          (replace.value ? '只替换工作区中的同名 SKILL.md。' : '') +
          '只安装来源可信的技能。'
      ))
    )
      return
    const selectedNames = dry ? undefined : names.value
    let r
    if (method.value === 'link')
      r = await api(root + '/import/link', {
        url: link.value,
        preview: dry,
        names: selectedNames,
        replace: replace.value,
      })
    else {
      if (!file.value) return
      const form = new FormData()
      form.set('file', file.value)
      form.set('replace', String(replace.value))
      form.set('preview', String(dry))
      selectedNames?.forEach((n) => form.append('names', n))
      r = await api(root + '/import', form)
    }
    failures.value = r.failed || []
    if (dry) {
      preview.value = r.found || []
      names.value = preview.value.filter((x) => !x.error && !x.exists).map((x) => x.name)
      if (!preview.value.length && !failures.value.length) notify('未找到可导入的技能', 'info')
    } else {
      if (r.imported?.length) notify('已导入 ' + r.imported.length + ' 个技能')
      if (!failures.value.length) mode.value = ''
      await reload()
    }
  })
}
</script>
<template>
  <div class="page space">
    <div class="page-head">
      <div>
        <h1>技能</h1>
        <p>用 SKILL.md 给模型提供可重复使用的说明和资源。</p>
      </div>
      <div class="row">
        <button class="secondary" @click="begin">
          <Upload :size="15" />
          导入
        </button>
        <button class="primary" @click="create">
          <Plus :size="16" />
          新建技能
        </button>
      </div>
    </div>
    <div class="tools">
      <input type="search" v-model.trim="search" placeholder="搜索名称或描述" />
      <select v-model="kind" aria-label="筛选来源">
        <option value="">全部来源</option>
        <option v-for="(n, k) in origins" :value="k">{{ translateUI(n) }}</option>
      </select>
      <select v-model="status" aria-label="筛选状态">
        <option value="">全部状态</option>
        <option value="on">已启用</option>
        <option value="off">不可用或已停用</option>
      </select>
      <select v-if="projects.length" v-model="project" :disabled="loading" aria-label="选择项目">
        <option value="">全局技能</option>
        <option v-for="p in projects" :value="p.id">{{ p.name }}</option>
      </select>
      <button class="icon" title="刷新" @click="reload">
        <RefreshCw :size="15" :class="{ spin: loading }" />
      </button>
    </div>
    <div class="tools spaced">
      <span class="hint">可选的只读技能目录</span>
      <label v-for="name of folders" :key="name" class="check">
        <input type="checkbox" :checked="sources[name]" :disabled="busy" @click.prevent="toggleSource(name)" />
        ~/.{{ name }}/skills
      </label>
    </div>
    <div class="failure spaced" v-if="error">{{ error }}</div>
    <div class="panel list" v-else-if="shown.length">
      <div class="between" v-for="s in shown" :key="s.path || s.source + s.name">
        <button class="skill fill" @click="display(s)">
          <span class="row">
            <b class="truncate">{{ s.name }}</b>
            <span class="badge">{{ translateUI(origins[s.source]) }}</span>
            <span v-if="s.linked" class="hint">链接</span>
            <span v-if="s.overridden" class="hint">项目已设置</span>
            <span v-if="s.user_invocable === false" class="hint">仅自动调用</span>
            <span v-if="s.shadowed" class="hint">已被覆盖</span>
          </span>
          <span :class="s.error ? 'danger' : 'hint'">
            {{ s.error || (s.source === 'bundled' ? translateUI(s.description) : s.description) }}
          </span>
        </button>
        <div class="row">
          <button class="icon" v-if="editable(s)" @click="s.valid ? display(s, true) : source(s)" title="编辑">
            <Pencil :size="14" />
          </button>
          <button
            class="icon"
            v-if="s.valid && !s.shadowed && s.source !== 'project'"
            title="导出 ZIP"
            @click="download(path(s) + '/export', s.name + '.zip')"
          >
            <Download :size="15" />
          </button>
          <button v-if="project && s.overridden && !s.shadowed" :disabled="busy" @click="setEnabled(s, true)">
            跟随全局
          </button>
          <label class="check">
            <input
              type="checkbox"
              :checked="s.enabled"
              :disabled="busy || s.shadowed || !s.valid"
              @click.prevent="setEnabled(s)"
            />
            启用
          </label>
        </div>
      </div>
    </div>
    <Blank v-else :icon="BookOpen" title="暂无匹配技能" :loading="loading" />
    <div class="between spaced">
      <span class="hint">
        {{ '在对话开头输入 /技能名 或在正文输入 @技能名 调用。工作区目录 ' + engine?.home + '/skills' }}
      </span>
      <div class="tools">
        <button :disabled="busy" @click="setAll(null)">恢复默认</button>
        <button :disabled="busy" @click="setAll(false)">全部停用</button>
        <button :disabled="busy" @click="setAll(true)">全部启用</button>
      </div>
    </div>
    <Sheet v-if="mode === 'view' && selected" :title="selected.name" :width="720" :busy="busy" @close="mode = ''">
      <div class="stack">
        <div class="failure" v-if="selected.error">{{ selected.error }}</div>
        <div v-if="selected.path" class="mono hint">{{ selected.path }}</div>
        <pre class="code">{{ selected.markdown || selected.instructions || selected.description }}</pre>
        <div class="tools" v-if="selected.valid && !selected.shadowed && selected.source !== 'project'">
          <button @click="download(path(selected) + '/export', selected.name + '.zip')">
            <Download :size="14" />
            导出 ZIP
          </button>
          <button v-if="editable(selected)" @click="api(path(selected) + '/reveal', {}, 'POST')">
            <FolderOpen :size="14" />
            在文件夹中显示
          </button>
        </div>
      </div>
      <template #footer>
        <template v-if="editable(selected)">
          <button class="danger" @click="remove(selected)" :disabled="busy">
            <Trash2 :size="15" />
            删除技能
          </button>
          <div class="fill" />
          <button class="secondary" @click="source(selected)">
            <Braces :size="15" />
            源文件
          </button>
          <button class="primary" v-if="selected.valid" @click="mode = 'edit'">编辑技能</button>
        </template>
        <button v-else @click="mode = ''">关闭</button>
      </template>
    </Sheet>
    <Sheet
      v-if="mode === 'edit' || mode === 'source'"
      :title="mode === 'source' ? '编辑 SKILL.md' : selected ? '编辑技能' : '新建技能'"
      :width="690"
      :busy="busy"
      @close="mode = ''"
    >
      <form id="skill-form" class="stack" @submit.prevent="save">
        <textarea
          v-if="mode === 'source'"
          class="mono"
          v-model="raw"
          spellcheck="false"
          rows="19"
          required
        ></textarea>
        <template v-else>
          <label>
            名称
            <input
              autofocus
              required
              v-model.trim="name"
              :disabled="!!selected"
              maxlength="64"
              pattern="[a-z0-9]+(-[a-z0-9]+)*"
              placeholder="example-skill"
            />
          </label>
          <label>
            何时使用
            <textarea required rows="3" maxlength="1024" v-model.trim="description"></textarea>
          </label>
          <label>
            技能指令
            <textarea
              required
              rows="10"
              class="mono"
              v-model="instructions"
              placeholder="用 Markdown 写下步骤、输入与预期输出"
            ></textarea>
          </label>
        </template>
      </form>
      <template #footer>
        <button class="secondary" :disabled="busy" @click="mode = ''">取消</button>
        <button class="primary" form="skill-form" :disabled="busy">保存</button>
      </template>
    </Sheet>
    <Sheet v-if="mode === 'import'" title="导入技能" :width="620" :busy="busy" @close="mode = ''">
      <div class="stack">
        <div class="tools">
          <label class="check">
            <input type="radio" value="file" v-model="method" />
            本地归档
          </label>
          <label class="check">
            <input type="radio" value="link" v-model="method" />
            链接
          </label>
        </div>
        <input type="file" v-if="method === 'file'" accept=".zip,.skill,.md" @change="choose" />
        <input type="url" v-else v-model.trim="link" placeholder="GitHub 上的 SKILL.md 链接" />
        <p class="callout">导入仅保留 SKILL.md 指令，不安装脚本。请先核对来源。</p>
        <div v-if="preview.length" class="list">
          <div class="between" v-for="s in preview" :key="s.name">
            <input
              type="checkbox"
              :aria-label="s.name"
              v-model="names"
              :disabled="!!s.error || (s.exists && !replace)"
              :value="s.name"
            />
            <div class="fill">
              <b>{{ s.name }}</b>
              <p :class="s.error ? 'danger' : 'hint'">{{ s.error || s.description }}</p>
            </div>
            <span class="hint">{{ s.exists ? '已存在 · ' : '' }}{{ s.files }} 文件 · {{ s.scripts }} 脚本</span>
          </div>
        </div>
        <label v-if="preview.some((x) => x.exists)" class="check">
          <input
            type="checkbox"
            v-model="replace"
            @change="!replace && (names = names.filter((n) => !preview.find((x) => x.name === n)?.exists))"
          />
          允许替换已选同名技能
        </label>
        <div v-for="f of failures" class="failure">{{ f.name }} {{ f.error }}</div>
      </div>
      <template #footer>
        <button class="secondary" @click="inspect(true)" :disabled="busy || (method === 'file' ? !file : !link)">
          检查内容
        </button>
        <button class="primary" @click="inspect(false)" :disabled="busy || !names.length">安装选中技能</button>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
.skill {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  text-align: left;
  gap: 5px;
  white-space: normal;
  padding: 5px 8px;
}
.skill .hint,
.skill .danger {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
</style>
