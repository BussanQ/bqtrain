<script setup lang="ts">
import { label as translateUI } from '../words'
import { ref } from 'vue'
import { api, navigate, notify } from '../api'
import { useLoad, useAction } from './common'
import { personDefaults, personOptions, refreshOptions } from '../chat/personOptions'
import type { Person } from '../chat/people'
const models = ref<Person[]>([])
const draft = ref({ ...personOptions })
const { busy, perform } = useAction()
const { error, loading } = useLoad(async () => {
  const [cards] = await Promise.all([api<{ characters: Person[] }>('/api/characters'), refreshOptions()])
  draft.value = { ...personOptions }
  models.value = cards.characters.filter((x) => x.assistant)
})
function save() {
  perform(async () => {
    await refreshOptions(draft.value)
    draft.value = { ...personOptions }
    notify('角色与助手设置已保存')
  })
}
const flags = {
  starters: '显示开场建议',
  modelHint: '显示首选模型',
  showAssistants: '在新对话中显示常用助手',
  timestamps: '显示回复时间',
  suggestions: '提供代写回复入口',
  trimIncomplete: '显示时略去未完成的尾句',
  collapseBlank: '合并连续空行',
  examples: '加入角色卡中的对话示例',
  autoNarrate: '自动朗读新的角色回复',
  selfReplies: '允许连续由同一角色发言',
} as const
</script>
<template>
  <form class="stack" @submit.prevent="save">
    <div class="between">
      <h2>角色与助手</h2>
      <div class="tools">
        <button type="button" @click="draft = { ...personDefaults }">恢复默认</button>
        <button class="primary" :disabled="busy || loading || !!error">保存设置</button>
      </div>
    </div>
    <p v-if="error" class="failure">{{ error }}</p>
    <section class="panel stack">
      <div class="between">
        <h3>新对话</h3>
        <button type="button" @click="navigate('assistants')">管理助手</button>
      </div>
      <label>
        默认助手
        <select v-model="draft.defaultAssistant">
          <option value="">普通对话</option>
          <option v-for="p in models" :key="p.id" :value="p.id">{{ p.name }}</option>
        </select>
      </label>
      <div class="tools">
        <label v-for="k in ['starters', 'modelHint', 'showAssistants'] as const" class="check" :key="k">
          <input type="checkbox" v-model="draft[k]" />
          {{ translateUI(flags[k]) }}
        </label>
      </div>
    </section>
    <section class="panel stack">
      <div class="between">
        <h3>角色与场景</h3>
        <button type="button" @click="navigate('characters')">管理角色和身份</button>
      </div>
      <div class="grid2">
        <label>
          卡片头像
          <select v-model="draft.shape">
            <option value="portrait">纵向</option>
            <option value="square">方形</option>
          </select>
        </label>
        <label>
          卡片排序
          <select v-model="draft.sort">
            <option value="recent">最近对话</option>
            <option value="created">创建时间</option>
            <option value="updated">修改时间</option>
            <option value="name">名称</option>
            <option value="chats">对话数量</option>
          </select>
        </label>
        <label>
          消息头像
          <select v-model="draft.avatars">
            <option value="portrait">纵向</option>
            <option value="square">方形</option>
            <option value="circle">圆形</option>
            <option value="hidden">隐藏</option>
          </select>
        </label>
        <label>
          场景视图
          <select v-model="draft.view">
            <option value="chat">聊天</option>
            <option value="stage">舞台</option>
            <option value="novel">小说</option>
          </select>
        </label>
        <label>
          群组发言顺序
          <select v-model="draft.replyOrder">
            <option value="natural">自然</option>
            <option value="list">依次</option>
            <option value="manual">手动</option>
          </select>
        </label>
        <label>
          朗读内容
          <select v-model="draft.narration">
            <option value="all">全部</option>
            <option value="plain">跳过动作描述</option>
            <option value="dialogue">仅引号内的对话</option>
          </select>
        </label>
        <label>
          世界书扫描消息数
          <input type="number" v-model.number="draft.scanDepth" min="0" max="200" required />
        </label>
        <label>
          世界书预算（估算词元）
          <input type="number" v-model.number="draft.budget" min="0" max="32768" required />
        </label>
      </div>
      <div class="grid2">
        <label
          v-for="k in [
            'timestamps',
            'suggestions',
            'examples',
            'selfReplies',
            'trimIncomplete',
            'collapseBlank',
            'autoNarrate',
          ] as const"
          class="check"
          :key="k"
        >
          <input type="checkbox" v-model="draft[k]" />
          {{ translateUI(flags[k]) }}
        </label>
      </div>
      <p class="hint">回复显示设置会保留原始消息。使用外部语音服务时每次先征求同意。</p>
    </section>
  </form>
</template>
