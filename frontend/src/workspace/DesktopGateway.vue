<script setup lang="ts">
import { onBeforeUnmount, onDeactivated, ref } from 'vue'
import { api, confirmAction, notify } from '../api'
import { errorText, useAction } from './common'
import { RefreshCw } from 'lucide-vue-next'

const props = defineProps<{ model?: { id: string; model: string; loaded: boolean; pid: number } }>()
const info = ref<any>()
const error = ref('')
const { busy, perform } = useAction()
const endpoint = '/api/settings/claude-desktop'
let timer = 0,
  seq = 0
function reset() {
  clearTimeout(timer)
  seq++
  info.value = undefined
}
onBeforeUnmount(reset)
onDeactivated(reset)
async function detect() {
  clearTimeout(timer)
  const ticket = ++seq
  try {
    const status = await api(endpoint)
    if (ticket !== seq) return
    info.value = status
    error.value = ''
    if (status.active) timer = window.setTimeout(detect, 3500)
  } catch (e) {
    if (ticket === seq) error.value = errorText(e)
  }
}
function change(action: 'connect' | 'disconnect' | 'open') {
  void perform(async () => {
    const state = info.value
    if (!state) return
    const m = props.model
    const prompt =
      action === 'connect'
        ? '为 ' +
          m?.model +
          ' 建立本机临时接口，在 Claude Desktop 中选择临时配置并打开应用？此配置文件包含临时密钥，关闭客户端或卸载模型后会恢复。'
        : action === 'disconnect'
          ? '断开临时推理接口并恢复之前的配置？'
          : '重新打开 Claude Desktop？'
    const quit = action !== 'open' && state.running
    if (
      !(await confirmAction(
        (quit ? '切换将请求退出 Claude Desktop，未保存的内容可能丢失。请先保存工作。\n' : '') + prompt
      ))
    )
      return
    try {
      await api(endpoint, {
        action,
        model_id: m?.id,
        pid: m?.pid,
        revision: state.revision,
        running: state.running,
        confirmed: true,
        confirm_quit: quit,
      })
      notify(action === 'disconnect' ? '已恢复桌面配置' : '已请求打开桌面客户端')
    } finally {
      await detect()
    }
  })
}
</script>
<template>
  <section class="panel stack">
    <div class="between">
      <h2>Claude Desktop</h2>
      <button class="secondary" :disabled="busy" @click="detect">
        <RefreshCw :size="14" />
        检测桌面连接
      </button>
    </div>
    <p class="hint">
      可将当前模型用于支持第三方推理网关的 Claude Desktop。检测会读取本机客户端的安装状态和配置索引。
    </p>
    <p class="failure" v-if="error || info?.message">{{ error || info.message }}</p>
    <div v-if="info" class="tools">
      <span class="badge">
        {{ info.active ? '已连接' : info.pending ? '等待恢复' : info.installed ? '已安装' : '未检测到' }}
      </span>
      <span v-if="info.running" class="hint">正在运行</span>
      <span v-if="info.model_id" class="hint truncate">{{ info.model_id }}</span>
      <button v-if="info.active" class="secondary" :disabled="busy" @click="change('open')">打开</button>
      <button v-if="info.pending || info.active" class="secondary" :disabled="busy" @click="change('disconnect')">
        {{ info.active ? '断开连接' : '恢复原配置' }}
      </button>
      <template v-else-if="info.installed">
        <button v-if="model?.loaded" class="primary" :disabled="busy" @click="change('connect')">
          连接当前模型
        </button>
        <small v-else>请先选择已加载的模型。</small>
      </template>
    </div>
  </section>
</template>
