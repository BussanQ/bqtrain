<script setup lang="ts">
import { computed, ref } from 'vue'
import { api, canManageHost, confirmAction, navigate, notify } from '../api'
import { chatPreferences } from '../chat/conversation'
import type { Thread } from '../chat/protocol'
import { useAction, useLoad } from './common'
import { label } from '../words'
const { busy, perform } = useAction()
const entries = ref<Thread[]>([])
const ask = ref(true),
  removeFiles = ref(false)
const saved = ref({ ask: true, files: false })
const { error, loading, reload } = useLoad(async () => {
  const [{ threads }, { settings }] = await Promise.all([api('/api/chat/threads'), api('/api/chat/settings')])
  entries.value = threads
  if (changed.value) return
  const prefs = chatPreferences(settings)
  ask.value = prefs.confirmBeforeDeleting
  removeFiles.value = canManageHost() && prefs.alwaysDeleteFiles
  saved.value = { ask: ask.value, files: removeFiles.value }
})
defineExpose({ reload })
const count = computed(() => entries.value.filter((t) => t.modelType !== 'model2').length)
const archived = computed(() => entries.value.filter((t) => t.modelType !== 'model2' && t.archived).length)
const changed = computed(() => saved.value.ask !== ask.value || saved.value.files !== removeFiles.value)
function save() {
  perform(async () => {
    if (
      ((!ask.value && saved.value.ask) || (removeFiles.value && !saved.value.files)) &&
      !(await confirmAction(
        '这些选项会影响以后从历史记录删除的对话。删除沙盒文件无法撤销。项目工作区中的文件会保留。',
        '保存删除偏好？'
      ))
    )
      return
    await api(
      '/api/chat/settings',
      { confirmBeforeDeleting: ask.value, alwaysDeleteFiles: removeFiles.value },
      'PUT'
    )
    saved.value = { ask: ask.value, files: removeFiles.value }
    notify('删除偏好已保存')
  })
}
function change(action: 'archive' | 'restore' | 'delete', files = false) {
  perform(async () => {
    const rows = entries.value.filter((t) => action === 'delete' || !!t.archived === (action === 'restore'))
    const total = rows.filter((t) => t.modelType !== 'model2').length
    if (!total) return
    if (rows.some((t) => t.pending)) throw new Error('请先停止当前回复并处理队列中的消息。')
    const title =
      action === 'delete'
        ? files
          ? label('删除所有对话和沙盒文件？')
          : label('仅删除所有对话？')
        : action === 'archive'
          ? label('归档全部对话？')
          : label('恢复全部归档对话？')
    const message =
      action !== 'delete'
        ? label('可以稍后更改归档状态。')
        : files
          ? label('将永久删除对话、消息和这些对话自己的沙盒目录。项目工作区中的文件会保留。此操作无法撤销。')
          : label('将永久删除对话和消息，保留沙盒及项目工作区文件。此操作无法撤销。')
    if (!(await confirmAction(message, title + ' (' + total + ')'))) return
    const result = await api(
      '/api/chat/threads',
      {
        action,
        ids: rows.map((t) => t.id),
        confirmed: action === 'delete',
        delete_sandbox: files,
        confirm_sandbox: files,
      },
      'PATCH'
    )
    if (result.cleanup_failed) notify('对话已删除，部分沙盒文件未能清理。', 'error')
    else notify('对话记录已更新')
    await reload()
  })
}
</script>
<template>
  <section class="panel stack chat-data">
    <div class="between">
      <h2>归档与文件</h2>
      <button :disabled="busy || loading" @click="reload()">刷新</button>
    </div>
    <p v-if="error" class="failure">{{ error }}</p>
    <div class="tools">
      <button @click="navigate('chat', { history: '1', archived: '1' })">已归档对话 ({{ archived }})</button>
      <template v-if="canManageHost()">
        <button @click="navigate('media', { type: 'image', archived: '1' })">已归档图片</button>
        <button @click="navigate('media', { type: 'video', archived: '1' })">已归档视频</button>
        <button @click="navigate('media', { type: 'audio', archived: '1' })">已归档音频</button>
      </template>
      <button @click="navigate('library', { scope: 'uploaded' })">已上传文件</button>
    </div>
    <div class="tools">
      <button :disabled="busy || loading || changed || count === archived" @click="change('archive')">
        归档全部对话
      </button>
      <button :disabled="busy || loading || changed || !archived" @click="change('restore')">
        恢复全部归档对话
      </button>
    </div>
    <h3>删除偏好</h3>
    <label class="check">
      <input type="checkbox" v-model="ask" />
      删除单条对话前询问
    </label>
    <label class="check" v-if="canManageHost()">
      <input type="checkbox" v-model="removeFiles" />
      从历史记录删除对话时，同时删除它的沙盒文件
    </label>
    <p class="hint">对话写入项目工作区的文件会保留。批量删除始终需要确认。</p>
    <div class="end">
      <button class="primary" :disabled="busy || loading || !changed" @click="save">保存删除偏好</button>
    </div>
    <details>
      <summary>清除所有对话 ({{ count }})</summary>
      <div class="tools">
        <button class="danger" :disabled="busy || loading || !count || changed" @click="change('delete')">
          仅删除对话
        </button>
        <button
          v-if="canManageHost()"
          class="danger"
          :disabled="busy || loading || !count || changed"
          @click="change('delete', true)"
        >
          删除对话和沙盒文件
        </button>
      </div>
    </details>
  </section>
</template>
