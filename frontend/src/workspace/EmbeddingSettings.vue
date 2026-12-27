<script setup lang="ts">
import { ref } from 'vue'
import { api, route, navigate, notify, pick, confirmAction } from '../api'
import { useLoad, useAction } from './common'
import SettingsHead from './SettingsHead.vue'
type Embedding = {
  backend: string
  id?: string
  loaded: boolean
  path?: string
  dimensions: number
  devices: string[]
  device: string
}
const endpoint = '/api/settings/embedding-model'
const speechEndpoint = '/api/settings/stt-device'
const speechDevice = ref('auto')
const model = ref<Embedding>()
const folder = ref('')
let suggested = route.params.model
const device = ref('cpu')
const { loading, error, reload } = useLoad(async () => {
  const [next, speech] = await Promise.all([api<Embedding>(endpoint), api<{ device: string }>(speechEndpoint)])
  model.value = next
  speechDevice.value = speech.device
  folder.value = suggested || model.value.path || ''
  suggested = ''
  device.value = model.value.device
})
const { busy, perform } = useAction()
function changeSpeechDevice(event: Event) {
  const choice = (event.target as HTMLSelectElement).value
  perform(async () => {
    speechDevice.value = (await api<{ device: string }>(speechEndpoint, { device: choice }, 'PUT')).device
    notify('新的设备偏好将在下次加载语音模型时生效')
  }).finally(() => {
    ;(event.target as HTMLSelectElement).value = speechDevice.value
  })
}
async function browse() {
  const path = await pick('directory', '选择本地嵌入模型或适配器目录')
  if (path) folder.value = path
}
function apply(action: 'select' | 'reset' | 'unload') {
  perform(async () => {
    if (
      action === 'reset' &&
      !(await confirmAction('将清除模型向量缓存，保留资料原文和内置索引。', '恢复内置检索器？'))
    )
      return
    if (action === 'select') {
      await api(endpoint, { path: folder.value, device: device.value }, 'PUT')
      notify('嵌入模型已验证并加载')
    } else if (action === 'unload') await api(endpoint + '/unload', {})
    else await api(endpoint, undefined, 'DELETE')
    await reload()
  })
}
</script>
<template>
  <div class="stack">
    <SettingsHead title="嵌入与语音" :loading="loading" :errors="error ? { 本机: error } : {}" @refresh="reload" />
    <section class="panel stack">
      <div class="between">
        <h2>知识库检索</h2>
        <span class="badge">
          {{ model?.backend === 'native' ? '内置检索器' : model?.loaded ? '模型已加载' : '按需加载' }}
        </span>
      </div>
      <p v-if="model?.backend === 'native'" class="hint">
        Go 内置索引使用关键词和上下文向量，无需下载模型或安装 Python。
      </p>
      <p v-else-if="model" class="hint">
        {{ model.dimensions }} 维 · {{ model.device.toUpperCase() }} · {{ model.path }}
      </p>
      <p class="hint" v-if="model?.id">
        本机 API 模型 ID ·
        <code>{{ model.id }}</code>
      </p>
      <label>
        本机嵌入模型
        <span class="row">
          <input
            v-model.trim="folder"
            class="fill"
            spellcheck="false"
            placeholder="Sentence Transformers 模型或本机训练的嵌入适配器目录"
          />
          <button class="secondary" :disabled="busy" @click="browse">选择目录</button>
        </span>
      </label>
      <label>
        计算设备
        <select v-model="device" :disabled="busy">
          <option v-for="d in model?.devices" :key="d" :value="d">{{ d.toUpperCase() }}</option>
        </select>
      </label>
      <p class="hint">
        仅使用本机文件和训练 Python 中的
        sentence-transformers。加载时会计算一条测试向量。更换模型后可在知识库重新索引，也可在下一次检索时按需计算。卸载后保留选择。
      </p>
      <div class="row">
        <button class="secondary" :disabled="busy" @click="navigate('knowledge')">管理资料与索引</button>
        <button v-if="model?.id" class="secondary" :disabled="busy" @click="apply('reset')">恢复内置检索</button>
        <button v-if="model?.loaded" class="secondary" :disabled="busy" @click="apply('unload')">卸载模型</button>
        <button class="primary" :disabled="busy || !folder" @click="apply('select')">
          {{ busy ? '处理中…' : '验证并加载' }}
        </button>
      </div>
    </section>
    <section class="panel stack">
      <h2>语音与转写</h2>
      <label>
        本机 Whisper 默认设备
        <select :value="speechDevice" :disabled="busy || loading" @change="changeSpeechDevice">
          <option value="auto">自动选择</option>
          <option value="cpu">仅使用 CPU</option>
        </select>
      </label>
      <p class="hint">
        下次加载 whisper.cpp 模型时生效。可以在语音工作区为单个模型另选设备。此设置不影响在线转写服务。
      </p>
      <div class="row">
        <button class="secondary" @click="navigate('media', { type: 'audio' })">语音工作区</button>
        <button class="secondary" @click="navigate('settings', { tab: 'providers' })">模型提供商</button>
      </div>
    </section>
  </div>
</template>
