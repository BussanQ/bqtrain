<script setup lang="ts">
import { ref } from 'vue'
import { api, confirmAction, navigate } from '../api'
import { label } from '../language'
import { bytes, useLoad, useAction } from './common'
import ClaudeSetup from './ClaudeSetup.vue'

const endpoint = '/api/settings/developer'
type Setting = 'claude_enabled' | 'cpu_video'
type State = Record<Setting, boolean> & {
  installed: boolean
  needs_cpu_video: boolean
  cpu_locked: boolean
  claude_locked: boolean
  device: string
  ram_bytes?: number
}
const state = ref<State>()
const { error, reload } = useLoad(async () => {
  state.value = await api<State>(endpoint)
})
const { busy, perform } = useAction()
function change(setting: Setting) {
  perform(async () => {
    if (!state.value) return
    const enabled = !state.value[setting]
    if (
      setting === 'cpu_video' &&
      enabled &&
      !(await confirmAction(
        label('CPU 视频生成可能耗时数小时，占用大量内存，甚至导致系统无响应。确认仍要开启？') +
          '\n' +
          label('主机内存') +
          ' ' +
          bytes(state.value.ram_bytes)
      ))
    )
      return
    if (
      setting === 'claude_enabled' &&
      !enabled &&
      !(await confirmAction('关闭后会停止当前 Claude Code 请求。已保存的连接会保留。'))
    )
      return
    state.value = await api<State>(
      endpoint,
      { [setting]: enabled, confirm_cpu: setting === 'cpu_video' && enabled },
      'PUT'
    )
  })
}
</script>
<template>
  <div class="stack">
    <div v-if="error" class="failure">
      {{ error }}
      <button @click="reload">重试</button>
    </div>
    <template v-if="state">
      <section class="panel stack">
        <div class="between">
          <h2>CPU 视频生成（实验性）</h2>
          <label class="check">
            <input
              type="checkbox"
              :checked="state.cpu_video"
              :disabled="busy || state.cpu_locked"
              @click.prevent="change('cpu_video')"
            />
            允许在 CPU 上生成视频
          </label>
        </div>
        <p>此选项仅控制本机 Diffusers 视频管线。请先尝试短片、低分辨率和较少的去噪步数。</p>
        <p v-if="state.cpu_locked" class="callout">已由 BQTRAIN_VIDEO_ALLOW_CPU 固定。</p>
        <p v-if="!state.needs_cpu_video" class="hint">当前优先使用加速设备。仅在回退到 CPU 时检查此开关。</p>
        <div class="tools">
          <span class="badge">{{ state.device }}</span>
          <span>主机内存 {{ bytes(state.ram_bytes) }}</span>
          <div class="fill" />
          <button @click="navigate('media', { type: 'video' })">前往视频生成</button>
        </div>
      </section>
      <section class="panel stack">
        <div class="between">
          <h2>Claude Code（实验性）</h2>
          <label class="check">
            <input
              type="checkbox"
              :checked="state.claude_enabled"
              :disabled="busy || state.claude_locked"
              @click.prevent="change('claude_enabled')"
            />
            允许本机 Claude Code 连接
          </label>
        </div>
        <p v-if="state.claude_locked" class="callout">已由 BQTRAIN_CLAUDE_CODE 固定。</p>
        <template v-if="state.claude_enabled">
          <ClaudeSetup :installed="state.installed" />
          <div class="tools">
            <button @click="navigate('settings', { tab: 'providers' })">管理模型提供商</button>
          </div>
        </template>
      </section>
    </template>
  </div>
</template>
