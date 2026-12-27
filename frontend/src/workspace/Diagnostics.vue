<script setup lang="ts">
import { computed, ref } from 'vue'
import { api, desktop, engine, saveText, copy } from '../api'
import { useLoad } from './common'
import SettingsHead from './SettingsHead.vue'
const logs = ref<string[]>([])
const filter = ref('')
const hardware = ref<{ backend: string; versions: Record<string, string> }>()
const { loading, reload, error } = useLoad(async () => {
  const [entries, system] = await Promise.all([desktop().Logs(), api('/api/system/hardware')])
  logs.value = entries
  hardware.value = system
}, 3500)
const shown = computed(() =>
  logs.value.filter((line) => line.toLowerCase().includes(filter.value.trim().toLowerCase())).join('\n')
)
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
      <button class="secondary" @click="desktop().OpenHome()">打开数据目录</button>
    </section>
    <section class="panel stack">
      <div class="between">
        <h2>运行日志</h2>
        <div class="row">
          <button :disabled="!shown" @click="copy(shown)">复制</button>
          <button :disabled="!shown" @click="saveText('bqtrain.log', shown)">导出</button>
        </div>
      </div>
      <p class="hint">日志可能包含本地路径和模型名称，分享前请核对内容。</p>
      <input v-model="filter" type="search" placeholder="筛选日志" />
      <pre class="code">{{ shown || '暂无匹配日志' }}</pre>
    </section>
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
