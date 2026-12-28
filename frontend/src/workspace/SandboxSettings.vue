<script setup lang="ts">
import { label as translateUI } from '../words'
import { ref } from 'vue'
import TrustedFolders from './TrustedFolders.vue'
import { ShieldCheck, RefreshCw } from 'lucide-vue-next'
import { api, confirmAction, copy, external, notify, navigate } from '../api'
import { useLoad, useAction } from './common'
type Options = { seconds: number; fileMiB: number; memoryMiB: number; windowsFallback: boolean }
type Info = {
  tools: boolean
  backend: string
  system: string
  local: boolean
  installed?: boolean
  canInstall?: boolean
  options: Options
  defaults: Options
  locked: Record<string, string>
  checks?: { name: string; available: boolean; detail: string }[]
}
const fields = [
  { key: 'memoryMiB', label: '内存上限（MiB）', min: 256, max: 131072 },
  { key: 'fileMiB', label: '单文件上限（MiB）', min: 1, max: 4096 },
  { key: 'seconds', label: '单次执行超时（秒）', min: 1, max: 600 },
] as const
const info = ref<Info>(),
  draft = ref<Options>(),
  operation = ref('')
const { perform, busy } = useAction()
const path = '/api/settings/sandbox'
function set(value: Info) {
  info.value = value
  draft.value = { ...value.options }
}
const { error, loading, reload } = useLoad(async () => set(await api(path)))
function action(kind: 'install' | 'probe' | 'save') {
  void perform(async () => {
    if (!info.value || !draft.value) return
    if (
      kind === 'install' &&
      !(await confirmAction(
        '从 Microsoft 发布的 npm 安装包下载并校验 MXC，仅在 BQTrain 工作区安装执行器与许可文件。继续？'
      ))
    )
      return
    const fallback = draft.value.windowsFallback && !info.value.options.windowsFallback
    if (
      kind === 'save' &&
      fallback &&
      !(await confirmAction(
        '兼容模式允许 MXC 临时修改所需文件夹的 Windows 访问控制列表，在任务结束后清理。仅在系统缺少内置隔离能力时使用。开启？'
      ))
    )
      return
    operation.value = kind
    try {
      if (kind === 'save') set(await api(path, { options: draft.value, confirmFallback: fallback }, 'PUT'))
      else set(await api(path + '/' + kind, { confirmed: true }))
      notify(kind === 'save' ? '沙盒设置已保存' : kind === 'probe' ? '检查已完成' : '运行时已安装，请检查能否运行')
    } finally {
      operation.value = ''
    }
  })
}
</script>
<template>
  <div class="stack">
    <div class="between">
      <h2>代码沙盒</h2>
      <button class="icon" title="刷新" :disabled="busy" @click="reload">
        <RefreshCw :size="16" :class="{ spin: loading }" />
      </button>
    </div>
    <div v-if="error" class="failure">{{ error }}</div>
    <template v-if="info && draft">
      <section class="panel stack">
        <div class="between">
          <span class="row">
            <ShieldCheck :size="17" />
            <b>{{ info.backend || '暂不支持当前平台' }}</b>
          </span>
          <span class="badge">{{ info.tools ? '工具可用' : '工具已关闭' }}</span>
        </div>
        <p>
          Python
          和终端在每个对话各自的工作目录中执行，无外部网络权限。文件工具使用相对路径。每次执行代码前都需要确认。系统隔离不可用时，命令不会启动。
        </p>
        <p v-if="!info.local" class="hint">仅在服务端本机页面检查、安装与修改沙盒。</p>
        <p v-if="info.system === 'darwin'" class="hint">
          使用系统自带的 sandbox-exec。Python 需要 Apple
          命令行工具。内存按进程树的实际驻留量定期检查，瞬时峰值可能超过设置值。
        </p>
        <div v-else-if="info.system === 'linux'" class="stack">
          <p>需要 bubblewrap、util-linux 中的 prlimit 和系统 Python 3。请先核对发行版和非特权用户命名空间设置。</p>
          <button class="secondary" @click="copy('sudo apt install bubblewrap util-linux python3')">
            复制 Debian / Ubuntu 安装命令
          </button>
        </div>
        <div v-else-if="info.system === 'windows'" class="stack">
          <p>
            终端使用 cmd.exe，Python 需要独立的系统安装，或在主机配置 BQTRAIN_SANDBOX_PYTHON。内存与进程数通过
            Windows 作业对象限制，单文件大小会定期检查。
          </p>
          <div class="tools">
            <button @click="external('https://github.com/microsoft/mxc')">Microsoft MXC 说明</button>
            <button
              class="secondary"
              v-if="info.canInstall && !info.installed"
              :disabled="busy"
              @click="action('install')"
            >
              {{ operation === 'install' ? '安装中…' : '安装或修复运行时' }}
            </button>
            <span v-if="info.installed" class="badge">文件已校验</span>
          </div>
        </div>
        <div class="between" v-for="row in info.checks" :key="row.name">
          <b>{{ row.name === 'terminal' ? '终端' : 'Python' }}</b>
          <span :class="row.available ? 'positive' : 'danger'">
            {{ row.available ? '已通过隔离执行测试' : row.detail }}
          </span>
        </div>
        <div class="end">
          <button v-if="!info.tools" class="secondary" @click="navigate('runtime')">运行环境</button>
          <button class="primary" v-if="info.local" :disabled="busy || !info.tools" @click="action('probe')">
            {{ operation === 'probe' ? '检查中…' : '检查 Python 和终端' }}
          </button>
        </div>
      </section>
      <TrustedFolders v-if="info.local" />
      <form class="panel stack" @submit.prevent="action('save')">
        <h3>资源与兼容性</h3>
        <p class="hint">沙盒执行超时与对话的工具超时同时生效。保存时会撤回正在进行的代码工具授权。</p>
        <label v-for="field in fields" :key="field.key">
          {{ translateUI(field.label) }}
          <input
            type="number"
            v-model.number="draft[field.key]"
            :min="field.min"
            :max="field.max"
            required
            :disabled="!info.local || !!info.locked[field.key] || busy"
          />
          <small v-if="info.locked[field.key]">由 {{ info.locked[field.key] }} 指定</small>
        </label>
        <label v-if="info.system === 'windows'" class="check">
          <input v-model="draft.windowsFallback" type="checkbox" :disabled="busy || !info.local" />
          缺少内置容器时允许临时调整目录访问控制列表
        </label>
        <div class="end" v-if="info.local">
          <button type="button" :disabled="busy" @click="draft = { ...info.defaults }">恢复默认</button>
          <button class="primary" :disabled="busy">保存沙盒设置</button>
        </div>
      </form>
    </template>
  </div>
</template>
