<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Bell, CheckCircle2, CircleAlert, Clock3, X } from 'lucide-vue-next'
import { api, connected, engine, navigate, notify, route } from '../api'
import { ActivityCursor, type ActivityPage, type TaskResult } from './activity'
import { date } from './common'
import { display } from '../display'
import { sendNotice } from '../notices'
import { label } from '../words'

const open = ref(false),
  unread = ref(0),
  pending = ref(0),
  results = ref<TaskResult[]>([])
const box = ref<HTMLElement>()
let timer = 0
function badge(n: number) {
  window.go?.main.App.NotificationCount?.(n).catch(() => {})
}
function show() {
  open.value = !open.value
  unread.value = 0
  badge(0)
}
function visit(item?: TaskResult) {
  open.value = false
  if (item?.trainingJob) navigate('runs', { run: item.trainingJob, mode: item.media ? 'diffusion' : 'text' })
  else if (item?.threadId) navigate('chat', { thread: item.threadId })
  else navigate('tasks', { tab: 'history' })
}
function outside(event: MouseEvent) {
  if (!box.value?.contains(event.target as Node)) open.value = false
}
function escape(event: KeyboardEvent) {
  if (event.key === 'Escape') open.value = false
}
onMounted(() => {
  window.addEventListener('mousedown', outside)
  window.addEventListener('keydown', escape)
})
onBeforeUnmount(() => {
  clearTimeout(timer)
  badge(0)
  window.removeEventListener('mousedown', outside)
  window.removeEventListener('keydown', escape)
})
watch(
  () => route.key,
  () => (open.value = false)
)
watch(
  () => (connected() && !engine.value?.ownerLocked ? engine.value?.base : undefined),
  (base, _, clean) => {
    clearTimeout(timer)
    results.value = []
    open.value = false
    unread.value = 0
    pending.value = 0
    badge(0)
    if (!base) return
    let alive = true
    clean(() => {
      alive = false
      clearTimeout(timer)
    })
    const cursor = new ActivityCursor()
    let trainingCursor = 'latest'
    async function read() {
      let wait = 30000
      try {
        const data = await api<ActivityPage>(
          '/api/scheduled-tasks/runs?training_cursor=' +
            trainingCursor +
            (cursor.since === undefined ? '' : '&since=' + cursor.since)
        )
        if (!alive || engine.value?.base !== base) return
        pending.value = data.activeRuns
        const updates = cursor.push(data)
        if (data.trainingCursor !== undefined) trainingCursor = String(data.trainingCursor)
        for (const run of data.training || []) {
          const media = !!run.media
          updates.push({
            id: 'training-' + run.job,
            trainingJob: run.job,
            media,
            taskTitle: media ? '媒体训练' : '模型训练',
            taskNotify: 'all',
            status: run.status === 'completed' ? 'succeeded' : 'failed',
            finishedAt: run.finishedAt,
          })
          if (display.trainingNotifications) sendNotice(run.status, run.job, media)
        }
        updates.sort((a, b) => a.finishedAt - b.finishedAt)
        if (updates.length) {
          results.value = [...updates.reverse(), ...results.value].slice(0, 40)
          if (!open.value) {
            unread.value = Math.min(results.value.length, unread.value + updates.length)
            badge(unread.value)
            const first = updates[0]
            notify(
              updates.length > 1
                ? updates.length + ' 项任务已结束'
                : (first.trainingJob ? label(first.taskTitle) : first.taskTitle) +
                    (first.status === 'failed' ? ' · 运行失败' : ' · 已完成'),
              first.status === 'failed' ? 'error' : 'success'
            )
          }
        }
        if (data.more || data.moreTraining) wait = 800
        else if (data.activeRuns || (data.nextRunAt && data.nextRunAt - data.now < 60000)) wait = 5000
      } catch {
        wait = 60000
      }
      if (alive) timer = window.setTimeout(read, wait)
    }
    void read()
  },
  { immediate: true }
)
</script>
<template>
  <div class="activity" ref="box">
    <button
      class="icon"
      :class="{ hot: unread > 0 }"
      title="任务通知"
      aria-label="任务通知"
      :aria-expanded="open"
      @click="show"
    >
      <Bell :size="16" />
      <b v-if="unread">{{ unread }}</b>
    </button>
    <div class="inbox" v-if="open" role="region" aria-label="任务结果">
      <div class="between">
        <h3>任务通知</h3>
        <span class="hint" v-if="pending">{{ pending }} 个运行中</span>
        <button class="icon" title="关闭" @click="open = false"><X :size="15" /></button>
      </div>
      <div class="entries" v-if="results.length">
        <button v-for="r of results" :key="r.id" @click="visit(r)">
          <CircleAlert v-if="r.status === 'failed'" class="danger" :size="16" />
          <CheckCircle2 v-else :size="16" class="positive" />
          <span class="truncate">
            {{ r.trainingJob ? label(r.taskTitle) : r.taskTitle }}
            <small class="truncate">
              {{ r.status === 'failed' ? r.error || '失败' : '已完成' }} · {{ date(r.finishedAt) }}
            </small>
          </span>
        </button>
      </div>
      <p v-else>本次连接暂无任务通知</p>
      <button class="footer" @click="visit()">
        <Clock3 :size="14" />
        查看全部运行记录
      </button>
    </div>
  </div>
</template>
<style scoped>
.activity {
  position: relative;
  --wails-draggable: no-drag;
}
.hot {
  color: var(--accent);
}
.hot b {
  width: 15px;
  height: 15px;
  line-height: 15px;
  font-size: 10px;
  color: white;
  background: var(--accent);
  border-radius: 50%;
  position: absolute;
  top: -2px;
  right: -3px;
}
.inbox {
  position: absolute;
  z-index: 3000;
  right: -24px;
  top: calc(100% + 8px);
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 14px;
  box-shadow: var(--shadow);
  width: 330px;
  padding: 9px;
  color: var(--text);
}
.inbox .between {
  padding: 1px 4px 5px 9px;
}
.inbox p {
  padding: 30px 12px;
  text-align: center;
  font-size: 13px;
  color: var(--muted);
}
.entries {
  max-height: 40vh;
  overflow: auto;
}
.entries button {
  width: 100%;
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 10px;
  text-align: left;
  padding: 11px;
  font-size: 13px;
}
.entries small {
  display: block;
  color: var(--muted);
  margin-top: 3px;
}
.footer {
  width: 100%;
  margin-top: 4px;
  font-size: 12.5px;
  background: var(--soft);
}
</style>
