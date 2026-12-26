<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import {
  ArrowUp,
  Square,
  Paperclip,
  Mic,
  X,
  Brain,
  Globe,
  BookOpen,
  FileText,
  FlaskConical,
  Code2,
  AudioLines,
  ScanText,
  Plus,
  Library,
  Bot,
  Terminal,
  ArrowRightLeft,
  MessageSquareText,
  Database,
  Volume2,
  LoaderCircle,
  MessagesSquare,
} from 'lucide-vue-next'
import { nativeOwner, navigate, notify } from '../api'
import ProjectContext from './ProjectContext.vue'
import { attachmentDescription, attachmentURL } from './attachments'
import { useRecorder } from './recorder'
import { useDictation } from './dictation'
import type { Chat } from './useChat'

const { chat } = defineProps<{ chat: Chat }>()
const field = ref<HTMLTextAreaElement>()
const files = ref<HTMLInputElement>()
const open = ref(false)
const projectContext = ref(false)
const sceneCount = ref(1)
const multiple = computed(
  () => chat.cast && chat.cast.members.length > 1 && chat.cast.scene.settings?.replyOrder !== 'manual'
)
const holder = ref<HTMLElement>()
const { toggle, recording, seconds, requesting, cancel } = useRecorder((file) => chat.attach([file]))
const { running: dictating, needsEngine, transcribe, cancel: stopDictation } = useDictation(chat)
const hasAudio = computed(() => chat.attachments.some((file) => file.content.some((p) => p.type === 'audio')))
const sendable = computed(
  () => chat.idle && !recording.value && !chat.models.loading && !!(chat.draft.trim() || chat.attachments.length)
)
const scopeName = computed(() => {
  const s = chat.settings.ragSource
  return s.type === 'kb' ? chat.kb.find((b) => b.id === s.kbId)?.name || '知识库' : '对话文档'
})
const placeholder = computed(() => {
  if (chat.research) return '描述你想深入研究的问题…'
  if (chat.compare) return '向两个模型发送同一个问题…'
  if (chat.editing) return '修改消息后发送，新回复将保留为分支…'
  if (!chat.online) return '连接运行环境后即可发送消息…'
  return chat.primary.model ? '输入消息，或拖入图片和文件…' : '输入消息，发送前可选择模型…'
})

function resize() {
  const el = field.value
  if (!el) return
  el.style.height = '0'
  el.style.height = Math.min(el.scrollHeight, 200) + 'px'
}
function focus() {
  void nextTick(() => {
    field.value?.focus({ preventScroll: true })
    resize()
  })
}
onMounted(() => {
  if (!chat.panel) focus()
})
watch(() => chat.focusRequest, focus)
watch(
  () => [chat.draft, chat.hasChat],
  () => nextTick(resize)
)
function keydown(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return
  if (e.key === 'Enter' && !e.shiftKey && !e.altKey) {
    e.preventDefault()
    if (!e.repeat && sendable.value) void chat.send()
  }
  if (e.key === 'Escape' && chat.editing) chat.cancelEdit()
}
function addFiles(e: Event) {
  const input = e.target as HTMLInputElement
  void chat.attach(Array.from(input.files || []))
  input.value = ''
}
function paste(e: ClipboardEvent) {
  const incoming = Array.from(e.clipboardData?.files || [])
  if (!incoming.length) return
  e.preventDefault()
  void chat.attach(incoming)
}
function toggleReasoning() {
  const s = chat.settings
  s.reasoningEnabled = s.reasoningEnabled ? false : true
  chat.focus()
}
function toggleResearch() {
  if (chat.compare || chat.attachments.length) {
    notify('请在单模型、无附件的消息中使用深入研究。', 'info')
    return
  }
  chat.research = !chat.research
  chat.focus()
}
function chooseFiles() {
  open.value = false
  files.value?.click()
}
function maybeClose(e: FocusEvent) {
  if (!holder.value?.contains(e.relatedTarget as Node)) open.value = false
}
</script>

<template>
  <div class="composer">
    <ProjectContext
      v-if="projectContext && nativeOwner() && chat.projectId"
      :chat="chat"
      @close="projectContext = false"
    />
    <div
      v-if="chat.cast?.speaker && !chat.cast.speaker.assistant && !chat.compare && !chat.editing && !chat.research"
      class="autoplay"
    >
      <span class="truncate">
        {{ chat.cast.speaker.name }} ·
        {{ chat.sceneRemaining ? '本轮还剩 ' + chat.sceneRemaining + ' 条' : '接续对话' }}
      </span>
      <select
        v-if="multiple"
        v-model="sceneCount"
        aria-label="连续发言数"
        :disabled="!chat.idle || !!chat.sceneRemaining"
      >
        <option v-for="i in 16" :key="i" :value="i">{{ i }} 条发言</option>
      </select>
      <button
        v-if="!chat.sceneRemaining"
        class="secondary"
        :disabled="!chat.idle || !!chat.draft.trim() || !!chat.attachments.length || recording"
        @click="chat.continueScene(multiple ? sceneCount : 1)"
      >
        <MessagesSquare :size="14" />
        继续对话
      </button>
      <button v-else class="secondary" @click="chat.stop()">
        <Square :size="13" />
        停止续聊
      </button>
    </div>
    <div class="compose-box" :class="{ streaming: chat.active }">
      <div v-if="chat.editing" class="line">
        <span>编辑为新分支</span>
        <button class="icon" aria-label="取消编辑" @click="chat.cancelEdit"><X :size="14" /></button>
      </div>
      <div v-if="chat.attachments.length || chat.pendingFiles" class="attached">
        <div v-for="(file, i) in chat.attachments" :key="file.id" class="asset">
          <img v-if="file.type === 'image' && attachmentURL(file)" :src="attachmentURL(file)" alt="" />
          <AudioLines v-else-if="file.contentType.startsWith('audio/')" :size="20" />
          <FileText v-else :size="20" />
          <div>
            <b class="truncate" :title="file.name">{{ file.name }}</b>
            <small>{{ attachmentDescription(file) }}</small>
          </div>
          <button v-if="dictating === file.id" class="convert" @click="stopDictation">
            <LoaderCircle class="spinning" :size="13" />
            停止转写
          </button>
          <button
            v-else-if="file.contentType.startsWith('audio/')"
            class="convert"
            title="使用已加载的本地转写模型将音频替换为文字"
            :disabled="!chat.idle || recording"
            @click="transcribe(file)"
          >
            转为文字
          </button>
          <button
            class="icon"
            :disabled="dictating === file.id"
            :aria-label="'移除 ' + file.name"
            @click="chat.attachments.splice(i, 1)"
          >
            <X :size="13" />
          </button>
        </div>
        <span v-if="chat.pendingFiles && !dictating" class="muted row">
          <LoaderCircle class="spinning" :size="14" />
          读取附件中
        </span>
      </div>
      <div v-if="needsEngine && hasAudio" class="line">
        <span>请先加载本地语音转写模型，录音会保留在草稿中。</span>
        <button class="secondary" @click="navigate('media', { type: 'audio', workflow: 'transcribe' })">
          前往加载
        </button>
      </div>
      <label v-if="hasAudio && chat.primary.model?.capabilities?.speaks" class="row spoken">
        <input v-model="chat.settings.spokenReply" type="checkbox" />
        同时生成语音回复
      </label>
      <div v-if="recording" class="recording row">
        <AudioLines :size="18" />
        录音中 {{ Math.floor(seconds / 60) }}:{{ String(seconds % 60).padStart(2, '0') }}
        <button @click="cancel">取消</button>
        <button class="secondary" @click="toggle">完成录音</button>
      </div>
      <textarea
        v-show="!recording"
        ref="field"
        v-model="chat.draft"
        :placeholder="placeholder"
        :class="{ 'first-message': !chat.hasChat }"
        rows="1"
        aria-label="消息内容"
        :disabled="chat.preparing"
        @paste="paste"
        @keydown="keydown"
      />
      <div
        v-if="
          chat.projectGrant ||
          chat.settings.ragEnabled ||
          (chat.settings.mcpEnabledForChat && chat.settings.toolsEnabled) ||
          chat.research ||
          chat.settings.json
        "
        class="modes"
      >
        <button
          v-if="chat.projectGrant"
          :disabled="chat.busy"
          title="移除本轮项目资料"
          @click="chat.clearProjectGrant"
        >
          <BookOpen :size="13" />
          本轮资料 · {{ chat.projectGrant.label }} · 工具暂停
          <X :size="12" />
        </button>
        <button v-if="chat.settings.ragEnabled" @click="chat.settings.ragEnabled = false">
          <Database :size="13" />
          {{ scopeName }}
          <X :size="12" />
        </button>
        <button
          v-if="!chat.projectGrant && chat.settings.mcpEnabledForChat && chat.settings.toolsEnabled"
          @click="chat.settings.mcpEnabledForChat = false"
        >
          MCP · {{ chat.settings.mcpChatServerIds.length }}
          <X :size="12" />
        </button>
        <button v-if="chat.research" @click="chat.research = false">
          <FlaskConical :size="14" />
          深入研究
          <X :size="12" />
        </button>
        <button v-if="chat.settings.json" @click="chat.settings.json = false">
          JSON
          <X :size="12" />
        </button>
      </div>
      <div class="toolbar">
        <input ref="files" type="file" multiple hidden @change="addFiles" />
        <div ref="holder" class="popup-holder" @focusout="maybeClose" @keydown.esc.stop="open = false">
          <button
            class="icon add"
            title="添加附件和工具"
            aria-label="添加附件和工具"
            :disabled="!chat.online"
            :aria-expanded="open"
            @click="open = !open"
          >
            <Plus :size="19" />
          </button>
          <div v-if="open" class="menu" @mousedown.prevent @click="open = false">
            <button @click="chooseFiles">
              <Paperclip :size="16" />
              添加图片和文件
            </button>
            <button v-if="nativeOwner() && chat.projectId" :disabled="!chat.idle" @click="projectContext = true">
              <BookOpen :size="16" />
              本轮项目资料
            </button>
            <button @click="chat.show('settings', 'tools')">
              <Library :size="16" />
              关联知识库
            </button>
            <button @click="chat.show('prompts')">
              <BookOpen :size="16" />
              提示词库
            </button>
            <button @click="chat.show('assistants')">
              <Bot :size="16" />
              选择助手
            </button>
            <button
              :class="{ enabled: chat.settings.toolsEnabled && chat.settings.codeToolsEnabled }"
              @click="chat.toggleTool('codeToolsEnabled')"
            >
              <Terminal :size="16" />
              代码工具
            </button>
            <button :class="{ enabled: chat.research }" @click="toggleResearch">
              <FlaskConical :size="16" />
              深入研究
            </button>
            <button @click="navigate('media', { type: 'audio' })">
              <Volume2 :size="16" />
              音频转写与合成
            </button>
          </div>
        </div>
        <button
          title="切换深度思考，实际支持取决于模型"
          :class="{ enabled: chat.settings.reasoningEnabled }"
          :aria-pressed="!!chat.settings.reasoningEnabled"
          @click="toggleReasoning"
        >
          <Brain :size="16" />
          思考
        </button>
        <button
          title="网页搜索与读取"
          :class="{ enabled: chat.settings.toolsEnabled && chat.settings.webFetchToolsEnabled }"
          :aria-pressed="chat.settings.toolsEnabled && chat.settings.webFetchToolsEnabled"
          @click="chat.toggleTool('webFetchToolsEnabled')"
        >
          <Globe :size="16" />
          联网
        </button>
        <button
          v-if="chat.settings.toolsEnabled && chat.settings.codeToolsEnabled"
          class="enabled"
          @click="chat.toggleTool('codeToolsEnabled')"
        >
          <Code2 :size="16" />
          代码
        </button>
        <div class="space"></div>
        <button
          v-if="chat.hasChat && chat.primary.model && !chat.primary.model.provider"
          class="count"
          title="用当前模型计算输入 token 数"
          :disabled="chat.busy"
          @click="chat.countTokens"
        >
          <ScanText :size="16" />
          {{ chat.tokenCount != null ? chat.tokenCount.toLocaleString() : '' }}
        </button>
        <button
          class="icon"
          title="录制语音附件"
          aria-label="录制语音附件"
          :class="{ enabled: recording }"
          :disabled="!chat.online || requesting || chat.research"
          @click="toggle"
        >
          <Mic :size="17" />
        </button>
        <button
          v-if="chat.active"
          class="icon primary send"
          aria-label="停止生成"
          title="停止生成 (Esc)"
          @click="chat.stop()"
        >
          <Square :size="14" fill="currentColor" />
        </button>
        <button
          v-else
          class="icon primary send"
          aria-label="发送"
          title="发送 (Enter)"
          :disabled="!sendable"
          @click="chat.send()"
        >
          <LoaderCircle v-if="chat.preparing" class="spinning" :size="17" />
          <ArrowUp v-else :size="19" :stroke-width="2.3" />
        </button>
      </div>
    </div>
    <div v-if="!chat.hasChat" class="shortcuts">
      <button @click="chat.show('prompts')">
        <MessageSquareText :size="15" />
        提示词库
      </button>
      <button @click="chat.show('assistants')">
        <Bot :size="15" />
        助手与角色
      </button>
      <button v-if="!chat.compare" :class="{ enabled: chat.research }" @click="toggleResearch">
        <FlaskConical :size="15" />
        深入研究
      </button>
      <button v-else @click="chat.toggleCompare()">
        <ArrowRightLeft :size="15" />
        退出对比
      </button>
    </div>
    <div v-else class="hints">
      <span v-if="chat.compare">本地模型未同时加载时将依次生成</span>
      <span v-else-if="chat.primary.model?.provider">
        消息将发往 {{ chat.primary.model.provider.display_name }}
      </span>
      <span v-else-if="chat.primary.model && !chat.models.loaded(chat.primary.model)">
        发送后将尝试加载所选模型
      </span>
      <span v-else>Enter 发送 · Shift + Enter 换行</span>
    </div>
  </div>
</template>

<style scoped>
.autoplay {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 9px;
  color: var(--muted);
  font-size: 12px;
}
.autoplay > span {
  margin-right: auto;
}
.autoplay select,
.autoplay button {
  font-size: 12px;
  width: auto;
  padding: 5px 9px;
}
.autoplay select {
  padding-right: 26px;
  background-position: right 7px center;
  background-size: 12px;
}
.composer {
  width: 100%;
  color: var(--muted);
  margin: 0 auto;
}
.compose-box {
  position: relative;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 20px;
  padding: 15px 15px 13px;
  box-shadow:
    0 3px 6px rgb(18 41 37 / 3%),
    0 11px 32px rgb(18 41 37 / 4%);
  transition:
    border-color 0.15s,
    box-shadow 0.15s;
}
.compose-box:focus-within {
  border-color: color-mix(in srgb, var(--accent) 42%, var(--border));
  box-shadow:
    0 3px 8px rgb(18 41 37 / 4%),
    0 13px 36px rgb(18 41 37 / 5%);
}
.compose-box textarea {
  display: block;
  min-height: 46px;
  max-height: 200px;
  padding: 3px 5px 6px;
  outline: none;
  border: none;
  resize: none;
  font: inherit;
  font-size: 15px;
  line-height: 1.62;
  color: var(--text);
  background: transparent;
  box-shadow: none;
  border-radius: 0;
}
.compose-box textarea.first-message {
  min-height: 76px;
}
textarea::placeholder {
  color: var(--muted);
  opacity: 0.83;
}
.toolbar,
.modes,
.attached,
.line,
.hints,
.shortcuts {
  display: flex;
  align-items: center;
  gap: 5px;
}
.toolbar {
  margin-top: 7px;
  min-width: 0;
}
.toolbar button:not(.icon),
.shortcuts button,
.modes button {
  font-size: 13px;
  font-weight: 450;
  color: var(--muted);
  padding: 7px 10px;
  white-space: nowrap;
}
.toolbar .add {
  border: 1px solid var(--border);
  border-radius: 50%;
  margin-right: 3px;
  color: var(--text);
}
.space {
  flex: 1;
}
.toolbar .send {
  border-radius: 50%;
  width: 34px;
  height: 34px;
  margin-left: 4px;
  flex: none;
  color: white;
  background: var(--accent);
}
.toolbar .send:not(:disabled):hover {
  background: var(--accent-hover);
}
.toolbar .send:disabled {
  opacity: 0.46;
}
.popup-holder {
  position: relative;
}
.menu {
  position: absolute;
  bottom: calc(100% + 9px);
  z-index: 6;
  left: 0;
  min-width: 184px;
  border: 1px solid var(--border);
  padding: 5px;
  border-radius: 12px;
  background: var(--surface);
  box-shadow: var(--shadow);
  max-height: min(305px, 48dvh);
  overflow-y: auto;
}
.toolbar .menu button:not(.icon) {
  display: flex;
  width: 100%;
  justify-content: flex-start;
  color: var(--text);
  gap: 9px;
  padding: 9px 10px;
}
.toolbar button.enabled,
.shortcuts button.enabled,
.modes button {
  background: var(--tint);
  color: var(--accent);
}
.modes {
  flex-wrap: wrap;
  margin: 4px 0 7px;
}
.modes button {
  padding: 4px 9px;
  font-size: 12px;
  border-radius: 10px;
  max-width: 100%;
  white-space: normal;
  overflow-wrap: anywhere;
}
.line {
  justify-content: space-between;
  padding: 0 0 7px 6px;
  color: var(--accent);
  font-size: 12px;
}
.asset {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 7px 6px 9px;
  background: var(--soft);
  border-radius: 10px;
  font-size: 12px;
}
.asset div {
  display: grid;
  gap: 2px;
}
.asset b {
  max-width: 135px;
  color: var(--text);
  font-weight: 500;
}
.asset img {
  width: 32px;
  height: 32px;
  object-fit: cover;
  border-radius: 6px;
}
.asset .icon {
  width: 20px;
  height: 20px;
}
.asset .convert {
  font-size: 12px;
  color: var(--accent);
  padding: 4px 6px;
}
.spoken {
  padding: 3px 5px 9px;
  font-size: 12px;
  color: var(--accent);
}
.attached {
  padding: 0 0 12px;
  overflow-x: auto;
  gap: 8px;
  font-size: 12px;
}
.recording {
  padding: 6px 4px;
  gap: 10px;
  color: var(--danger);
}
.recording button:first-of-type {
  margin-left: auto;
}
.hints,
.shortcuts {
  justify-content: center;
  margin-top: 11px;
  text-align: center;
  font-size: 11.5px;
  color: var(--muted);
}
.shortcuts {
  margin-top: 20px;
  gap: 10px;
  flex-wrap: wrap;
}
.shortcuts button {
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 20px;
  padding: 8px 14px;
  color: var(--text);
}
.shortcuts button:hover {
  background: var(--hover);
}
.shortcuts svg {
  color: var(--muted);
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}
.spinning {
  animation: spin 1s linear infinite;
}
@container (max-width:680px) {
  .toolbar .count {
    display: none;
  }
  .shortcuts {
    gap: 6px;
  }
  .shortcuts button {
    padding: 7px 10px;
  }
}
</style>
