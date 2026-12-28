<script setup lang="ts">
import { ref, onActivated, onDeactivated, onBeforeUnmount, watch } from 'vue'
import { CircleStop, Trash2, Terminal } from 'lucide-vue-next'
import { api, confirmAction, alertError, route } from '../api'
import { date } from '../workspace/common'
import { label, diagnostic } from '../words'
import { threadPath } from './generation'

type Task = {
  id: string
  tool: string
  status: 'running' | 'stopping' | 'cancelled' | 'completed' | 'failed'
  started: number
  ended: number
  result?: string
  error?: string
}
const { thread, changes } = defineProps<{ thread: string; changes: string }>()
const states = {
  running: '正在运行',
  stopping: '正在停止',
  cancelled: '已停止',
  completed: '已完成',
  failed: '失败',
}
const list = ref<Task[]>([]),
  detail = ref<Task>(),
  pending = ref(false)
const path = () => threadPath(thread) + '/code-runs'
let interval: ReturnType<typeof setTimeout> | undefined
let serial = 0,
  paused = false

async function refresh() {
  clearTimeout(interval)
  if (paused || !thread || route.page !== 'chat') return
  const current = ++serial
  try {
    const { jobs } = await api<{ jobs: Task[] }>(path())
    if (serial !== current) return
    list.value = jobs
    if (detail.value && !jobs.some((x) => x.id === detail.value?.id)) detail.value = undefined
    if (jobs.some((t) => !t.ended)) interval = setTimeout(refresh, 1800)
  } catch (e) {
    if (current === serial) {
      list.value = []
      detail.value = undefined
      alertError(e)
    }
  }
}
async function action(t: Task, kind: 'check' | 'stop' | 'clear') {
  if (pending.value) return
  const chat = thread
  pending.value = true
  try {
    if (kind === 'check') {
      if (detail.value?.id === t.id) {
        detail.value = undefined
        return
      }
      const item = await api<Task>(path() + '?id=' + encodeURIComponent(t.id))
      if (thread === chat && !paused) detail.value = item
      return
    }
    if (kind === 'stop' && !(await confirmAction('停止正在后台运行的代码？已写入的文件会保留。'))) return
    if (thread !== chat || paused) return
    await api(path(), { action: kind, id: t.id, confirmed: true })
    await refresh()
  } catch (e) {
    if (thread === chat) {
      alertError(e)
      void refresh()
    }
  } finally {
    pending.value = false
  }
}
function pause() {
  paused = true
  serial++
  clearTimeout(interval)
  detail.value = undefined
}
watch(
  () => thread,
  () => {
    serial++
    list.value = []
    detail.value = undefined
    void refresh()
  },
  { immediate: true }
)
watch(
  () => changes,
  () => void refresh()
)
onActivated(() => {
  if (paused) {
    paused = false
    void refresh()
  }
})
onDeactivated(pause)
onBeforeUnmount(pause)
</script>
<template>
  <section class="jobs" v-if="list.length">
    <header>
      <Terminal :size="15" />
      后台代码任务
    </header>
    <small>结果仅保留在当前服务中，完成 30 分钟后过期。移除记录会保留工作目录中的文件。</small>
    <div class="job" v-for="item of list" :key="item.id">
      <div class="between">
        <div>
          <b>{{ item.tool }}</b>
          · {{ label(states[item.status]) }}
          <small>{{ date(item.started, true) }}</small>
        </div>
        <button
          v-if="!item.ended"
          :disabled="pending || item.status === 'stopping'"
          class="danger"
          @click="action(item, 'stop')"
        >
          <CircleStop :size="14" />
          停止任务
        </button>
        <template v-else>
          <button :disabled="pending" @click="action(item, 'check')">
            {{ detail?.id === item.id ? '收起' : '查看结果' }}
          </button>
          <button class="icon" title="移除任务记录" :disabled="pending" @click="action(item, 'clear')">
            <Trash2 :size="14" />
          </button>
        </template>
      </div>
      <pre v-if="detail?.id === item.id">{{
        detail.error ? diagnostic(detail.error) : detail.result || label('无输出')
      }}</pre>
    </div>
  </section>
</template>
<style scoped>
.jobs {
  display: grid;
  gap: 8px;
  min-width: 0;
  border: 1px solid var(--border);
  border-radius: 10px;
  padding: 10px;
  background: var(--surface);
  font-size: 13px;
}
header {
  display: flex;
  align-items: center;
  gap: 6px;
  font-weight: 600;
}
small {
  display: block;
  line-height: 1.5;
  color: var(--muted);
}
.job {
  border-top: 1px solid var(--border);
  padding-top: 8px;
  min-width: 0;
}
pre {
  white-space: pre-wrap;
  overflow: auto;
  max-height: 220px;
  overflow-wrap: anywhere;
  user-select: text;
}
</style>
