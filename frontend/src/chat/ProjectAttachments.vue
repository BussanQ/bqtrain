<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Paperclip, Unlink } from 'lucide-vue-next'
import { api, confirmAction, notify } from '../api'
import { date, useAction, useLoad } from '../workspace/common'
import { newID, type Attachment } from './protocol'
import Dialog from './Dialog.vue'
import type { Chat } from './useChat'
const { chat } = defineProps<{ chat: Chat }>()
const emit = defineEmits<{ close: [] }>()
type Source = {
  message: string
  thread: string
  title: string
  createdAt: number
  slot: number
  id: string
  name: string
  contentType: string
}
const query = ref(''),
  offset = ref(0)
const base = '/api/chat/project-attachments'
const listing = ref<{ files: Source[]; more: boolean }>({ files: [], more: false })
const { perform, busy } = useAction()
const project = chat.projectId
const share = computed(() => chat.settings.projectAttachments ?? chat.options.projectAttachments)
const { error, loading, reload } = useLoad(async () => {
  const params = new URLSearchParams({ q: query.value, offset: String(offset.value), project })
  listing.value = await api(base + '?' + params)
})
watch(query, (_, __, cleanup) => {
  const t = window.setTimeout(() => {
    offset.value = 0
    void reload()
  }, 220)
  cleanup(() => clearTimeout(t))
})
function switchSharing() {
  perform(async () => {
    const value = !share.value
    const lane = chat.primary
    if (lane.thread) await chat.patchThread(lane.thread.id, { settingsPatch: { projectAttachments: value } })
    if (chat.projectId === project && chat.primary === lane) chat.settings.projectAttachments = value
  })
}
function attach(file: Source) {
  perform(async () => {
    const lane = chat.primary
    const { attachment } = await api<{ attachment: Attachment }>(base, { ...file, project })
    if (project !== chat.projectId || chat.primary !== lane || !chat.idle || chat.attachments.length >= 12)
      throw new Error('当前不能添加附件，请检查对话和附件数量。')
    chat.attachments.push({
      ...attachment,
      id: newID(),
      contentType: attachment.contentType || 'application/octet-stream',
    })
    emit('close')
    chat.focus()
  })
}
function unlink(file: Source) {
  perform(async () => {
    if (!(await confirmAction('停止共享“' + file.name + '”？原消息以及已使用此文件的对话不受影响。'))) return
    await api(base, { ...file, project }, 'DELETE')
    if (listing.value.files.length === 1) offset.value = Math.max(0, offset.value - 100)
    await reload()
    notify('已停止共享')
  })
}
function move(delta: number) {
  offset.value = Math.max(0, offset.value + delta)
  void reload()
}
</script>
<template>
  <Dialog title="项目共享附件" @close="emit('close')">
    <div class="stack">
      <label class="row">
        <input type="checkbox" :checked="share" :disabled="busy || !chat.idle" @change="switchSharing" />
        本对话发送的新附件在项目内共享
      </label>
      <p class="hint">仅列出当前项目内已共享的消息附件。点击添加后，文件会随下一条消息发送给所选模型。</p>
      <input type="search" v-model="query" placeholder="搜索文件或来源对话" autofocus />
      <p class="failure" v-if="error">{{ error }}</p>
      <p class="hint" v-else-if="!loading && !listing.files.length">没有找到共享附件</p>
      <div v-for="file in listing.files" :key="file.message + '-' + file.slot" class="row file">
        <button
          type="button"
          class="pick"
          :disabled="busy || loading || !chat.idle || chat.research || chat.attachments.length >= 12"
          @click="attach(file)"
        >
          <Paperclip :size="16" />
          <span class="truncate">
            {{ file.name }}
            <small class="truncate">{{ file.title }} · {{ date(file.createdAt) }}</small>
          </span>
        </button>
        <button type="button" class="icon" title="停止共享" :disabled="busy || loading" @click="unlink(file)">
          <Unlink :size="15" />
        </button>
      </div>
      <div v-if="listing.more || offset" class="between">
        <button :disabled="!offset || loading" @click="move(-100)">上一页</button>
        <button :disabled="!listing.more || loading" @click="move(100)">下一页</button>
      </div>
    </div>
  </Dialog>
</template>
<style scoped>
.stack {
  display: grid;
  gap: 14px;
  grid-template-columns: minmax(0, 1fr);
}
.file {
  display: flex;
  gap: 8px;
}
.pick {
  flex: 1;
  min-width: 0;
  justify-content: flex-start;
  gap: 10px;
  text-align: left;
  padding: 8px;
}
small {
  display: block;
  color: var(--muted);
  margin-top: 5px;
}
</style>
