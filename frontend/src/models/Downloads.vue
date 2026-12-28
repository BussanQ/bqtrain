<script setup lang="ts">
import { label as translateUI } from '../words'
import { onMounted, ref } from 'vue'
import {
  AlertCircle,
  ArrowDownToLine,
  CircleCheck,
  CircleX,
  DownloadCloud,
  LoaderCircle,
  RotateCcw,
  SlidersHorizontal,
  X,
} from 'lucide-vue-next'
import { api, notify } from '../api'
import {
  activeJob,
  errorText,
  jobKey,
  size,
  type DownloadJob,
  type TransferOptions,
  type TransferState,
} from './catalog'
import type { Transfers } from './transfers'

const props = defineProps<{ queue: Transfers }>()
const { jobs, error, working, clear, start, cancel, busy, poll } = props.queue
const show = ref(false)
const transport = ref<TransferOptions>()
const speed = ref<number | string>('')
const saving = ref(false)
const settingsError = ref('')
const status: Record<TransferState, string> = {
  idle: '已停止',
  running: '下载中',
  cancelled: '已取消',
  cancelling: '正在取消',
  complete: '已完成',
  error: '失败',
}
function fraction(job: DownloadJob) {
  return job.state === 'complete' ? 1 : job.total > 0 ? Math.min(0.999, job.bytes / job.total) : undefined
}
async function read() {
  settingsError.value = ''
  try {
    const [pref, limit] = await Promise.all([
      api<TransferOptions>('/api/settings/download-transport'),
      api<{ mbps?: number }>('/api/settings/download-speed-limit'),
    ])
    if (pref.native_models && !pref.xet_available && pref.mode === 'xet') pref.mode = 'auto'
    transport.value = pref
    speed.value = limit.mbps || ''
  } catch (e) {
    settingsError.value = errorText(e)
  }
}
async function save() {
  if (!transport.value) return
  saving.value = true
  try {
    transport.value = await api<TransferOptions>(
      '/api/settings/download-transport',
      { mode: transport.value.mode },
      'PUT'
    )
    const limit = await api<{ mbps?: number }>(
      '/api/settings/download-speed-limit',
      { mbps: Number(speed.value) || null },
      'PUT'
    )
    speed.value = limit.mbps || ''
    notify('新下载将使用这些设置。', 'success')
    show.value = false
  } catch (e) {
    notify(errorText(e), 'error')
    await read()
  } finally {
    saving.value = false
  }
}
onMounted(() => {
  void read()
  void poll()
})
</script>
<template>
  <section>
    <div class="tools">
      <h2>{{ working.length ? working.length + ' 个任务进行中' : '下载记录' }}</h2>
      <span class="push" />
      <button :aria-expanded="show" :class="show ? 'ok' : ''" @click="show = !show">
        <SlidersHorizontal :size="15" />
        传输设置
      </button>
      <button v-if="jobs.length > working.length" class="secondary" @click="clear">清除记录</button>
    </div>
    <form v-if="show" class="panel stack pref" @submit.prevent="save">
      <div v-if="settingsError" class="error-box">
        {{ settingsError }}
        <button type="button" class="link" @click="read">重试</button>
      </div>
      <template v-else-if="transport">
        <div class="fields">
          <label class="field">
            默认传输方式
            <select v-model="transport.mode">
              <option value="auto">自动选择（当前为 {{ transport.auto_resolves_to.toUpperCase() }}）</option>
              <option value="http">HTTP</option>
              <option value="xet" :disabled="!transport.xet_available">Xet</option>
            </select>
            <span v-if="!transport.xet_available" class="hint">{{ transport.xet_unavailable_reason }}</span>
          </label>
          <label class="field">
            下载速度上限（Mbit/s）
            <input type="number" min="0" step="any" v-model="speed" placeholder="不限速" />
          </label>
        </div>
        <div class="row">
          <p class="hint push">应用于新建的模型和数据集下载。设定速度上限时优先使用 HTTP。</p>
          <button class="primary" :disabled="saving">保存</button>
        </div>
      </template>
    </form>
    <div v-if="error" class="error-box">
      <AlertCircle :size="16" />
      {{ error }}
      <button class="link" @click="poll">重试</button>
    </div>
    <div v-if="!jobs.length" class="empty panel">
      <span class="empty-mark"><DownloadCloud :size="24" /></span>
      <h3>当前没有下载任务</h3>
      <p>在在线目录中选择仓库发起下载。离开本页后，服务仍会继续传输。</p>
    </div>
    <div v-for="job in jobs" :key="jobKey(job.input)" class="panel job">
      <div class="row">
        <span class="mark">
          <component
            :is="activeJob(job) ? ArrowDownToLine : job.state === 'complete' ? CircleCheck : CircleX"
            :class="{ bad: job.state === 'error' }"
            :size="18"
          />
        </span>
        <div class="push">
          <h3 :title="job.input.repo_id" class="truncate">{{ job.input.repo_id }}</h3>
          <div class="meta">
            <span :class="{ ok: job.state === 'complete', bad: job.state === 'error' }">
              {{ translateUI(status[job.state]) }}
            </span>
            <span v-if="job.input.gguf_variant">{{ job.input.gguf_variant }}</span>
            <span v-if="job.input.scope_id">{{ job.input.scope_id }}</span>
            <span v-if="job.input.hub_source">
              {{ job.input.hub_source === 'modelscope' ? 'ModelScope' : 'Hugging Face' }}
            </span>
            <span v-if="job.transport">{{ job.transport.toUpperCase() }}</span>
            <span v-if="job.attempt && job.attempt > 1">第 {{ job.attempt }} 次尝试</span>
            <span v-if="job.retries">已重试 {{ job.retries }} 次</span>
            <span v-if="job.mirror">已使用备用镜像</span>
            <span v-if="job.attached">模型正在使用</span>
          </div>
        </div>
        <button
          v-if="activeJob(job)"
          class="secondary"
          @click="cancel(job)"
          :disabled="job.pending || job.state === 'cancelling'"
        >
          <X :size="14" />
          取消
        </button>
        <button
          v-else-if="job.state !== 'complete' && (!job.input.scope_id || job.input.files?.length)"
          class="secondary"
          :disabled="busy"
          @click="start(job.input, job.total)"
        >
          <RotateCcw :size="14" />
          重新下载
        </button>
      </div>
      <template v-if="activeJob(job) || job.state === 'complete'">
        <progress :value="fraction(job)" max="1" :aria-label="job.input.repo_id" />
        <div class="meta">
          <span>
            {{ job.activeFiles ? '当前文件' : '' }}
            {{ job.state === 'complete' && !job.bytes ? '' : size(job.bytes) }}
            <template v-if="job.total && job.state !== 'complete'">/ {{ size(job.total) }}</template>
          </span>
          <span v-if="job.speed && activeJob(job)">{{ size(job.speed) }}/s</span>
          <span class="push" />
          <span v-if="fraction(job) !== undefined">{{ (fraction(job)! * 100).toFixed(1) }}%</span>
          <LoaderCircle v-else :size="14" class="spin" />
        </div>
      </template>
      <div v-if="job.error" class="error-box">{{ job.error }}</div>
      <p v-if="job.note && activeJob(job)" class="hint">{{ job.note }}</p>
    </div>
    <p v-if="jobs.length" class="hint">显示近期记录和当前活跃的任务。清除记录不会删除文件。</p>
  </section>
</template>
<style scoped>
.pref,
.job {
  margin-bottom: 12px;
}
.job progress {
  margin: 17px auto 8px;
}
.job h3 {
  margin-bottom: 5px;
}
.job .error-box {
  margin: 14px 0 0;
}
</style>
