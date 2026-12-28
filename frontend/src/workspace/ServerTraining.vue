<script setup lang="ts">
import { formattedDate } from '../formatting.ts'
import { ref, computed } from 'vue'
import { RefreshCw, Square } from 'lucide-vue-next'
import { api, confirmAction, refreshState, notify, type TrainingInstallPlan } from '../api'
import { label, diagnostic } from '../words'
import TrainingInstall from './TrainingInstall.vue'
import { useAction, useLoad } from './common'
import { managedPath, type ManagedJob } from '../models/managed'
type Item = { id: string; python: string; backend: string; created: number }
type Status = {
  uv: boolean
  plan: TrainingInstallPlan
  options: { id: string; name: string }[]
  current: string
  selected: string
  environments: Item[]
  job: ManagedJob
}
const endpoint = '/api/settings/training-environment'
const info = ref<Status>()
const choice = ref('auto')
const { busy, perform } = useAction()
const running = computed(() => info.value?.job?.state === 'running')
const dirty = ref(true)
const { error, loading, reload } = useLoad(async () => {
  if (!dirty.value && !running.value) return
  dirty.value = false
  const before = info.value?.job
  const state = await api<Status>(endpoint)
  info.value = state
  if (before?.id === state.job.id && before?.state === 'running' && !running.value) await refreshState()
}, 1800)
function refresh() {
  dirty.value = true
  void reload()
}
function activate(item?: Item, repair = false) {
  void perform(async () => {
    const target = repair ? info.value?.plan.repair : choice.value
    const message = item
      ? label('切换到') + ' ' + item.backend.toUpperCase() + ' · ' + item.id + '?'
      : (repair
          ? label('将使用 uv 创建并验证新的独立环境。原环境与工作区数据会保留，安装可能需要数 GB 空间。')
          : label('使用 uv 在服务端安装独立训练环境？可能需要数 GB 存储，已有环境将保留。')) +
        ' ' +
        target?.toUpperCase()
    if (!(await confirmAction(message + ' 计算设备发生变化时需重启 bqtraind。'))) return
    await api(endpoint, {
      action: item ? 'activate' : repair ? 'repair' : 'install',
      choice: item?.id || choice.value,
      confirmed: true,
    })
    refresh()
    notify('已提交环境管理任务。')
  })
}
function cancel() {
  void perform(async () => {
    await api(managedPath, { action: 'cancel', id: info.value?.job.id })
    refresh()
  })
}
</script>
<template>
  <section class="panel stack">
    <div class="between">
      <h2>服务端训练环境</h2>
      <button class="icon" title="刷新训练环境" :disabled="busy || loading" @click="refresh">
        <RefreshCw :size="16" />
      </button>
    </div>
    <p v-if="error" class="failure">{{ error }}</p>
    <template v-if="info">
      <p class="hint">只在本机管理。正在运行的计算进程继续使用原环境。</p>
      <div v-if="info.selected !== info.current" class="note">重启 bqtraind 后将使用 {{ info.selected }}</div>
      <div class="tools">
        <select v-model="choice" aria-label="安装目标" :disabled="busy || running">
          <option v-for="o of info.options" :value="o.id" :key="o.id">{{ label(o.name) }}</option>
        </select>
        <button v-if="running && info.job.id" class="danger" @click="cancel">
          <Square :size="13" />
          取消安装
        </button>
      </div>
      <TrainingInstall
        :plan="info.plan"
        :available="info.uv"
        :busy="busy || running"
        :choice="choice"
        :options="info.options"
        @install="activate()"
        @repair="activate(undefined, true)"
      />
      <p v-if="info.job.error" class="failure">{{ diagnostic(info.job.error) }}</p>
      <div class="logsBox" v-if="info.job.log?.length">
        <p class="hint">{{ info.job.state === 'cancelled' ? '任务已取消' : info.job.log.at(-1) }}</p>
        <details>
          <summary>安装日志</summary>
          <pre>{{ info.job.log.join('\n') }}</pre>
        </details>
      </div>
      <p v-else-if="running">正在处理其他引擎任务。</p>
      <div class="between" v-for="v of info.environments" :key="v.id">
        <div>
          <b>{{ v.backend.toUpperCase() }}</b>
          · {{ formattedDate(v.created) }}
          <p class="hint">{{ v.id }}</p>
        </div>
        <span class="badge" v-if="v.python === info.current">当前环境</span>
        <button v-else class="secondary" :disabled="busy || running" @click="activate(v)">切换至此环境</button>
      </div>
    </template>
  </section>
</template>
<style scoped>
.logsBox pre {
  max-height: 184px;
  white-space: pre-wrap;
  overflow: auto;
  font-size: 12px;
}
.logsBox,
.note {
  overflow-wrap: anywhere;
}
</style>
