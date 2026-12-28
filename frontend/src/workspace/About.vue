<script setup lang="ts">
import { computed, ref } from 'vue'
import { api, confirmAction, copy, desktop, external, navigate, refreshState, canManageHost } from '../api'
import { browserMode, remote } from '../web'
import { locale } from '../language'
import { bytes, useAction, useLoad } from './common'
import Sheet from './Sheet.vue'
import { pdfMarkdown } from '../chat/markdown'
import guideZh from '../help/zh-CN.md?raw'
import guideEn from '../help/en.md?raw'
type Build = {
  version: string
  go: string
  os: string
  arch: string
  revision?: string
  modified: boolean
  built?: string
}
type Version = { name: string; version: string; id: string }
type About = {
  build: Build
  repository: string
  license: string
  backend: string
  cpu_count: number
  ram_bytes?: number
  unified: boolean
  devices: { name: string; vram_gb?: number }[]
  packages?: Record<string, string>
  training?: boolean
  training_backend?: string
  llama?: { available: boolean; version: string; source: string }
  installed?: Version[]
}
import ApplicationUpdates from './ApplicationUpdates.vue'
const report = ref<About>()
const guide = ref(false),
  stopped = ref(false),
  stopAvailable = ref(false)
const { busy, perform } = useAction()
const endpoint = '/api/settings/about'
const local = computed(() => canManageHost() && !remote.value)
const { loading, error, reload } = useLoad(async () => {
  report.value = await api<About>(endpoint)
  if (local.value && browserMode) stopAvailable.value = !!(await api('/api/capabilities')).shutdown
})
const guideText = computed(() => pdfMarkdown(locale.value === 'en' ? guideEn : guideZh))
const versions = computed(() => {
  const data = report.value
  if (!data) return []
  const out = [
    ['BQTrain', data.build.version],
    ['Go', data.build.go],
    ['OS', data.build.os + ' · ' + data.build.arch],
  ]
  if (data.llama?.available) out.push(['llama.cpp', data.llama.version || data.llama.source])
  for (const item of data.installed || []) out.push([item.name, item.version])
  out.push(...Object.entries(data.packages || {}))
  return out
})
function open(url: string) {
  perform(() => external(url))
}
function stop() {
  perform(async () => {
    if (
      !(await confirmAction(
        '停止服务会断开当前连接，并中断正在进行的训练、导出、推理和下载。请先保存工作。',
        '停止 BQTrain 服务？'
      ))
    )
      return
    if (browserMode) {
      try {
        await api('/api/access/shutdown', { confirmed: true }, 'POST')
      } catch (e) {
        if (!(e instanceof Error && 'status' in e && e.status === 409)) throw e
        if (
          !(await confirmAction('本机还有运行中的任务，强制停止会丢失未保存的进度。', '仍要中断任务并停止服务？'))
        )
          return
        await api('/api/access/shutdown', { confirmed: true, interrupt_tasks: true }, 'POST')
      }
      stopped.value = true
    } else {
      await desktop().Stop()
      await refreshState()
      navigate('runtime')
    }
  })
}
</script>
<template>
  <div class="stack about-workspace">
    <section class="panel stack" v-if="stopped">
      <h2>服务已停止</h2>
      <p>请在主机上重新启动 bqtraind 后刷新本页。</p>
    </section>
    <template v-else>
      <section class="panel stack">
        <div class="between">
          <h2>关于 BQTrain</h2>
          <button :disabled="busy || loading" @click="reload()">刷新</button>
        </div>
        <p class="failure" v-if="error">{{ error }}</p>
        <div class="tools">
          <button class="primary" @click="guide = true">离线使用指南</button>
          <button @click="navigate('settings', { tab: 'general', setup: '1' })">重新进行首次设置</button>
          <button v-if="report" @click="open(report.repository + '/tree/HEAD/docs')">项目文档</button>
          <button v-if="report" @click="open(report.repository + '/issues/new')">反馈问题</button>
        </div>
        <template v-if="report">
          <p>
            {{ browserMode ? '网页工作台' : '桌面应用' }} · {{ report.license }} ·
            {{ report.build.revision || report.build.version }} {{ report.build.modified ? '· 本地构建' : '' }}
          </p>
          <div class="versions">
            <div v-for="[key, value] in versions" :key="key" class="between">
              <span>{{ key }}</span>
              <code>{{ value }}</code>
            </div>
          </div>
          <div class="tools">
            <button @click="copy(versions.map((v) => v.join(' ')).join('\n'))">复制版本信息</button>
            <button v-if="local" @click="navigate('settings', { tab: 'diagnostics' })">查看诊断</button>
          </div>
        </template>
      </section>
      <section class="panel stack" v-if="report">
        <h2>硬件与计算环境</h2>
        <div class="tools">
          <span>CPU · {{ report.cpu_count }}</span>
          <span>{{ report.unified ? '统一内存' : '系统内存' }} · {{ bytes(report.ram_bytes) }}</span>
          <b class="badge">{{ report.backend.toUpperCase() }}</b>
        </div>
        <div v-for="gpu in report.devices" class="between">
          <b>{{ gpu.name }}</b>
          <span v-if="gpu.vram_gb">{{ gpu.vram_gb }} GiB</span>
        </div>
        <template v-if="local">
          <p class="hint">
            {{ report.training ? '已配置训练环境' : '尚未配置训练环境' }}
            {{ report.training_backend?.toUpperCase() }}
          </p>
          <div class="tools">
            <button @click="navigate('runtime', { section: 'install' })">安装或修复训练环境</button>
            <button @click="navigate('models', { tab: 'engines' })">管理推理引擎</button>
          </div>
        </template>
      </section>
      <ApplicationUpdates v-if="report" :repository="report.repository" :local="local" />
      <section v-if="local && (!browserMode || stopAvailable)" class="panel between">
        <h2>服务管理</h2>
        <button class="danger" :disabled="busy" @click="stop">停止 BQTrain 服务</button>
      </section>
    </template>
    <Sheet v-if="guide" title="离线使用指南" :width="760" @close="guide = false">
      <article class="guide" v-html="guideText" />
    </Sheet>
  </div>
</template>
<style scoped>
.versions {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(235px, 100%), 1fr));
  gap: 8px 24px;
}
.versions > div {
  min-width: 0;
  padding: 7px 0;
  border-bottom: 1px solid var(--border);
}
.versions code {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  user-select: text;
}
.guide {
  font-size: 14px;
  line-height: 1.75;
  user-select: text;
  overflow-wrap: anywhere;
}
.guide :deep(h2) {
  margin-top: 1.4em;
}
.guide :deep(code) {
  background: var(--soft);
  padding: 2px 5px;
}
</style>
