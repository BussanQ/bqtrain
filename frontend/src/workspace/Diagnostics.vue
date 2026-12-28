<script setup lang="ts">
import { ref } from 'vue'
import { api, desktop, engine } from '../api'
import { browserMode } from '../web'
import { useLoad } from './common'
import SettingsHead from './SettingsHead.vue'
import LogViewer from './LogViewer.vue'
const hardware = ref<{ backend: string; versions: Record<string, string> }>()
const { loading, reload, error } = useLoad(async () => {
  hardware.value = await api('/api/system/hardware')
})
</script>
<template>
  <div class="stack">
    <SettingsHead title="诊断与日志" :errors="error ? { 本机: error } : {}" :loading="loading" @refresh="reload" />
    <section class="panel stack">
      <div class="between">
        <h2>BQTrain</h2>
        <span class="badge tinted">本机 Go 网关</span>
      </div>
      <div class="between" v-for="(v, k) in hardware?.versions" :key="k">
        <span>{{ k }}</span>
        <code>{{ v }}</code>
      </div>
      <div class="between">
        <span>训练设备</span>
        <code>{{ hardware?.backend }}</code>
      </div>
      <div class="stack">
        <b>训练 Python</b>
        <code>{{ engine?.python || '未配置' }}</code>
      </div>
      <div class="stack">
        <b>数据目录</b>
        <code>{{ engine?.home }}</code>
      </div>
      <button v-if="!browserMode" class="secondary" @click="desktop().OpenHome()">打开数据目录</button>
    </section>
    <LogViewer />
  </div>
</template>
<style scoped>
code,
pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  user-select: text;
}
</style>
