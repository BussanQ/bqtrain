<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, ref, watch } from 'vue'
import {
  Check,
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
import { api, blobURL, copy, download, external } from '../api'
import { contentParts, textOf, visibleMessage, type Message, type Tool } from './protocol'
import { metricsText, studioMetrics } from './metrics'
import { pathID, type Lane } from './generation'
import { attachmentURL } from './attachments'
import type { Chat } from './useChat'
import Markdown from './Markdown.vue'
import SourceCitations from './SourceCitations.vue'
import ResearchPlan from './ResearchPlan.vue'
import { useSpeech } from './speech'

const props = defineProps<{ chat: Chat; lane: Lane; index: number }>()
const scroller = ref<HTMLElement>()
const nearBottom = ref(true)
const member = (m: Message) => props.chat.cast?.members.find((p) => p.id === m.metadata?.roleplay?.speakerId)
const { voiceId, audio } = useSpeech(member)
function avatar(m: Message) {
  const p = member(m)
  return p?.hasAvatar ? blobURL('/api/characters/' + pathID(p.id) + '/avatar?rev=' + (p.avatarRev || 0)) : ''
}
const view = computed(() => props.chat.cast?.scene.settings?.view || 'chat')
const items = computed(() => props.chat.turns[props.index] || [])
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
  quote_cut: '响应被截断',
}

function onScroll() {
  const v = scroller.value
  if (v) nearBottom.value = v.scrollHeight - v.scrollTop - v.clientHeight < 75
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
defineExpose({ jump })

let observer: ResizeObserver | undefined
const feed = ref<HTMLElement>()
watch(feed, (el) => {
  observer?.disconnect()
  if (!el) return
  observer = new ResizeObserver(() => {
    if (nearBottom.value) scrollToEnd()
  })
  observer.observe(el)
})
watch(
  () => props.lane.tip,
  () => {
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
async function decide(p: Tool, decision: 'allow' | 'deny') {
  const id = p.toolApprovalId
  if (!id || approving.value.has(id)) return
  approving.value.add(id)
  try {
    await api('/api/inference/tool-confirm', {
      session_id: props.lane.thread?.projectId || props.lane.thread?.id,
      approval_id: id,
      decision,
    })
    p.pending = false
  } catch (err) {
    props.chat.report(err)
  } finally {
    approving.value.delete(id)
  }
}
const liveUsage = computed(() => metricsText(props.lane.job?.metrics))
function retry(m: Message) {
  const user = m.role === 'user' ? m : userFor(m)
  if (user) void props.chat.send({ lane: props.lane, user })
}
</script>

<template>
  <div class="timeline" :class="{ novel: view === 'novel', stage: view === 'stage' }">
    <div ref="scroller" class="scroll" @scroll.passive="onScroll">
      <div ref="feed" class="feed">
        <article v-for="(m, i) in items" :key="m.id" :data-turn="m.id" :class="{ user: m.role === 'user' }">
          <div v-if="m.role === 'assistant'" class="source">
            <span class="model-mark">
              <img v-if="avatar(m)" :src="avatar(m)" alt="" />
              <span v-else-if="member(m)?.assistant?.emoji">{{ member(m)?.assistant?.emoji }}</span>
              <Bot v-else :size="16" />
            </span>
            <b class="truncate">
              {{
                m.metadata?.roleplay?.speakerName ||
                m.metadata?.bq?.model ||
                m.metadata?.modelId ||
                lane.model?.name ||
                '助手'
              }}
            </b>
            <time>
              {{ new Date(m.createdAt).toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' }) }}
            </time>
          </div>
          <div v-if="m.attachments?.length" class="assets">
            <div v-for="a in m.attachments" :key="a.id" class="asset">
              <img
                v-if="a.type === 'image' && attachmentURL(a)"
                :src="attachmentURL(a)"
                :alt="a.name"
                @load="nearBottom && scrollToEnd()"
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
            <template v-for="(part, j) in contentParts(m)" :key="j">
              <Markdown v-if="part.type === 'text' && part.text" :text="part.text" :streaming="streaming(m)" />
              <details v-else-if="part.type === 'reasoning' || part.type === 'thinking'" class="thought">
                <summary>
                  <Brain :size="14" />
                  {{ streaming(m) && j === m.content.length - 1 ? '思考中' : '思考过程' }}
                  <ChevronRight :size="14" />
                </summary>
                <div class="thought-text">{{ part.text }}</div>
              </details>
              <details
                v-else-if="part.type === 'tool-call'"
                :open="!!part.pending"
                class="tool"
                :class="{ pending: part.pending && streaming(m) }"
              >
                <summary>
                  <Wrench :size="14" />
                  {{ part.toolName }}
                  <span v-if="part.pending && streaming(m)">等待确认</span>
                  <ChevronRight :size="14" />
                </summary>
                <pre v-if="part.args || part.argsText">{{ format(part.argsText || part.args) }}</pre>
                <div v-if="part.pending && streaming(m) && part.toolApprovalId" class="row approval">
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
                <SourceCitations v-if="part.sources?.length" :references="part.sources" />
              </details>
              <button
                v-else-if="part.type === 'source' && part.url"
                class="link"
                @click="external(part.url).catch(chat.report)"
              >
                <ExternalLink :size="14" />
                {{ part.title || part.url }}
              </button>
              <img
                v-else-if="part.type === 'image' && /^data:image\/(png|jpeg|webp|gif);base64,/i.test(part.image)"
                :src="part.image"
                alt="生成图片"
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
            <template v-if="m.metadata?.bq?.citations">
              <SourceCitations v-if="m.metadata.bq.citations.length" :references="m.metadata.bq.citations" />
              <small v-else class="muted">本次检索没有匹配的文档片段。</small>
            </template>
            <div v-if="streaming(m) && !m.content.length && !lane.research" class="pending-text row">
              <LoaderCircle :size="14" />
              {{ lane.job?.phase }}
            </div>
            <div v-if="m.metadata?.bq?.error" class="error">{{ m.metadata.bq.error }}</div>
            <div v-else-if="m.metadata?.incomplete" class="pending-text">
              {{ errorReason[m.metadata.incomplete.reason || ''] || '响应未完成' }}
            </div>
          </div>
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
            <button v-if="textOf(m)" class="icon" title="复制" aria-label="复制消息" @click="copy(textOf(m))">
              <Copy :size="14" />
            </button>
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
              v-if="m.role === 'assistant' && textOf(m)"
              class="icon"
              title="朗读回复"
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
              title="从此处新建对话"
              aria-label="从此处新建对话"
              :disabled="chat.busy"
              @click="chat.fork(m)"
            >
              <GitFork :size="14" />
            </button>
            <span v-if="m.role === 'assistant' && m.metadata" class="usage">{{
              metricsText(m.metadata.bq ?? studioMetrics(m.metadata))
            }}</span>
          </div>
        </article>
        <div v-if="lane.error" class="error">
          <CircleAlert :size="16" />
          {{ lane.error }}
          <button v-if="lane.thread" :disabled="chat.busy" @click="chat.openThread(lane.thread.id)">
            重新同步
          </button>
        </div>
      </div>
    </div>
    <button
      v-show="!nearBottom"
      class="icon secondary jump"
      title="滚动到底部"
      aria-label="滚动到底部"
      @click="scrollToEnd"
    >
      <ArrowDown :size="16" />
    </button>
  </div>
</template>

<style scoped>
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
.feed {
  display: flex;
  flex-direction: column;
  gap: 23px;
  max-width: 806px;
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
