<script setup lang="ts">
import { ref } from 'vue'
import { download, navigate } from '../api'
import { useAction } from './common'
import Sheet from './Sheet.vue'
const props = defineProps<{ project?: string; thread?: string }>()
const open = ref(false),
  scope = ref(props.thread ? 'thread' : props.project ? 'project' : 'projects'),
  format = ref('json'),
  archive = ref('all')
const { busy, perform } = useAction()
function save() {
  perform(async () => {
    const q = new URLSearchParams({
      id: props.thread || props.project || '',
      scope: scope.value,
      format: format.value,
      archived: archive.value,
    })
    await download(
      '/api/chat/export?' + q,
      'BQTrain-对话-' + new Date().toISOString().slice(0, 10) + '.' + format.value
    )
    open.value = false
  })
}
</script>
<template>
  <button @click="open = true" :class="thread ? '' : 'secondary'" :title="thread ? '导出对话' : '导入与导出'">
    {{ thread ? '导出' : '导入与导出' }}
  </button>
  <Sheet v-if="open" title="项目与对话" :busy="busy" @close="open = false">
    <div class="stack">
      <label>
        范围
        <select v-model="scope">
          <option v-if="thread" value="thread">当前对话</option>
          <option v-else-if="project" value="project">当前项目</option>
          <option value="projects">所有项目</option>
          <option value="all">所有项目与未归类对话</option>
        </select>
      </label>
      <label>
        状态
        <select v-model="archive">
          <option value="all">包括归档</option>
          <option value="false">未归档</option>
          <option value="true">仅归档</option>
        </select>
      </label>
      <label>
        保存方式
        <select v-model="format">
          <option value="json">合并为一个 JSON 文件</option>
          <option value="zip">每个对话一个 JSON，打包为 ZIP</option>
        </select>
      </label>
      <p class="hint">
        包含各分支消息、内嵌附件及项目指令，可能含有敏感数据。外部原始文件和连接凭据不随对话导出。
      </p>
      <button
        v-if="!thread"
        class="secondary"
        @click="
          () => {
            open = false
            navigate('chat', { import: '1' })
          }
        "
      >
        导入对话备份
      </button>
    </div>
    <template #footer>
      <button @click="open = false">取消</button>
      <button class="primary" @click="save" :disabled="busy">导出</button>
    </template>
  </Sheet>
</template>
