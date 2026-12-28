<script setup lang="ts">
import { label as translateUI } from '../words'
import { linkActions, fileActions } from './resourceMenu'
import { clockOnly } from '../formatting.ts'
import { chatDisplay as display, showActivity } from './conversation'
import { label } from '../language'
import TurnNavigation from './TurnNavigation.vue'
import ActivityGroup from './ActivityGroup.vue'
import { profile, profileName } from '../profile'
import ProfileImage from '../workspace/ProfileImage.vue'
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {
  Check,
  Bookmark,
  History,
  TextCursorInput,
  FileDown,
  Ellipsis,
  Copy,
  ChevronRight,
  ChevronLeft,
  GitFork,
  Pencil,
  RotateCcw,
  ArrowDown,
  ArrowDownToLine,
  Wrench,
  Volume2,
  Square,
  FileText,
  Brain,
  LoaderCircle,
  Bot,
  CircleAlert,
  ExternalLink,
  X,
} from 'lucide-vue-next'
import { restricted } from '../web'
import { api, blobURL, copy, download, saveText } from '../api'
import { link as external } from './browser'
import { contentParts, textOf, visibleMessage, type Message, type Thread, type Tool } from './protocol'
import { metricsText, legacyMetrics } from './metrics'
import { pathID, type Lane } from './generation'
import { openPicture } from './pictures'
import { attachmentURL } from './attachments'
import type { Chat } from './useChat'
import ReplyEditor from './ReplyEditor.vue'
const revising = ref<{ message: Message; start: boolean }>()
import Markdown from './Markdown.vue'
import ConnectorApp from '../workspace/ConnectorApp.vue'
import SourceCitations from './SourceCitations.vue'
import ResearchPlan from './ResearchPlan.vue'
import { personOptions, displayReply } from './personOptions'
import { useCommands } from '../shortcuts'
import { voiceOptions } from './voiceOptions'
import { useSpeech } from './speech'

const props = defineProps<{ chat: Chat; lane: Lane; index: number }>()
const emit = defineEmits<{ related: [thread: string, message?: string | null] }>()
const links = computed(() => {
  const thread = props.lane.thread,
    forks = new Map<string, Thread[]>()
  let source: Thread | undefined
  if (thread && !thread.ephemeral) {
    for (const entry of props.chat.threads) {
      if (entry.id === thread.id) continue
      if (entry.id === thread.forkedFromThreadId) source = entry
      if (entry.forkedFromThreadId !== thread.id || !entry.forkedFromMessageId) continue
      const bucket = forks.get(entry.forkedFromMessageId) || []
      bucket.push(entry)
      forks.set(entry.forkedFromMessageId, bucket)
    }
  }
  return { source, forks }
})
const scroller = ref<HTMLElement>()
const nearBottom = ref(true)
const unseen = ref(0)
const activeTurn = ref('')
function grouped(m: Message) {
  const parts = contentParts(m)
  const groups: {
    activity: boolean
    expanded: boolean
    members: { part: (typeof parts)[number]; j: number }[]
  }[] = []
  for (const [j, part] of parts.entries()) {
    const tool = part.type === 'tool-call'
    // A pending approval must never be hidden in a folded group.
    const activity =
      display.foldTools && (part.type === 'reasoning' || part.type === 'thinking' || (tool && !part.pending))
    const open = showActivity(
      tool ? display.toolVisibility : display.thinking,
      streaming(m) && j === parts.length - 1
    )
    const previous = groups.at(-1)
    if (activity && previous?.activity) {
      previous.members.push({ part, j })
      previous.expanded ||= open
    } else groups.push({ activity, expanded: open, members: [{ part, j }] })
  }
  return groups
}
function replyTime(m: Message) {
  const stats = m.metadata?.bq
  return clockOnly(stats?.completedAt ?? m.createdAt + (stats?.elapsed || 0))
}
const member = (m: Message) => props.chat.cast?.members.find((p) => p.id === m.metadata?.roleplay?.speakerId)
const { voiceId, audio } = useSpeech(member)
function avatar(m: Message) {
  const p = member(m)
  return p?.hasAvatar ? blobURL('/api/characters/' + pathID(p.id) + '/avatar?rev=' + (p.avatarRev || 0)) : ''
}
const view = computed(() => props.chat.cast?.scene.settings?.view || 'chat')
const items = computed(() => props.chat.turns[props.index] || [])
watch(
  () => items.value.at(-1)?.id,
  (id, old) => {
    if (
      !nearBottom.value &&
      old &&
      id &&
      items.value.at(-1)?.role === 'assistant' &&
      props.lane.job?.messageId === id
    )
      unseen.value++
  }
)
watch(
  () => props.chat.narration,
  (last) => {
    if (props.index === 0 && last?.role === 'assistant' && textOf(last) && last.threadId === props.lane.thread?.id)
      void audio(last)
  }
)
useCommands((id) => {
  if (props.index !== 0 || id !== 'readLastReplyAloud') return false
  const last = items.value
    .slice()
    .reverse()
    .find((m) => m.role === 'assistant' && textOf(m))
  if (last) void audio(last)
  return true
})
const siblings = computed(() => {
  const map = new Map<string, Message[]>()
  for (const m of props.lane.messages) {
    const key = m.parentId || 'root'
    const list = map.get(key) || []
    list.push(m)
    map.set(key, list)
  }
  return map
})
const childrenOf = (m: Message) => siblings.value.get(m.parentId || 'root') || []
const siblingIndex = (m: Message) => childrenOf(m).findIndex((s) => s.id === m.id)
const userFor = (m: Message) =>
  props.lane.messages.find((n) => n.id === m.parentId && n.role === 'user' && visibleMessage(n))
const streaming = (m: Message) => props.lane.job?.messageId === m.id
const approving = ref(new Set<string>())
const errorReason: Record<string, string> = {
  length: '已达到输出上限',
  cancelled: '已停止生成',
  interrupted: '生成中断',
  quote_cut: '回复可能在引用特殊令牌时提前结束。请尝试在令牌内加一个空格后重新提问。',
  empty: '模型没有返回正文。请重新生成或切换模型。',
  context_window: '上下文窗口已满。请压缩对话、缩短输入或新建对话。',
  content_filter: '模型服务的内容过滤器终止了回复。',
}

function onScroll() {
  const v = scroller.value
  if (!v) return
  nearBottom.value = v.scrollHeight - v.scrollTop - v.clientHeight < 75
  if (nearBottom.value) unseen.value = 0
  if (display.turnNavigation && feed.value) {
    const anchors = feed.value.getElementsByClassName('user')
    let low = 0,
      high = anchors.length
    const point = v.scrollTop + v.clientHeight * 0.4
    while (low < high) {
      const mid = (low + high) >> 1
      if ((anchors[mid] as HTMLElement).offsetTop <= point) low = mid + 1
      else high = mid
    }
    activeTurn.value = (anchors[Math.max(0, low - 1)] as HTMLElement | undefined)?.dataset.turn || ''
  }
}
function scrollToEnd() {
  const v = scroller.value
  if (v) v.scrollTop = v.scrollHeight
}
function jump(id: string) {
  const e = scroller.value?.querySelector<HTMLElement>('[data-turn="' + CSS.escape(id) + '"]')
  if (!e) return
  e.scrollIntoView({ block: 'center', behavior: 'smooth' })
  e.classList.add('found')
  setTimeout(() => e.classList.remove('found'), 1400)
}
defineExpose({ jump, thread: () => props.lane.thread?.id })

let observer: ResizeObserver | undefined
const feed = ref<HTMLElement>()
watch(feed, (el) => {
  observer?.disconnect()
  if (!el) return
  observer = new ResizeObserver(() => {
    if (display.autoScroll && nearBottom.value) scrollToEnd()
    onScroll()
  })
  observer.observe(el)
})
watch(
  () => props.lane.tip,
  () => {
    if (props.lane.job && (!display.autoScroll || !nearBottom.value)) return
    nearBottom.value = true
    void nextTick(scrollToEnd)
  },
  { immediate: true }
)
onBeforeUnmount(() => {
  observer?.disconnect()
})

function format(value: unknown) {
  return typeof value === 'string' ? value : JSON.stringify(value, null, 2)
}
const answers = ref<Record<string, string>>({})
function question(part: Tool) {
  if (part.provenance?.function_name !== 'ask_user' || !part.args || typeof part.args !== 'object') return
  return part.args as { question: string; options?: string[] }
}
async function decide(p: Tool, decision: 'allow' | 'deny', answer?: string) {
  const id = p.toolApprovalId
  if (!id || approving.value.has(id)) return
  approving.value.add(id)
  try {
    await api('/api/inference/tool-confirm', {
      session_id: props.lane.thread?.projectId || props.lane.thread?.id,
      approval_id: id,
      decision,
      answer,
    })
    p.pending = false
    delete answers.value[id]
  } catch (err) {
    props.chat.report(err)
  } finally {
    approving.value.delete(id)
  }
}
const liveUsage = computed(() =>
  display.realtime ? metricsText(props.lane.job?.metrics, display.showGenerationDetails, label) : ''
)
function retry(m: Message) {
  const user = m.role === 'user' ? m : userFor(m)
  if (user) void props.chat.send({ lane: props.lane, user })
}
</script>

<template>
  <div class="timeline" data-picture-set :class="{ novel: view === 'novel', stage: view === 'stage' }">
    <ReplyEditor
      v-if="revising"
      :lane="lane"
      :chat="chat"
      :message="revising.message"
      :start="revising.start"
      @close="revising = undefined"
    />
    <TurnNavigation
      v-if="display.turnNavigation"
      :items="items"
      :temporary="chat.temporary"
      :active="activeTurn"
      @jump="jump"
      @bookmark="chat.bookmark"
    />
    <div ref="scroller" class="scroll" :class="{ rail: display.turnNavigation }" @scroll.passive="onScroll">
      <div ref="feed" class="feed">
        <button
          v-if="links.source"
          class="fork-link"
          :disabled="chat.busy"
          aria-label="打开来源对话"
          @click="emit('related', links.source.id, lane.thread?.forkedFromMessageId)"
        >
          <GitFork :size="14" />
          <span>分支来源</span>
          <span class="truncate">{{ links.source.title }}</span>
        </button>
        <article v-for="(m, i) in items" :key="m.id" :data-turn="m.id" :class="{ user: m.role === 'user' }">
          <div
            v-if="m.role === 'assistant' && (chat.cast || display.showResponseModel || m.metadata?.revisedFrom)"
            class="source"
          >
            <span
              v-if="!chat.cast || personOptions.avatars !== 'hidden'"
              class="model-mark"
              :class="chat.cast && personOptions.avatars"
            >
              <img v-if="avatar(m)" :src="avatar(m)" alt="" />
              <span v-else-if="member(m)?.assistant?.emoji">{{ member(m)?.assistant?.emoji }}</span>
              <Bot v-else :size="16" />
            </span>
            <b v-if="chat.cast || display.showResponseModel" class="truncate">
              {{
                m.metadata?.roleplay?.speakerName ||
                m.metadata?.bq?.model ||
                m.metadata?.modelId ||
                lane.model?.name ||
                '助手'
              }}
            </b>
            <small v-if="m.metadata?.revisedFrom" class="muted">
              {{ m.metadata.continued ? '已续写' : '已编辑' }}
            </small>
          </div>
          <div
            v-if="
              m.role === 'user' &&
              profile &&
              (profile.name || !['default', 'none'].includes(profile.picture)) &&
              (!chat.cast || personOptions.avatars !== 'hidden')
            "
            class="source own"
          >
            <b v-if="profile.name" class="truncate">{{ profileName }}</b>
            <ProfileImage v-if="profile.picture !== 'none'" :data="profile" :size="24" />
          </div>
          <div v-if="m.attachments?.length" class="assets" :class="{ many: m.attachments.length > 6 }">
            <div
              v-for="a in m.attachments"
              :key="a.id"
              class="asset"
              @contextmenu="
                fileActions($event, {
                  name: a.name,
                  url: '/api/chat/attachments/' + pathID(m.id) + '/' + pathID(a.id) + '/file',
                  size: a.original?.sizeBytes,
                  contentType: a.contentType,
                })
              "
            >
              <img
                v-if="a.type === 'image' && attachmentURL(a)"
                :src="attachmentURL(a)"
                :alt="a.name"
                data-picture
                tabindex="0"
                role="button"
                @click="openPicture($event)"
                @keydown.enter="openPicture($event)"
                @keydown.space="openPicture($event)"
                :data-path="
                  a.original ? '/api/chat/attachments/' + pathID(m.id) + '/' + pathID(a.id) + '/file' : undefined
                "
                @load="display.autoScroll && nearBottom && scrollToEnd()"
              />
              <audio
                v-if="a.contentType?.startsWith('audio/') && attachmentURL(a)"
                :src="attachmentURL(a)"
                controls
                preload="none"
              />
              <video
                v-if="a.contentType?.startsWith('video/') && attachmentURL(a)"
                :src="attachmentURL(a)"
                controls
                preload="metadata"
              />
              <button
                :title="a.name"
                @click="
                  download('/api/chat/attachments/' + pathID(m.id) + '/' + pathID(a.id) + '/file', a.name).catch(
                    chat.report
                  )
                "
              >
                <FileText :size="14" />
                <span class="truncate">{{ a.name }}</span>
                <ArrowDownToLine :size="13" />
              </button>
            </div>
          </div>
          <template v-if="m.role === 'user'">
            <template v-for="(part, j) in contentParts(m)" :key="j">
              <img
                v-if="part.type === 'image' && /^data:image\/(png|jpeg|webp|gif);base64,/i.test(part.image)"
                :src="part.image"
                alt="消息图片"
                data-picture
                tabindex="0"
                role="button"
                @click="openPicture($event)"
                @keydown.enter="openPicture($event)"
                @keydown.space="openPicture($event)"
                class="inline-media"
              />
              <audio
                v-else-if="part.type === 'audio' && /^[\w.+-]+$/.test(part.audio?.format)"
                :src="'data:audio/' + part.audio.format + ';base64,' + part.audio.data"
                controls
                preload="none"
                class="inline-media"
              />
            </template>
            <div v-if="textOf(m)" class="bubble">{{ textOf(m) }}</div>
          </template>
          <div v-else class="answer">
            <ResearchPlan
              v-if="lane.research && m.id === lane.research.assistantMessageId"
              :run="lane.research"
              :lane="lane"
            />
            <ActivityGroup
              v-for="group in grouped(m)"
              :key="group.members[0].j"
              :count="group.members.length"
              :expanded="group.expanded"
            >
              <template v-for="{ part, j } in group.members" :key="j">
                <Markdown
                  v-if="part.type === 'text' && part.text"
                  :text="chat.cast ? displayReply(part.text, !streaming(m)) : part.text"
                  :streaming="streaming(m)"
                />
                <details
                  v-else-if="part.type === 'reasoning' || part.type === 'thinking'"
                  class="thought"
                  :open="showActivity(display.thinking, streaming(m) && j === m.content.length - 1)"
                >
                  <summary>
                    <Brain :size="14" />
                    {{ streaming(m) && j === m.content.length - 1 ? '思考中' : '思考过程' }}
                    <ChevronRight :size="14" />
                  </summary>
                  <div class="thought-text">{{ part.text }}</div>
                </details>
                <details
                  v-else-if="part.type === 'tool-call'"
                  :open="
                    !!part.pending ||
                    showActivity(
                      display.toolVisibility,
                      streaming(m) && part.result === undefined && !part.isError
                    )
                  "
                  class="tool"
                  :class="{ pending: part.pending && streaming(m) }"
                >
                  <summary>
                    <Wrench :size="14" />
                    {{ part.toolName }}
                    <span v-if="part.provenance?.repaired">已修复参数格式</span>
                    <span v-if="part.provenance?.duplicate">已跳过重复调用</span>
                    <span v-if="part.pending && streaming(m)">等待确认</span>
                    <ChevronRight :size="14" />
                  </summary>
                  <p v-if="part.provenance?.function_name === 'computer'" class="hint">
                    窗口 {{ part.provenance.scope }} ·
                    {{
                      part.provenance.access === 'screenshot' ? '向模型发送窗口截图' : '操作此窗口，请核对下方参数'
                    }}
                    · {{ part.provenance.destination }} ·
                    {{ part.provenance.coordinates === 'grid' ? '0 至 1000 坐标' : '截图像素' }}
                  </p>
                  <p v-else-if="part.provenance?.scope" class="hint">
                    {{ part.provenance.scope }} ·
                    {{
                      part.provenance.access === 'write'
                        ? '允许写入'
                        : part.provenance.access === 'execute'
                          ? '隔离执行脚本'
                          : '只读'
                    }}
                  </p>
                  <p v-if="part.provenance?.background_after" class="hint">
                    {{
                      part.provenance.background
                        ? '任务已转到后台，可在对话活动中查看。'
                        : '批准后超过前台等待时间将转到后台，仍受沙盒限制。'
                    }}
                  </p>
                  <p v-if="part.provenance?.attachment_field" class="callout">
                    此次操作会将本条消息的图片发给连接器，字段为 {{ part.provenance.attachment_field }}。
                  </p>
                  <p v-if="question(part)">{{ question(part)?.question }}</p>
                  <pre v-else-if="part.args || part.argsText">{{ format(part.argsText || part.args) }}</pre>
                  <div v-if="part.pending && streaming(m) && part.toolApprovalId && question(part)" class="stack">
                    <div class="row">
                      <button
                        v-for="option of question(part)?.options"
                        :key="option"
                        class="secondary"
                        @click="decide(part, 'allow', option)"
                      >
                        {{ option }}
                      </button>
                    </div>
                    <textarea
                      v-model="answers[part.toolApprovalId]"
                      maxlength="2400"
                      rows="2"
                      placeholder="输入回答，不要提供密码或密钥"
                    ></textarea>
                    <div class="row">
                      <button @click="decide(part, 'deny')">跳过</button>
                      <button
                        class="primary"
                        :disabled="!answers[part.toolApprovalId]?.trim()"
                        @click="decide(part, 'allow', answers[part.toolApprovalId])"
                      >
                        发送回答
                      </button>
                    </div>
                  </div>
                  <div v-else-if="part.pending && streaming(m) && part.toolApprovalId" class="row approval">
                    <span>允许此工具调用？</span>
                    <button
                      class="secondary"
                      :disabled="approving.has(part.toolApprovalId)"
                      @click="decide(part, 'deny')"
                    >
                      <X :size="14" />
                      拒绝
                    </button>
                    <button
                      class="primary"
                      :disabled="approving.has(part.toolApprovalId)"
                      @click="decide(part, 'allow')"
                    >
                      <Check :size="14" />
                      允许一次
                    </button>
                  </div>
                  <pre v-else-if="part.result !== undefined || part.output" :class="{ error: part.isError }">{{
                    format(part.result ?? part.output)
                  }}</pre>
                  <ConnectorApp
                    v-if="part.provenance?.app && !part.pending && !part.isError && part.result !== undefined"
                    :app="part.provenance.app"
                    :thread="lane.thread?.ephemeral ? undefined : lane.thread?.id"
                    :project="lane.thread?.projectId"
                    :input="part.args"
                    :result="part.result"
                  />
                  <SourceCitations v-if="part.sources?.length" :references="part.sources" />
                </details>
                <button
                  v-else-if="part.type === 'source' && part.url"
                  class="link"
                  :title="display.showLinkPreviews ? part.url : undefined"
                  @contextmenu="linkActions($event, part.url)"
                  @click="external(part.url).catch(chat.report)"
                >
                  <ExternalLink :size="14" />
                  {{ part.title || part.url }}
                </button>
                <img
                  v-else-if="part.type === 'image' && /^data:image\/(png|jpeg|webp|gif);base64,/i.test(part.image)"
                  :src="part.image"
                  alt="生成图片"
                  data-picture
                  tabindex="0"
                  role="button"
                  @click="openPicture($event)"
                  @keydown.enter="openPicture($event)"
                  @keydown.space="openPicture($event)"
                />
                <audio
                  v-else-if="part.type === 'audio' && /^[\w.+-]+$/.test(part.audio?.format)"
                  :src="'data:audio/' + part.audio.format + ';base64,' + part.audio.data"
                  aria-label="语音回复"
                  controls
                  preload="none"
                  class="inline-media"
                />
              </template>
            </ActivityGroup>
            <template v-if="m.metadata?.bq?.citations">
              <SourceCitations v-if="m.metadata.bq.citations.length" :references="m.metadata.bq.citations" />
              <small v-else class="muted">本次检索没有匹配的文档片段。</small>
            </template>
            <div v-if="streaming(m) && !m.content.length && !lane.research" class="pending-text row">
              <LoaderCircle :size="14" />
              {{ translateUI(lane.job?.phase || '') }}
            </div>
            <div v-if="m.metadata?.bq?.error" class="error">{{ m.metadata.bq.error }}</div>
            <div v-else-if="m.metadata?.incomplete" class="pending-text">
              {{ translateUI(errorReason[m.metadata.incomplete.reason || ''] || '响应未完成') }}
            </div>
          </div>
          <div v-if="m.metadata?.remembered" class="muted row">
            <small>已保存到{{ lane.thread?.projectId ? '项目' : '个人' }}记忆</small>
          </div>
          <details v-if="m.metadata?.compaction" class="summary">
            <summary>
              已压缩 {{ m.metadata.compaction.messages }} 条消息 · 约 {{ m.metadata.compaction.before }} →
              {{ m.metadata.compaction.after }} 词元
            </summary>
            <p style="white-space: pre-wrap">{{ m.metadata.compaction.text }}</p>
            <button
              class="secondary"
              :disabled="chat.busy"
              @click="chat.summarize(m, false, 1024, true).catch(chat.report)"
            >
              撤销压缩
            </button>
          </details>
          <div v-if="streaming(m)" class="message-actions">
            <span v-if="liveUsage" class="usage">{{ liveUsage }}</span>
          </div>
          <div v-else class="message-actions">
            <template v-if="childrenOf(m).length > 1">
              <button
                class="icon"
                aria-label="上一个分支"
                :disabled="chat.busy || !siblingIndex(m)"
                @click="chat.switchBranch(lane, childrenOf(m)[siblingIndex(m) - 1])"
              >
                <ChevronLeft :size="14" />
              </button>
              <span>{{ siblingIndex(m) + 1 }} / {{ childrenOf(m).length }}</span>
              <button
                class="icon"
                aria-label="下一个分支"
                :disabled="chat.busy || siblingIndex(m) >= childrenOf(m).length - 1"
                @click="chat.switchBranch(lane, childrenOf(m)[siblingIndex(m) + 1])"
              >
                <ChevronRight :size="14" />
              </button>
            </template>
            <button
              v-if="!chat.temporary"
              class="icon"
              :title="m.metadata?.bookmark ? '取消书签' : '添加书签'"
              :aria-pressed="!!m.metadata?.bookmark"
              @click="chat.bookmark(m)"
            >
              <Bookmark :size="14" :fill="m.metadata?.bookmark ? 'currentColor' : 'none'" />
            </button>
            <button
              v-if="!chat.temporary && !chat.compare && !restricted"
              class="icon"
              title="回退到此消息"
              :disabled="chat.busy"
              @click="chat.collection(m.id)"
            >
              <History :size="14" />
            </button>
            <button v-if="textOf(m)" class="icon" title="复制" aria-label="复制消息" @click="copy(textOf(m))">
              <Copy :size="14" />
            </button>
            <button
              class="icon"
              v-if="textOf(m)"
              title="导出 Markdown"
              @click="saveText('message.md', textOf(m)).catch(chat.report)"
            >
              <FileDown :size="14" />
            </button>
            <template v-if="m.role === 'assistant' && textOf(m) && !chat.compare">
              <button
                v-if="display.inlineEditResponse"
                class="icon"
                aria-label="编辑回复"
                title="编辑回复"
                :disabled="chat.busy"
                @click="revising = { message: m, start: false }"
              >
                <Pencil :size="14" />
              </button>
              <details v-else class="more-action">
                <summary aria-label="更多回复操作"><Ellipsis :size="16" /></summary>
                <button
                  :disabled="chat.busy"
                  @click="
                    revising = { message: m, start: false }
                    ;($event.currentTarget as HTMLElement).closest('details')!.open = false
                  "
                >
                  <Pencil :size="14" />
                  编辑回复
                </button>
              </details>
              <button
                v-if="
                  !m.metadata?.researchRunId &&
                  !m.metadata?.bq?.citations?.length &&
                  contentParts(m).every((p) => ['text', 'reasoning', 'thinking'].includes(p.type))
                "
                class="icon"
                title="续写回复"
                :disabled="chat.busy"
                @click="revising = { message: m, start: true }"
              >
                <TextCursorInput :size="14" />
              </button>
            </template>
            <button
              v-if="m.role === 'user' && !chat.compare"
              class="icon"
              title="编辑为新分支"
              aria-label="编辑消息"
              :disabled="chat.busy"
              @click="chat.edit(m)"
            >
              <Pencil :size="14" />
            </button>
            <button
              v-if="
                m.role === 'assistant' && textOf(m) && (voiceOptions.button || voiceId === m.id || !!member(m))
              "
              class="icon"
              :title="voiceId === m.id ? '停止朗读' : '朗读回复'"
              aria-label="朗读回复"
              @click="audio(m)"
            >
              <component :is="voiceId === m.id ? Square : Volume2" :size="14" />
            </button>
            <button
              v-if="
                (m.role === 'assistant' && userFor(m) && !m.metadata?.researchRunId) ||
                (m.role === 'user' && i === items.length - 1)
              "
              class="icon"
              title="重新生成"
              aria-label="重新生成"
              :disabled="chat.busy"
              @click="retry(m)"
            >
              <RotateCcw :size="14" />
            </button>
            <button
              class="icon"
              v-if="!chat.temporary"
              title="从此处新建对话"
              aria-label="从此处新建对话"
              :disabled="chat.busy"
              @click="chat.fork(m)"
            >
              <GitFork :size="14" />
            </button>
            <time
              v-if="m.role === 'assistant' && display.showReplyTimes && (!chat.cast || personOptions.timestamps)"
              class="usage"
            >
              {{ replyTime(m) }}
            </time>
            <span v-if="m.role === 'assistant' && m.metadata" class="usage">
              {{ metricsText(m.metadata.bq ?? legacyMetrics(m.metadata), display.showGenerationDetails, label) }}
            </span>
          </div>
          <details v-if="links.forks.has(m.id)" class="fork-list">
            <summary>
              <GitFork :size="13" />
              {{ translateUI('对话分支') }} · {{ links.forks.get(m.id)?.length }}
            </summary>
            <button
              v-for="child in links.forks.get(m.id)"
              :key="child.id"
              class="fork-link"
              :disabled="chat.busy"
              @click="emit('related', child.id, child.forkBoundaryMessageId)"
            >
              <ChevronRight :size="14" />
              <span class="truncate">{{ child.title }}</span>
              <small v-if="child.archived">已归档</small>
            </button>
          </details>
          <div class="fork-line" v-if="m.id === lane.thread?.forkBoundaryMessageId">从此处继续对话</div>
        </article>
        <div v-if="lane.error" class="error">
          <CircleAlert :size="16" />
          {{ lane.error }}
          <button
            v-if="lane.thread && !lane.thread.ephemeral"
            :disabled="chat.busy"
            @click="chat.openThread(lane.thread.id)"
          >
            重新同步
          </button>
        </div>
      </div>
    </div>
    <button
      v-show="!nearBottom"
      class="icon secondary jump"
      :class="{ unseen }"
      title="滚动到底部"
      aria-label="滚动到底部"
      @click="scrollToEnd"
    >
      <span v-if="unseen" aria-live="polite">
        {{ translateUI(unseen === 1 ? '有新回复' : '有多条新回复') }} · {{ unseen }}
      </span>
      <ArrowDown :size="16" />
    </button>
  </div>
</template>

<style scoped>
.scroll.rail {
  padding-left: max(30px, min(3.5cqw, 44px));
}
.message-actions .usage {
  margin-left: 8px;
}
.more-action {
  position: relative;
}
.more-action summary {
  padding: 5px;
}
.message-actions .more-action button {
  width: auto;
  white-space: nowrap;
  position: absolute;
  z-index: 1;
  bottom: 100%;
  left: 0;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 12px;
  height: 36px;
  border: 1px solid var(--border);
  border-radius: 8px;
  background: var(--surface);
  box-shadow: 0 5px 15px #0002;
}
.timeline {
  position: relative;
  height: 100%;
  min-height: 0;
  min-width: 0;
}
.scroll {
  overflow-y: auto;
  overscroll-behavior: contain;
  height: 100%;
  padding: 0 clamp(16px, 3.5cqw, 44px);
  scrollbar-gutter: stable both-edges;
}
.fork-link,
.fork-list summary,
.fork-line {
  display: flex;
  align-items: center;
  color: var(--muted);
  font-size: 12px;
  gap: 7px;
}
.fork-link,
.fork-list summary {
  background: transparent;
  width: fit-content;
  max-width: 100%;
  padding: 5px 8px;
  border: 0;
  border-radius: 9px;
  cursor: pointer;
}
.fork-link :not(.truncate) {
  flex-shrink: 0;
}
.fork-link:hover,
.fork-list summary:hover {
  background: var(--tint);
  color: var(--text);
}
.fork-list summary::-webkit-details-marker {
  display: none;
}
.fork-line {
  margin-top: 8px;
}
.fork-line::before,
.fork-line::after {
  content: '';
  height: 1px;
  flex: 1;
  background: var(--border);
}
.feed {
  display: flex;
  flex-direction: column;
  gap: 23px;
  max-width: var(--chat-width, 806px);
  margin: auto;
  padding: 26px 0 15px;
}
article {
  display: grid;
  gap: 9px;
  border-radius: 12px;
  min-width: 0;
  grid-template-columns: minmax(0, 1fr);
}
article.found {
  outline: 4px solid var(--tint);
  background: var(--tint);
}
.source.own {
  justify-content: flex-end;
}
article.user {
  justify-items: end;
}
.source {
  display: flex;
  align-items: center;
  gap: 9px;
  font-size: 13px;
  color: var(--text);
  min-width: 0;
}
.source b {
  font-weight: 550;
}
.source time,
.pending-text,
.message-actions,
.asset button {
  color: var(--muted);
  font-size: 12px;
}
.model-mark {
  border-radius: 8px;
  color: var(--accent);
  background: var(--tint);
  display: grid;
  place-items: center;
  width: 26px;
  height: 26px;
  flex: none;
}
.model-mark img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  border-radius: inherit;
}
.source .model-mark.square,
.source .model-mark.portrait {
  border-radius: 6px;
}
.source .model-mark.portrait {
  height: 42px;
}
.stage .source .model-mark {
  width: 48px;
  height: 48px;
  font-size: 22px;
  border-radius: 14px;
}
.stage article:not(.user) {
  padding: 18px 22px;
  border: 1px solid var(--border);
  background: var(--surface);
}
.novel .feed {
  max-width: 708px;
  gap: 12px;
}
.novel .source time,
.novel .source .model-mark {
  display: none;
}
.novel .answer :deep(.markdown),
.novel .bubble {
  background: none;
  font:
    17px/1.95 'Songti SC',
    'STSong',
    serif;
  max-width: 100%;
  padding: 0;
}
.novel article.user {
  justify-items: start;
  color: var(--muted);
  border-left: 2px solid var(--border);
  padding-left: 14px;
  border-radius: 0;
}
.novel .message-actions {
  opacity: 0;
}
.bubble {
  font-size: 15px;
  line-height: 1.7;
  background: var(--tint);
  padding: 12px 17px;
  border-radius: 18px 18px 5px 18px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-width: 85%;
  user-select: text;
}
.answer {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 12px;
  min-width: 0;
  user-select: text;
}
.message-actions {
  display: flex;
  align-items: center;
  gap: 2px;
  margin-top: -3px;
  opacity: 0.58;
  transition: opacity 0.15s;
  flex-wrap: wrap;
}
article:hover .message-actions,
.message-actions:focus-within,
article:last-child .message-actions {
  opacity: 1;
}
.message-actions button {
  width: 26px;
  height: 26px;
  padding: 0;
  color: var(--muted);
}
.usage:empty {
  display: none;
}
.usage {
  text-wrap: pretty;
  line-height: 1.6;
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}
.icon + .usage {
  margin-left: 8px;
}
summary {
  display: flex;
  align-items: center;
  gap: 7px;
  list-style: none;
  font-size: 13px;
  cursor: pointer;
  color: var(--muted);
}
summary::-webkit-details-marker {
  display: none;
}
summary::before {
  display: none;
}
details[open] summary svg:last-child {
  transform: rotate(90deg);
}
.thought-text {
  font-size: 13px;
  color: var(--muted);
  padding: 5px 14px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  border-left: 2px solid var(--border);
  margin: 10px 0 0 7px;
  line-height: 1.7;
  max-height: 40vh;
  overflow: auto;
}
.tool,
.error {
  border: 1px solid var(--border);
  border-radius: 11px;
  padding: 12px;
  font-size: 13px;
  overflow-wrap: anywhere;
}
.tool.pending {
  border-color: var(--accent);
}
.tool pre {
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 260px;
  font: 12px/1.6 var(--mono);
  padding: 8px;
  background: var(--soft);
  border-radius: 8px;
  margin: 10px 0 0;
}
.approval {
  margin-top: 10px;
  flex-wrap: wrap;
}
.approval span {
  margin-right: auto;
}
.error {
  color: var(--danger);
}
.link {
  overflow-wrap: anywhere;
  color: var(--accent);
  text-align: left;
  justify-self: start;
}
.jump.unseen {
  width: auto;
  border-radius: 18px;
  padding: 0 12px;
  font-size: 12px;
  gap: 4px;
}
.jump {
  position: absolute;
  left: 50%;
  transform: translateX(-50%);
  bottom: 8px;
  box-shadow: var(--shadow);
  border-radius: 50%;
}
.assets {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
}
.asset {
  display: grid;
  min-width: 0;
  max-width: 100%;
  gap: 4px;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 10px;
  overflow: hidden;
}
.asset button {
  min-width: 0;
  max-width: 250px;
  justify-content: flex-start;
}
.asset img,
.asset video,
.asset audio,
.answer img,
.inline-media {
  max-width: 100%;
  max-height: 260px;
  object-fit: contain;
}
.pending-text svg {
  animation: spin 1s linear infinite;
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}
</style>
