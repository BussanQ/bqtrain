<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref, watch, onBeforeUnmount, onDeactivated } from 'vue'
import { Box, X, Copy, Focus, Minus, Plus, Maximize2, Minimize2 } from 'lucide-vue-next'
import { api, alertError, confirmAction, copy, download, navigate } from '../api'
import { esc, errorText } from './common'
import type { Chat, Mcp } from '../chat/useChat'

const props = defineProps<{ chat?: Chat; servers: Mcp[] }>()
const emit = defineEmits<{ close: [] }>()
const current = ref('')
const state = ref<any>()
const image = ref('')
const problem = ref('')
const loading = ref(false)
const pan = ref(false)
const large = ref(false)
const eligible = computed(() =>
  props.servers.filter(
    (s) =>
      s.is_enabled &&
      s.builtin_id &&
      s.builtin_id !== 'figma' &&
      (!props.chat?.project?.mcpServerIds || props.chat.project.mcpServerIds.includes(s.id))
  )
)
const server = computed(() => eligible.value.find((item) => item.id === current.value) || eligible.value[0])
const toolsEnabled = computed(
  () =>
    props.chat?.settings.toolsEnabled &&
    props.chat.settings.mcpEnabledForChat &&
    props.chat.settings.mcpChatServerIds.includes(server.value?.id || '')
)
const base = computed(() => '/api/mcp/servers/builtins/' + esc(server.value?.builtin_id || ''))
const instructions: Record<string, string> = {
  blender: '在 Blender 安装并启用下载的 ZIP，在 3D 视图侧栏的 BQTrain 中粘贴配对码。',
  godot: '解压至项目根目录，在项目设置中启用 BQTrain 插件，打开底部面板进行配对。',
  unity: '将扩展解压到项目根目录，在 Window → BQTrain 窗口粘贴配对码。',
  unreal:
    '启用 Python Editor Script Plugin，将扩展解压到项目根目录。在 Python 控制台输入 import bqtrain_editor as bq 并执行 bq.connect("配对码")。',
  roblox: '将解压后的 Lua 文件放入本地插件目录。打开 BQTrain 面板配对，按需同意视口截图和本机网络权限。',
}
let seq = 0,
  timer = 0,
  path = ''
function stop() {
  seq++
  clearTimeout(timer)
  if (path) void api(path, undefined, 'DELETE').catch(() => {})
  path = ''
  state.value = undefined
  loading.value = false
  image.value = ''
  problem.value = ''
  large.value = false
}
function close() {
  stop()
  emit('close')
}
onBeforeUnmount(stop)
onDeactivated(close)
watch(
  () => [server.value?.id, server.value?.updated_at],
  () => {
    if (state.value) stop()
  }
)
watch(
  () => props.chat?.primary.thread?.id,
  () => {
    if (state.value) close()
  }
)
async function start() {
  const item = server.value
  if (!item || loading.value) return
  if (
    !(await confirmAction(
      '配对后，此窗口可查看并操作 ' +
        item.display_name +
        ' 的三维视口。场景工具会单独确认。新配对会关闭该编辑器之前的预览。请只将配对码填入可信扩展。',
      '打开编辑器预览？'
    ))
  )
    return
  stop()
  const ticket = seq
  loading.value = true
  try {
    const thread = props.chat ? await props.chat.documentThread('编辑器预览') : undefined
    if (ticket !== seq || (props.chat && !thread) || server.value !== item) return
    const endpoint = base.value + '/preview'
    const session = await api(endpoint, {
      confirmed: true,
      if_updated_at: item.updated_at,
      thread_id: thread?.id,
      project_id: thread?.projectId,
    })
    const url = endpoint + '/' + esc(session.id)
    if (ticket !== seq) {
      void api(url, undefined, 'DELETE').catch(() => {})
      return
    }
    path = url
    state.value = session
    void poll(ticket)
  } catch (e) {
    if (ticket === seq) problem.value = errorText(e)
  } finally {
    if (ticket === seq) loading.value = false
  }
}
async function poll(ticket: number) {
  try {
    const data = await api(path + '?after=' + (state.value?.serial || 0))
    if (ticket !== seq) return
    if (data.frame) image.value = data.frame
    if (!data.connected) image.value = ''
    state.value = data
    timer = window.setTimeout(() => poll(ticket), !document.hidden && data.connected ? 320 : 960)
  } catch (e) {
    if (ticket === seq) {
      stop()
      problem.value = errorText(e)
    }
  }
}
function enable() {
  if (!props.chat || !server.value) return
  const s = props.chat.settings
  if (!s.mcpChatServerIds.includes(server.value.id)) s.mcpChatServerIds.push(server.value.id)
  s.mcpEnabledForChat = true
  s.toolsEnabled = true
}
let moving = false
async function gesture(kind: string, dx = 0, dy = 0) {
  if (moving || !state.value?.connected || !path) return
  moving = true
  const clamp = (n: number) => Math.max(-2, Math.min(2, n))
  try {
    await api(path, { gesture: kind, dx: clamp(dx), dy: clamp(dy) })
  } catch (e) {
    alertError(e)
  } finally {
    moving = false
  }
}
let point: [number, number] | undefined
function down(e: PointerEvent) {
  const target = e.currentTarget as HTMLImageElement
  target.setPointerCapture(e.pointerId)
  point = [e.clientX, e.clientY]
}
function move(e: PointerEvent) {
  if (!point || moving) return
  const el = e.currentTarget as HTMLImageElement
  const dx = (e.clientX - point[0]) / el.width,
    dy = (e.clientY - point[1]) / el.height
  if (Math.abs(dx) + Math.abs(dy) < 0.02) return
  point = [e.clientX, e.clientY]
  void gesture(pan.value || e.shiftKey ? 'pan' : 'orbit', dx, dy)
}
function downloadPlugin() {
  download(base.value + '/adapter.zip', 'BQTrain-' + server.value?.builtin_id + '.zip').catch(alertError)
}
</script>
<template>
  <section class="editor-preview" :class="{ large }">
    <div class="toolbar row">
      <Box :size="16" />
      <b>编辑器预览</b>
      <select
        v-if="server"
        aria-label="编辑器"
        :value="server.id"
        :disabled="loading || !!state"
        @change="current = ($event.target as HTMLSelectElement).value"
      >
        <option v-for="item in eligible" :key="item.id" :value="item.id">{{ item.display_name }}</option>
      </select>
      <button v-if="server && !state" class="primary" :disabled="loading" @click="start">
        {{ loading ? '正在连接' : '生成配对码' }}
      </button>
      <button v-if="server" @click="downloadPlugin">下载扩展</button>
      <template v-if="state">
        <span class="badge">{{ state.connected ? '已配对' : state.pairing_code ? '等待配对' : '连接中断' }}</span>
        <button @click="stop">断开</button>
      </template>
      <span class="fill" />
      <button v-if="image" class="icon" title="切换大小" @click="large = !large">
        <Minimize2 v-if="large" :size="15" />
        <Maximize2 v-else :size="15" />
      </button>
      <button class="icon" title="关闭预览" @click="close"><X :size="16" /></button>
    </div>
    <p v-if="!server" class="hint">
      此对话没有可用的编辑器，请先启用本地工具并检查项目权限。
      <button @click="navigate('connectors')">管理连接器</button>
    </p>
    <p v-if="problem" class="failure">{{ problem }}</p>
    <p class="hint" v-if="server && !state?.connected">
      {{ translateUI(instructions[server.builtin_id || ''] || '') }}
    </p>
    <div class="toolbar row" v-if="state?.pairing_code">
      <input type="password" readonly aria-label="临时配对码" :value="state.pairing_code" autocomplete="off" />
      <button @click="copy(state.pairing_code)">
        <Copy :size="14" />
        复制配对码
      </button>
      <small>五分钟内有效，只能使用一次</small>
    </div>
    <div v-if="state?.connected" class="toolbar row">
      <b class="truncate">{{ state.scene || '已连接场景' }}</b>
      <button class="icon" title="缩小" @click="gesture('zoom', 0, 0.15)"><Minus :size="15" /></button>
      <button class="icon" title="放大" @click="gesture('zoom', 0, -0.15)"><Plus :size="15" /></button>
      <button class="icon" title="聚焦" @click="gesture('focus')"><Focus :size="15" /></button>
      <button :class="{ active: pan }" @click="pan = !pan">拖动{{ pan ? '平移' : '旋转' }}</button>
      <button v-if="chat && !toolsEnabled" class="secondary" @click="enable">在本对话启用场景工具</button>
      <span v-if="!image" class="hint">等待视口画面，请检查编辑器和截图权限</span>
    </div>
    <img
      v-if="image"
      :src="image"
      alt="三维视口"
      draggable="false"
      @pointerdown="down"
      @lostpointercapture="point = undefined"
      @pointermove="move"
      @wheel.prevent="gesture('zoom', 0, Math.sign($event.deltaY) * 0.08)"
    />
  </section>
</template>
<style scoped>
.editor-preview {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 12px;
  padding: 10px 14px;
  margin: 6px 12px;
  display: grid;
  gap: 8px;
  overflow: auto;
  max-height: 45vh;
  flex: none;
}
.editor-preview.large {
  max-height: 84vh;
  position: absolute;
  inset: 60px 14px auto 14px;
  z-index: 6;
  box-shadow: var(--shadow);
}
.toolbar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: 13px;
}
.toolbar select,
.toolbar input {
  max-width: 190px;
}
.toolbar .fill {
  flex: 1;
}
.toolbar button.active {
  color: var(--accent);
  background: var(--tint);
}
.editor-preview img {
  display: block;
  max-width: 100%;
  max-height: 27vh;
  margin: 0 auto;
  border-radius: 8px;
  cursor: grab;
  touch-action: none;
}
.editor-preview.large img {
  max-height: 66vh;
}
</style>
