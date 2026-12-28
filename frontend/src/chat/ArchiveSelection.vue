<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import { ArrowDownToLine } from 'lucide-vue-next'
import { api, download } from '../api'
import { date, useAction, useLoad } from '../workspace/common'
import type { Project, Thread } from './protocol'
import TrainingSelection from './TrainingSelection.vue'
const props = defineProps<{ training?: boolean }>()
const emit = defineEmits<{ close: [] }>()

const threads = shallowRef<Thread[]>([])
const projects = shallowRef<Project[]>([])
const group = ref('*')
const archive = ref('false')
const period = ref('all')
const format = ref(props.training ? 'training' : 'json')
const merged = ref(true)
const includeProjects = ref(true)
const query = ref('')
const excluded = ref(new Set<string>())
const limit = ref(80)
const { busy, perform } = useAction()
const { loading, error } = useLoad(async () => {
  const [a, b] = await Promise.all([api('/api/chat/threads'), api('/api/chat/projects')])
  threads.value = a.threads
  projects.value = b.projects
})
const archived = computed(() => threads.value.filter((t) => t.archived).length)
const options: Record<string, number> = { all: 0, week: 7, month: 30, year: 365 }
const visible = computed(() => {
  const start = Date.now() - options[period.value] * 86400000
  const keyword = query.value.trim().toLowerCase()
  return threads.value.filter(
    (t) =>
      (group.value === '*' || (t.projectId || '') === group.value) &&
      (archive.value === 'all' || !!t.archived === (archive.value === 'true')) &&
      (!options[period.value] || (t.updatedAt || t.createdAt) >= start) &&
      t.title.toLowerCase().includes(keyword)
  )
})
const selected = computed(() => visible.value.filter((t) => !excluded.value.has(t.id)).map((t) => t.id))
watch([group, archive, period, query], () => (limit.value = 80))
function selectAll() {
  if (selected.value.length === visible.value.length) for (const t of visible.value) excluded.value.add(t.id)
  else for (const t of visible.value) excluded.value.delete(t.id)
}
function save() {
  perform(async () => {
    const kind =
      merged.value || format.value === 'jsonl' ? format.value : format.value === 'json' ? 'zip' : 'markdown-zip'
    const ext = kind.endsWith('zip') ? 'zip' : kind === 'markdown' ? 'md' : kind
    const params = new URLSearchParams({
      scope: 'selected',
      archived: archive.value,
      range: period.value,
      format: kind,
      projects: String(includeProjects.value),
    })
    await download('/api/chat/export?' + params, 'BQTrain-' + new Date().toISOString().slice(0, 10) + '.' + ext, {
      ids: selected.value,
    })
  })
}
</script>
<template>
  <div class="stack archive">
    <p class="hint" v-if="format !== 'training'">
      从列表选择对话。JSON 备份包含所有消息分支、内嵌附件、提示词和工具记录，请妥善保管。
    </p>
    <p v-if="error" role="alert">{{ error }}</p>
    <div class="tools">
      <select v-model="group" aria-label="导出项目">
        <option value="*">全部项目和未分组对话</option>
        <option value="">仅未分组对话</option>
        <option v-for="p in projects" :key="p.id" :value="p.id">{{ p.name }}</option>
      </select>
      <select v-model="archive" aria-label="导出归档状态">
        <option value="false">未归档</option>
        <option value="all">包含归档</option>
        <option value="true">仅归档 · {{ archived }}</option>
      </select>
      <select v-model="period" aria-label="导出时间范围">
        <option value="all">不限时间</option>
        <option value="week">最近 7 天</option>
        <option value="month">最近 30 天</option>
        <option value="year">最近 12 个月</option>
      </select>
    </div>
    <div class="tools">
      <input type="search" v-model="query" placeholder="按对话标题筛选" />
      <button :disabled="!visible.length" @click="selectAll">
        {{ selected.length === visible.length ? '取消全选' : '全选' }}
      </button>
    </div>
    <div class="items">
      <label v-for="t in visible.slice(0, limit)" :key="t.id" class="row">
        <input
          type="checkbox"
          :checked="!excluded.has(t.id)"
          @change="excluded.has(t.id) ? excluded.delete(t.id) : excluded.add(t.id)"
        />
        <b class="truncate fill">{{ t.title }}</b>
        <span class="hint">{{ t.archived ? '已归档 · ' : '' }}{{ date(t.updatedAt || t.createdAt) }}</span>
      </label>
      <button v-if="limit < visible.length" @click="limit += 80">显示更多</button>
      <p v-else-if="!visible.length" class="hint">{{ loading ? '正在加载…' : '没有符合条件的对话' }}</p>
    </div>
    <div class="tools">
      <select v-model="format" aria-label="导出格式">
        <option value="json">JSON 备份</option>
        <option value="markdown">Markdown 文本</option>
        <option value="jsonl">JSONL 消息</option>
        <option value="training">训练数据 JSONL</option>
      </select>
      <label class="row" v-if="!['jsonl', 'training'].includes(format)">
        <input type="checkbox" v-model="merged" />
        {{ merged ? '合并为一个文件' : '每条对话一个文件，打包为 ZIP' }}
      </label>
    </div>
    <TrainingSelection
      v-if="format === 'training'"
      :ids="selected"
      :period="period"
      :archived="archive"
      @close="emit('close')"
    />
    <template v-else>
      <label class="row" v-if="format === 'json'">
        <input type="checkbox" v-model="includeProjects" />
        包含关联项目名称和指令
      </label>
      <p class="hint" v-else>适合查看和处理消息。需要恢复项目、模型和分支结构时请选择 JSON 备份。</p>
      <div class="end">
        <button class="primary" :disabled="busy || !selected.length || selected.length > 20000" @click="save">
          <ArrowDownToLine :size="15" />
          {{ busy ? '正在导出…' : '导出 ' + selected.length + ' 条对话' }}
        </button>
      </div>
    </template>
    <p v-if="selected.length > 20000" class="hint">一次最多导出 20000 条，请缩小范围。</p>
  </div>
</template>
<style scoped>
.archive {
  font-size: 13px;
}
.items {
  max-height: 32vh;
  overflow: auto;
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 6px;
}
.items label {
  border-radius: 6px;
  padding: 8px;
}
.items label:hover {
  background: var(--tint);
}
[role='alert'] {
  color: var(--danger);
}
</style>
