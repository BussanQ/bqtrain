<script setup lang="ts">
import { ref } from 'vue'
import { api, confirmAction, desktop } from '../api'
import { useLoad, useAction } from './common'
const trusted = ref<{ id: string; name: string; path: string; available: boolean }[]>([])
const { perform, busy } = useAction()
async function folders(method = 'GET', body?: object) {
  trusted.value = (await api('/api/settings/sandbox/trusted', body, method)).folders
}
const { error, loading, reload } = useLoad(() => folders())
function addFolder() {
  void perform(async () => {
    if (
      !(await confirmAction(
        '添加后，当前账户可以在本机对话中选用这个文件夹。自动模式可读取普通文本，并在沙盒里运行该目录的独立脚本。写入仍会逐次询问。请只选择你完全信任的目录。',
        '添加受信任的文件夹？'
      ))
    )
      return
    const lease = await desktop().PickWorkspaceFolder()
    if (lease) await folders('POST', { lease, confirmed: true })
  })
}
function removeFolder(id: string) {
  void perform(async () => {
    if (
      await confirmAction(
        '移除后会撤回该目录的待处理授权并中止正在使用它的工具。文件不会删除。',
        '移除受信任的文件夹？'
      )
    )
      await folders('DELETE', { id })
  })
}
</script>
<template>
  <section class="panel stack trusted">
    <div class="between">
      <h3>受信任的文件夹</h3>
      <button class="secondary" :disabled="busy || loading" @click="addFolder">添加文件夹</button>
    </div>
    <p class="hint">
      仅在本机对话的代码工具里选择后生效。文件夹授权在切换对话或模型时清除。脚本需要独立运行，不能直接访问主机目录或网络。
    </p>
    <div v-if="error" class="failure">
      {{ error }}
      <button @click="reload()">重试</button>
    </div>
    <div class="between" v-for="row in trusted" :key="row.id">
      <div class="folder">
        <code>{{ row.path }}</code>
        <small v-if="!row.available" class="danger">目录不可用，请重新授权。</small>
      </div>
      <button class="secondary" :disabled="busy" @click="removeFolder(row.id)">移除信任</button>
    </div>
    <p class="hint" v-if="!trusted.length && !loading && !error">尚未添加受信任的文件夹。</p>
  </section>
</template>
<style scoped>
.folder {
  min-width: 0;
  overflow-wrap: anywhere;
}
.folder code,
.folder small {
  display: block;
  user-select: text;
}
.trusted button {
  flex: none;
}
</style>
