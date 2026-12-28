<script setup lang="ts">
import { ref } from 'vue'
import { copy, desktop, engine, refreshState, alertError } from '../api'
import { browserMode, remote } from '../web'
const command = String.raw`reg.exe ADD HKLM\SYSTEM\CurrentControlSet\Control\FileSystem /v LongPathsEnabled /t REG_DWORD /d 1 /f`
const waiting = ref(false)
async function apply() {
  waiting.value = true
  try {
    if (!browserMode) await desktop().EnableWindowsLongPaths?.()
    await refreshState()
  } catch (e) {
    alertError(e)
  } finally {
    waiting.value = false
  }
}
</script>
<template>
  <section class="panel stack" v-if="engine?.platform === 'windows' && engine.longPaths && !remote">
    <div class="between">
      <h2>Windows 长路径</h2>
      <button @click="refreshState()" type="button" class="secondary" :disabled="waiting">刷新状态</button>
    </div>
    <p v-if="engine.longPaths === 'enabled'" class="hint">
      长路径已启用。已有进程可能需要重新启动才能使用这一设置。
    </p>
    <p v-else-if="engine.longPaths === 'unsupported'" class="hint">
      当前系统版本不支持长路径策略，请使用较短的工作区路径。
    </p>
    <p v-else-if="engine.longPaths === 'unknown'" class="hint">
      无法读取系统的长路径策略。若安装失败，请使用较短的工作区路径。
    </p>
    <template v-else>
      <p class="hint">
        部分训练库和编译缓存可能超过 Windows 的旧路径限制。启用此系统设置需要管理员权限，也可以改用较短的目录。
      </p>
      <button
        v-if="!browserMode && desktop().EnableWindowsLongPaths"
        type="button"
        :disabled="waiting"
        class="secondary"
        @click="apply"
      >
        {{ waiting ? '等待 Windows 授权…' : '启用 Windows 长路径' }}
      </button>
      <details>
        <summary>查看管理员命令</summary>
        <code>{{ command }}</code>
        <button type="button" class="secondary" @click="copy(command)">复制命令</button>
      </details>
    </template>
  </section>
</template>
<style scoped>
code {
  display: block;
  overflow-wrap: anywhere;
  user-select: text;
  padding: 10px 0;
}
</style>
