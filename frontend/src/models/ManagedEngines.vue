<script setup lang="ts">
import { label as translateUI } from '../words'
import { formattedDate } from '../formatting.ts'
import { computed, ref } from 'vue'
import { Boxes, RefreshCw, Download, Square, RotateCcw } from 'lucide-vue-next'
import { api, external, notify } from '../api'
import { useLoad, useAction } from '../workspace/common'
import { size } from './catalog'
import NPUModels from './NPUModels.vue'
import {
  engineNames,
  managedPath,
  operationNames,
  inventory,
  manageInstall,
  type RuntimeStatus,
  type EngineInventory,
  type EngineTask,
} from './managed'
const emit = defineEmits<{ change: [list: RuntimeStatus[]] }>()
const value = ref<EngineInventory>()
const shown = ref(false)
const job = computed(() => value.value?.job)
const pending = computed(() => job.value?.state === 'running')
const { busy, perform } = useAction()
const { error, loading, reload } = useLoad(async () => {
  if (!value.value || pending.value || refreshRequested.value) {
    refreshRequested.value = false
    const last = job.value
    const data = await inventory()
    value.value = data
    emit('change', data.items)
    if (last?.state === 'running' && last.id === data.job.id && data.job.state === 'completed')
      notify((engineNames[data.job.engine] || '引擎') + ' ' + operationNames[data.job.action] + '完成')
  }
}, 1600)
const refreshRequested = ref(true)
function refresh() {
  refreshRequested.value = true
  void reload()
}
const descriptions: Record<string, string> = {
  audiocpp: '本机语音、转写与音频处理。仅使用命令行程序，模型按任务单独下载。',
  whispercpp: '离线语音转写和英译。安装需要 CMake 与 C++ 编译器，macOS 使用 Metal。',
  vllm: 'Safetensors 文本和视觉模型，支持 NVIDIA 和 AMD ROCm。',
  sglang: 'Safetensors 文本和视觉模型，需要 NVIDIA GPU。',
  exllamav3: '通过 TabbyAPI 加载 EXL3 和未量化模型，需要 NVIDIA GPU。',
  strata: '支持特定系列和量化的 GGUF，首次运行还会下载设备对应的计算组件。',
  flm: 'AMD XDNA 2 NPU 专用 Q4NX 模型，需要对应驱动。',
  lemonade: 'Windows AMD ONNX Runtime GenAI，支持 NPU 和混合推理。',
}
const items = computed(() => value.value?.items.filter((i) => shown.value || !i.reason || i.current) || [])
function disabled(i: RuntimeStatus) {
  return pending.value || busy.value || !value.value?.local || value.value.in_use.includes(i.id)
}
function action(item: RuntimeStatus, kind: EngineTask) {
  void perform(async () => {
    if (await manageInstall(item, kind)) refresh()
  })
}
function cancel() {
  void perform(async () => {
    await api(managedPath, { action: 'cancel', id: job.value?.id })
    refresh()
  })
}
</script>
<template>
  <section class="panel stack">
    <div class="row">
      <span class="mark"><Boxes :size="18" /></span>
      <h2 class="push">更多推理引擎</h2>
      <button class="icon" title="刷新可选引擎" @click="refresh">
        <RefreshCw :size="16" :class="{ spin: loading && !pending }" />
      </button>
    </div>
    <div v-if="error" class="error-box">{{ translateUI(error) }}</div>
    <template v-if="value">
      <p class="hint">
        每个引擎独立安装。安装成功后，在单个模型的运行设置中选择。正在使用的引擎需先卸载模型才能修改。
      </p>
      <p v-if="!value.local" class="note">请在服务器本机管理运行时。</p>
      <div v-if="job?.id && job.engine !== 'training'" class="stack engine-job" aria-live="polite">
        <div class="wrap-row">
          <b>{{ engineNames[job.engine] }} · {{ operationNames[job.action] }}</b>
          <span class="push">
            {{
              pending ? '进行中' : job.state === 'failed' ? '失败' : job.state === 'cancelled' ? '已取消' : '完成'
            }}
          </span>
          <button v-if="pending && value.local" class="secondary" :disabled="busy" @click="cancel">
            <Square :size="13" />
            取消安装
          </button>
        </div>
        <progress v-if="pending" :value="job.total > 0 ? job.done : undefined" :max="Math.max(1, job.total)" />
        <p v-if="job.error" class="error-box">{{ job.error }}</p>
        <span class="hint" v-if="pending">
          {{ job.log?.at(-1) }} {{ job.total > 0 ? size(job.done) + ' / ' + size(job.total) : '' }}
        </span>
        <details v-if="job.log?.length">
          <summary>安装详情 · {{ formattedDate(job.started) }}</summary>
          <pre>{{ job.log.join('\n') }}</pre>
        </details>
      </div>
      <div v-for="item in items" class="stack runtime" :key="item.id">
        <div class="wrap-row">
          <b class="push">{{ item.name }}</b>
          <span v-if="value.in_use.includes(item.id)" class="pill">使用中</span>
          <span v-if="item.custom" class="pill">宿主指定</span>
          <span class="pill" :class="{ positive: item.ready }">
            {{
              item.ready
                ? '可用 ' + (item.current?.version || '')
                : item.current
                  ? '需要修复'
                  : item.reason
                    ? '当前平台不支持'
                    : '未安装'
            }}
          </span>
        </div>
        <div class="hint">
          {{ translateUI(descriptions[item.id] || '') }} {{ item.reason || item.problem || '' }}
        </div>
        <div class="hint" v-if="!item.reason && !item.custom">
          {{ item.profile }} · {{ item.version }} {{ item.wsl ? '· WSL2' : '' }}
          {{ item.python ? '· Python ' + item.python : '' }} {{ item.size ? '· ' + size(item.size) : '' }}
        </div>
        <template v-if="!item.custom && value.local">
          <div class="wrap-row">
            <template v-if="!item.reason">
              <button
                v-if="item.wsl && !value.wsl"
                class="secondary"
                :disabled="disabled(item)"
                @click="action(item, 'setup')"
              >
                设置 WSL2
              </button>
              <button
                v-else-if="item.python && !item.wsl && !value.uv"
                class="secondary"
                @click="external('https://docs.astral.sh/uv/getting-started/installation/')"
              >
                先安装 uv
              </button>
              <button
                v-else-if="!item.current"
                class="secondary"
                :disabled="disabled(item)"
                @click="action(item, 'install')"
              >
                <Download :size="15" />
                安装引擎
              </button>
              <button
                v-else
                class="secondary"
                :disabled="disabled(item)"
                @click="action(item, item.current.version === item.version ? 'repair' : 'update')"
              >
                {{ item.current.version === item.version ? '修复' : '更新引擎' }}
              </button>
              <button v-if="item.previous" :disabled="disabled(item)" @click="action(item, 'rollback')">
                <RotateCcw :size="14" />
                恢复 {{ item.previous.version }}
              </button>
            </template>
            <button v-if="item.current" :disabled="disabled(item)" @click="action(item, 'remove')">移除</button>
          </div>
        </template>
      </div>
      <NPUModels
        v-if="value.local && value.items.some((i) => i.ready && ['flm', 'lemonade'].includes(i.id))"
        :runtimes="value.items"
      />
      <button v-if="value.items.some((i) => i.reason && !i.current)" class="link" @click="shown = !shown">
        {{ shown ? '隐藏其他平台' : '查看其他平台的引擎' }}
      </button>
    </template>
  </section>
</template>
<style scoped>
.runtime,
.engine-job {
  border-top: 1px solid var(--line);
  padding-top: 14px;
  gap: 8px;
}
.engine-job pre {
  max-height: 180px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: 12px;
}
.engine-job progress {
  width: 100%;
  accent-color: var(--accent);
}
.runtime .wrap-row:empty {
  display: none;
}
</style>
