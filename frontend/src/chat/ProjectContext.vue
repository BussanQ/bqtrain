<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { api, nativeOwner, navigate } from '../api'
import { modelRequestID } from './protocol'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'

type Item = { id: string; name: string; path?: string; size: number; version: string }
type Preview = { preview: string; entries: { name: string; text: string }[] }
const { chat } = defineProps<{ chat: Chat }>()
const emit = defineEmits<{ close: [] }>()
const project = chat.projectId
const base = '/api/chat/projects/' + encodeURIComponent(project) + '/context'
const choices = ref<Item[]>([])
const picked = ref<string[]>([])
const preview = ref<Preview>()
const notice = ref('')
const error = ref('')
const busy = ref(false)
const controller = new AbortController()
const selected = computed(() => choices.value.filter((item) => picked.value.includes(item.id)))
const size = computed(() => selected.value.reduce((sum, item) => sum + item.size, 0))
const model = computed(() => chat.primary.model)
const available = computed(
  () =>
    nativeOwner() &&
    chat.projectId === project &&
    chat.idle &&
    !chat.compare &&
    !chat.research &&
    model.value &&
    !model.value.provider &&
    chat.models.loaded(model.value)
)
const target = computed(() =>
  model.value ? [model.value.name, model.value.quant].filter(Boolean).join(' · ') : ''
)

async function perform(fn: () => Promise<void>) {
  if (busy.value || !nativeOwner() || chat.projectId !== project) return
  error.value = ''
  busy.value = true
  try {
    await fn()
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  } finally {
    busy.value = false
  }
}
onMounted(() =>
  perform(async () => {
    const data = await api(base, undefined, 'GET', {}, controller.signal)
    choices.value = data.items
    notice.value = data.warning || (!data.folderSkills ? '项目设置中未开启工作目录技能。' : '')
  })
)

function read() {
  perform(async () => {
    preview.value = await api(
      base + '/preview',
      {
        items: selected.value.map(({ id, version }) => ({ id, version })),
        confirmRead: true,
      },
      'POST',
      {},
      controller.signal
    )
  })
}
function reset() {
  const key = preview.value?.preview
  preview.value = undefined
  if (key && nativeOwner()) void api(base, { token: key }, 'DELETE').catch(() => {})
}
function authorize() {
  if (!available.value || !preview.value || !model.value) return
  const id = modelRequestID(model.value)
  const threadId = chat.primary.thread?.id
  const key = preview.value.preview
  const label = target.value
  perform(async () => {
    const result = await api(
      base + '/grant',
      {
        preview: key,
        confirmUse: true,
        model: id,
        threadId,
      },
      'POST',
      {},
      controller.signal
    )
    preview.value = undefined
    if (
      !available.value ||
      !model.value ||
      modelRequestID(model.value) !== id ||
      chat.primary.thread?.id !== threadId ||
      controller.signal.aborted
    )
      return
    chat.clearProjectGrant()
    chat.projectGrant = {
      projectId: project,
      model: id,
      threadId,
      label,
      token: result.token,
      expiresAt: result.expiresAt,
    }
    emit('close')
    chat.focus()
  })
}
onBeforeUnmount(() => {
  controller.abort()
  reset()
})
</script>
<template>
  <Dialog title="本轮项目资料" :width="600" @close="emit('close')">
    <div class="selection">
      <p v-if="!available" class="hint">请先选择并加载一个本机模型，退出对比和深入研究。</p>
      <p v-else>仅供本轮本机模型「{{ target }}」参考，授权在 5 分钟后失效。</p>
      <p class="hint">
        请核实资料来源。本轮保留附件和已选检索，暂停代码工具、联网与
        MCP。不会执行技能中的命令。模型的回答可能引用这些内容并保存到对话。
      </p>
      <div v-if="error" class="failure">{{ error }}</div>
      <template v-if="preview">
        <div v-for="(entry, i) in preview.entries" :key="i">
          <b>{{ entry.name }}</b>
          <pre>{{ entry.text }}</pre>
        </div>
      </template>
      <template v-else>
        <p class="hint" v-if="notice">{{ notice }}</p>
        <label v-for="item in choices" :key="item.id">
          <input type="checkbox" v-model="picked" :value="item.id" :disabled="busy" />
          <span>
            {{ item.name }}
            <small v-if="item.path">{{ item.path }}</small>
          </span>
        </label>
        <p v-if="!choices.length && !busy">暂无可选资料。可在项目中编辑本机记忆，或关联含技能的工作目录。</p>
        <small v-else>已选 {{ picked.length }} / 8 项 · {{ (size / 1024).toFixed(1) }} / 32 KiB</small>
        <button @click="navigate('projects', { project })">管理项目资料</button>
      </template>
    </div>
    <template #footer>
      <template v-if="preview">
        <button :disabled="busy" @click="reset">重新选择</button>
        <button class="primary" :disabled="busy || !available" @click="authorize">仅本轮使用</button>
      </template>
      <button
        v-else
        class="primary"
        :disabled="busy || !available || !picked.length || picked.length > 8 || size > 32768"
        @click="read"
      >
        确认读取并预览
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.selection {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
}
.selection label {
  display: flex;
  align-items: center;
  gap: 10px;
  overflow-wrap: anywhere;
}
.selection small {
  display: block;
  color: var(--muted);
}
.selection button {
  justify-self: start;
}
.selection pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 35vh;
  overflow: auto;
  user-select: text;
  padding: 12px;
  background: var(--surface);
}
</style>
