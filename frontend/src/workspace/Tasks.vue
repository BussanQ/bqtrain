<script setup lang="ts">
import { computed, onActivated, ref, watch } from 'vue'
import { AlarmClock, Clock3, Copy, History, Pause, Pencil, Play, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import { alertError, api, engine, studioConnected, confirmAction, navigate, notify, route } from '../api'
import { keyOf, type Model } from '../chat/protocol'
import { useModels } from '../chat/models'
import { date, duration, esc, lines, useAction, useLoad } from './common'
import { describeSchedule, frequencies, scheduleDraft, toSchedule, weekdays } from './schedule'
import Sheet from './Sheet.vue'
import Blank from './Blank.vue'
import TaskStudioHint from './TaskStudioHint.vue'
const root = '/api/scheduled-tasks'
const stateLabel: Record<string, string> = {
  active: '已启用',
  paused: '已暂停',
  completed: '已完成',
  queued: '排队中',
  running: '运行中',
  succeeded: '成功',
  failed: '失败',
}
const reasoning = ['off', 'lowest', 'highest', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max']
const toolOptions = { web_search: '联网搜索', code: '执行代码', computer: '操作电脑' }
const list = ref<any[]>([]),
  runs = ref<any[]>([]),
  active = ref(0),
  next = ref(0),
  computer = ref('')
const { choices, refresh } = useModels()
const books = ref<any[]>([])
const projects = ref<any[]>([]),
  threads = ref<any[]>([]),
  connectors = ref<any[]>([])
const status = ref(''),
  filter = ref(''),
  history = ref(route.params.tab === 'history'),
  task = ref(''),
  modal = ref(false),
  lastOpened = ref(0)
watch(
  () => route.key,
  () => {
    if (route.page === 'tasks') history.value = route.params.tab === 'history'
  }
)
const schedule = ref(scheduleDraft())
const today = Date.now()
const zone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
const timezones = Array.from(new Set([zone, 'UTC', ...(Intl.supportedValuesOf?.('timeZone') || [])]))
const local = computed(() => !engine.value?.config.remote)
const studioOffline = computed(() => local.value && !engine.value?.ownerLocked && !studioConnected())
const { busy, perform } = useAction()
const form = ref(reset())
const owner = computed(() => local.value && !engine.value?.ownerLocked &&
  (!studioConnected() || !!engine.value?.managedLogin))
const originallyNative = ref(false)
const disablingNative = computed(() => originallyNative.value && !form.value.nativeTools)
function switchTools() {
  // A mode change starts with no authority or IDs from the previous source.
  Object.assign(form.value, {
    tools: [], mcpServerIds: [], knowledgeId: '', authorizeTools: false,
    access: 'sandboxed', sandboxLevel: 'high', skills: '',
  })
}
const skills = computed(() => {
  const names = lines(form.value.skills)
  return form.value.skills.trim() === '*' ? '*' : names.length ? names : null
})
type Requirements = { requiresStudio: boolean; studioReason: string; blockedReason?: string }
const requirements = ref<Requirements>()
const previewFailed = ref(false)
const retry = ref(0)
// Only send dependency fields to the native gateway. A late response must
// never re-enable the action for a discarded selection or another draft.
const draft = computed(() => {
  if (!modal.value || !studioOffline.value) return
  const { projectId, threadId, model, tools, mcpServerIds, access, nativeTools, knowledgeId, authorizeTools, sandboxLevel } = form.value
  return { projectId, threadId, model, tools, mcpServerIds, access, nativeTools, knowledgeId, authorizeTools, sandboxLevel, skills: skills.value }
})
watch([draft, retry], async ([value], _, cleanup) => {
  requirements.value = undefined
  previewFailed.value = false
  if (!value) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  try {
    const info = await api<Requirements>(root + '/requirements', value, 'POST', undefined, controller.signal)
    if (!controller.signal.aborted) requirements.value = info
  } catch {
    if (!controller.signal.aborted) previewFailed.value = true
  }
})
let resumeEditor = false
function configureStudio() {
  resumeEditor = modal.value
  modal.value = false
  navigate('runtime')
}
onActivated(() => {
  if (resumeEditor) {
    resumeEditor = false
    modal.value = true
  }
})
function reset(t?: any) {
  return {
    title: t?.title || '',
    prompt: t?.prompt || '',
    timezone: t?.timezone || zone,
    enabled: t?.enabled ?? true,
    notify: t?.notify || 'all',
    named: t?.named ?? true,
    model: t?.model || '',
    reasoningEffort: t?.reasoningEffort || '',
    allowModelLoad: !!t?.allowModelLoad,
    archiveSuccessful: !!t?.archiveSuccessful,
    projectId: t?.projectId || '',
    threadId: t?.threadId || '',
    nativeTools: !!t?.nativeTools,
    knowledgeId: t?.knowledgeId || '',
    authorizeTools: false,
    tools: [...(t?.tools || [])] as string[],
    skills: t?.skills === '*' ? '*' : t?.skills?.join(', ') || '',
    access: t?.access || 'sandboxed',
    sandboxLevel: t?.sandboxLevel || 'high',
    maxToolCalls: t?.maxToolCalls || 50,
    maxRunMinutes: t?.maxRunMinutes || 30,
    mcpServerIds: [...(t?.mcpServerIds || [])] as string[],
  }
}
const match = (value: string) => !filter.value || value.toLowerCase().includes(filter.value.toLowerCase())
const shown = computed(() =>
  list.value.filter((t) => (!status.value || status.value === t.status) && match(t.title + ' ' + t.prompt))
)
const shownRuns = computed(() => runs.value.filter((t) => match(t.taskTitle + ' ' + (t.model || ''))))
const { reload, error, loading } = useLoad(async () => {
  const [response, activity] = await Promise.all([api(root), api(root + '/runs')])
  list.value = response.tasks
  computer.value = response.computerUseUnavailable || ''
  active.value = activity.activeRuns
  next.value = activity.nextRunAt
  if (history.value) await loadHistory()
}, 10000)
watch(studioConnected, () => {
  if (!local.value || route.page !== 'tasks') return
  // useLoad skips a refresh while polling. Fetch the new policy after any
  // in-flight response so the editor never keeps an old permission state.
  if (loading.value) watch(loading, reload, { once: true })
  else void reload()
})
async function loadHistory() {
  const have = new Map<string, any>()
  let cursor = lastOpened.value
  for (let i = 0; i < 20; i++) {
    const a = await api(root + '/runs?since=' + cursor)
    for (const r of a.runs) have.set(r.id, r)
    if (!a.more || !a.runs.length || a.runs.at(-1).finishedAt === cursor) break
    cursor = a.runs.at(-1).finishedAt
  }
  runs.value = [...have.values()].reverse()
}
watch(history, (v) => {
  filter.value = ''
  if (v) loadHistory()
})
function setFrequency() {
  const s = schedule.value
  if (s.kind === 'hourly') s.days = []
  if (s.kind === 'weekly' && !s.days.length) s.days = [1]
}
function modelID(m: Model) {
  return keyOf(m) + (m.quant && !m.provider ? ':' + m.quant : '')
}
function edit(t?: any, duplicate = false) {
  task.value = duplicate ? '' : t?.id || ''
  originallyNative.value = owner.value && !!t?.nativeTools
  form.value = reset(t)
  form.value.nativeTools = originallyNative.value
  if (duplicate) {
    form.value.enabled = false
    form.value.title += ' 副本'
  }
  schedule.value = scheduleDraft(t?.schedule)
  modal.value = true
}
// Resource selection is independent of Studio's project/model refresh.
// Discard even a late response from the previous mode, task or session.
watch([modal, form, studioConnected, owner, () => form.value.nativeTools, () => engine.value?.base],
  async ([open], _, cleanup) => {
    connectors.value = []
    books.value = []
    if (!open) return
    if (!owner.value && (originallyNative.value || form.value.nativeTools)) {
      modal.value = false
      return
    }
    if (disablingNative.value) return
    const controller = new AbortController()
    cleanup(() => controller.abort())
    const { signal } = controller
    try {
      if (owner.value && form.value.nativeTools) {
        const data = await api(root + '/native-resources', undefined, 'GET', {}, signal)
        if (signal.aborted) return
        books.value = data.knowledgeBases
        connectors.value = data.servers
      } else if (studioConnected()) {
        const data = await api('/api/mcp/servers/', undefined, 'GET', {}, signal)
        if (!signal.aborted) connectors.value = data.servers || data
      }
    } catch (err) {
      if (!signal.aborted && form.value.nativeTools) alertError(err)
    }
  }
)
watch([modal, studioConnected], async ([open], _, cleanup) => {
  if (!open) return
  let stale = false
  cleanup(() => (stale = true))
  try {
    const [p, c] = await Promise.all([
      api('/api/chat/projects'),
      api('/api/chat/threads'),
      refresh(),
    ])
    if (stale) return
    projects.value = p.projects
    threads.value = c.threads.filter((t: any) => !t.pairId && !t.archived)
  } catch (err) {
    if (!stale) alertError(err)
  }
})
function submit() {
  perform(async () => {
    const f = form.value
    const { nativeTools, knowledgeId, authorizeTools, ...basic } = f
    const changes = {
      ...basic,
      ...(owner.value && (originallyNative.value || nativeTools) ? {
        nativeTools,
        knowledgeId: nativeTools && f.tools.includes('search_knowledge_base') ? knowledgeId : '',
        authorizeTools: nativeTools && authorizeTools,
      } : {}),
      projectId: f.projectId || null,
      threadId: f.threadId || null,
      skills: skills.value,
      model: f.model || null,
      reasoningEffort: f.reasoningEffort || null,
      schedule: toSchedule(schedule.value),
    }
    if (
      (f.enabled || authorizeTools) &&
      (f.tools.length || f.mcpServerIds.length || f.skills.trim() || f.access === 'full' || f.model.startsWith('external::')) &&
      !(await confirmAction('任务在你不操作时也能按所选权限运行。使用外部服务可能传输内容并产生费用。确定启用？'))
    )
      return
    await api(root + (task.value ? '/' + esc(task.value) : ''), changes, task.value ? 'PATCH' : 'POST')
    modal.value = false
    history.value = false
    status.value = ''
    filter.value = ''
    notify('任务已保存')
    await reload()
  })
}
function action(t: any, kind: string) {
  perform(async () => {
    const url = root + '/' + esc(t.id)
    if (kind === 'cancel') {
      await api(url + '/cancel', {})
    } else if (kind === 'delete') {
      if (!(await confirmAction('删除任务「' + t.title + '」和运行记录？已有对话会保留。'))) return
      await api(url, undefined, 'DELETE')
    } else if (kind === 'run') {
      if (
        !(await confirmAction(
          '立即按当前权限运行「' +
            t.title +
            '」？' +
            (t.allowModelLoad ? '可能载入指定模型。' : '') +
            (t.model?.startsWith('external::') ? '可能产生外部服务费用。' : '')
        ))
      )
        return
      await api(url + '/run', { loadModel: !!t.allowModelLoad })
      notify('已提交运行请求')
    } else {
      if (!t.enabled && !(await confirmAction('恢复「' + t.title + '」的定时执行？'))) return
      await api(url, { enabled: !t.enabled }, 'PATCH')
    }
    await reload()
  })
}
</script>
<template>
  <div class="page space">
    <div class="page-head">
      <div>
        <h1>定时任务</h1>
        <p>按指定时间运行提示词，结果会保存在对话中。{{ local ? '本机任务需保持 BQTrain 运行。错过多次的同一计划恢复后只执行一次。' : '远端任务由远程 Studio 调度。' }}</p>
      </div>
      <button class="primary" @click="edit()">
        <Plus :size="16" />
        新建任务
      </button>
    </div>
    <div class="tabs-row">
      <button :class="{ active: !history }" @click="history = false">
        我的任务
        <span class="badge">{{ list.length }}</span>
      </button>
      <button :class="{ active: history }" @click="history = true">
        <History :size="15" />
        运行记录
      </button>
    </div>
    <div class="tools">
      <input type="search" v-model.trim="filter" placeholder="搜索任务" />
      <select v-if="!history" v-model="status" aria-label="筛选状态">
        <option value="">全部状态</option>
        <option value="active">已启用</option>
        <option value="paused">已暂停</option>
        <option value="completed">已完成</option>
      </select>
      <select v-else v-model="lastOpened" @change="loadHistory()" aria-label="选择时间">
        <option :value="0">全部记录</option>
        <option :value="today - 86400000">最近一天</option>
        <option :value="today - 7 * 86400000">最近一周</option>
      </select>
      <div class="fill" />
      <span class="badge tinted" v-if="active">{{ active }} 个任务运行中</span>
      <span v-if="next" class="hint">下次运行 {{ date(next) }}</span>
      <button class="icon" title="刷新" @click="reload">
        <RefreshCw :size="15" :class="{ spin: loading }" />
      </button>
    </div>
    <div v-if="error" class="failure spaced">{{ error }}</div>
    <template v-else-if="!history">
      <div class="stack spaced" v-if="shown.length">
        <div class="panel task" v-for="t in shown" :key="t.id">
          <div class="between">
            <div class="row fill">
              <h2 class="truncate">{{ t.title }}</h2>
              <span class="badge" :class="{ tinted: t.enabled }">{{ stateLabel[t.status] }}</span>
            </div>
            <div class="row">
              <button class="icon" @click="edit(t)" title="编辑"><Pencil :size="15" /></button>
              <button class="icon" @click="edit(t, true)" title="复制"><Copy :size="15" /></button>
              <button
                class="icon"
                :disabled="busy"
                @click="action(t, 'toggle')"
                :title="t.enabled ? '暂停' : '启用'"
              >
                <Pause v-if="t.enabled" :size="16" />
                <AlarmClock v-else :size="16" />
              </button>
              <button class="icon danger" :disabled="busy" @click="action(t, 'delete')" title="删除">
                <Trash2 :size="15" />
              </button>
              <button v-if="t.nativeTools && ['queued', 'running'].includes(t.lastRun?.status)" :disabled="busy" @click="action(t, 'cancel')">取消运行</button>
              <button
                class="secondary"
                :disabled="busy || !!t.blockedReason || ['queued', 'running'].includes(t.lastRun?.status)"
                @click="action(t, 'run')"
              >
                <Play :size="13" />
                立即运行
              </button>
            </div>
          </div>
          <p class="failure" v-if="t.blockedReason">{{ t.blockedReason }}</p>
          <TaskStudioHint
            v-else-if="studioOffline && t.requiresStudio && t.lastRun?.status !== 'running' &&
              (t.status === 'active' || t.lastRun?.status === 'queued')"
            :reason="t.studioReason"
            :queued="t.lastRun?.status === 'queued'"
            :busy="busy"
            @configure="configureStudio"
          />
          <p class="muted excerpt">{{ t.prompt }}</p>
          <div class="tools hint">
            <Clock3 :size="14" />
            {{ describeSchedule(t.schedule) }} · {{ t.timezone }}
            <span v-if="t.nextRunAt">下次 {{ date(t.nextRunAt) }}</span>
            <div class="fill" />
            <button
              v-if="t.lastRun"
              :disabled="!t.lastRun.threadId"
              @click="navigate('chat', { thread: t.lastRun.threadId })"
            >
              上次{{ stateLabel[t.lastRun.status] }} · {{ date(t.lastRun.createdAt) }}
            </button>
          </div>
          <p v-if="t.lastRun?.error" class="failure">{{ t.lastRun.error }}</p>
        </div>
      </div>
      <Blank
        v-else
        :loading="loading"
        :icon="AlarmClock"
        :title="list.length ? '没有匹配的任务' : '还没有定时任务'"
        info="可以设置一次、每小时、每日、每周或每月运行。"
      >
        <button class="secondary" @click="edit()">
          <Plus :size="14" />
          新建任务
        </button>
      </Blank>
    </template>
    <div v-else-if="shownRuns.length" class="table-wrap spaced">
      <table>
        <thead>
          <tr>
            <th>任务</th>
            <th>来源</th>
            <th>完成时间</th>
            <th>耗时</th>
            <th>状态</th>
            <th>结果</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="r in shownRuns" :key="r.id">
            <td>
              <b>{{ r.taskTitle }}</b>
              <p class="hint">{{ r.model }}</p>
            </td>
            <td>{{ r.source === 'manual' ? '手动' : '定时' }}</td>
            <td>{{ date(r.finishedAt, true) }}</td>
            <td>{{ duration(r.startedAt ? (r.finishedAt - r.startedAt) / 1000 : undefined) }}</td>
            <td :class="r.status === 'failed' ? 'danger' : 'positive'">
              {{ stateLabel[r.status] }}
              <p v-if="r.error" :title="r.error" class="hint">{{ r.error }}</p>
            </td>
            <td><button v-if="r.threadId" @click="navigate('chat', { thread: r.threadId })">查看对话</button></td>
          </tr>
        </tbody>
      </table>
    </div>
    <Blank v-else :icon="History" title="没有已完成的运行记录" />
    <Sheet v-if="modal" :busy="busy" :title="task ? '编辑任务' : '新建任务'" :width="680" @close="modal = false">
      <form id="schedule-edit" class="stack" @submit.prevent="submit">
        <label>
          任务名称
          <input required maxlength="120" v-model.trim="form.title" placeholder="例如 每周实验报告" autofocus />
        </label>
        <label>
          提示词
          <textarea
            required
            rows="4"
            maxlength="20000"
            v-model="form.prompt"
            placeholder="描述要完成的任务"
          ></textarea>
        </label>
        <div class="grid2">
          <label>
            频率
            <select v-model="schedule.kind" @change="setFrequency">
              <option v-for="(title, k) of frequencies" :value="k">{{ title }}</option>
            </select>
          </label>
          <label>
            时区
            <input v-model.trim="form.timezone" list="zones" required />
            <datalist id="zones"><option v-for="z in timezones" :value="z" /></datalist>
          </label>
        </div>
        <label v-if="schedule.kind === 'once'">
          执行时间
          <input v-model="schedule.at" type="datetime-local" required />
        </label>
        <div v-else-if="schedule.kind === 'hourly'" class="grid2">
          <label>
            间隔小时数
            <input type="number" min="1" max="24" required v-model.number="schedule.hours" />
          </label>
          <label class="check">
            <input type="checkbox" v-model="schedule.limit" />
            限定执行时段
          </label>
          <template v-if="schedule.limit">
            <label>
              开始时间
              <input type="time" required v-model="schedule.after" />
            </label>
            <label>
              结束时间
              <input type="time" required v-model="schedule.before" />
            </label>
          </template>
        </div>
        <div v-else class="grid2">
          <label>
            时间
            <input type="time" required v-model="schedule.time" />
          </label>
          <label>
            每隔几{{ schedule.kind === 'daily' ? '天' : schedule.kind === 'weekly' ? '周' : '个月' }}
            <input type="number" min="1" max="99" v-model.number="schedule.every" required />
          </label>
          <label v-if="schedule.every > 1">
            起始日期
            <input type="date" v-model="schedule.start" required />
          </label>
          <label v-if="schedule.kind === 'monthly'">
            每月几号
            <input type="number" min="1" max="31" v-model.number="schedule.day" required />
          </label>
        </div>
        <div v-if="['weekly', 'hourly'].includes(schedule.kind)" class="tools">
          <label class="check week" v-for="(name, i) in weekdays">
            <input type="checkbox" :value="i + 1" v-model="schedule.days" />
            周{{ name }}
          </label>
          <span v-if="schedule.kind === 'hourly' && !schedule.days.length" class="hint">不限星期</span>
        </div>
        <div class="grid2">
          <label v-if="schedule.kind !== 'once'">
            结束日期（可选）
            <input type="date" v-model="schedule.until" />
          </label>
          <label>
            通知
            <select v-model="form.notify">
              <option value="all">每次完成</option>
              <option value="failures">仅失败</option>
              <option value="none">不通知</option>
            </select>
          </label>
          <label>
            模型
            <select v-model="form.model">
              <option value="">使用已加载模型</option>
              <option v-if="form.model && !choices.some((m) => modelID(m) === form.model)" :value="form.model">
                {{ form.model }}
              </option>
              <option v-for="m in choices" :value="modelID(m)">
                {{ m.name }} {{ m.quant || m.provider?.display_name }}
              </option>
            </select>
          </label>
          <label>
            推理强度
            <select v-model="form.reasoningEffort">
              <option value="">模型默认</option>
              <option v-for="r in reasoning">{{ r }}</option>
            </select>
          </label>
          <label>
            关联项目
            <select v-model="form.projectId">
              <option value="">无</option>
              <option v-for="p in projects" :value="p.id">{{ p.name }}</option>
            </select>
          </label>
          <label>
            对话
            <select v-model="form.threadId">
              <option value="">每次创建新对话</option>
              <option v-for="t in threads" :value="t.id">{{ t.title }}</option>
            </select>
          </label>
        </div>
        <div class="tools">
          <label v-if="form.model && !form.model.startsWith('external::')" class="check">
            <input type="checkbox" v-model="form.allowModelLoad" />
            允许加载模型
          </label>
          <label class="check">
            <input type="checkbox" v-model="form.archiveSuccessful" />
            自动归档成功的对话
          </label>
        </div>
        <details>
          <summary>工具、权限与执行限制</summary>
          <div class="stack">
            <div class="grid2">
              <label>
                访问级别
                <select v-model="form.access" :disabled="disablingNative">
                  <option value="sandboxed">沙盒</option>
                  <option value="full">完全访问</option>
                </select>
              </label>
              <label v-if="form.access === 'sandboxed'">
                沙盒限制
                <select v-model="form.sandboxLevel" :disabled="disablingNative">
                  <option value="high">严格</option>
                  <option value="low">宽松</option>
                </select>
              </label>
            </div>
            <p class="failure" v-if="form.access === 'full'">
              完全访问可在无人值守时修改文件或执行命令，仅用于信任的任务。
            </p>
            <label v-if="owner && (studioOffline || originallyNative || form.nativeTools)" class="check">
              <input v-model="form.nativeTools" type="checkbox" @change="switchTools" />
              使用本机工具（无需 Studio）
            </label>
            <p class="hint" v-if="disablingNative">保存后将撤回授权并移除工具、知识库和连接器。任务将按普通对话运行。</p>
            <div v-if="form.nativeTools" class="stack callout">
              <p>请指定支持工具的模型并使用严格沙盒。仅启用联网搜索、检索和所选连接器中已设为始终允许的工具。变更权限后需重新授权。</p>
              <label class="check"><input v-model="form.tools" type="checkbox" value="search_knowledge_base" />检索知识库</label>
              <select v-if="form.tools.includes('search_knowledge_base')" v-model="form.knowledgeId" :required="form.authorizeTools">
                <option value="">请选择知识库</option>
                <option v-for="b in books" :value="b.id">{{ b.name }}</option>
              </select>
              <label class="check">
                <input v-model="form.authorizeTools" type="checkbox" />
                明确允许此任务无人值守调用所选工具，并允许向所选服务或外部模型发送参数、文档片段和结果。未勾选保存会撤回授权。
              </label>
            </div>
            <div v-if="!disablingNative" class="tools">
              <label class="check" v-for="(label, k) in toolOptions" :title="k === 'computer' ? computer : ''">
                <input
                  type="checkbox"
                  v-model="form.tools"
                  :value="k"
                  :disabled="k === 'computer' && !form.tools.includes(k) && (!!computer || form.access !== 'full')"
                />
                {{ label }}
              </label>
            </div>
            <label v-if="!disablingNative">
              允许的技能
              <input v-model="form.skills" placeholder="名称以逗号分隔，* 代表全部" />
            </label>
            <div v-if="connectors.length" class="tools">
              <span>连接器</span>
              <label class="check" v-for="m in connectors">
                <input type="checkbox" v-model="form.mcpServerIds" :value="m.id" />
                {{ m.display_name || m.name }}
              </label>
            </div>
            <div class="grid2">
              <label>
                工具调用上限
                <input type="number" min="1" max="200" required v-model.number="form.maxToolCalls" />
              </label>
              <label>
                最长运行分钟数
                <input type="number" min="1" max="360" required v-model.number="form.maxRunMinutes" />
              </label>
            </div>
          </div>
        </details>
      </form>
      <template #footer>
        <div class="stack fill">
          <p class="failure" v-if="requirements?.blockedReason">{{ requirements.blockedReason }}</p>
          <TaskStudioHint
            v-else-if="studioOffline && requirements?.requiresStudio"
            :reason="requirements.studioReason"
            :busy="busy"
            @configure="configureStudio"
          />
          <div v-else-if="previewFailed" class="tools hint">
            暂时无法检查此任务的运行要求。
            <button class="secondary" type="button" @click="retry++">重试</button>
          </div>
          <div class="row">
            <label class="check fill">
              <input type="checkbox" v-model="form.enabled" />
              启用任务
            </label>
            <button class="secondary" @click="modal = false" :disabled="busy">取消</button>
            <button class="primary" form="schedule-edit" :disabled="busy || !form.title.trim() || !form.prompt.trim()">
              保存任务
            </button>
          </div>
        </div>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
.task {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
}
.excerpt {
  font-size: 13px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  display: -webkit-box;
  -webkit-line-clamp: 3;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
.week {
  padding: 6px 7px;
  border-radius: 6px;
  background: var(--soft);
}
</style>
