<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import {
  ArrowDownToLine,
  ArrowUpRight,
  Check,
  ChevronLeft,
  ChevronRight,
  Database,
  LoaderCircle,
  RefreshCw,
  Square,
  Upload,
} from 'lucide-vue-next'
import { api, confirmAction, download, external, nativeOwner, navigate, notify } from '../api'
import { errorText, query, repoId, when, type Sample } from './catalog'
import { prefix, type Config } from './recipe'
import { jobPath, stateNames, terminal, type Execution, type LogLine } from './recipeJobs'
import CatalogDialog from './CatalogDialog.vue'
import SamplesTable from './SamplesTable.vue'

const props = defineProps<{ job: Execution; live: boolean; logs: LogLine[]; warning: string }>()
const emit = defineEmits<{ close: []; cancel: [] }>()
const tab = ref('dataset')
const processor = ref('')
const responding = ref('')
const confirmed = ref<string[]>([])
const readable = computed(
  () => props.live || (props.job.status === 'completed' && !!props.job.artifact_path && nativeOwner())
)
const approvals = computed(() =>
  ((props.job.approvals || []) as Config[]).filter((a) => !confirmed.value.includes(a.approval_id))
)
async function confirmTool(id: string, decision: 'allow' | 'deny') {
  if (responding.value || !props.live || !props.job.bqNative || !nativeOwner()) return
  responding.value = id
  error.value = ''
  try {
    await api(path + '/tool-confirm', { approval_id: id, decision })
    confirmed.value.push(id)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    responding.value = ''
  }
}
function selectProcessor(input: Event) {
  processor.value = (input.target as HTMLSelectElement).value
  rows.value = []
  total.value = 0
  void read()
}
const page = ref(0),
  limit = 20,
  total = ref(0)
const rows = ref<Sample[]>([])
const busy = ref('')
const error = ref('')
const analysis = ref<Config>()
const result = ref('')
const repo = ref(''),
  desc = ref(''),
  token = ref(''),
  privateRepo = ref(true)
const path = jobPath(props.job.jobId)
const done = computed(() => props.job.status === 'completed')
const running = computed(() => props.live && !terminal(props.job.status))
const label = computed(() =>
  !props.live && !terminal(props.job.status) ? '状态未知' : stateNames[props.job.status] || props.job.status
)
const progress = computed(() => props.job.progress || {})
const elapsed = computed(() =>
  Math.max(0, (props.job.finished_at || Date.now() / 1000) - (props.job.started_at || props.job.createdAt / 1000))
)
const tabs = computed(() => [
  { id: 'dataset', name: '生成数据' },
  { id: 'analysis', name: '质量分析' },
  { id: 'usage', name: '模型用量' },
  ...(props.live ? [{ id: 'events', name: '运行日志' }] : []),
  ...(done.value && props.job.artifact_path ? [{ id: 'publish', name: '发布到 Hub' }] : []),
])
async function read(index = 0) {
  if (busy.value || !readable.value) return
  busy.value = 'dataset'
  error.value = ''
  try {
    const data = await api<{ dataset: Sample[]; total: number }>(
      path +
        '/dataset?' +
        query({
          limit,
          offset: index * limit,
          processor: processor.value || undefined,
          artifact_path: props.live ? undefined : props.job.artifact_path,
        })
    )
    page.value = index
    rows.value = data.dataset
    total.value = data.total
  } catch (e) {
    error.value = running.value ? '还没有可用结果。稍后可刷新查看已完成的批次。' : errorText(e)
  } finally {
    busy.value = ''
  }
}
async function loadAnalysis() {
  if (props.job.analysis || !props.live || !props.job.has_analysis) return
  try {
    analysis.value = await api<Config>(path + '/analysis')
  } catch (e) {
    error.value = errorText(e)
  }
}
const stats = computed(() => props.job.analysis || analysis.value)
async function save(format: 'jsonl' | 'parquet') {
  if (busy.value) return
  busy.value = format
  error.value = ''
  try {
    const signed = await api<{ path: string; filename: string }>(
      path +
        '/download-url?' +
        query({
          format,
          artifact_path: props.job.artifact_path,
          filename: props.job.recipeName || 'dataset',
          processor: processor.value || undefined,
        })
    )
    if (!signed.path.startsWith('/jobs/' + props.job.jobId + '/download?')) throw Error('收到无效的下载链接。')
    await download(prefix + signed.path, signed.filename)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = ''
  }
}
async function publish() {
  const id = repoId(repo.value)
  if (!id || !desc.value.trim()) return
  if (
    !(await confirmAction(
      '即将把完整数据集上传到 Hugging Face 的 ' +
        id +
        '。\n' +
        (privateRepo.value
          ? '新仓库将设为私有。若仓库已存在，请先检查可见性。'
          : '新仓库将公开，其他人可以读取数据。') +
        '\n确认拥有发布权限且数据不含敏感内容后继续。',
      '发布数据集'
    ))
  )
    return
  busy.value = 'publish'
  error.value = ''
  try {
    const res = await api<{ success: boolean; url: string; message: string }>(path + '/publish', {
      artifact_path: props.job.artifact_path,
      repo_id: id,
      description: desc.value.trim(),
      private: privateRepo.value,
      hf_token: token.value || undefined,
    })
    if (!res.success) throw Error(res.message)
    result.value = res.url
    notify('数据集已发布。')
  } catch (e) {
    error.value = errorText(e)
  } finally {
    token.value = ''
    busy.value = ''
  }
}
function showDataset() {
  const d = props.job.artifact_path
  if (!d) return
  emit('close')
  navigate('data', { dataset: d })
}
function clock(ts?: number) {
  if (!ts) return ''
  return new Date(ts * (ts < 1e12 ? 1000 : 1)).toLocaleTimeString('zh-CN', { hour12: false })
}
watch([done, () => props.job.has_analysis], () => {
  if (done.value && !busy.value) read()
  if (done.value) loadAnalysis()
})
watch(tab, () => {
  error.value = ''
  token.value = ''
})
onMounted(() => {
  if (done.value) {
    read()
    loadAnalysis()
  } else if (props.job.status === 'error' && props.live) tab.value = 'events'
})
</script>
<template>
  <CatalogDialog
    :title="(job.execution_type === 'preview' ? '预览' : '生成') + ' · ' + (job.recipeName || '配方任务')"
    :width="900"
    :locked="busy === 'publish'"
    @close="emit('close')"
  >
    <div class="stack">
      <div class="wrap-row">
        <span class="pill" :class="{ positive: done, pending: running }">
          <LoaderCircle v-if="running" class="spin" :size="13" />
          <Check v-if="done" :size="13" />
          {{ label }}
        </span>
        <span v-if="job.current_column && running" class="path">{{ job.current_column }}</span>
        <span v-if="job.batch?.total && running" class="hint">
          批次 {{ job.batch.idx }} / {{ job.batch.total }}
        </span>
        <span v-if="job.rows != null">
          {{ job.dataset_rows ?? job.rows }} 行
          <span v-if="job.cols != null">· {{ job.cols }} 列</span>
        </span>
        <span class="push" />
        <span class="hint">
          {{ when(job.createdAt, true) }}
          <template v-if="job.finished_at">· {{ elapsed.toFixed(1) }} 秒</template>
        </span>
        <button
          v-if="running"
          class="secondary danger"
          :disabled="job.status === 'cancelling'"
          @click="emit('cancel')"
        >
          <Square :size="12" />
          取消任务
        </button>
      </div>
      <div v-if="running" class="stack">
        <progress :value="progress.percent ?? undefined" max="100" />
        <div class="meta">
          <span>{{ job.stage || '准备中' }}</span>
          <span v-if="progress.percent != null">{{ Number(progress.percent).toFixed(1) }}%</span>
          <span v-if="progress.done != null">处理 {{ progress.done }} / {{ progress.total || '—' }}</span>
          <span v-if="progress.rate != null">{{ Number(progress.rate).toFixed(2) }} 行/秒</span>
          <span v-if="progress.failed" class="bad">失败 {{ progress.failed }}</span>
          <span v-if="progress.eta_sec != null">预计剩余 {{ Math.round(progress.eta_sec) }} 秒</span>
          <span v-if="job.column_progress?.percent != null">
            当前列 {{ Number(job.column_progress.percent).toFixed(1) }}%
          </span>
        </div>
        <p v-if="job.source_progress" class="hint">
          {{ job.source_progress.repo }} · {{ job.source_progress.resource }} ·
          {{ job.source_progress.message || job.source_progress.status }}
        </p>
      </div>
      <template v-if="running && job.bqNative && nativeOwner()">
        <div v-for="approval in approvals" :key="approval.approval_id" class="note stack">
          <strong>允许 {{ approval.server }} 调用 {{ approval.tool_name }} 吗？</strong>
          <pre class="arguments">{{ approval.arguments_text }}</pre>
          <div class="wrap-row">
            <span class="hint push">仅对这次调用有效，结果会发回模型。</span>
            <button :disabled="!!responding" @click="confirmTool(approval.approval_id, 'deny')">拒绝</button>
            <button class="primary" :disabled="!!responding" @click="confirmTool(approval.approval_id, 'allow')">
              允许一次
            </button>
          </div>
        </div>
      </template>
      <div v-if="job.error || warning || error" class="error-box">{{ job.error || warning || error }}</div>
      <div v-if="job.artifact_path" class="path">{{ job.artifact_path }}</div>
      <div class="tabs">
        <button
          v-for="t in tabs"
          :key="t.id"
          :class="{ chosen: tab === t.id }"
          :disabled="busy === 'publish'"
          @click="tab = t.id"
        >
          {{ t.name }}
        </button>
      </div>
      <template v-if="tab === 'dataset'">
        <template v-if="readable">
          <label v-if="job.bqNative && stats?.processors?.length" class="field">
            查看和导出
            <select :value="processor" :disabled="!!busy" @change="selectProcessor">
              <option value="">主数据集</option>
              <option v-for="name in stats.processors" :key="name" :value="name">结构转换 · {{ name }}</option>
            </select>
          </label>
          <SamplesTable v-if="rows.length" :key="page" :rows="rows" :offset="page * limit" />
          <div v-else class="empty">
            <Database :size="22" class="muted" />
            <p>
              {{
                busy === 'dataset'
                  ? '正在读取结果…'
                  : running
                    ? '任务在后台运行，完成后会自动显示生成结果。'
                    : '暂无可预览的数据。'
              }}
            </p>
          </div>
          <div class="wrap-row">
            <button class="secondary" :disabled="!!busy" @click="read(page)">
              <RefreshCw :size="14" />
              刷新
            </button>
            <span v-if="done && !job.artifact_path" class="hint">预览仅临时保留，请在下次运行前导出。</span>
            <span class="push" />
            <template v-if="total > limit">
              <button class="icon" :disabled="!!busy || page === 0" title="上一页" @click="read(page - 1)">
                <ChevronLeft :size="16" />
              </button>
              <span class="hint">第 {{ page + 1 }} / {{ Math.ceil(total / limit) }} 页</span>
              <button
                class="icon"
                :disabled="!!busy || (page + 1) * limit >= total"
                title="下一页"
                @click="read(page + 1)"
              >
                <ChevronRight :size="16" />
              </button>
            </template>
          </div>
        </template>
        <p v-else class="hint">
          {{
            job.artifact_path
              ? '在数据集页面查看已保存的数据，或从下方导出。'
              : '历史记录只保留预览摘要。需要再次查看样本时，请重新运行预览。'
          }}
        </p>
      </template>
      <template v-else-if="tab === 'analysis'">
        <div v-if="stats" class="stack">
          <p>有效记录 {{ stats.num_records ?? '—' }} / {{ stats.target_num_records ?? '—' }}</p>
          <table v-if="stats.column_statistics?.length">
            <thead>
              <tr>
                <th>列名</th>
                <th>类型</th>
                <th>记录</th>
                <th>空值</th>
                <th>不同值</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="s in stats.column_statistics" :key="s.column_name">
                <td>{{ s.column_name }}</td>
                <td>{{ s.simple_dtype || s.pyarrow_dtype }}</td>
                <td>{{ s.num_records }}</td>
                <td>{{ s.num_null }}</td>
                <td>{{ s.num_unique }}</td>
              </tr>
            </tbody>
          </table>
          <details>
            <summary>原始分析</summary>
            <pre>{{ JSON.stringify(stats, null, 2) }}</pre>
          </details>
        </div>
        <p v-else class="hint">暂无分析结果。</p>
      </template>
      <template v-else-if="tab === 'usage'">
        <table v-if="Object.keys(job.model_usage || {}).length">
          <thead>
            <tr>
              <th>模型</th>
              <th>输入 / 输出 Token</th>
              <th>Token/秒</th>
              <th>请求成功 / 失败</th>
              <th>请求/分</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(u, k) in job.model_usage" :key="k">
              <td>{{ u.model || k }}</td>
              <td>{{ u.tokens?.input ?? '—' }} / {{ u.tokens?.output ?? '—' }}</td>
              <td>{{ u.tokens?.tps ?? '—' }}</td>
              <td>{{ u.requests?.success ?? '—' }} / {{ u.requests?.failed ?? '—' }}</td>
              <td>{{ u.requests?.rpm ?? '—' }}</td>
            </tr>
          </tbody>
        </table>
        <p v-else class="hint">本次任务暂无模型调用记录。</p>
      </template>
      <template v-else-if="tab === 'events'">
        <div v-if="logs.length" class="log">
          <p v-for="(line, i) in [...logs].reverse()" :key="i">
            <span class="muted">{{ clock(line.ts) }}</span>
            {{ line.message }}
          </p>
        </div>
        <p v-else class="hint">暂无实时日志。</p>
      </template>
      <template v-else-if="tab === 'publish'">
        <div v-if="result" class="row">
          <Check :size="16" class="ok" />
          发布完成
          <button class="link" @click="external(result).catch((e) => notify(errorText(e), 'error'))">
            {{ result }}
            <ArrowUpRight :size="14" />
          </button>
        </div>
        <form v-else class="fields" @submit.prevent="publish">
          <label class="field">
            Hugging Face 数据集 ID
            <input required v-model.trim="repo" placeholder="组织名/仓库名" />
          </label>
          <label class="field">
            写入令牌
            <input
              type="password"
              autocomplete="off"
              v-model.trim="token"
              placeholder="留空使用已保存的 Hugging Face 凭据"
            />
          </label>
          <label class="field wide">
            数据集说明
            <textarea required maxlength="4000" rows="4" v-model="desc" />
          </label>
          <label class="check">
            <input type="checkbox" v-model="privateRepo" />
            新建为私有仓库
          </label>
          <div class="row">
            <span class="push" />
            <button class="primary" :disabled="!!busy || !repoId(repo) || !desc.trim()">
              <Upload :size="15" />
              {{ busy === 'publish' ? '上传中' : '确认发布' }}
            </button>
          </div>
        </form>
      </template>
    </div>
    <template #footer>
      <template v-if="done && (live || job.artifact_path)">
        <button class="secondary" :disabled="!!busy" @click="save('jsonl')">
          <ArrowDownToLine :size="15" />
          JSONL
        </button>
        <button v-if="job.artifact_path" class="secondary" :disabled="!!busy" @click="save('parquet')">
          <ArrowDownToLine :size="15" />
          Parquet
        </button>
      </template>
      <span v-if="processor" class="hint">导出 {{ processor }}</span>
      <span class="push" />
      <button :disabled="busy === 'publish'" @click="emit('close')">{{ running ? '后台运行' : '关闭' }}</button>
      <button v-if="job.artifact_path && done" class="primary" :disabled="!!busy" @click="showDataset">
        <Database :size="15" />
        查看数据集
      </button>
    </template>
  </CatalogDialog>
</template>
<style scoped>
.arguments {
  max-height: 140px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.tabs {
  margin-bottom: 0;
}
.path {
  font-size: 12px;
  color: var(--muted);
  overflow-wrap: anywhere;
}
.empty {
  padding: 32px 12px;
}
table {
  border-collapse: collapse;
  width: 100%;
  table-layout: fixed;
  font-size: 13px;
  text-align: left;
}
td,
th {
  padding: 9px;
  border-bottom: var(--cat-line);
  overflow-wrap: anywhere;
}
th {
  color: var(--muted);
  font-weight: 500;
}
pre,
.log {
  font: 12px/1.6 var(--mono);
  max-height: 345px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  padding: 12px;
  border-radius: 9px;
  background: var(--soft);
}
.log p + p {
  margin-top: 8px;
}
</style>
