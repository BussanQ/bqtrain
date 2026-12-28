<script setup lang="ts">
import { label as translateUI } from '../words'
import { diagnostic } from '../words'
import SharePreview from './SharePreview.vue'
import {
  computed,
  defineAsyncComponent,
  nextTick,
  onActivated,
  onBeforeUnmount,
  onDeactivated,
  onMounted,
  ref,
  shallowRef,
  watch,
} from 'vue'
import {
  ArrowRight,
  Check,
  ChevronDown,
  Copy,
  Download,
  FileJson,
  FlaskConical,
  GitCompare,
  History,
  Image,
  LoaderCircle,
  MessageSquare,
  Pencil,
  Play,
  Plus,
  RotateCw,
  Search,
  Trash2,
  X,
} from 'lucide-vue-next'
import { alertError, api, confirmAction, copy, engine, navigate, notify, route, saveText } from '../api'
import { type MediaInfo, shortName } from './config'
import {
  date,
  duration,
  fmt,
  mediaDetail,
  metrics,
  pct,
  phases,
  safeConfig,
  size,
  timestamp,
  title,
  type MediaRun,
  type Run,
  type RunDetail,
} from './metrics'
import { deployment } from './media'
import { getDetail, chatArtifact, modelChatParams } from './records'
import { localLoraId, type Adapter } from './exporting'
import { enc, message } from './session'
import Samples from './Samples.vue'
import './training.css'

const DecisionPreview = defineAsyncComponent(() => import('./DecisionPreview.vue'))
const Trend = defineAsyncComponent(() => import('./Trend.vue'))
const rows = shallowRef<Run[]>([])
const selected = ref('')
const detail = shallowRef<RunDetail>()
const compareId = ref('')
const b = shallowRef<RunDetail>()
const loading = ref(false)
const inspecting = ref(false)
const comparing = ref(false)
const failure = ref('')
const inspectError = ref('')
const query = ref('')
const status = ref('')
const category = ref('')
const renaming = ref(false)
const name = ref('')
const deleting = ref(false)
const withFiles = ref(false)
const busy = ref(false)
const total = ref(0)
const limit = ref(60)
const visible = computed(() =>
  rows.value.filter((r) => {
    if ((category.value === 'language' && r.diffusion) || (category.value === 'media' && !r.diffusion))
      return false
    if (status.value === 'resumable' ? !r.can_resume : status.value && r.status !== status.value) return false
    return [r.display_name, r.model_name, r.project_name, r.dataset_name, r.id, r.output_dir]
      .join(' ')
      .toLowerCase()
      .includes(query.value.toLowerCase().trim())
  })
)
const d = computed(() => detail.value)
const run = computed(() => d.value?.run)
const count = computed(() => rows.value.length)
const map = computed(() => metrics(d.value?.metrics))
const other = computed(() => (b.value ? metrics(b.value.metrics) : undefined))
const config = computed(() => safeConfig(d.value?.config || {}))
const available = computed(() => rows.value.filter((item) => item.id !== selected.value))
const statusNames = computed(() => [...new Set(rows.value.map((r) => r.status))])
const artifact = computed(() => run.value?.artifact_path || run.value?.output_dir)
const runAPI = (r: Run) => '/api/train/' + (r.diffusion ? 'diffusion/' : '') + 'runs/' + enc(r.id)
const canPreview = computed(() => !!chatArtifact(d.value))
const percent = computed(() => pct(run.value?.final_step, run.value?.total_steps))
const allowExport = computed(
  () =>
    run.value?.artifacts_available &&
    (run.value.diffusion ? run.value.catalog_path || d.value?.lora_path : artifact.value)
)
const differences = computed(() => {
  if (!b.value) return []
  const other = safeConfig(b.value.config)
  return Array.from(new Set([...Object.keys(config.value), ...Object.keys(other)]))
    .filter((k) => JSON.stringify(config.value[k]) !== JSON.stringify(other[k]))
    .map((k) => [k, JSON.stringify(config.value[k]) || '—', JSON.stringify(other[k]) || '—'])
})
let live = false,
  seq = 0,
  detailSeq = 0,
  otherSeq = 0
let timer: ReturnType<typeof setTimeout> | undefined
function color(v: string) {
  return ['completed', 'finished', 'success'].includes(v)
    ? 'good'
    : ['running', 'training'].includes(v)
      ? 'active'
      : ['failed', 'error'].includes(v)
        ? 'bad'
        : ''
}
function resetCompare() {
  compareId.value = ''
  b.value = undefined
  comparing.value = false
  otherSeq++
}
async function compare(id: string) {
  const item = rows.value.find((r) => r.id === id)
  resetCompare()
  if (!item) return
  const token = otherSeq
  compareId.value = id
  comparing.value = true
  try {
    const result = await getDetail(id, !!item.diffusion)
    if (token === otherSeq) b.value = result
  } catch (e) {
    if (token === otherSeq) {
      resetCompare()
      alertError(e)
    }
  } finally {
    if (token === otherSeq) comparing.value = false
  }
}
async function select(item: Run, refresh = false, loaded?: RunDetail) {
  const v = ++detailSeq
  const same = selected.value === item.id && detail.value?.run.id === item.id && refresh
  if (!same) {
    selected.value = item.id
    detail.value = undefined
    renaming.value = false
    resetCompare()
    deleting.value = false
    withFiles.value = false
  }
  inspecting.value = !same || !detail.value
  inspectError.value = ''
  try {
    const data = loaded || (await getDetail(item.id, !!item.diffusion))
    if (v === detailSeq) detail.value = data
  } catch (e) {
    if (v === detailSeq) inspectError.value = message(e)
  } finally {
    if (v === detailSeq) inspecting.value = false
  }
}
async function refresh(quiet = false) {
  if (!live) return
  const v = ++seq
  failure.value = ''
  if (!quiet) loading.value = true
  const aggregate = async () => {
    const all: Run[] = []
    let count = 0
    do {
      const data = await api<{ runs: Run[]; total: number }>(
        '/api/train/runs?limit=' + Math.min(200, limit.value - all.length) + '&offset=' + all.length
      )
      all.push(...data.runs)
      count = data.total
      if (!data.runs.length || all.length >= count || v !== seq) break
    } while (all.length < limit.value)
    return { all, count }
  }
  const [language, media] = await Promise.allSettled([
    aggregate(),
    api<{ runs: MediaRun[] }>('/api/train/diffusion/runs?limit=' + (limit.value + 1)),
  ])
  if (v !== seq || !live) return
  const next: Run[] = []
  if (language.status === 'fulfilled') next.push(...language.value.all)
  else {
    failure.value = message(language.reason)
    next.push(...rows.value.filter((r) => !r.diffusion))
  }
  if (media.status === 'fulfilled') next.push(...media.value.runs.map((r) => mediaDetail(r).run))
  else {
    failure.value = message(media.reason)
    next.push(...rows.value.filter((r) => r.diffusion))
  }
  // A link can point to an older record outside the current page of results.
  let extra: RunDetail | undefined
  const requested = selected.value
  if (requested && requested === route.params.run && !next.some((row) => row.id === requested)) {
    const mediaFirst = route.params.mode === 'diffusion'
    const lookups = route.params.mode ? [mediaFirst] : [false, true]
    for (const isMedia of lookups) {
      try {
        extra = await getDetail(requested, isMedia)
        next.push(extra.run)
        break
      } catch {
        if (v !== seq || !live) return
      }
    }
    if (v !== seq || !live) return
    if (!extra && !failure.value) failure.value = '指定的训练记录暂不可用，已列出最近任务。'
  }
  loading.value = false
  next.sort((a, b) => timestamp(b.started_at) - timestamp(a.started_at))
  rows.value = next
  total.value =
    (language.status === 'fulfilled' ? language.value.count : 0) +
    (media.status === 'fulfilled' ? media.value.runs.length : 0)
  const desired = visible.value.find((r) => r.id === (selected.value || route.params.run))
  const target = desired || visible.value[0]
  if (target) {
    if (!quiet || target.id !== selected.value || run.value?.status === 'running')
      void select(target, target.id === selected.value, target.id === extra?.run.id ? extra : undefined)
  } else if (!desired) {
    selected.value = ''
    detail.value = undefined
  }
  clearTimeout(timer)
  if (next.some((r) => r.status === 'running')) timer = setTimeout(() => void refresh(true), 7000)
}
function enter() {
  if (live || route.page !== 'runs') return
  live = true
  if (route.params.run) {
    selected.value = route.params.run
    query.value = ''
    status.value = ''
    category.value = ''
  }
  void refresh()
}
function leave() {
  live = false
  seq++
  detailSeq++
  otherSeq++
  clearTimeout(timer)
  if (comparing.value) resetCompare()
}
watch(
  () => engine.value?.base,
  () => {
    selected.value = ''
    rows.value = []
    detail.value = undefined
    query.value = ''
    status.value = ''
    category.value = ''
    resetCompare()
    seq++
    detailSeq++
    if (live) void refresh()
  }
)
onMounted(enter)
onActivated(enter)
onDeactivated(leave)
onBeforeUnmount(leave)
watch(
  () => route.key,
  () => {
    if (route.page === 'runs' && live && route.params.run) {
      const target = rows.value.find((r) => r.id === route.params.run)
      query.value = ''
      status.value = ''
      category.value = ''
      if (target) void select(target)
      else {
        selected.value = route.params.run
        void refresh()
      }
    }
  }
)
watch([query, status, category], () => {
  if (live && !loading.value && visible.value.length && !visible.value.some((r) => r.id === selected.value))
    void select(visible.value[0])
})
async function rename() {
  const item = run.value
  if (!item || busy.value) return
  busy.value = true
  try {
    const r = await api<Run>(runAPI(item), { display_name: name.value.trim() || null }, 'PATCH')
    rows.value = rows.value.map((x) => (x.id === r.id ? r : x))
    if (d.value && selected.value === r.id) {
      detail.value = { ...d.value, run: r }
      renaming.value = false
    }
    notify('记录名称已更新')
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
async function remove() {
  const item = run.value
  const files = withFiles.value && !!item?.can_delete_artifacts
  if (!item || busy.value || item.status === 'running') return
  const text =
    '删除「' +
    title(item) +
    '」的记录与全部指标。' +
    (files ? '同时删除输出目录及模型文件，无法撤销。\n' + item.output_dir : '模型文件将保留。')
  if (!(await confirmAction(text, files ? '永久删除记录和模型文件？' : '删除记录？'))) return
  busy.value = true
  try {
    const result = await api<{ artifacts_deleted: boolean; artifacts_kept_reason?: string }>(
      runAPI(item) + '?delete_artifacts=' + files,
      undefined,
      'DELETE'
    )
    if (selected.value === item.id) {
      selected.value = ''
      detail.value = undefined
      deleting.value = false
      withFiles.value = false
    }
    rows.value = rows.value.filter((r) => r.id !== item.id)
    if (files && !result.artifacts_deleted)
      notify('记录已删除，部分文件保留。' + (result.artifacts_kept_reason || ''), 'info')
    else notify(files ? '记录和模型文件已删除' : '已删除训练记录')
    await refresh()
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
function replay(resume: boolean) {
  const r = run.value
  if (r)
    navigate('train', { run: r.id, mode: r.diffusion ? 'diffusion' : 'text', restore: resume ? 'resume' : 'copy' })
}
async function previewImage() {
  const item = run.value
  const path = item?.catalog_path || d.value?.lora_path
  if (!item || !path) return
  try {
    const [result, info] = await Promise.all([
      api<{ loras: Adapter[] }>('/api/models/diffusion-loras'),
      api<MediaInfo>('/api/train/diffusion/info'),
    ])
    const target = deployment(info.families, item.model_name, String(d.value?.config.model_family || ''))
    const id = localLoraId(
      path,
      result.loras.filter((a) => a.source === 'local')
    )
    if (selected.value === item.id) navigate('media', { ...target, lora: id })
  } catch (e) {
    alertError(e)
  }
}
function sendToChat(compare = false) {
  if (!d.value) return
  const params = modelChatParams(d.value, compare)
  if (params) navigate('chat', params)
}
function exportRun() {
  if (!run.value) return
  if (run.value.diffusion)
    navigate('export', { mode: 'diffusion', checkpoint: run.value.catalog_path || d.value?.lora_path || '' })
  else
    navigate('export', {
      checkpoint: artifact.value || '',
      mode: config.value.training_type === 'Full Finetuning' ? 'base' : 'lora',
    })
}
const edit = ref<HTMLInputElement>()
async function beginRename() {
  name.value = run.value?.display_name || ''
  renaming.value = true
  await nextTick()
  edit.value?.focus()
}
</script>

<template>
  <div class="ft page">
    <header class="page-head">
      <div>
        <h1>训练记录</h1>
        <p>查看指标、比较参数，或从保存的检查点继续。</p>
      </div>
      <div class="ft-row">
        <button class="icon" title="刷新记录" :disabled="loading" @click="refresh()">
          <RotateCw :size="16" :class="{ 'ft-spin': loading }" />
        </button>
        <button class="primary" @click="navigate('train', { fresh: '1' })">
          <Plus :size="15" />
          新建训练
        </button>
      </div>
    </header>
    <p v-if="failure" class="ft-error" role="alert">{{ failure }}</p>
    <section v-if="!count" class="panel ft-empty blank">
      <LoaderCircle v-if="loading" :size="28" class="ft-spin" />
      <History v-else :size="33" />
      <h2>{{ loading ? '读取记录中…' : failure ? '无法读取记录' : '还没有训练记录' }}</h2>
      <p v-if="!loading && !failure">启动训练后，模型、参数和损失曲线会保存在这里。</p>
      <button v-if="!loading" class="secondary" @click="failure ? refresh() : navigate('train')">
        {{ failure ? '重试' : '配置首次训练' }}
        <ArrowRight :size="15" />
      </button>
    </section>
    <div v-else class="history-grid">
      <aside class="panel list">
        <div class="filters ft-column">
          <div class="search ft-row">
            <Search :size="15" />
            <input v-model="query" type="search" placeholder="搜索项目、模型和数据集" aria-label="搜索训练记录" />
          </div>
          <div class="ft-row">
            <select v-model="category" aria-label="训练类型">
              <option value="">全部类型</option>
              <option value="language">模型微调</option>
              <option value="media">图像与视频</option>
            </select>
            <select v-model="status" aria-label="训练状态">
              <option value="">全部状态</option>
              <option value="resumable">可恢复</option>
              <option v-for="v in statusNames" :key="v" :value="v">{{ translateUI(phases[v] || v) }}</option>
            </select>
          </div>
          <small>已显示 {{ visible.length }} 条 · 最新在前</small>
        </div>
        <div class="entries">
          <button
            v-for="item in visible"
            :key="item.id"
            :class="{ selected: selected === item.id }"
            @click="select(item)"
          >
            <div class="ft-row">
              <component :is="item.diffusion ? Image : FlaskConical" :size="15" />
              <strong class="truncate ft-rest" :title="title(item)">{{ title(item) }}</strong>
              <span class="phase" :class="color(item.status)">
                {{ translateUI(phases[item.status] || item.status) }}
              </span>
            </div>
            <small class="truncate">{{ date(item.started_at) }} · {{ item.final_step || 0 }} 步</small>
            <div class="ft-split ft-note">
              <span>Loss {{ fmt(item.final_loss) }}</span>
              <span v-if="item.can_resume" class="ft-ok">可恢复</span>
            </div>
          </button>
          <p v-if="!visible.length" class="ft-note nomatch">未找到匹配记录。</p>
          <button
            v-if="total > count || rows.filter((x) => x.diffusion).length > limit"
            class="ft-fill"
            :disabled="loading"
            @click="
              () => {
                limit += 60
                refresh()
              }
            "
          >
            <ChevronDown :size="14" />
            加载更多
          </button>
        </div>
      </aside>
      <div class="ft-column content">
        <section v-if="!visible.length" class="ft-empty panel">
          <Search :size="29" />
          <h2>没有匹配记录</h2>
          <button
            class="secondary"
            @click="
              () => {
                category = ''
                status = ''
                query = ''
              }
            "
          >
            清除筛选
          </button>
        </section>
        <section v-else-if="inspecting" class="ft-empty panel">
          <LoaderCircle class="ft-spin" :size="24" />
          读取训练详情…
        </section>
        <section v-else-if="inspectError" class="ft-error">{{ inspectError }}</section>
        <template v-else-if="d && run">
          <section class="panel ft-column">
            <div v-if="renaming" class="ft-row">
              <input
                ref="edit"
                v-model="name"
                maxlength="120"
                placeholder="清空使用默认名称"
                @keydown.enter.prevent="rename"
                @keydown.esc="renaming = false"
              />
              <button class="primary" :disabled="busy" @click="rename">
                <Check :size="14" />
                保存
              </button>
              <button class="icon" title="取消" @click="renaming = false"><X :size="14" /></button>
            </div>
            <div v-else class="ft-row">
              <h2 class="truncate ft-rest" :title="title(run)">{{ title(run) }}</h2>
              <span class="phase" :class="color(run.status)">
                {{ translateUI(phases[run.status] || run.status) }}
              </span>
              <SharePreview
                :run="run.id"
                :chat="!run.diffusion && !!run.artifacts_available"
                :checkpoint="!!run.can_resume"
              />
              <button v-if="run.status !== 'running'" class="icon" title="重命名" @click="beginRename">
                <Pencil :size="15" />
              </button>
              <button
                v-if="run.status !== 'running'"
                class="icon danger"
                title="删除训练记录"
                @click="
                  () => {
                    deleting = !deleting
                    withFiles = false
                  }
                "
              >
                <Trash2 :size="15" />
              </button>
            </div>
            <div v-if="deleting" class="ft-warn ft-split">
              <label class="ft-check">
                <input v-model="withFiles" :disabled="!run.can_delete_artifacts" type="checkbox" />
                同时删除输出目录
              </label>
              <div class="ft-row">
                <button
                  @click="
                    () => {
                      deleting = false
                      withFiles = false
                    }
                  "
                >
                  取消
                </button>
                <button class="danger" :disabled="busy" @click="remove">确认删除</button>
              </div>
            </div>
            <div class="stats">
              <div>
                <small>步数</small>
                <strong>{{ fmt(run.final_step) }} / {{ fmt(run.total_steps) }}</strong>
              </div>
              <div>
                <small>{{ run.diffusion ? '平均损失' : '最终损失' }}</small>
                <strong>{{ fmt(run.final_loss, 5) }}</strong>
              </div>
              <div>
                <small>用时</small>
                <strong>{{ duration(run.duration_seconds) }}</strong>
              </div>
            </div>
            <div class="ft-meter"><i :style="{ width: percent + '%' }" /></div>
            <dl class="ft-values">
              <dt>模型</dt>
              <dd class="truncate" :title="run.model_name">{{ run.model_name }}</dd>
              <template v-if="run.backend">
                <dt>计算后端</dt>
                <dd>{{ run.backend.toUpperCase() }}</dd>
              </template>
              <dt>数据集</dt>
              <dd class="truncate" :title="run.dataset_name">{{ run.dataset_name || '—' }}</dd>
              <dt>开始时间</dt>
              <dd>{{ date(run.started_at) }}</dd>
              <template v-if="run.artifact_path && run.artifact_path !== run.output_dir">
                <dt>可用权重</dt>
                <dd :title="run.artifact_path">{{ shortName(run.artifact_path) }}</dd>
              </template>
              <template v-if="run.output_dir">
                <dt>输出目录</dt>
                <dd class="folder">
                  <span class="truncate" :title="run.output_dir">{{ shortName(run.output_dir) }}</span>
                  <button class="icon" title="复制输出目录" @click="copy(run.output_dir)">
                    <Copy :size="14" />
                  </button>
                </dd>
              </template>
              <template v-if="run.drafter">
                <dt>草稿模型</dt>
                <dd>
                  {{ run.drafter.strategy.toUpperCase() }} ·
                  {{ translateUI(phases[run.drafter.status] || run.drafter.status) }}
                </dd>
                <template v-if="run.drafter.path">
                  <dt>草稿损失</dt>
                  <dd>{{ fmt(run.drafter.loss) }} · {{ fmt(run.drafter.step) }} 步</dd>
                  <dt>草稿目录</dt>
                  <dd class="folder">
                    <span class="truncate" :title="run.drafter.path">{{ shortName(run.drafter.path) }}</span>
                    <button class="icon" title="复制草稿目录" @click="copy(run.drafter.path)">
                      <Copy :size="14" />
                    </button>
                  </dd>
                </template>
              </template>
              <template v-if="run.gpu_peak_allocated_bytes">
                <dt>峰值显存</dt>
                <dd>{{ size(run.gpu_peak_allocated_bytes) }}</dd>
              </template>
              <template v-if="run.host_peak_rss_bytes">
                <dt>峰值内存</dt>
                <dd>{{ size(run.host_peak_rss_bytes) }}</dd>
              </template>
              <template v-if="d.metrics.final_num_tokens">
                <dt>已训练 Token</dt>
                <dd>{{ fmt(d.metrics.final_num_tokens) }}</dd>
              </template>
            </dl>
            <p v-if="run.error_message" class="ft-error">{{ diagnostic(run.error_message) }}</p>
            <p v-if="run.resume_blocked_reason" class="ft-warn">{{ run.resume_blocked_reason }}</p>
            <div class="ft-wrap">
              <button v-if="run.status === 'running'" class="primary" @click="navigate('train')">
                训练监控
                <ArrowRight :size="15" />
              </button>
              <button v-if="run.can_resume" class="primary" @click="replay(true)">
                <Play :size="14" />
                恢复训练
              </button>
              <button class="secondary" :disabled="!Object.keys(d.config).length" @click="replay(false)">
                <Copy :size="14" />
                复用配置
              </button>
              <button v-if="allowExport" class="secondary" @click="exportRun">
                <Download :size="14" />
                导出成果
              </button>
              <button v-if="run.diffusion && allowExport" class="secondary" @click="previewImage">
                <Image :size="14" />
                试用适配器
              </button>
              <button
                v-if="config.is_embedding && run.artifacts_available && artifact"
                class="secondary"
                @click="navigate('settings', { tab: 'embedding', model: artifact })"
              >
                用于知识库检索
              </button>
              <button v-if="canPreview" class="secondary" @click="sendToChat()">
                <MessageSquare :size="14" />
                试用模型
              </button>
              <button v-if="canPreview && run.model_name" class="secondary" @click="sendToChat(true)">
                <GitCompare :size="14" />
                对比基座
              </button>
            </div>
          </section>
          <DecisionPreview
            v-if="
              run.artifacts_available &&
              config.is_decision &&
              ['clef', 'clef_checkpoint', 'laya', 'd1'].includes(String(config.decision_head))
            "
            :key="run.id"
            :job="run.id"
            :layout="String(config.decision_head)"
          />
          <section v-if="available.length" class="panel ft-column">
            <div class="ft-row">
              <GitCompare :size="16" />
              <h3>对比记录</h3>
              <select
                class="ft-rest"
                aria-label="选择比较记录"
                :value="compareId"
                @change="compare(($event.target as HTMLSelectElement).value)"
              >
                <option value="">添加对照记录…</option>
                <option v-for="r in available" :key="r.id" :value="r.id">
                  {{ date(r.started_at) }} · {{ title(r) }}
                </option>
              </select>
              <LoaderCircle v-if="comparing" class="ft-spin" :size="15" />
              <button v-else-if="compareId" class="icon" title="结束对比" @click="resetCompare">
                <X :size="15" />
              </button>
            </div>
            <template v-if="b">
              <div class="ft-wrap ft-note">
                B · {{ fmt(b.run.final_step) }} 步 · Loss {{ fmt(b.run.final_loss) }} ·
                {{ duration(b.run.duration_seconds) }}
              </div>
              <details class="ft-detail">
                <summary>参数差异（{{ differences.length }}）</summary>
                <div class="ft-scroll">
                  <table>
                    <thead>
                      <tr>
                        <th>字段</th>
                        <th>A · 当前</th>
                        <th>B · 对照</th>
                      </tr>
                    </thead>
                    <tbody>
                      <tr v-for="[k, v, w] in differences" :key="k">
                        <td>{{ k }}</td>
                        <td>{{ v }}</td>
                        <td>{{ w }}</td>
                      </tr>
                    </tbody>
                  </table>
                </div>
              </details>
            </template>
          </section>
          <Trend
            :data="map"
            :compare="other"
            :label="title(run)"
            :compare-label="b ? title(b.run) : undefined"
            :name="run.id"
          />
          <Samples v-if="d.samples?.length" :id="run.id" :samples="d.samples" />
          <section class="panel ft-column">
            <div class="ft-split">
              <h3 class="ft-caption">
                <FileJson :size="16" />
                训练配置
              </h3>
              <div class="ft-row">
                <button class="ft-link" @click="copy(JSON.stringify(config, null, 2))">
                  <Copy :size="14" />
                  复制
                </button>
                <button class="ft-link" @click="saveText(run.id + '.json', JSON.stringify(config, null, 2))">
                  <Download :size="14" />
                  保存 JSON
                </button>
              </div>
            </div>
            <details class="ft-detail">
              <summary>查看完整参数</summary>
              <pre class="ft-code">{{ JSON.stringify(config, null, 2) }}</pre>
            </details>
          </section>
        </template>
      </div>
    </div>
  </div>
</template>
<style scoped>
.folder {
  display: flex;
  align-items: center;
  gap: 6px;
  justify-content: flex-end;
  min-width: 0;
}
.folder .icon {
  height: 23px;
  width: 24px;
}
.blank {
  min-height: clamp(300px, 52vh, 520px);
}
.history-grid {
  display: grid;
  grid-template-columns: clamp(245px, 29cqw, 340px) minmax(0, 1fr);
  gap: 18px;
  align-items: start;
}
.history-grid > * {
  min-width: 0;
}
.list {
  position: sticky;
  top: 14px;
  max-height: calc(100vh - 105px);
  display: flex;
  flex-direction: column;
  padding: 0;
  overflow: hidden;
}
.filters {
  padding: 14px;
  gap: 10px;
}
.filters select {
  font-size: 12px;
}
.search {
  position: relative;
}
.search > svg {
  position: absolute;
  left: 10px;
  color: var(--muted);
}
.search input[type='search'] {
  padding-left: 32px;
}
.entries {
  overflow: auto;
  border-top: 1px solid var(--border);
  padding: 6px;
}
.entries > button:not(.ft-fill) {
  width: 100%;
  text-align: left;
  display: grid;
  gap: 5px;
  grid-template-columns: minmax(0, 1fr);
  padding: 13px 12px;
}
.entries > button.selected {
  background: var(--tint);
}
.entries > button.selected strong,
.entries > button.selected svg {
  color: var(--accent);
}
.phase {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 12px;
  white-space: nowrap;
  color: var(--muted);
}
.phase::before {
  content: '';
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}
.phase.good {
  color: var(--accent);
}
.phase.active {
  color: var(--ft-blue);
}
.phase.bad {
  color: var(--danger);
}
.nomatch {
  padding: 20px 10px;
  text-align: center;
}
.stats {
  display: grid;
  grid-template-columns: 1fr 1fr 1fr;
  gap: 12px;
}
.stats > div {
  display: grid;
  gap: 4px;
}
.stats strong {
  font-size: 17px;
  font-weight: 580;
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}
.ft-error {
  margin-bottom: 12px;
}
@container (max-width:880px) {
  .history-grid {
    grid-template-columns: 1fr;
  }
  .list {
    position: static;
    max-height: 308px;
  }
  .filters {
    display: grid;
    grid-template-columns: 1fr 1fr;
    gap: 8px;
  }
  .filters small {
    display: none;
  }
  .entries {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
