<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ChevronDown, ChevronsRight, CornerDownRight, FolderOpen, Pin, PinOff, Settings2 } from 'lucide-vue-next'
import { api, navigate } from '../api'
import { restricted, remote, user } from '../web'
import { useAction, useLoad } from '../workspace/common'
import { contentParts, type ResearchRun, type Tool } from './protocol'
import { researchBase, pathID } from './generation'
import { link } from './browser'
import type { Chat } from './useChat'
import type { useSurfaces } from './ChatSurfaces'
import ChatSettings from './ChatSettings.vue'
import ChatCollection from './ChatCollection.vue'
import ChatDirectory from './ChatDirectory.vue'
import CodeActivity from './CodeActivity.vue'
import ChatPlan from './ChatPlan.vue'
import SideDiscussion from './SideDiscussion.vue'
import ResearchPlan from './ResearchPlan.vue'
import Markdown from './Markdown.vue'
const { panel, chat } = defineProps<{ panel: ReturnType<typeof useSurfaces>; chat: Chat }>()
const emit = defineEmits<{ jump: [id: string, index: number] }>()
const { width, pins, tab, allowed } = panel
const sideVisited = ref(tab.value === 'side')
watch(tab, (id) => {
  if (id === 'side') sideVisited.value = true
})
const menu = ref(false),
  custom = ref(false)
const main = computed(() => allowed.value.find((s) => s.id === tab.value))
const thread = computed(() => chat.primary.thread?.id || '')
const root = computed(() => user.value?.owner !== false && !restricted.value)
const directory = ref<'files' | 'dir' | 'project'>('files')
const { perform, busy } = useAction()
const hide = ref<Set<string>>(new Set())
const activities = computed(() =>
  chat.turns[0]
    .flatMap((m) =>
      contentParts(m)
        .filter((x): x is Tool => x.type === 'tool-call')
        .map((tool) => {
          const k = m.id + '-' + tool.toolCallId
          const running = !!tool.pending || (tool.result == null && !tool.isError && chat.active)
          return { k, tool, id: m.id, running, failed: !!tool.isError || tool.approvalOutcome === 'denied' }
        })
    )
    .filter((v) => v.running || !hide.value.has(v.k))
    .reverse()
)
const pending = computed(() => activities.value.filter((x) => x.running))
const failed = computed(() => activities.value.filter((x) => x.failed && !x.running).length)
const research = ref<ResearchRun[]>([])
const runs = computed(() => chat.turns[0].map((v) => v.metadata?.researchRunId).filter((v): v is string => !!v))
const current = computed(() => chat.primary.research)
function clear() {
  for (const v of activities.value) if (!v.running) hide.value.add(v.k)
}
function print(v: unknown) {
  const value = typeof v === 'string' ? v : JSON.stringify(v, null, 2) || ''
  return value.length > 12000 ? value.slice(0, 12000) + '…' : value
}
function resize(e: PointerEvent) {
  const el = e.currentTarget as HTMLElement
  const from = e.clientX,
    size = width.value
  el.setPointerCapture(e.pointerId)
  el.onpointermove = (event) => (width.value = Math.max(328, Math.min(850, size + from - event.clientX)))
  el.onlostpointercapture = () => {
    el.onpointermove = null
    el.onlostpointercapture = null
  }
}
function bindFolder() {
  perform(async () => {
    await chat.openFolderProject()
  })
}
const { error: researchError, reload: readRuns } = useLoad(async () => {
  if (tab.value !== 'research' || !root.value) return
  const id = thread.value
  const data = await Promise.all(
    runs.value
      .filter((run) => run !== current.value?.id)
      .slice(-30)
      .reverse()
      .map((key) => api<ResearchRun>(researchBase + '/' + pathID(key)))
  )
  if (id === thread.value) research.value = data.filter((r) => r.threadId === id)
})
watch([tab, () => runs.value.join(','), () => current.value?.id], () => {
  menu.value = false
  custom.value = false
  if (tab.value === 'research') void readRuns()
})
watch(thread, () => {
  directory.value = 'files'
  hide.value.clear()
  research.value = []
  if (tab.value === 'research') void readRuns()
})
</script>
<template>
  <aside
    class="work-panel"
    :style="{ width: width + 'px' }"
    aria-label="对话侧栏"
    @keydown.esc.stop="menu ? (menu = false) : panel.close()"
  >
    <div
      class="drag"
      role="separator"
      aria-label="调整侧栏宽度"
      aria-orientation="vertical"
      tabindex="0"
      :aria-valuenow="width"
      aria-valuemin="328"
      aria-valuemax="850"
      @pointerdown="resize"
      @dblclick="width = 398"
      @keydown.left.prevent="width = Math.min(850, width + 20)"
      @keydown.right.prevent="width = Math.max(328, width - 20)"
    />
    <header class="row">
      <button
        class="name"
        :aria-expanded="menu"
        @click="
          () => {
            menu = !menu
            custom = false
          }
        "
      >
        {{ main?.name }}
        <ChevronDown :size="14" />
      </button>
      <div class="pins row">
        <button
          class="icon"
          v-for="s in allowed.filter((x) => pins.includes(x.id))"
          :key="s.id"
          :title="'打开' + s.name"
          :aria-label="'打开' + s.name"
          :class="{ active: tab === s.id }"
          @click="
            () => {
              panel.open(s.id)
              menu = false
            }
          "
        >
          <component :is="s.icon" :size="16" />
        </button>
      </div>
      <button
        class="icon"
        title="自定义侧栏"
        @click="
          () => {
            menu = !custom
            custom = menu
          }
        "
      >
        <Settings2 :size="15" />
      </button>
      <button class="icon" title="关闭对话侧栏" @click="panel.close"><ChevronsRight :size="17" /></button>
    </header>
    <div v-if="menu" class="menu stack">
      <b v-if="custom">选择固定在顶部的功能</b>
      <div class="between" v-for="s in allowed" :key="s.id">
        <button class="fill" @click="custom ? panel.pin(s.id) : (panel.open(s.id), (menu = false))">
          <component :is="s.icon" :size="15" />
          {{ s.name }}
        </button>
        <button
          class="icon"
          :aria-label="(pins.includes(s.id) ? '取消固定' : '固定') + s.name"
          @click="panel.pin(s.id)"
        >
          <component :is="pins.includes(s.id) ? PinOff : Pin" :size="13" />
        </button>
      </div>
      <button
        class="secondary"
        @click="
          () => {
            menu = false
            custom = false
          }
        "
      >
        完成
      </button>
    </div>
    <div class="content" :key="thread">
      <ChatSettings v-if="tab === 'settings'" :chat="chat" embedded @done="panel.close" />
      <p class="hint" v-else-if="!thread">打开一条历史对话或发送第一条消息后，即可查看{{ main?.name }}。</p>
      <template v-else>
        <SideDiscussion v-show="tab === 'side'" v-if="sideVisited" :chat="chat" :thread="thread" />
        <ChatPlan v-if="tab === 'plan'" :thread="thread" :chat="chat" />
        <div v-if="tab === 'activity'" class="stack">
          <CodeActivity
            v-if="root && !remote"
            :thread="thread"
            :changes="activities.length + '-' + pending.length"
          />
          <div class="between">
            <span class="hint">
              {{ pending.length }} 进行中 · {{ activities.length - pending.length - failed }} 完成 ·
              {{ failed }} 失败或拒绝
            </span>
            <button @click="clear" :disabled="activities.length === pending.length">清除已完成</button>
          </div>
          <p class="hint" v-if="!activities.length">此分支暂无工具运行记录。</p>
          <article v-for="{ k, tool, id, running, failed: issue } in activities" :key="k">
            <div class="between">
              <b>{{ tool.toolName }}</b>
              <span :class="issue ? 'issue' : 'hint'">
                {{ running ? '执行中' : issue ? '失败或拒绝' : '完成' }}
              </span>
            </div>
            <details>
              <summary>输入和输出</summary>
              <pre>{{ print(tool.args || tool.argsText) }}</pre>
              <pre>{{ print(tool.result ?? tool.output) }}</pre>
            </details>
            <button @click="emit('jump', id, 0)">
              <CornerDownRight :size="13" />
              定位消息
            </button>
          </article>
        </div>
        <template v-if="tab === 'files'">
          <div class="row folders">
            <button :class="{ active: directory === 'files' }" @click="directory = 'files'">此对话</button>
            <button v-if="root" :class="{ active: directory === 'dir' }" @click="directory = 'dir'">
              工作目录
            </button>
            <button :class="{ active: directory === 'project' }" @click="directory = 'project'">项目目录</button>
          </div>
          <ChatCollection
            v-if="directory === 'files'"
            embedded
            initial="files"
            :chat="chat"
            @jump="(id, index) => emit('jump', id, index)"
          />
          <div v-else-if="directory === 'project' && !chat.projectId" class="stack">
            <p class="hint">当前对话未分配项目。可通过历史对话移动至已有项目。</p>
            <button class="secondary" @click="chat.show('pickProject')">管理对话项目</button>
            <button v-if="root && !remote" class="secondary" :disabled="busy || !chat.idle" @click="bindFolder">
              <FolderOpen :size="15" />
              选择工作文件夹
            </button>
          </div>
          <ChatDirectory
            v-else
            :key="directory + chat.projectId"
            :edits="false"
            :thread="thread"
            :project="directory === 'project' ? chat.projectId : undefined"
            :idle="chat.idle"
            @jump="(id) => emit('jump', id, 0)"
          />
        </template>
        <div v-if="tab === 'edits'" class="stack">
          <button
            v-if="chat.projectId"
            class="secondary"
            @click="navigate('projects', { project: chat.projectId, tab: 'git' })"
          >
            查看项目版本控制
          </button>
          <ChatDirectory :edits="true" :thread="thread" :idle="chat.idle" @jump="(id) => emit('jump', id, 0)" />
        </div>
        <div class="stack" v-if="tab === 'research'">
          <p v-if="researchError" class="issue">{{ researchError }}</p>
          <p v-if="!current && !runs.length" class="hint">这条对话还没有研究记录。</p>
          <ResearchPlan v-if="current" :run="current" :lane="chat.primary" />
          <article v-for="r in current ? [current, ...research] : research" :key="r.id">
            <b>{{ r.plan?.title || '研究报告' }}</b>
            <p v-for="(step, i) in r.steps" :key="i">{{ step.title }} · {{ step.status }}</p>
            <details v-if="r.report">
              <summary>查看报告</summary>
              <Markdown :text="r.report" />
            </details>
            <button
              class="citation"
              v-for="src in r.sources"
              :key="src.url"
              @click="link(src.url).catch(chat.report)"
            >
              {{ src.title || src.url }}
            </button>
            <p v-for="src in r.documentSources" :key="src.chunkId" class="hint">
              {{ src.filename }} {{ src.page ? '· 第 ' + src.page + ' 页' : '' }}
            </p>
            <button @click="emit('jump', r.assistantMessageId, 0)">
              <CornerDownRight :size="14" />
              定位报告
            </button>
          </article>
        </div>
      </template>
    </div>
  </aside>
</template>
<style scoped>
.work-panel {
  position: relative;
  display: flex;
  flex: none;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  min-width: 0;
  max-width: 55%;
  border-left: 1px solid var(--border);
  background: var(--surface);
  font-size: 13px;
  z-index: 3;
}
header {
  flex: none;
  height: 58px;
  border-bottom: 1px solid var(--border);
  padding: 0 12px;
  gap: 5px;
}
.pins {
  flex: 1;
  min-width: 0;
  overflow: auto;
  gap: 3px;
}
.name {
  font-weight: 600;
  padding: 6px;
}
.content {
  overflow: auto;
  flex: 1;
  padding: 16px;
  overflow-wrap: anywhere;
}
.menu {
  position: absolute;
  top: 50px;
  left: 12px;
  right: 12px;
  z-index: 4;
  background: var(--surface);
  border: 1px solid var(--border);
  box-shadow: var(--shadow);
  border-radius: 12px;
  padding: 12px;
  gap: 5px;
  max-height: calc(100% - 68px);
  overflow: auto;
}
.fill {
  flex: 1;
  justify-content: flex-start;
}
.active {
  color: var(--accent);
  background: var(--tint);
}
.folders {
  margin-bottom: 14px;
  gap: 3px;
  flex-wrap: wrap;
}
article {
  padding-bottom: 12px;
  border-bottom: 1px solid var(--border);
  display: grid;
  gap: 9px;
  min-width: 0;
}
article button {
  justify-self: start;
}
article summary {
  cursor: pointer;
  color: var(--muted);
}
.citation {
  color: var(--accent);
  white-space: normal;
  word-break: break-all;
  text-align: left;
}
pre {
  font-size: 12px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 240px;
  overflow: auto;
  background: var(--bg);
  border-radius: 6px;
  padding: 9px;
  margin-top: 8px;
}
.hint {
  font-size: 12px;
  color: var(--muted);
  line-height: 1.65;
}
.issue {
  color: var(--danger);
}
.drag {
  position: absolute;
  left: -4px;
  top: 0;
  bottom: 0;
  width: 8px;
  cursor: col-resize;
  z-index: 4;
  touch-action: none;
}
.drag:hover,
.drag:focus-visible {
  background: color-mix(in srgb, var(--accent) 27%, transparent);
}
@container (max-width:850px) {
  .work-panel {
    position: absolute;
    right: 0;
    inset-block: 0;
    max-width: 98%;
    box-shadow: var(--shadow);
  }
}
</style>
