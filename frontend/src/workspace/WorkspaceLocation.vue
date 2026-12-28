<script setup lang="ts">
import { onActivated, onMounted, shallowRef } from 'vue'
import { desktop, copy, type DesktopWorkspace } from '../api'
import { browserMode } from '../web'
import { diagnostic } from '../words'
import { useAction } from './common'
const choice = shallowRef<DesktopWorkspace>()
const { busy, perform } = useAction()
function read() {
  if (browserMode || !desktop().WorkspaceLocation) return
  perform(async () => {
    choice.value = await desktop().WorkspaceLocation!()
  })
}
onMounted(read)
onActivated(read)
function choose(reset: boolean) {
  perform(async () => {
    choice.value = await desktop().ChooseWorkspaceLocation!(reset)
  })
}
</script>
<template>
  <section v-if="choice" class="panel stack workspace-choice">
    <div class="between">
      <h2>工作区位置</h2>
      <button class="secondary" :disabled="busy" @click="copy(choice.active)">复制当前路径</button>
    </div>
    <p class="hint">存放配置、训练环境、聊天数据和训练记录。外部项目和单独指定的缓存保持原位置。</p>
    <code>{{ choice.active }}</code>
    <p v-if="choice.warning" class="failure">{{ diagnostic(choice.warning) }}</p>
    <p v-if="choice.managed" class="hint">工作区位置由启动参数或 BQTRAIN_HOME 指定</p>
    <template v-else>
      <div v-if="choice.active !== choice.next" class="stack pending-location">
        <strong>下次正常启动时使用</strong>
        <code>{{ choice.next }}</code>
        <p class="hint" v-if="choice.loginItem">现有登录启动项仍指向原工作区。</p>
      </div>
      <div class="tools">
        <button class="secondary" :disabled="busy" @click="choose(false)">更换工作区位置</button>
        <button :disabled="busy || (!choice.warning && choice.next === choice.default)" @click="choose(true)">
          恢复默认位置
        </button>
      </div>
      <p class="hint">请选择空目录或可信的 BQTrain 工作区。不会移动文件，需完全退出桌面应用后重新打开。</p>
    </template>
  </section>
</template>
<style scoped>
.workspace-choice code {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  user-select: text;
}
.pending-location {
  border-left: 3px solid var(--accent);
  padding: 6px 13px;
}
.workspace-choice .tools {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
}
</style>
