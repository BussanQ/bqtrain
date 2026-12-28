<script setup lang="ts">
import { computed, ref, watch, onBeforeUnmount } from 'vue'
import { api, confirmAction, download, navigate, route } from '../api'
import { restricted } from '../web'
import { label } from '../words'
import { bytes, useAction } from '../workspace/common'
type Preview = {
  rows: number
  turns: number
  skipped: number
  duplicates: number
  bytes: number
  digest: string
  examples: { messages: { role: string; content: string }[] }[]
}
const props = defineProps<{ ids: string[]; archived: string; period: string }>()
const emit = defineEmits<{ close: [] }>()
const split = ref(false),
  system = ref(false),
  preview = ref<Preview>()
const { perform, busy } = useAction()
const endpoint = computed(
  () =>
    '/api/chat/export?' +
    new URLSearchParams({ scope: 'selected', format: 'training', archived: props.archived, range: props.period })
)
const selection = computed(() => ({ ids: props.ids, include_system: system.value, split_turns: split.value }))
let revision = 0
watch(
  [endpoint, selection],
  () => {
    revision++
    preview.value = undefined
  },
  { flush: 'sync' }
)
onBeforeUnmount(() => {
  revision++
})
function review() {
  perform(async () => {
    const request = revision
    preview.value = undefined
    const value = await api<Preview>(endpoint.value, { ...selection.value, action: 'preview' }, 'POST')
    if (request === revision) preview.value = value
  })
}
function use(target: 'download' | 'train' | 'recipes') {
  perform(async () => {
    const sample = preview.value
    if (!sample?.rows) return
    const request = revision,
      page = route.key
    const store = target !== 'download'
    if (
      !(await confirmAction(
        store
          ? '将所选对话中的训练样本写入当前账户的数据集目录。删除对话不会删除生成的数据集，请检查文本是否包含敏感信息。此操作不会启动训练。'
          : '训练数据可能包含私人信息。请确认已检查样本，并妥善保管下载文件。',
        '确认使用这些对话样本？'
      ))
    )
      return
    if (request !== revision || page !== route.key) return
    const body = {
      ...selection.value,
      action: store ? 'store' : 'download',
      confirmed: true,
      digest: sample.digest,
    }
    if (!store) {
      await download(endpoint.value, 'BQTrain-chats-' + new Date().toISOString().slice(0, 10) + '.jsonl', body)
      return
    }
    const result = await api<{ stored_path: string }>(endpoint.value, body, 'POST')
    if (request !== revision || page !== route.key) return
    emit('close')
    const dataset = result.stored_path
    if (target === 'train') navigate('train', { dataset, mode: 'text' })
    else
      navigate('recipes', {
        dataset,
        title: label('对话训练数据'),
        seed: 'local',
        columns: JSON.stringify(['messages']),
      })
  })
}
</script>
<template>
  <section class="stack corpus">
    <h3>对话训练数据</h3>
    <p class="hint">
      只提取当前分支中已完成的问答，忽略附件、单独的推理过程、工具结果和对话设置。完全相同的样本只保留一份。
    </p>
    <label class="check">
      <input type="checkbox" v-model="split" />
      每轮问答单独生成一条样本
    </label>
    <label class="check">
      <input type="checkbox" v-model="system" />
      包含对话首条显式系统消息
    </label>
    <button :disabled="busy || !ids.length || ids.length > 20000" @click="review">预览训练样本</button>
    <template v-if="preview">
      <div class="tools">
        <b>{{ preview.rows }} 条样本</b>
        <span>{{ preview.turns }} 轮问答</span>
        <span>{{ bytes(preview.bytes) }}</span>
      </div>
      <p class="hint">
        跳过 {{ preview.skipped }} 条没有完整问答的对话，去除 {{ preview.duplicates }} 条重复样本。
      </p>
      <template v-if="preview.rows">
        <p class="hint">
          以下为前三条样本的节选。JSONL 每行仅包含
          <code>messages</code>
          ，每条消息只有
          <code>role</code>
          和
          <code>content</code>
          。
        </p>
        <div class="examples">
          <div class="example" v-for="(row, index) in preview.examples" :key="index">
            <div class="line" v-for="(message, n) in row.messages" :key="n">
              <code>{{ message.role }}</code>
              <span>{{ message.content }}</span>
            </div>
          </div>
        </div>
        <div class="end">
          <button :disabled="busy" @click="use('download')">导出 JSONL</button>
          <template v-if="!restricted">
            <button :disabled="busy" @click="use('recipes')">在配方中打开</button>
            <button class="primary" :disabled="busy" @click="use('train')">加载到训练页</button>
          </template>
        </div>
      </template>
    </template>
  </section>
</template>
<style scoped>
.examples {
  max-height: 26vh;
  overflow: auto;
  display: grid;
  gap: 12px;
}
.example {
  padding: 12px;
  border: 1px solid var(--border);
  border-radius: 8px;
  display: grid;
  gap: 8px;
}
.line {
  display: grid;
  grid-template-columns: 76px minmax(0, 1fr);
  gap: 6px;
  align-items: start;
}
.line span {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
