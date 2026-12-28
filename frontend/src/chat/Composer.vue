<script setup lang="ts">
import QuoteList from './QuoteList.vue'
import { label as translateUI } from '../words'
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import {
  ArrowUp,
  ListPlus,
  CornerDownRight,
  Square,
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
  Bot,
  ArrowRightLeft,
  MessageSquareText,
  Database,
  LoaderCircle,
  MessagesSquare,
} from 'lucide-vue-next'
import { nativeOwner, navigate, notify, external, alertError } from '../api'
import { useCommands, shortcutKeys, stroke, displayKey } from '../shortcuts'
import { spelling, checkSpelling, locale } from '../language'
import { sendIntent } from '../keyNames'
import { pastedMarkdown } from './paste'
import Markdown from './Markdown.vue'
import { prefs } from '../preferences'
import { openPanel } from './browser'
import type { ActionId } from './composerMenu'
import ComposerMenu from './ComposerMenu.vue'
import LibraryPicker from './LibraryPicker.vue'
import { chatDisplay } from './conversation'
import PromptEnhance from './PromptEnhance.vue'
import PromptQueue from './PromptQueue.vue'
import SkillPicker from './SkillPicker.vue'
import ProjectContext from './ProjectContext.vue'
import ProjectAttachments from './ProjectAttachments.vue'
import Dialog from './Dialog.vue'
import ComputerSettings from '../workspace/ComputerSettings.vue'
import { browserMode } from '../web'
import { Monitor, OctagonX } from 'lucide-vue-next'
import { openPicture } from './pictures'
import { attachmentDescription, attachmentURL } from './attachments'
import { voiceOptions } from './voiceOptions'
import { useDictation } from './dictation'
import type { Chat } from './useChat'

const { chat } = defineProps<{ chat: Chat }>()
function inspectDraft(event: Event) {
  openPicture(event, (id) => {
    const at = chat.attachments.findIndex((item) => item.id === id && item.type === 'image')
    if (at >= 0) chat.attachments.splice(at, 1)
  })
}
const contextStats = computed(() => {
  const lane = chat.primary
  const stats =
    chatDisplay.realtime && lane.job?.metrics?.input
      ? lane.job.metrics
      : chat.turns[0]
          ?.slice()
          .reverse()
          .find((m) => m.role === 'assistant' && m.id !== lane.job?.messageId && !!m.metadata?.bq?.input)?.metadata
          ?.bq
  const used = chat.tokenCount ?? (stats?.input ? stats.input + (stats.tokens || 0) : 0)
  const total = lane.model?.context || 0
  return { used, total, fraction: total ? Math.min(1, used / total) : 0 }
})
const field = ref<HTMLTextAreaElement>()
const picker = ref<InstanceType<typeof SkillPicker>>()
const caret = ref(0)
function moveCaret() {
  caret.value = field.value?.selectionStart ?? 0
}
function insertSkill(text: string, position: number) {
  chat.draft = text
  caret.value = position
  void nextTick(() => {
    field.value?.focus()
    field.value?.setSelectionRange(position, position)
  })
}
const files = ref<HTMLInputElement>()
const menu = ref<InstanceType<typeof ComposerMenu>>()
const enhance = ref<InstanceType<typeof PromptEnhance>>()
const library = ref(false)
const projectContext = ref(false)
const projectFiles = ref(false)
const windowsPanel = ref(false)
const sceneCount = ref(1)
const multiple = computed(
  () => chat.cast && chat.cast.members.length > 1 && chat.cast.scene.settings?.replyOrder !== 'manual'
)
const {
  toggle,
  recording,
  seconds,
  requesting,
  cancel,
  partial,
  running: dictating,
  needsEngine,
  transcribe,
} = useDictation(chat)
const hasAudio = computed(() => chat.attachments.some((file) => file.content.some((p) => p.type === 'audio')))
const sendable = computed(
  () =>
    chat.idle && !recording.value && !chat.models.loading && !!(chat.outgoing.trim() || chat.attachments.length)
)
const queueable = computed(
  () =>
    chat.active &&
    chat.promptQueue.canAdd &&
    !chat.pendingFiles &&
    !recording.value &&
    !chat.preparing &&
    !!(chat.outgoing.trim() || chat.attachments.length)
)
const scopeName = computed(() => {
  const s = chat.settings.ragSource
  return s.type === 'kb' ? chat.kb.find((b) => b.id === s.kbId)?.name || '知识库' : '对话文档'
})
const placeholder = computed(() => {
  if (chat.active && chat.promptQueue.available) {
    const keys = shortcutKeys('sendMessage')
    const key = keys[0] === 'Enter' && prefs.sendMode === 'always' ? 'Mod+Enter' : keys[0]
    return (key ? displayKey(key) : '点击按钮') + (prefs.queuePrompts ? ' 排队' : ' 打断并发送')
  }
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
const previewText = ref('')
watch(
  () => (prefs.draftPreview ? chat.outgoing : ''),
  (text, _, clear) => {
    const timer = setTimeout(() => (previewText.value = text.slice(0, 30000)), 160)
    clear(() => clearTimeout(timer))
  },
  { immediate: true }
)
let plainUntil = 0
useCommands((id, e) => {
  if (chat.panel || !chat.online) return false
  switch (id) {
    case 'startDictation':
      if (!e.isTrusted || requesting.value || chat.research) return false
      void toggle()
      break
    case 'attachFiles':
      chooseFiles()
      break
    case 'openComposerMenu':
      menu.value?.toggle()
      break
    case 'queueMessage':
    case 'steerMessage':
      if (queueable.value) void chat.enqueue(id === 'steerMessage')
      break
    default:
      return false
  }
  return true
})
function keydown(e: KeyboardEvent) {
  if (e.isComposing || e.keyCode === 229) return
  if (picker.value?.key(e)) return
  const combo = stroke(e)
  if (combo === 'Mod+Shift+V') plainUntil = Date.now() + 450
  const intent = sendIntent(
    combo,
    shortcutKeys('sendMessage'),
    chat.draft,
    prefs.sendMode,
    chat.active,
    prefs.queuePrompts
  )
  if (intent) {
    e.preventDefault()
    if (e.repeat) return
    if (queueable.value && intent !== 'send') void chat.enqueue(intent === 'steer')
    else if (sendable.value && intent === 'send') void chat.send()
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
  const html = e.clipboardData?.getData('text/html')
  if (!incoming.length && Date.now() > plainUntil && field.value) {
    const value = prefs.richPaste && html ? pastedMarkdown(html) : ''
    const content = value || e.clipboardData?.getData('text/plain') || ''
    if (
      chatDisplay.pastedTextThreshold > 0 &&
      !chat.research &&
      chat.online &&
      chat.attachments.length < 12 &&
      content.length >= chatDisplay.pastedTextThreshold &&
      content.length <= 500000 &&
      content.trim() &&
      Array.from(content).length >= chatDisplay.pastedTextThreshold
    ) {
      e.preventDefault()
      void chat.attach([new File([content], 'paste-' + Date.now() + '.txt', { type: 'text/plain' })])
      return
    }
    if (value) {
      const input = field.value
      e.preventDefault()
      input.setRangeText(value, input.selectionStart, input.selectionEnd, 'end')
      chat.draft = input.value
      moveCaret()
    }
    return
  }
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
  menu.value?.close()
  files.value?.click()
}
function insertCommand(name: string) {
  const input = field.value
  if (!input) return
  const pos = input.selectionStart
  const pre = input.value.slice(0, pos)
  const command = (pre && !/\s$/.test(pre) ? ' ' : '') + '@' + name + ' '
  input.setRangeText(command, pos, input.selectionEnd, 'end')
  insertSkill(input.value, pos + command.length)
}
function menuAction(id: ActionId) {
  switch (id) {
    case 'files':
      chooseFiles()
      break
    case 'library':
      library.value = true
      break
    case 'projectFiles':
      projectFiles.value = true
      break
    case 'context':
      projectContext.value = true
      break
    case 'computer':
      windowsPanel.value = true
      break
    case 'prompts':
      chat.show('prompts')
      break
    case 'assistant':
      chat.show('assistants')
      break
    case 'rag':
    case 'tools':
      chat.show('settings', 'tools')
      break
    case 'code':
      chat.toggleTool('codeToolsEnabled')
      break
    case 'fetch':
      chat.toggleTool('urlFetchToolsEnabled')
      break
    case 'web':
      chat.toggleTool('webFetchToolsEnabled')
      break
    case 'research':
      toggleResearch()
      break
    case 'audio':
    case 'image':
      navigate('media', { type: id })
      break
    case 'browser':
      void openPanel()
      break
    case 'connectors':
      navigate('connectors')
      break
    case 'manageSkills':
      navigate('skills')
      break
    case 'improve':
      void enhance.value?.show()
      break
    case 'compare':
      void chat.toggleCompare()
      break
    case 'export':
      chat.show('export')
      break
    case 'memory':
      navigate('settings', { tab: 'memory' })
      break
    case 'settings':
      navigate('settings', { tab: 'chat', section: 'menu' })
      break
  }
}
</script>

<template>
  <div class="composer">
    <Dialog
      v-if="windowsPanel && !browserMode && nativeOwner()"
      title="电脑操作"
      :width="580"
      @close="windowsPanel = false"
    >
      <ComputerSettings :chat="chat" @close="windowsPanel = false" />
    </Dialog>
    <p v-if="chat.primary.model?.provider?.provider_type === 'openai_codex'" class="row hint">
      正在使用 ChatGPT 套餐
      <button @click="external('https://chatgpt.com/settings/usage').catch(alertError)">管理用量</button>
    </p>
    <PromptQueue :chat="chat" />
    <LibraryPicker v-if="library" :chat="chat" @close="library = false" />
    <ProjectAttachments v-if="projectFiles && chat.projectId" :chat="chat" @close="projectFiles = false" />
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
        :disabled="!chat.idle || !!chat.outgoing.trim() || !!chat.attachments.length || recording"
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
      <div v-if="chat.projectId && chat.attachments.length" class="line">
        <button type="button" @click="projectFiles = true">
          {{
            (chat.settings.projectAttachments ?? chat.options.projectAttachments)
              ? '将共享到当前项目'
              : '仅附加到本对话'
          }}
        </button>
      </div>
      <div v-if="chat.editing" class="line">
        <span>编辑为新分支</span>
        <button class="icon" aria-label="取消编辑" @click="chat.cancelEdit"><X :size="14" /></button>
      </div>
      <QuoteList v-if="chat.quotes.length" :chat="chat" />
      <div v-if="chat.attachments.length || chat.pendingFiles" class="attached" data-picture-set>
        <div v-for="(file, i) in chat.attachments" :key="file.id" class="asset">
          <img
            v-if="file.type === 'image' && attachmentURL(file)"
            :src="attachmentURL(file)"
            :alt="file.name"
            :data-draft="file.id"
            data-picture
            tabindex="0"
            role="button"
            @click="inspectDraft($event)"
            @keydown.enter="inspectDraft($event)"
            @keydown.space="inspectDraft($event)"
          />
          <AudioLines v-else-if="file.contentType.startsWith('audio/')" :size="20" />
          <FileText v-else :size="20" />
          <div>
            <b class="truncate" :title="file.name">{{ file.name }}</b>
            <small>{{ attachmentDescription(file) }}</small>
          </div>
          <button v-if="dictating === file.id" class="convert" @click="cancel">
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
        <span v-if="partial" class="truncate">{{ partial }}</span>
        <button @click="cancel">取消</button>
        <button class="secondary" @click="toggle">完成录音</button>
      </div>
      <div v-if="prefs.draftPreview && !recording && chat.outgoing.trim() && previewText" class="draft-preview">
        <div class="between">
          <small>草稿预览{{ chat.outgoing.length > 30000 ? ' · 前 30000 个字符' : '' }}</small>
          <button class="icon" title="关闭草稿预览" @click="prefs.draftPreview = false"><X :size="14" /></button>
        </div>
        <Markdown :text="previewText" />
      </div>
      <SkillPicker
        v-if="nativeOwner() && !recording && !chat.research && !chat.temporary && !chat.cast && !chat.projectGrant"
        ref="picker"
        :project="chat.projectId"
        :text="chat.draft"
        :caret="caret"
        @select="insertSkill"
      />
      <textarea
        v-show="!recording"
        @input="moveCaret"
        @select="moveCaret"
        @click="moveCaret"
        @keyup="moveCaret"
        ref="field"
        v-model="chat.draft"
        :placeholder="translateUI(placeholder)"
        :class="{ 'first-message': !chat.hasChat }"
        rows="1"
        :lang="spelling || locale"
        :spellcheck="checkSpelling"
        aria-label="消息内容"
        :disabled="chat.preparing"
        @paste="paste"
        @keydown="keydown"
      />
      <div
        v-if="
          chat.computerGrant ||
          chat.computerActive ||
          chat.projectGrant ||
          chat.settings.ragEnabled ||
          (chat.settings.mcpEnabledForChat && chat.settings.toolsEnabled) ||
          chat.research ||
          chat.settings.json
        "
        class="modes"
      >
        <button
          v-if="chat.computerGrant"
          :disabled="chat.preparing"
          @click="chat.revokeWindow"
          title="撤销窗口授权"
        >
          <Monitor :size="14" />
          本轮窗口 · {{ chat.computerGrant.name }} · {{ chat.computerGrant.input ? '逐次确认' : '仅查看' }}
          <X :size="13" />
        </button>
        <button
          v-if="chat.computerActive"
          @click="chat.emergencyStop"
          class="danger"
          title="撤销授权并停止所有电脑操作"
        >
          <OctagonX :size="15" />
          紧急停止电脑操作
        </button>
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
        <ComposerMenu ref="menu" :chat="chat" :recording="recording" @choose="menuAction" @skill="insertCommand" />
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
          v-if="!chat.temporary"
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
        <button
          class="enabled"
          v-if="chat.settings.toolsEnabled && chat.settings.urlFetchToolsEnabled"
          @click="chat.toggleTool('urlFetchToolsEnabled')"
          title="关闭网页读取"
        >
          读取网页
        </button>
        <PromptEnhance ref="enhance" v-if="!recording && !chat.projectGrant" :chat="chat" />
        <div class="space"></div>
        <button
          v-if="chat.primary.model && prefs.contextDisplay"
          class="count"
          title="上下文用量与压缩"
          :disabled="chat.busy"
          @click="chat.countTokens"
        >
          <ScanText :size="16" />
          <span v-if="contextStats.used" class="usage-meter">
            {{ contextStats.used.toLocaleString() }}
            <span v-if="contextStats.total">/ {{ contextStats.total.toLocaleString() }}</span>
            <i v-if="contextStats.total" :style="{ width: 100 * contextStats.fraction + '%' }"></i>
          </span>
        </button>
        <button
          class="icon"
          :title="voiceOptions.dictate ? '语音听写' : '录制语音附件'"
          :aria-label="voiceOptions.dictate ? '语音听写' : '录制语音附件'"
          :class="{ enabled: recording }"
          :disabled="!chat.online || requesting || chat.research"
          @click="toggle"
        >
          <Mic :size="17" />
        </button>
        <button
          v-if="queueable"
          class="icon primary send"
          :title="prefs.queuePrompts ? '加入待发队列' : '打断并优先发送'"
          @click="chat.enqueue(!prefs.queuePrompts)"
        >
          <ListPlus v-if="prefs.queuePrompts" :size="17" />
          <CornerDownRight v-else :size="17" />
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
          :title="
            shortcutKeys('sendMessage').length
              ? '发送 (' + displayKey(shortcutKeys('sendMessage')[0]) + ')'
              : '发送'
          "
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
      <button v-if="!chat.compare && !chat.temporary" :class="{ enabled: chat.research }" @click="toggleResearch">
        <FlaskConical :size="15" />
        深入研究
      </button>
      <button v-else-if="chat.compare" @click="chat.toggleCompare()">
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
.usage-meter {
  font-size: 11px;
  line-height: 1.6;
  position: relative;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.usage-meter i {
  position: absolute;
  height: 2px;
  left: 0;
  bottom: 0;
  background: var(--accent);
  border-radius: 4px;
}
@container (max-width:770px) {
  .usage-meter span {
    display: none;
  }
}
.draft-preview {
  max-height: min(25vh, 240px);
  overflow: auto;
  padding: 8px 14px 12px;
  margin: 0 0 6px;
  border-bottom: 1px solid var(--border);
}
.draft-preview small {
  color: var(--muted);
}
.draft-preview :deep(.markdown) {
  font-size: 13px;
}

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
