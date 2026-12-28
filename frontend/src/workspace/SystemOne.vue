<script setup lang="ts">
import { ref } from 'vue'
import { api, confirmAction, copy, navigate, pick } from '../api'
import { useLoad, useAction } from './common'
import DecisionPreview from '../training/DecisionPreview.vue'
import '../training/training.css'

type Entry = {
  id: string
  name: string
  provider: string
  layout: string
  model: string
  available: boolean
  publish: boolean
  default?: boolean
  endpoint?: string
}
type Provider = { id: string; name: string; models: string[] }
const root = '/api/settings/systemone'
const localAPI = ref('')
const entries = ref<Entry[]>([]),
  providers = ref<Provider[]>([])
const name = ref(''),
  model = ref(''),
  provider = ref('')
const { busy, perform } = useAction()
const { error, reload } = useLoad(async () => {
  const data = await api(root)
  localAPI.value = data.endpoint || ''
  providers.value = data.providers
  entries.value = data.items
})
async function browse() {
  const folder = await pick('directory', '选择 Laya、Clef 或 d1 检查点')
  if (folder) {
    model.value = folder
    if (!name.value) name.value = folder.split(/[\\/]/).at(-1) || ''
  }
}
function save() {
  perform(async () => {
    await api(root, { name: name.value, model: model.value, provider: provider.value })
    name.value = model.value = ''
    await reload()
  })
}
function chooseDefault(entry: Entry) {
  perform(async () => {
    if (
      !entry.default &&
      !(await confirmAction(
        '授权客户端省略模型 ID 时将使用此模型，原有密钥的模型范围保持不变。',
        '更换默认决策模型？'
      ))
    )
      return
    await api(root, { id: entry.id, default: !entry.default }, 'PATCH')
    await reload()
  })
}
function update(entry: Entry, remove = false) {
  perform(async () => {
    if (
      !remove &&
      !entry.publish &&
      !(await confirmAction('允许已授权的本机 API 客户端请求此模型。推理会按需占用本机算力。', '开放决策模型？'))
    )
      return
    await api(root, { id: entry.id, publish: !entry.publish }, remove ? 'DELETE' : 'PATCH')
    await reload()
  })
}
</script>
<template>
  <div class="stack">
    <form class="panel stack" @submit.prevent="save">
      <div class="between">
        <h2>结构化决策</h2>
        <button type="button" @click="navigate('settings', { tab: 'providers' })">配置 SystemOne 连接</button>
      </div>
      <p class="hint">
        为本机模型或外部连接设置易认的名称，支持选择、等级评分与真假问题。为本机模型开放 API 后，客户端可调用
        /v1/systemone。
      </p>
      <label>
        名称
        <input v-model.trim="name" required maxlength="80" />
      </label>
      <label>
        来源
        <select v-model="provider" @change="model = ''">
          <option value="">本机检查点</option>
          <option v-for="p of providers" :key="p.id" :value="p.id">{{ p.name }}</option>
        </select>
      </label>
      <div class="row">
        <input
          required
          v-model.trim="model"
          class="fill"
          :placeholder="provider ? '远程模型 ID' : '本机模型目录'"
          list="decision-models"
        />
        <datalist id="decision-models">
          <option v-for="m in providers.find((p) => p.id === provider)?.models" :key="m" :value="m" />
        </datalist>
        <button v-if="!provider" type="button" class="secondary" @click="browse">选择目录</button>
        <button class="primary" :disabled="busy">添加模型</button>
      </div>
      <p v-if="error" class="failure">{{ error }}</p>
    </form>
    <section class="panel stack" v-for="item in entries" :key="item.id">
      <div class="between">
        <h3>
          {{ item.name }} · {{ item.layout }}
          <small class="badge" v-if="item.default">API 默认模型</small>
        </h3>
        <div class="row">
          <button
            v-if="item.publish && !item.provider"
            :disabled="busy || (!item.default && !item.available)"
            @click="chooseDefault(item)"
          >
            {{ item.default ? '取消默认' : '设为 API 默认' }}
          </button>
          <button
            v-if="!item.provider"
            :disabled="busy || (!item.publish && !item.available)"
            @click="update(item)"
          >
            {{ item.publish ? '关闭 API' : '开放 API' }}
          </button>
          <button :disabled="busy" @click="update(item, true)">移除</button>
        </div>
      </div>
      <code>{{ item.model }}</code>
      <button v-if="item.publish" @click="copy(item.id)">复制模型 ID · {{ item.id }}</button>
      <DecisionPreview
        v-if="item.available"
        :model="item.id"
        :layout="item.layout"
        :endpoint="item.endpoint"
        :published="item.publish"
        :localAPI="localAPI"
      />
      <p v-else class="failure">权重或连接已变更，请检查后重新添加。</p>
    </section>
  </div>
</template>
