<script setup lang="ts">
import { computed, ref } from 'vue'
import { Download, FolderOpen, Search } from 'lucide-vue-next'
import { api, download, saveText, navigate } from '../api'
import type { Chat } from './useChat'
import { newID, textOf, type Project } from './protocol'
import { pathID } from './generation'
import { escapeHTML, pdfMarkdown } from './markdown'
import Dialog from './Dialog.vue'
import { trainingHistory } from './history'

const { chat } = defineProps<{ chat: Chat }>()
const emit = defineEmits<{ jump: [id: string, index: number] }>()
const term = ref('')
const busy = ref(false)
const format = ref<'md' | 'json' | 'pdf' | 'sharegpt' | 'openai'>('md')
const all = ref(false)
const active = chat.editorProject
const name = ref(active?.name || '')
const prompt = ref(active?.instructions || '')
const memory = ref(active?.memoryMode || 'default')

const matches = computed(() => {
  const q = term.value.trim().toLocaleLowerCase()
  if (!q) return []
  return chat.turns.flatMap((messages, index) =>
    messages.flatMap((m) => {
      const text = textOf(m).replace(/\s+/g, ' ')
      const pos = text.toLocaleLowerCase().indexOf(q)
      if (pos < 0) return []
      return [
        {
          id: m.id,
          index,
          role: m.role === 'user' ? '你' : chat.lanes[index].model?.name || '助手',
          text: (pos > 25 ? '…' : '') + text.slice(Math.max(0, pos - 25), pos + 125),
        },
      ]
    })
  )
})

async function saveProject() {
  busy.value = true
  try {
    const data = {
      name: name.value.trim(),
      instructions: prompt.value,
      memoryMode: memory.value,
      updatedAt: Date.now(),
    }
    const p = active
      ? await api<Project>('/api/chat/projects/' + pathID(active.id), data, 'PATCH')
      : await api<Project>('/api/chat/projects', { ...data, id: newID(), createdAt: Date.now() })
    await chat.refreshHistory()
    if (!active) chat.fresh(p.id, false)
    chat.close()
  } catch (e) {
    chat.report(e)
  } finally {
    busy.value = false
  }
}
async function exportChat() {
  busy.value = true
  try {
    const title = chat.primary.thread?.title || '对话'
    const name =
      Array.from(title.replace(/[\\/:*?"<>|]/g, '_'))
        .slice(0, 72)
        .join('') +
      '.' +
      (['sharegpt', 'openai'].includes(format.value) ? format.value + '.jsonl' : format.value)
    const groups = chat.lanes.map((l, i) => ({
      thread: l.thread,
      messages: format.value === 'json' && all.value ? l.messages : chat.turns[i],
    }))
    if (format.value === 'openai' || format.value === 'sharegpt') {
      await saveText(
        name,
        trainingHistory(
          groups.map((g) => g.messages),
          format.value === 'sharegpt'
        )
      )
    } else if (format.value === 'json') {
      await saveText(
        name,
        JSON.stringify(
          {
            version: 1,
            exportedAt: new Date().toISOString(),
            threads: groups.map((g) => g.thread),
            messages: groups.flatMap((g) => g.messages),
          },
          null,
          2
        )
      )
    } else if (format.value === 'md') {
      const md = groups
        .map((g, i) => {
          const model = chat.lanes[i].model?.name || '助手'
          return (
            '## ' +
            model +
            '\n\n' +
            g.messages
              .map(
                (m) =>
                  '### ' +
                  (m.role === 'user' ? '你' : model) +
                  '\n\n' +
                  [textOf(m), ...(m.attachments || []).map((a) => '> 附件 · ' + a.name)]
                    .filter(Boolean)
                    .join('\n\n')
              )
              .join('\n\n')
          )
        })
        .join('\n\n---\n\n')
      await saveText(name, '# ' + title + '\n\n' + md)
    } else {
      const html = groups
        .map((g, i) =>
          g.messages
            .map((m) => {
              const role = m.role === 'user' ? '你' : chat.lanes[i].model?.name || '助手'
              return (
                '<h3>' +
                escapeHTML(role) +
                '</h3>' +
                pdfMarkdown(textOf(m)) +
                (m.attachments || []).map((a) => '<p>附件 · ' + escapeHTML(a.name) + '</p>').join('')
              )
            })
            .join('')
        )
        .join('<hr>')
      await download('/api/chat-export/pdf', name, {
        title,
        html,
        model: chat.lanes
          .map((l) => l.model?.name)
          .filter(Boolean)
          .join(' / '),
      })
    }
  } catch (e) {
    chat.report(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <Dialog v-if="chat.panel === 'search'" title="在对话内查找" @close="chat.close">
    <div class="row">
      <Search :size="16" />
      <input
        v-model="term"
        autofocus
        type="search"
        placeholder="输入关键字"
        @keydown.enter.prevent="matches.length && emit('jump', matches[0].id, matches[0].index)"
      />
    </div>
    <p v-if="term" class="summary muted">{{ matches.length }} 条相关消息</p>
    <button v-for="r in matches" :key="r.id" class="match" @click="emit('jump', r.id, r.index)">
      <b>{{ r.role }}</b>
      <span>{{ r.text }}</span>
    </button>
  </Dialog>
  <Dialog v-if="chat.panel === 'export'" title="导出对话" @close="chat.close">
    <div class="stack">
      <p class="truncate">{{ chat.primary.thread?.title }}</p>
      <select v-model="format" aria-label="文件格式">
        <option value="md">Markdown 文本 (.md)</option>
        <option value="json">JSON 数据 (.json)</option>
        <option value="pdf">PDF 文档 (.pdf)</option>
        <option value="openai">OpenAI messages (.jsonl)</option>
        <option value="sharegpt">ShareGPT conversations (.jsonl)</option>
      </select>
      <label v-if="format === 'json'" class="row">
        <input v-model="all" type="checkbox" />
        包含所有消息分支
      </label>
      <small class="muted">
        {{
          format === 'json'
            ? '包含消息内容、系统提示词、工具记录及附件数据，请注意隐私。'
            : ['sharegpt', 'openai'].includes(format)
              ? '按对话分行，仅导出当前分支的文本消息，适用于训练数据整理。'
              : '仅导出当前分支中的消息正文和附件名。'
        }}
      </small>
    </div>
    <template #footer>
      <button class="primary" :disabled="busy || chat.busy" @click="exportChat">
        <Download :size="15" />
        导出
      </button>
    </template>
  </Dialog>
  <Dialog v-if="chat.panel === 'project'" :title="active ? '编辑项目' : '创建项目'" @close="chat.close">
    <form id="chat-project" class="stack" @submit.prevent="saveProject">
      <label>
        项目名称
        <input v-model="name" autofocus required maxlength="200" placeholder="为相关对话创建一个项目" />
      </label>
      <label>
        项目指令
        <textarea v-model="prompt" rows="6" placeholder="该项目内的每轮对话都会使用这些指令。"></textarea>
      </label>
      <label>
        记忆范围
        <select v-model="memory">
          <option value="default">默认</option>
          <option value="project_only">仅项目内</option>
          <option value="off">关闭</option>
        </select>
      </label>
    </form>
    <template #footer>
      <button
        v-if="active"
        @click="
          () => {
            const id = active?.id
            chat.close()
            if (id) navigate('projects', { project: id })
          }
        "
      >
        <FolderOpen :size="15" />
        进入项目
      </button>
      <button class="primary" form="chat-project" :disabled="busy || !name.trim()">
        {{ active ? '保存' : '创建并开始对话' }}
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.summary {
  font-size: 12px;
  margin: 15px 0 7px;
}
.match {
  width: 100%;
  display: grid;
  justify-content: stretch;
  white-space: normal;
  text-align: left;
  overflow-wrap: anywhere;
  font-size: 13px;
  padding: 10px;
  line-height: 1.6;
}
.match b {
  color: var(--accent);
  font-size: 12px;
}
form label {
  display: grid;
  gap: 7px;
  font-size: 13px;
}
</style>
