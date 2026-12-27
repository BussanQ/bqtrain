<script setup lang="ts">
import { computed, ref } from 'vue'
import { Pencil, Plus, Trash2 } from 'lucide-vue-next'
import { api, confirmAction, notify } from '../api'
import { bytes, esc, useLoad } from './common'
import { settingsBase, useSettings } from './settings'
import SettingsHead from './SettingsHead.vue'
import Sheet from './Sheet.vue'
const {
  state: s,
  errors,
  busy,
  perform,
  loading,
  reload,
  commit,
} = useSettings(['current-date-prompt', 'chat-memory', 'learned-memory'])
const instructions = computed(() => s['chat-memory'])
const length = computed(() => new TextEncoder().encode(instructions.value?.text || '').length)
const projects = ref<any[]>([]),
  scope = ref(''),
  editor = ref(false),
  factKey = ref(''),
  value = ref(''),
  editing = ref(false)
const m = computed(() => s['learned-memory'])
const endpoint = computed(
  () => settingsBase + 'learned-memory' + (scope.value ? '?project_id=' + esc(scope.value) : '')
)
useLoad(async () => {
  projects.value = (await api('/api/chat/projects')).projects
})
function edit(k?: string) {
  editing.value = !!k
  factKey.value = k || ''
  value.value = k ? m.value.entries[k] : ''
  editor.value = true
}
function patch(changes: any, warning = '') {
  perform(async () => {
    if (warning && !(await confirmAction(warning))) return
    s['learned-memory'] = await api(endpoint.value, { ...changes, revision: m.value.revision }, 'PUT')
    editor.value = false
    notify('记忆已更新')
  })
}
function refreshMemory(p: string) {
  perform(async () => {
    const r = await api(settingsBase + 'learned-memory' + (p ? '?project_id=' + esc(p) : ''))
    scope.value = p
    s['learned-memory'] = r
  })
}
function refresh() {
  scope.value = ''
  reload()
}
</script>
<template>
  <div class="stack">
    <SettingsHead title="对话与记忆" :errors="errors" :loading="loading" @refresh="refresh" />
    <section class="panel stack" v-if="s['current-date-prompt']">
      <div class="between">
        <div>
          <h3>将当前日期加入提示词</h3>
          <p class="hint">由 BQTrain 在生成时提供日期信息。</p>
        </div>
        <input
          type="checkbox"
          aria-label="加入当前日期"
          :checked="s['current-date-prompt'].enabled"
          :disabled="busy"
          @click.prevent="commit('current-date-prompt', { enabled: !s['current-date-prompt'].enabled })"
        />
      </div>
    </section>
    <section class="panel stack" v-if="instructions">
      <div class="between">
        <h2>全局对话指令</h2>
        <label class="check">
          <input type="checkbox" v-model="instructions.enabled" :disabled="instructions.locked_by_environment" />
          启用
        </label>
      </div>
      <label class="check">
        <input type="checkbox" v-model="instructions.share_external" />
        使用外部模型时也发送全局指令
      </label>
      <textarea
        v-model="instructions.text"
        :disabled="instructions.locked_by_environment"
        rows="7"
        placeholder="使用 Markdown 说明你的偏好、约定或常用术语"
      ></textarea>
      <div class="between">
        <span class="hint">{{ bytes(length) }} / {{ bytes(instructions.max_bytes) }}</span>
        <button
          class="primary"
          :disabled="busy || length > instructions.max_bytes || instructions.locked_by_environment"
          @click="
            commit('chat-memory', {
              enabled: instructions.enabled,
              text: instructions.text,
              share_external: !!instructions.share_external,
            })
          "
        >
          保存指令
        </button>
      </div>
    </section>
    <section class="panel stack" v-if="m">
      <div class="between">
        <h2>已学习的记忆</h2>
        <label class="check">
          <input
            type="checkbox"
            :checked="m.enabled"
            :disabled="busy"
            @click.prevent="patch({ enabled: !m.enabled })"
          />
          启用记忆
        </label>
      </div>
      <label class="check">
        <input
          type="checkbox"
          :checked="m.share_external"
          :disabled="busy"
          @click.prevent="patch({ share_external: !m.share_external })"
        />
        使用外部模型时也发送此处记忆
      </label>
      <p class="hint">允许模型在后续对话中使用保存的事实。请避免将密钥和其他敏感数据存入记忆。</p>
      <div class="tools">
        <select
          :value="scope"
          :disabled="busy"
          @change="refreshMemory(($event.target as HTMLSelectElement).value)"
        >
          <option value="">个人记忆</option>
          <option v-for="p of projects" :value="p.id">{{ p.name }}</option>
        </select>
        <span class="hint">{{ bytes(m.used_bytes) }} / {{ bytes(m.max_bytes) }}</span>
        <div class="fill" />
        <button class="secondary" @click="edit()">
          <Plus :size="14" />
          添加记忆
        </button>
      </div>
      <div v-if="Object.keys(m.entries).length" class="list">
        <div v-for="(v, k) in m.entries" class="between">
          <div class="fill break">
            <b>{{ k }}</b>
            <p class="hint">{{ v }}</p>
          </div>
          <button class="icon" title="编辑" @click="edit(String(k))"><Pencil :size="14" /></button>
          <button class="icon danger" title="删除" @click="patch({ key: k, value: null }, '删除这条记忆？')">
            <Trash2 :size="14" />
          </button>
        </div>
      </div>
      <p class="callout" v-else>尚未保存记忆</p>
      <div v-if="Object.keys(m.entries).length" class="end">
        <button class="danger" @click="patch({ clear: true }, '清空当前范围内的所有记忆？')">清空记忆</button>
      </div>
    </section>
    <Sheet v-if="editor" :busy="busy" :title="editing ? '编辑记忆' : '添加记忆'" @close="editor = false">
      <form class="stack" @submit.prevent="patch({ key: factKey, value })">
        <label>
          名称
          <input :disabled="editing" required v-model.trim="factKey" placeholder="例如 language" />
        </label>
        <label>
          内容
          <textarea rows="4" required v-model.trim="value"></textarea>
        </label>
        <div class="end"><button class="primary" :disabled="busy || !factKey || !value">保存</button></div>
      </form>
    </Sheet>
  </div>
</template>
