<script setup lang="ts">
import { computed, ref } from 'vue'
import { Paperclip, Star } from 'lucide-vue-next'
import { api, blob, navigate } from '../api'
import { bytes, date, useAction, useLoad } from '../workspace/common'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'
const { chat } = defineProps<{ chat: Chat }>()
const emit = defineEmits<{ close: [] }>()
type Entry = {
  id: string
  fileName: string
  name: string
  sizeBytes: number
  contentType?: string
  folderId?: string
  favorite?: boolean
  updatedAt: number
}
const entries = ref<Entry[]>([]),
  folders = ref<{ id: string; name: string }[]>([])
const search = ref(''),
  folder = ref(''),
  favorite = ref(false)
const { busy, perform } = useAction()
const { error, loading } = useLoad(async () => {
  const result = await api('/api/library')
  entries.value = result.items || []
  folders.value = result.folders || []
})
const matches = computed(() =>
  entries.value.filter(
    (item) =>
      (!favorite.value || item.favorite) &&
      (!folder.value || item.folderId === folder.value) &&
      [item.name, item.fileName, item.contentType]
        .join(' ')
        .toLowerCase()
        .includes(search.value.trim().toLowerCase())
  )
)
const limit = (item: Entry) => (item.contentType?.startsWith('video/') ? 64 : 24) * 1024 * 1024
function choose(item: Entry) {
  perform(async () => {
    const lane = chat.primary
    const data = await blob('/api/library/items/download?id=' + encodeURIComponent(item.id))
    if (data.size > limit(item) || (item.sizeBytes > 0 && data.size !== item.sizeBytes))
      throw new Error('文件大小发生变化或超过附件限制。')
    if (chat.primary !== lane || chat.research || chat.attachments.length >= 12)
      throw new Error('当前对话已切换或无法添加附件。')
    const n = chat.attachments.length
    await chat.attach([
      new File([data], item.fileName || item.name, {
        type: item.contentType || data.type || 'application/octet-stream',
      }),
    ])
    if (chat.attachments.length > n) emit('close')
  })
}
</script>
<template>
  <Dialog title="从资料库添加" :width="615" @close="!busy && emit('close')">
    <div class="tools">
      <input type="search" class="fill" v-model="search" placeholder="搜索资料库文件" autofocus />
      <select v-model="folder" aria-label="资料库文件夹">
        <option value="">全部文件夹</option>
        <option v-for="item in folders" :key="item.id" :value="item.id">{{ item.name }}</option>
      </select>
      <button type="button" title="只看收藏" :aria-pressed="favorite" class="icon" @click="favorite = !favorite">
        <Star :size="16" :fill="favorite ? 'currentColor' : 'none'" />
      </button>
    </div>
    <p v-if="error" class="failure">{{ error }}</p>
    <p v-else-if="loading" class="hint">正在读取资料库…</p>
    <p v-else-if="!matches.length" class="hint">没有符合条件的文件</p>
    <div class="files">
      <button
        v-for="item in matches"
        :key="item.id"
        :disabled="busy || item.sizeBytes > limit(item) || chat.attachments.length >= 12"
        @click="choose(item)"
      >
        <Paperclip :size="16" />
        <span class="fill truncate">
          {{ item.name || item.fileName }}
          <small class="truncate">{{ item.fileName }} · {{ date(item.updatedAt) }}</small>
        </span>
        <small>{{ bytes(item.sizeBytes) }} {{ item.sizeBytes > limit(item) ? '超过附件上限' : '' }}</small>
      </button>
    </div>
    <template #footer>
      <button
        class="secondary"
        :disabled="busy"
        @click="
          () => {
            emit('close')
            navigate('library')
          }
        "
      >
        管理资料库
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.tools,
.files button {
  display: flex;
  align-items: center;
  gap: 10px;
}
.tools {
  margin-bottom: 12px;
}
.fill {
  flex: 1;
  min-width: 0;
}
.tools select {
  max-width: 40%;
}
.files button {
  width: 100%;
  justify-content: flex-start;
  text-align: left;
  padding: 10px;
  min-width: 0;
}
small {
  display: block;
  color: var(--muted);
  font-size: 11px;
  line-height: 1.7;
}
</style>
