<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref } from 'vue'
import { Activity, Pause, Play, Trash2, KeyRound, Download, Copy, ChevronRight } from 'lucide-vue-next'
import { api, confirmAction, copy, navigate, notify, saveText } from '../api'
import { useLoad, esc, date, duration } from './common'
import Blank from './Blank.vue'
import Sheet from './Sheet.vue'
const paused = ref(false),
  filter = ref(''),
  kind = ref('all')
const data = ref<any>(),
  selected = ref<any>()
const base = '/api/inference/monitor'
const { reload, error, loading } = useLoad(async () => {
  if (!paused.value) data.value = await api(base)
}, 2600)
const entries = computed<any[]>(() => data.value?.entries || [])
const visible = computed(() =>
  entries.value.filter(
    (e) =>
      (kind.value === 'all' ||
        (kind.value === 'api'
          ? e.via_api_key
          : kind.value === 'events'
            ? e.kind !== 'request'
            : kind.value === e.status)) &&
      [e.endpoint, e.model, e.status, e.prompt_preview, e.id]
        .join(' ')
        .toLowerCase()
        .includes(filter.value.toLowerCase())
  )
)
const totals = computed(() =>
  entries.value.reduce(
    (a, e) => {
      if (e.kind === 'request') {
        a.count++
        a.input += e.prompt_tokens || 0
        a.output += e.completion_tokens || 0
      }
      return a
    },
    { count: 0, input: 0, output: 0 }
  )
)
const names: Record<string, string> = {
  running: '运行中',
  queued: '队列中',
  failed: '失败',
  completed: '已完成',
  cancelled: '已取消',
  error: '错误',
}
async function show(e: any) {
  selected.value = await api(base + '/' + esc(e.id))
}
async function clear(id?: string) {
  if (
    !(await confirmAction(
      id ? '移除该请求的监控记录？' : '清除已结束的请求记录？聊天记录和正在运行的请求会保留。'
    ))
  )
    return
  await api(base + (id ? '/' + esc(id) : ''), undefined, 'DELETE')
  selected.value = null
  paused.value = false
  await reload()
  notify('监控记录已清除')
}
</script>
<template>
  <div class="space page">
    <div class="page-head">
      <div>
        <h1>API 监控</h1>
        <p>{{ data?.active_model || '尚未载入模型' }} · 当前有 {{ data?.active_requests || 0 }} 个活跃请求</p>
      </div>
      <div class="row">
        <button
          class="secondary"
          @click="
            () => {
              paused = !paused
              if (!paused) reload()
            }
          "
        >
          <Play v-if="paused" :size="15" />
          <Pause v-else :size="15" />
          {{ paused ? '继续' : '暂停' }}
        </button>
        <button class="primary" @click="navigate('settings', { tab: 'keys' })">
          <KeyRound :size="15" />
          API 密钥
        </button>
      </div>
    </div>
    <div v-if="error" class="failure">{{ error }}</div>
    <div class="grid3">
      <div
        class="panel"
        v-for="(v, k) in { 请求总数: totals.count, '输入 Token': totals.input, '输出 Token': totals.output }"
        :key="k"
      >
        <span class="muted">{{ translateUI(k) }}</span>
        <strong>{{ v.toLocaleString() }}</strong>
      </div>
    </div>
    <div class="tools spaced">
      <input type="search" v-model="filter" placeholder="搜索模型、接口或提示词" />
      <select v-model="kind">
        <option value="all">全部记录</option>
        <option value="api">使用 API 密钥</option>
        <option value="events">模型事件</option>
        <option v-for="(name, id) in names" :key="id" :value="id">{{ translateUI(name) }}</option>
      </select>
      <div class="fill"></div>
      <button
        class="secondary"
        :disabled="!visible.length"
        @click="saveText('requests.json', JSON.stringify(visible, null, 2))"
      >
        <Download :size="15" />
        导出列表
      </button>
      <button class="icon danger" title="清空请求记录" :disabled="!entries.length" @click="clear()">
        <Trash2 :size="16" />
      </button>
    </div>
    <div class="table-wrap spaced" v-if="visible.length">
      <table>
        <thead>
          <tr>
            <th>开始时间</th>
            <th>模型与接口</th>
            <th>状态</th>
            <th>首字延迟</th>
            <th>总耗时</th>
            <th>输入 / 输出</th>
            <th>Token/s</th>
            <th></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="e of visible" :key="e.id" @click="show(e)" class="selectable">
            <td>{{ date(e.started_at, true) }}</td>
            <td>
              <b class="truncate">{{ e.model || '—' }}</b>
              <p class="hint truncate">{{ e.endpoint }}</p>
            </td>
            <td>
              <span class="badge" :class="{ danger: e.error, tinted: e.status === 'completed' }">
                {{ translateUI(names[e.status] || e.status) }}
              </span>
            </td>
            <td>{{ e.ttft_ms == null ? '—' : e.ttft_ms + ' ms' }}</td>
            <td>{{ duration(e.duration_ms / 1000) }}</td>
            <td>{{ e.prompt_tokens ?? '—' }} / {{ e.completion_tokens ?? '—' }}</td>
            <td>{{ e.tok_per_sec?.toFixed(1) ?? '—' }}</td>
            <td>
              <button class="icon" title="请求详情" @click.stop="show(e)"><ChevronRight :size="15" /></button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <Blank
      v-else
      title="暂无请求记录"
      :icon="Activity"
      :loading="loading && !data"
      info="在聊天页运行推理，或通过 OpenAI 兼容接口发起请求。"
    />
    <Sheet v-if="selected" title="请求详情" :width="740" @close="selected = null">
      <div class="stack">
        <code>{{ selected.method }} {{ selected.endpoint }}</code>
        <div v-if="selected.error" class="failure">{{ selected.error }}</div>
        <div v-for="k in ['prompt', 'reply']" :key="k" class="col">
          <div class="between">
            <b>{{ k === 'prompt' ? '输入' : '响应' }}</b>
            <button class="icon" title="复制" @click="copy(selected[k] || selected[k + '_preview'] || '')">
              <Copy :size="14" />
            </button>
          </div>
          <pre class="code">{{ selected[k] || selected[k + '_preview'] || '—' }}</pre>
        </div>
        <details>
          <summary>完整请求信息</summary>
          <pre class="code">{{ JSON.stringify(selected, null, 2) }}</pre>
        </details>
      </div>
      <template #footer>
        <button class="danger" @click="clear(selected.id)">删除记录</button>
        <button class="secondary" @click="saveText(selected.id + '.json', JSON.stringify(selected, null, 2))">
          保存 JSON
        </button>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
.panel {
  padding: 16px 19px;
  font-size: 13px;
}
strong {
  display: block;
  margin-top: 6px;
  font-size: 25px;
  letter-spacing: -0.5px;
}
td b,
td p {
  display: block;
  max-width: clamp(140px, 23cqw, 360px);
}
td:first-child {
  width: 100px;
  color: var(--muted);
  font-size: 12px;
}
th,
td {
  padding: 11px;
}
</style>
