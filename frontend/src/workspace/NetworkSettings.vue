<script setup lang="ts">
import { label as translateUI } from '../words'
import { engine, navigate, api, copy, confirmAction, notify } from '../api'
import { ref } from 'vue'
import { useLoad, useAction } from './common'
import ClientAccess from './ClientAccess.vue'
import SettingsHead from './SettingsHead.vue'
const address = ref('')
const mcp = ref<{
  enabled: boolean
  url: string
  tools: { name: string; enabled: boolean; full: boolean; description: string }[]
}>()
const descriptions: Record<string, string> = {
  workbench_status: '查看计算队列和可用内存',
  load_model: '加载本机已有模型',
  unload_model: '卸载空闲模型',
  plan_load: '估算加载内存',
  download_model: '下载模型到默认缓存',
  system_one: '结构化决策',
  generate_image: '提交图片生成',
  generate_video: '提交视频生成',
  generate_audio: '生成音频',
  transcribe: '转写音频',
  analyze_audio: '分析音频',
  run_recipe: '运行数据配方',
  get_job: '查询任务',
  datasets: '查看本机数据集',
  start_training: '开始训练',
  list_training_runs: '读取训练记录',
  export_model: '导出模型到工作区',
  list_media: '查看媒体库',
  voices: '列出音色',
  cancel: '取消任务',
  list_models: '列出可访问的模型',
  generate_text: '使用已加载的模型生成文本',
  embed_text: '使用已加载的嵌入模型计算向量',
}
const selected = ref<string[]>([])
const { busy, perform } = useAction()
function publish(enabled: boolean) {
  perform(async () => {
    if (
      enabled &&
      !(await confirmAction(
        '发布后，具有完整权限的密钥可执行所选操作，包括读取工作区数据和启动计算。仅推理密钥仍受模型和工具范围限制。',
        '开放所选 MCP 工具？'
      ))
    )
      return
    await api(
      '/api/settings/mcp-access',
      { enabled, tool_states: Object.fromEntries(selected.value.map((name) => [name, true])) },
      'PUT'
    )
    await reload()
    notify(enabled ? '已更新 MCP 工具' : '已关闭 MCP 服务')
  })
}
const servers = ref<{ display_name: string; is_enabled: boolean }[]>([])
const { error, loading, reload } = useLoad(async () => {
  const [runtime, connections, access] = await Promise.all([
    api('/api/settings/native-runtime'),
    api('/api/mcp/servers/'),
    api('/api/settings/mcp-access'),
  ])
  mcp.value = access
  selected.value = access.enabled
    ? access.tools.filter((t: { enabled: boolean }) => t.enabled).map((t: { name: string }) => t.name)
    : ['list_models']
  address.value = runtime.url || ''
  servers.value = connections
})
</script>
<template>
  <div class="stack">
    <SettingsHead title="网络与工具" :loading="loading" :errors="error ? { 本机: error } : {}" @refresh="reload" />
    <section class="panel stack">
      <div class="between">
        <h2>本机客户端接入</h2>
        <span class="badge">{{ address ? '已开启' : '已关闭' }}</span>
      </div>
      <code v-if="address">{{ address }}</code>
      <p class="hint">兼容接口只监听本机回环地址。客户端使用密钥认证，可调用的操作取决于密钥权限和工具开关。</p>
      <div class="row">
        <button class="secondary" @click="navigate('settings', { tab: 'inference' })">设置端口与开关</button>
        <button class="secondary" @click="navigate('settings', { tab: 'keys' })">管理 API 密钥</button>
      </div>
    </section>
    <ClientAccess />
    <section v-if="mcp" class="panel stack">
      <div class="between">
        <h2>本机 MCP 服务</h2>
        <span class="badge">{{ mcp.enabled ? '已开启' : '已关闭' }}</span>
      </div>
      <p class="hint">
        通过 Streamable HTTP 向其他客户端提供已授权的工具。使用本机 API 的 Bearer 密钥。关闭本机 API
        或退出应用时，MCP 也会关闭。
      </p>
      <p v-if="!mcp.url" class="hint">请先在推理与资源中开启本机 API。</p>
      <div v-if="mcp.enabled" class="between">
        <code>{{ mcp.url }}</code>
        <button class="secondary" @click="copy(mcp.url)">复制地址</button>
      </div>
      <div class="between" v-for="tool in mcp.tools" :key="tool.name">
        <label class="check">
          <input v-model="selected" type="checkbox" :value="tool.name" :disabled="busy || !mcp.url" />
          <span :title="tool.description">{{ translateUI(descriptions[tool.name]) }}</span>
          <small class="badge" v-if="tool.full">完整权限</small>
        </label>
        <code>{{ tool.name }}</code>
      </div>
      <div class="end">
        <button v-if="mcp.enabled" class="secondary" :disabled="busy" @click="publish(false)">
          关闭 MCP 服务
        </button>
        <button class="primary" :disabled="busy || !mcp.url || !selected.length" @click="publish(true)">
          {{ mcp.enabled ? '保存开放范围' : '开启 MCP 服务' }}
        </button>
      </div>
    </section>
    <section class="panel stack">
      <div class="between">
        <h2>对话与任务工具</h2>
        <span class="badge">{{ engine?.config.tools ? '已允许' : '已禁用' }}</span>
      </div>
      <p class="hint">
        本机 MCP
        命令按当前用户权限运行。请只配置可信程序，并在连接器中逐项检查授权。后台任务只使用已明确批准的工具。
      </p>
      <div class="between" v-for="server of servers" :key="server.display_name">
        <b>{{ server.display_name }}</b>
        <span>{{ server.is_enabled ? '已启用' : '已停用' }}</span>
      </div>
      <div class="row">
        <button class="secondary" @click="navigate('connectors')">配置搜索与 MCP</button>
        <button class="secondary" @click="navigate('runtime')">运行环境</button>
      </div>
    </section>
  </div>
</template>
