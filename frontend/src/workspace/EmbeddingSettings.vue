<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import { AudioLines, Box, FolderOpen, Loader2 } from 'lucide-vue-next'
import { api, ApiError, engine, pick, navigate, notify, confirmAction } from '../api'
import { bytes, esc } from './common'
import { settingsBase, useSettings } from './settings'
import SettingsHead from './SettingsHead.vue'
const {
  state: s,
  errors,
  busy,
  perform,
  loading,
  reload,
  fetchSetting,
} = useSettings(['embedding-model', 'stt-device'])
const model = ref(''),
  plan = ref<any>(),
  connections = ref<any[]>([])
const base = settingsBase + 'embedding-model'
const embed = computed(() => s['embedding-model'])
const devices = { auto: '自动选择', cpu: 'CPU', gpu: 'GPU' }
watch(embed, (v) => {
  if (v) {
    model.value = v.embedding_model
    plan.value = undefined
  }
})
watch(model, () => (plan.value = undefined))
const remote = computed(() => model.value.startsWith('connection:'))
async function list() {
  const providers = await api('/api/providers/')
  connections.value = providers
    .filter((p: any) => p.is_enabled)
    .flatMap((p: any) =>
      [...new Set<string>([...p.models, ...p.manual_models])].map((m) => ({
        id: 'connection:' + p.id + '/' + m,
        label: p.display_name + ' · ' + m,
      }))
    )
}
function resolve() {
  perform(async () => {
    plan.value = await api(base + '/resolve?model=' + esc(model.value))
  })
}
function save(reset = false) {
  perform(async () => {
    if (
      !(await confirmAction(
        '变更嵌入模型后，旧文档需要重新建立索引。' +
          (remote.value && !reset ? '检索与建库时文本会发送给所选模型服务。' : '') +
          '确认继续？'
      ))
    )
      return
    if (reset) await api(base, undefined, 'DELETE')
    else {
      const payload = {
        embedding_model: model.value,
        backend: plan.value?.backend,
        gguf_repo: plan.value?.backend === 'llama' ? plan.value.download_repo : undefined,
      }
      try {
        await api(base, payload, 'PUT')
      } catch (e) {
        if (!(e instanceof ApiError) || e.status !== 409 || remote.value) throw e
        if (!(await confirmAction('服务无法核验此模型。如果你使用已知的离线模型，可继续保存。\n' + e.message)))
          return
        await api(base, { ...payload, force: true }, 'PUT')
      }
    }
    await fetchSetting('embedding-model')
    notify('已更新嵌入模型')
  })
}
function changeDevice(kind: string, device: string) {
  perform(async () => {
    const key = kind === 'stt-device' ? kind : 'embedding-model/device'
    await api(settingsBase + key, { device }, 'PUT')
    await fetchSetting(kind)
    notify('设备设置已更新')
  })
}
function unload() {
  perform(async () => {
    await api(base + '/unload', {})
    await fetchSetting('embedding-model')
    notify('已释放嵌入模型')
  })
}
</script>
<template>
  <div class="stack">
    <SettingsHead title="嵌入与语音" :loading="loading" :errors="errors" @refresh="reload" />
    <section class="panel stack" v-if="embed">
      <div class="between">
        <h2 class="row">
          <Box :size="18" />
          知识库嵌入模型
        </h2>
        <span class="badge" :class="{ tinted: embed.loaded }">{{ embed.loaded ? '已加载' : '未加载' }}</span>
      </div>
      <p class="hint">
        当前模型为 {{ embed.embedding_model }}。可以指定模型仓库、服务器本地路径或兼容 /embeddings 的已连接模型。
      </p>
      <div class="row">
        <input
          aria-label="嵌入模型"
          list="embedding-list"
          v-model.trim="model"
          :disabled="busy"
          :placeholder="embed.default_embedding_model"
          @focus="list"
        />
        <datalist id="embedding-list">
          <option :value="embed.default_embedding_model">默认模型</option>
          <option v-for="c in connections" :value="c.id">{{ c.label }}</option>
        </datalist>
        <button
          class="icon"
          v-if="!engine?.config.remote"
          title="选择本地模型目录"
          @click="
            pick('directory', '选择嵌入模型').then((x) => {
              if (x) model = x
            })
          "
        >
          <FolderOpen :size="16" />
        </button>
        <button class="secondary" :disabled="busy || !model" @click="resolve">检查模型</button>
      </div>
      <p v-if="!engine?.config.remote" class="hint">
        嵌入后端 · {{ engine?.config.embedBackend || '跟随运行时' }}
        <button class="flat-btn" @click="navigate('runtime')">更改嵌入后端</button>
      </p>
      <div v-if="plan" class="callout">
        <p>
          {{ plan.backend }} · {{ plan.backend === 'connection' ? '提供商' : plan.cached ? '已缓存' : '未缓存' }}
          {{ plan.size_bytes ? bytes(plan.size_bytes) : '' }}
        </p>
        <p>{{ plan.download_repo }}</p>
        <p class="danger" v-if="plan.error">{{ plan.error }}</p>
      </div>
      <p class="hint" v-if="remote">文本将发送给该连接器提供的模型。输入格式为 connection:连接名称/模型 ID。</p>
      <div class="between">
        <h3>嵌入计算设备</h3>
        <select
          :value="embed.embedding_device"
          :disabled="busy || embed.embedding_device_locked || remote"
          @change="changeDevice('embedding-model', ($event.target as HTMLSelectElement).value)"
        >
          <option v-for="(n, k) in devices" :value="k">{{ n }}</option>
        </select>
      </div>
      <div class="tools">
        <button v-if="embed.backend_loaded" class="secondary" @click="unload" :disabled="busy">卸载</button>
        <button class="flat-btn" @click="navigate('knowledge')">知识库</button>
        <div class="fill" />
        <button :disabled="busy || !embed.is_custom" @click="save(true)">恢复默认</button>
        <button class="primary" @click="save()" :disabled="busy || !model || model === embed.embedding_model">
          <Loader2 v-if="busy" :size="14" class="spin" />
          应用模型
        </button>
      </div>
    </section>
    <section v-if="s['stt-device']" class="panel stack">
      <div class="between">
        <h2 class="row">
          <AudioLines :size="18" />
          语音识别设备
        </h2>
        <select
          :value="s['stt-device'].device"
          :disabled="busy || s['stt-device'].locked"
          @change="changeDevice('stt-device', ($event.target as HTMLSelectElement).value)"
        >
          <option v-for="(n, k) in devices" :value="k">{{ n }}</option>
        </select>
      </div>
      <p class="hint">用于语音输入与转写。设备实际可用性由模型和运行后端决定。</p>
      <div class="end">
        <button class="secondary" @click="navigate('media', { type: 'audio' })">打开音频工具</button>
      </div>
    </section>
  </div>
</template>
