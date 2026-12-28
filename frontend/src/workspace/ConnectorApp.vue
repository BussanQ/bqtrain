<script setup lang="ts">
import { onBeforeUnmount, onDeactivated, computed, ref, shallowRef } from 'vue'
import { PanelsTopLeft, Loader2 } from 'lucide-vue-next'
import { api, alertError, confirmAction, external } from '../api'
import { errorText, esc } from './common'
import Sheet from './Sheet.vue'

const props = defineProps<{
  app: any
  thread?: string
  project?: string | null
  input?: unknown
  result?: unknown
}>()
const frame = shallowRef<any>()
const open = ref(false)
const pending = ref(false)
const preview = ref<HTMLImageElement>()
const problem = ref('')
const request = computed(() => frame.value?.proposal)
const address = computed(() => {
  if (request.value?.method !== 'ui/open-link') return ''
  try {
    const url = new URL(request.value.params.url)
    if (url.protocol === 'https:' && !url.username && !url.password && url.href.length <= 4096) return url.href
  } catch {}
  return ''
})
const valid = computed(
  () => /^bqm-[a-zA-Z0-9_-]{48}$/.test(props.app?.server || '') && props.app?.name && props.app?.revision
)
let seq = 0
let queue = Promise.resolve()
let timer = 0
let base = ''
let controller: AbortController | undefined
function dispose(path: string, connection?: string) {
  if (connection) void api(path + 'ui-close', { connection }).catch(() => {})
}
function close() {
  seq++
  clearTimeout(timer)
  controller?.abort()
  dispose(base, frame.value?.connection)
  open.value = false
  frame.value = undefined
  pending.value = false
  queue = Promise.resolve()
}
onBeforeUnmount(close)
onDeactivated(close)
async function launch() {
  if (
    !valid.value ||
    open.value ||
    !(await confirmAction(
      '在隔离的离线 Chromium 窗口运行此连接器的界面？将读取当前工具的界面资源，使用本地命令的服务会启动对应程序。界面发起的外部请求须另行确认。'
    ))
  )
    return
  const ticket = ++seq
  open.value = true
  problem.value = ''
  const path = (base = '/api/mcp/servers/' + esc(props.app.server) + '/')
  controller = new AbortController()
  try {
    const data = await api(
      path + 'ui-resource',
      {
        confirmed: true,
        if_updated_at: props.app.revision,
        tool_name: props.app.name,
        thread_id: props.thread,
        project_id: props.project,
        input: props.input,
        result: typeof props.result === 'string' ? props.result : JSON.stringify(props.result),
        theme: document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light',
      },
      'POST',
      undefined,
      controller.signal
    )
    if (ticket !== seq) {
      dispose(path, data.connection)
      return
    }
    frame.value = data
    schedule()
  } catch (e) {
    if (ticket === seq) problem.value = errorText(e)
  }
}
function schedule() {
  clearTimeout(timer)
  if (open.value && frame.value && !request.value && !problem.value)
    timer = window.setTimeout(() => {
      if (document.hidden) schedule()
      else act('frame')
    }, 650)
}
function act(action: string, args: Record<string, unknown> = {}) {
  const ticket = seq
  clearTimeout(timer)
  queue = queue
    .then(async () => {
      if (ticket !== seq || !open.value || !frame.value || problem.value) return
      if (request.value && action !== 'answer') return
      const path = action === 'answer' ? 'ui-tool-call' : 'ui-frame'
      const uri = address.value
      const data = await api(
        base + path,
        { connection: frame.value.connection, action, ...args },
        'POST',
        undefined,
        controller?.signal
      )
      if (ticket !== seq) return
      frame.value = data
      pending.value = false
      if (action === 'answer' && args.approved && uri) await external(uri).catch(alertError)
      schedule()
    })
    .catch((e) => {
      if (ticket === seq) {
        problem.value = errorText(e)
        pending.value = false
      }
    })
}
function decide(approved: boolean) {
  if (!request.value || pending.value) return
  pending.value = true
  act('answer', { request_id: frame.value.request_id, approved })
}
function point(e: MouseEvent) {
  const rect = preview.value!.getBoundingClientRect()
  return {
    x: Math.max(0, Math.min(frame.value.width - 1, ((e.clientX - rect.left) * frame.value.width) / rect.width)),
    y: Math.max(0, Math.min(frame.value.height - 1, ((e.clientY - rect.top) * frame.value.height) / rect.height)),
  }
}
function click(e: MouseEvent) {
  preview.value?.focus()
  act('click', point(e))
}
let last = 0
function wheel(e: WheelEvent) {
  if (performance.now() - last < 70) return
  last = performance.now()
  act('scroll', {
    ...point(e),
    dx: Math.max(-4000, Math.min(e.deltaX, 4000)),
    dy: Math.max(-4000, Math.min(e.deltaY, 4000)),
  })
}
function key(e: KeyboardEvent) {
  if (e.ctrlKey || e.altKey || e.metaKey || e.isComposing || e.key === 'Escape') return
  if (e.key.length === 1) {
    e.preventDefault()
    act('type', { text: e.key })
  } else if (
    ['Enter', 'Backspace', 'Delete', 'ArrowUp', 'ArrowDown', 'ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(
      e.key
    )
  ) {
    e.preventDefault()
    act('key', { text: e.key })
  }
}
</script>
<template>
  <button v-if="valid" class="secondary" type="button" @click.stop="launch">
    <PanelsTopLeft :size="14" />
    打开交互面板
  </button>
  <Sheet v-if="open" :title="app.name + ' · 离线应用'" :width="990" @close="close">
    <div class="stack" @keydown.stop>
      <p class="hint">
        此面板接收当前工具的输入与输出，不能直接访问网络。请勿输入密码或令牌。打开 15 分钟后自动关闭。
      </p>
      <p v-if="problem" class="failure">{{ problem }}</p>
      <p v-else-if="!frame" class="row">
        <Loader2 :size="16" class="spin" />
        正在获取应用资源并启动离线预览
      </p>
      <template v-else>
        <div v-if="request" class="callout stack">
          <strong>
            {{
              request.method === 'ui/open-link'
                ? '应用想打开外部地址'
                : '应用请求调用工具 ' + (request.params?.name || '')
            }}
          </strong>
          <pre class="code">{{ address || JSON.stringify(request.params, null, 2) }}</pre>
          <div class="row">
            <button class="secondary" :disabled="pending" @click="decide(false)">拒绝</button>
            <button
              class="primary"
              :disabled="pending || (!address && request.method !== 'tools/call')"
              @click="decide(true)"
            >
              允许一次
            </button>
          </div>
        </div>
        <img
          ref="preview"
          class="app-preview"
          :src="'data:image/jpeg;base64,' + frame.image"
          alt="应用视图"
          draggable="false"
          tabindex="0"
          @keydown="key"
          @click="click"
          @wheel.prevent="wheel"
          @paste.prevent="act('type', { text: $event.clipboardData?.getData('text/plain') || '' })"
        />
      </template>
    </div>
  </Sheet>
</template>
<style scoped>
.app-preview {
  max-width: 100%;
  width: 100%;
  display: block;
  border: 1px solid var(--border);
  border-radius: 8px;
}
pre {
  max-height: 23vh;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  unicode-bidi: plaintext;
}
</style>
