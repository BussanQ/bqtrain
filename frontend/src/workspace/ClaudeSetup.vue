<script setup lang="ts">
import { ref } from 'vue'
import { api, copy, external } from '../api'
import { errorText } from './common'
defineProps<{ installed?: boolean }>()
const busy = ref(false),
  failure = ref('')
const status = ref<{ installed: boolean; checked: boolean; signed_in: boolean; method: string }>()
async function probe() {
  if (busy.value) return
  busy.value = true
  status.value = undefined
  failure.value = ''
  try {
    status.value = await api('/api/settings/developer', { action: 'check_claude', confirmed: true })
  } catch (e) {
    failure.value = errorText(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <div class="stack">
    <p class="callout">
      请先在终端安装并登录 Claude Code。BQTrain 使用非交互文本模式，不会向它开放工作区文件或命令工具。
    </p>
    <div class="tools">
      <button type="button" @click="external('https://code.claude.com/docs/en/setup')">安装说明</button>
      <button type="button" class="secondary" @click="copy('claude auth login')">复制登录命令</button>
      <button type="button" :disabled="busy" @click="probe">
        {{ busy ? '正在检查…' : '检查 Claude Code 登录状态' }}
      </button>
    </div>
    <small>点击检查会运行本机的 claude auth status。仅显示登录结果和认证方式。</small>
    <p v-if="failure" role="alert" class="failure">{{ failure }}</p>
    <p v-else-if="(status?.installed ?? installed) === false" role="status">
      找不到 Claude Code。安装后请重启 BQTrain 并再次检查。
    </p>
    <p v-else-if="status?.checked" role="status">
      {{ status.signed_in ? '已登录' : '尚未登录' }}
      <span v-if="status.method && status.method !== 'none'">· {{ status.method }}</span>
    </p>
  </div>
</template>
