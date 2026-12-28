<script setup lang="ts">
import { formattedDate } from '../formatting.ts'
import { ref } from 'vue'
import { api, copy, navigate, confirmAction, saveText } from '../api'
import { audioPath } from '../chat/audio'
import { useAction, useLoad } from './common'
import { Copy, Trash2 } from 'lucide-vue-next'

type Entry = {
  id: string
  text: string
  created: number
  engine: 'local' | 'browser' | 'custom'
  title?: string
  thread?: string
}
const endpoint = audioPath + '/dictation'
const items = ref<Entry[]>([])
const query = ref('')
const offset = ref(0)
const more = ref(false)
const order = ref('newest')
const { busy, perform } = useAction()
const { loading, error, reload } = useLoad(async () => {
  const search = new URLSearchParams({ q: query.value, order: order.value, offset: String(offset.value) })
  const data = await api<{ items: Entry[]; more: boolean }>(endpoint + '?' + search)
  items.value = data.items || []
  more.value = data.more
})
function search(start = 0) {
  offset.value = start
  void reload()
}
function remove(entry?: Entry, linked = false) {
  void perform(async () => {
    const question = !entry
      ? '清空全部听写文本？已有对话将保留。'
      : linked
        ? '同时删除这条记录和完整对话「' + (entry.title || '未命名对话') + '」？此操作无法撤销。'
        : '移除这条听写记录？'
    if (!(await confirmAction(question))) return
    await api(endpoint, {
      action: entry ? 'delete' : 'clear',
      id: entry?.id,
      thread: entry?.thread,
      delete_thread: linked,
      confirmed: true,
    })
    if (!entry) {
      query.value = ''
      offset.value = 0
    } else if (items.value.length === 1 && offset.value > 0) offset.value -= 30
    await reload()
  })
}
</script>
<template>
  <section class="stack panel">
    <div class="between">
      <h2>听写记录</h2>
      <button :disabled="busy || loading || (!items.length && !query)" @click="remove()">清空记录</button>
    </div>
    <p class="hint">仅保存转写后的文字。关闭记忆会停止新增记录，清空记录会保留关联对话。</p>
    <form class="row" @submit.prevent="search()">
      <input class="fill" type="search" v-model.trim="query" placeholder="搜索听写记录" @search="search()" />
      <select aria-label="听写记录排序" v-model="order" @change="search()">
        <option value="newest">最新在前</option>
        <option value="oldest">最早在前</option>
        <option value="alpha">按文本</option>
      </select>
      <button class="secondary" :disabled="busy || loading">搜索</button>
    </form>
    <p class="failure" v-if="error">{{ error }}</p>
    <p class="hint" v-else-if="!items.length">{{ loading ? '正在读取…' : query ? '无匹配结果' : '暂无记录' }}</p>
    <div class="history" v-for="entry of items" :key="entry.id">
      <div class="between">
        <small>
          {{ formattedDate(entry.created) }} ·
          {{ { browser: '浏览器', local: '本地模型', custom: '提供商' }[entry.engine] }}
        </small>
        <div class="row">
          <button title="复制听写文本" class="icon" @click="copy(entry.text)"><Copy :size="15" /></button>
          <button @click="perform(() => saveText('听写-' + entry.id + '.txt', entry.text))">导出</button>
          <button title="移除听写记录" class="icon" :disabled="busy || loading" @click="remove(entry)">
            <Trash2 :size="15" />
          </button>
        </div>
      </div>
      <p>{{ entry.text }}</p>
      <div class="tools">
        <button @click="navigate('chat', { new: '1', prompt: entry.text })">用作草稿</button>
        <button class="truncate" v-if="entry.thread" @click="navigate('chat', { thread: entry.thread })">
          打开对话 · {{ entry.title || '未命名' }}
        </button>
        <button v-if="entry.thread" :disabled="busy || loading" @click="remove(entry, true)">连同对话删除</button>
      </div>
    </div>
    <div class="row" v-if="offset || more">
      <button :disabled="!offset || loading" @click="search(offset - 30)">上一页</button>
      <span>{{ offset / 30 + 1 }}</span>
      <button :disabled="!more || loading" @click="search(offset + 30)">下一页</button>
    </div>
  </section>
</template>
<style scoped>
.history {
  border-top: 1px solid var(--border);
  padding-top: 12px;
}
.history p {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 12em;
  overflow: auto;
  user-select: text;
  margin: 6px 0 10px;
  line-height: 1.6;
}
.history small {
  color: var(--muted);
}
select {
  max-width: 128px;
}
.truncate {
  max-width: 50%;
}
</style>
