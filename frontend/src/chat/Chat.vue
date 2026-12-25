<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  ArrowRight,
  ArrowRightLeft,
  ChevronDown,
  Cloud,
  Cpu,
  Download,
  Folder,
  History,
  LoaderCircle,
  Power,
  PowerOff,
  RefreshCw,
  Search,
  SlidersHorizontal,
  SquarePen,
  UploadCloud,
  UsersRound,
} from 'lucide-vue-next'
import { navigate, route } from '../api'
import { previewSplash, draftNotice } from '../models/splash'
import { localSplash } from './models'
import { useChat } from './useChat'
import Composer from './Composer.vue'
import Timeline from './Timeline.vue'
import ModelChooser from './ModelChooser.vue'
import HistoryPanel from './History.vue'
import ImportHistory from './ImportHistory.vue'
import ChatSettings from './ChatSettings.vue'
import Utilities from './Utilities.vue'
import Shelf from './Shelf.vue'
import SceneDialog from './SceneDialog.vue'

const chat = useChat()
const drag = ref(false)
const timelines = ref<InstanceType<typeof Timeline>[]>([])
const recent = computed(() =>
  chat.threads
    .filter((t) => !t.archived && t.modelType !== 'model2' && (!t.sleepUntil || t.sleepUntil < Date.now()))
    .slice(0, 3)
)
function drop(e: DragEvent) {
  drag.value = false
  if (e.dataTransfer?.files.length) void chat.attach(Array.from(e.dataTransfer.files))
}
function keyboard(e: KeyboardEvent) {
  if (route.page !== 'chat' || e.isComposing || e.defaultPrevented || chat.panel) return
  if (e.metaKey || e.ctrlKey) {
    if (e.key.toLowerCase() === 'n') {
      e.preventDefault()
      chat.fresh()
    }
    if (e.shiftKey && e.key.toLowerCase() === 'h') {
      e.preventDefault()
      chat.show('history')
    }
    if (e.key.toLowerCase() === 'f' && chat.hasChat) {
      e.preventDefault()
      chat.show('search')
    }
  }
  if (e.key === 'Escape' && chat.active) {
    e.preventDefault()
    void chat.stop()
  }
}
function jump(id: string, index: number) {
  chat.close()
  timelines.value[index]?.jump(id)
}
onMounted(() => document.addEventListener('keydown', keyboard))
onBeforeUnmount(() => document.removeEventListener('keydown', keyboard))
const splashHint = ref('')
watch(() => {
  const m = chat.primary.model
  return m && localSplash(m) && !chat.models.loaded(m) && !chat.models.loading && route.page === 'chat' ? m : undefined
}, async (model, _, cleanup) => {
  splashHint.value = ''
  if (!model) return
  const request = new AbortController()
  cleanup(() => request.abort())
  try {
    const plan = await previewSplash({ model_path: model.id, gguf_variant: model.quant, use_saved_settings: true }, request.signal)
    if (!request.signal.aborted) splashHint.value = plan.splash_reason || draftNotice(plan)
  } catch (err) {
    if (!request.signal.aborted) splashHint.value = String(err)
  }
}, { immediate: true })
</script>

<template>
  <main
    class="chat"
    @dragover.prevent="drag = !!$event.dataTransfer?.types.includes('Files')"
    @dragleave.self="drag = false"
    @drop.prevent="drop"
  >
    <header class="chat-tools">
      <button class="icon" title="历史对话 (⌘⇧H)" aria-label="历史对话" @click="chat.show('history')">
        <History :size="18" />
      </button>
      <button
        class="icon"
        title="新建对话 (⌘N)"
        aria-label="新建对话"
        :disabled="!chat.idle"
        @click="chat.fresh()"
      >
        <SquarePen :size="17" />
      </button>
      <span class="divider"></span>
      <div v-if="!chat.compare" class="model-holder">
        <button class="choose" :disabled="chat.busy" @click="chat.choose()">
          <component :is="chat.primary.model?.provider ? Cloud : Cpu" :size="16" />
          <b class="truncate">{{ chat.primary.model?.name || '选择模型' }}</b>
          <span v-if="chat.primary.model?.quant" class="badge">{{ chat.primary.model.quant }}</span>
          <ChevronDown :size="14" />
        </button>
        <button
          v-if="chat.primary.model && !chat.primary.model.provider && !chat.models.loading"
          class="state"
          :class="{ loaded: chat.models.loaded(chat.primary.model) }"
          :disabled="chat.busy"
          :title="chat.models.loaded(chat.primary.model) ? '卸载模型' : '立即加载模型'"
          @click="
            chat.models.loaded(chat.primary.model)
              ? chat.models.unload(chat.primary.model)
              : chat.models.load(chat.primary.model)
          "
        >
          <span></span>
          {{ chat.models.loaded(chat.primary.model) ? '已加载' : '加载' }}
        </button>
      </div>
      <span v-else class="pair-label">双模型对比</span>
      <button
        v-if="chat.project"
        class="project truncate"
        :title="chat.project.name"
        @click="chat.editProject(chat.project)"
      >
        <Folder :size="14" />
        {{ chat.project.name }}
      </button>
      <template v-if="chat.cast">
        <button
          class="scene"
          title="管理对话成员"
          aria-label="管理对话成员"
          :disabled="!chat.idle"
          @click="chat.show('scene')"
        >
          <UsersRound :size="16" />
          <span v-if="chat.cast.members.length === 1" class="truncate">{{ chat.cast.speaker?.name }}</span>
        </button>
        <select
          v-if="chat.cast.members.length > 1"
          :value="chat.cast.speaker?.id"
          class="speaker"
          aria-label="发言角色"
          :disabled="!chat.idle"
          @change="
            chat.speakAs(chat.cast.members.find((m) => m.id === ($event.target as HTMLSelectElement).value))
          "
        >
          <option v-for="m in chat.cast.members" :key="m.id" :value="m.id">{{ m.name }}</option>
        </select>
      </template>
      <div class="space"></div>
      <button
        v-if="chat.hasChat"
        class="icon"
        title="对话内查找 (⌘F)"
        aria-label="对话内查找"
        @click="chat.show('search')"
      >
        <Search :size="17" />
      </button>
      <button v-if="chat.hasChat" class="icon" title="导出对话" aria-label="导出对话" @click="chat.show('export')">
        <Download :size="17" />
      </button>
      <button
        :class="{ active: chat.compare }"
        title="双模型对比"
        aria-label="双模型对比"
        :aria-pressed="chat.compare"
        :disabled="!chat.idle"
        @click="chat.toggleCompare()"
      >
        <ArrowRightLeft :size="16" />
        <span class="label">对比</span>
      </button>
      <button title="推理参数" aria-label="推理参数" @click="chat.show('settings')">
        <SlidersHorizontal :size="16" />
        <span class="label">参数</span>
      </button>
    </header>
    <div v-if="chat.primary.model?.engineReason && !chat.models.loaded(chat.primary.model)" class="load">{{ chat.primary.model.engineReason }}</div>
    <div v-if="splashHint" class="load">{{ splashHint }}</div>
    <div v-if="chat.models.loading" class="load row">
      <LoaderCircle class="spin" :size="15" />
      <span class="truncate">{{ chat.models.loading.phase }} {{ chat.models.loading.model.name }}</span>
      <progress :value="chat.models.loading.fraction || undefined" max="1"></progress>
      <button :disabled="chat.models.loading.stopping" @click="chat.models.cancelLoad">取消</button>
    </div>
    <div v-if="chat.loadError" class="load issue row">
      <span>{{ chat.loadError }}</span>
      <button @click="chat.enter(route.params)">
        <RefreshCw :size="14" />
        重新连接
      </button>
    </div>
    <div v-if="chat.compare" class="compare-bar">
      <div v-for="(lane, i) in chat.lanes" :key="i">
        <button class="choose" :disabled="chat.busy" @click="chat.choose(i)">
          <span class="model-letter">{{ i ? 'B' : 'A' }}</span>
          <b class="truncate">{{ lane.model?.name || '选择模型' }}</b>
          <span v-if="lane.model?.quant" class="badge">{{ lane.model.quant }}</span>
          <ChevronDown :size="14" />
        </button>
        <button
          v-if="lane.model && !lane.model.provider && !chat.models.loading"
          class="icon"
          :disabled="chat.busy"
          :title="chat.models.loaded(lane.model) ? '卸载模型' : '加载模型'"
          @click="
            chat.models.loaded(lane.model) ? chat.models.unload(lane.model) : chat.models.load(lane.model, true)
          "
        >
          <PowerOff v-if="chat.models.loaded(lane.model)" :size="14" />
          <Power v-else :size="14" />
        </button>
      </div>
    </div>
    <div v-if="chat.opening" class="opening row">
      <LoaderCircle class="spin" :size="15" />
      打开对话中
    </div>
    <div v-else class="body" :class="{ welcome: !chat.hasChat }">
      <div v-if="!chat.hasChat" class="hero">
        <svg class="mark" xmlns="http://www.w3.org/2000/svg" viewBox="0 0 56 48" fill="none" aria-hidden="true">
          <path
            d="M11 7h20a8 8 0 0 1 8 8v10a8 8 0 0 1-8 8H19L9 40v-7a8 8 0 0 1-6-8V15a8 8 0 0 1 8-8Z"
            fill="currentColor"
            opacity=".16"
          />
          <path
            d="M22 11h20a9 9 0 0 1 9 9v8a9 9 0 0 1-6 8.5V44l-10-7H22a9 9 0 0 1-9-9v-8a9 9 0 0 1 9-9Z"
            fill="currentColor"
          />
          <g stroke="var(--surface)" stroke-width="2.4" stroke-linecap="round">
            <path d="M22 23v2m5-5v8m5-11v14m5-11v8m5-5v2" />
          </g>
        </svg>
        <h1>
          {{
            chat.compare ? '对比两种模型的回答' : chat.cast?.speaker?.name || chat.project?.name || '想聊点什么？'
          }}
        </h1>
        <div v-if="!chat.online" class="callout">
          <button @click="navigate('runtime')">
            {{ chat.initialising ? '正在连接运行环境' : '查看运行环境' }}
            <ArrowRight :size="14" />
          </button>
        </div>
        <div v-else-if="!chat.primary.model && !chat.compare" class="callout">
          <button @click="chat.choose()">选择已有模型</button>
          <span>或</span>
          <button @click="navigate('models')">
            前往模型库
            <ArrowRight :size="13" />
          </button>
        </div>
        <p v-else-if="chat.compare">同一条消息，两段独立的对话历史。</p>
        <p v-else-if="chat.primary.model?.provider">消息将发往 {{ chat.primary.model.provider.display_name }}</p>
        <p v-else-if="chat.primary.model">
          {{ chat.primary.model.name }} ·
          {{ chat.models.loaded(chat.primary.model) ? '本地运行中' : '发送时加载' }}
        </p>
      </div>
      <div v-else class="panes" :class="{ paired: chat.compare }">
        <Timeline
          v-for="(lane, i) in chat.lanes"
          :key="lane.thread?.id || i"
          ref="timelines"
          :chat="chat"
          :lane="lane"
          :index="i"
        />
      </div>
      <div class="editor"><Composer :chat="chat" /></div>
      <div v-if="!chat.hasChat && chat.cast?.speaker?.assistant?.starters?.length" class="recent">
        <button
          v-for="s in chat.cast.speaker.assistant.starters"
          :key="s"
          @click="
            () => {
              chat.draft = s
              chat.focus()
            }
          "
        >
          <ArrowRight :size="14" />
          <span class="truncate">{{ s }}</span>
        </button>
      </div>
      <div v-else-if="!chat.hasChat && !chat.compare && recent.length" class="recent">
        <div class="row">
          <span>继续对话</span>
          <button @click="chat.show('history')">
            全部记录
            <ArrowRight :size="13" />
          </button>
        </div>
        <button v-for="t in recent" :key="t.id" @click="chat.openThread(t.id)">
          <History :size="14" />
          <span class="truncate">{{ t.title }}</span>
          <time>
            {{
              new Date(t.updatedAt || t.createdAt).toLocaleDateString('zh-CN', { month: 'short', day: 'numeric' })
            }}
          </time>
        </button>
      </div>
    </div>
    <div v-if="drag" class="drop">
      <UploadCloud :size="31" />
      松开以添加附件
    </div>
    <ModelChooser v-if="chat.panel === 'choose'" :chat="chat" />
    <ImportHistory v-if="chat.panel === 'import'" :chat="chat" />
    <HistoryPanel v-if="chat.panel === 'history'" :chat="chat" />
    <ChatSettings v-if="chat.panel === 'settings'" :chat="chat" />
    <Utilities v-if="['search', 'export', 'project'].includes(chat.panel)" :chat="chat" @jump="jump" />
    <SceneDialog
      v-if="chat.panel === 'scene' && chat.cast"
      :scene="chat.cast.scene"
      @changed="chat.reloadScene"
      @close="chat.close"
    />
    <Shelf v-if="chat.panel === 'prompts' || chat.panel === 'assistants'" :chat="chat" />
  </main>
</template>

<style scoped>
.chat {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  overflow: hidden;
  background: var(--bg);
  position: relative;
  color: var(--text);
}
.chat-tools,
.model-holder,
.compare-bar > div {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
.chat-tools {
  padding: 13px 22px;
  flex: none;
  min-height: 58px;
}
.chat-tools button {
  flex: none;
  color: var(--muted);
  font-size: 13px;
  gap: 7px;
  font-weight: 500;
}
.chat-tools button:hover {
  color: var(--text);
}
.chat-tools .active {
  color: var(--accent);
  background: var(--tint);
}
.space {
  flex: 1;
}
.scene {
  min-width: 32px;
  max-width: 145px;
  color: var(--accent);
}
.speaker {
  max-width: 145px;
  font-size: 12px;
}
.divider {
  flex: none;
  width: 1px;
  height: 17px;
  background: var(--border);
  margin: 0 7px;
}
.model-holder {
  max-width: 53%;
}
.chat-tools .choose,
.choose {
  min-width: 0;
  flex: 0 1 auto;
  color: var(--text);
  max-width: 100%;
  font-size: 14px;
}
.choose b {
  font-weight: 550;
  min-width: 0;
}
.choose .badge {
  font-size: 11px;
  padding: 3px 7px;
}
.choose svg {
  flex: none;
  color: var(--muted);
}
.state,
.pair-label,
.project {
  font-size: 12px !important;
}
.state span {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
}
.chat-tools .loaded,
.pair-label {
  color: var(--accent);
}
.chat-tools .project {
  max-width: 18%;
  min-width: 0;
  flex: 0 1 auto;
}
.load {
  flex: none;
  padding: 6px 26px;
  color: var(--muted);
  font-size: 12px;
  background: var(--soft);
}
.load progress {
  height: 5px;
  accent-color: var(--accent);
}
.load button {
  color: var(--accent);
  margin-left: auto;
  font-size: 12px;
}
.issue {
  color: var(--danger);
  max-height: 120px;
  overflow: auto;
  overflow-wrap: anywhere;
}
.issue button {
  flex: none;
}
.opening {
  margin: auto;
  color: var(--muted);
}
.body {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  padding-bottom: 15px;
}
.welcome {
  justify-content: safe center;
  padding: 30px 0 clamp(72px, 16vh, 178px);
  overflow: auto;
}
.hero {
  text-align: center;
  margin: 0 auto 27px;
  padding: 0 24px;
  max-width: 90%;
}
.hero h1 {
  font-size: clamp(26px, 3.4cqw, 35px);
  line-height: 1.35;
  font-weight: 620;
  letter-spacing: -0.04em;
  overflow-wrap: anywhere;
}
.mark {
  width: 52px;
  height: 46px;
  color: var(--accent);
  margin-bottom: 13px;
}
.hero .callout,
.hero p {
  font-size: 13px;
  color: var(--muted);
  margin: 9px 0 0;
  line-height: 1.6;
  overflow-wrap: anywhere;
}
.callout {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 2px;
}
.callout button {
  color: var(--accent);
  padding: 3px 5px;
  font-size: 13px;
  display: inline-flex;
  font-weight: 500;
}
.panes,
.compare-bar {
  width: 100%;
  display: grid;
  grid-template-columns: minmax(0, 1fr);
}
.panes {
  flex: 1;
  min-height: 0;
}
.paired,
.compare-bar {
  grid-template-columns: repeat(2, minmax(0, 1fr));
}
.paired > :nth-child(2),
.compare-bar > div:nth-child(2) {
  border-left: 1px solid var(--border);
}
.compare-bar {
  flex: none;
  border-bottom: 1px solid var(--border);
  padding-bottom: 8px;
}
.compare-bar > div {
  justify-content: center;
  padding: 0 16px;
}
.model-letter {
  display: inline-grid;
  place-items: center;
  flex: none;
  min-width: 21px;
  height: 21px;
  color: var(--accent);
  background: var(--tint);
  border-radius: 6px;
  font-size: 12px;
  font-weight: 600;
}
.editor {
  width: min(824px, calc(100% - 56px));
  flex: none;
  padding-top: 10px;
}
.welcome .editor,
.recent {
  width: min(736px, calc(100% - 76px));
  padding: 0;
}
.recent {
  margin-top: 43px;
  font-size: 12px;
  color: var(--muted);
  line-height: 1.5;
}
.recent > div {
  justify-content: space-between;
  margin-left: 9px;
  margin-bottom: 4px;
}
.recent > div button {
  font-size: 12px;
  color: var(--muted);
  padding: 5px 9px;
}
.recent > button {
  width: 100%;
  justify-content: flex-start;
  gap: 10px;
  padding: 8px 9px;
  color: var(--text);
  font-size: 13px;
}
.recent > button svg,
.recent time {
  color: var(--muted);
  flex: none;
}
.recent time {
  margin-left: auto;
  font-size: 12px;
}
.drop {
  pointer-events: none;
  position: absolute;
  inset: 12px;
  z-index: 8;
  display: flex;
  flex-direction: column;
  gap: 10px;
  align-items: center;
  justify-content: center;
  background: color-mix(in srgb, var(--tint) 93%, transparent);
  color: var(--accent);
  border: 2px dashed var(--accent);
  border-radius: 18px;
}
@keyframes spin {
  to {
    transform: rotate(360deg);
  }
}
.spin {
  animation: spin 1s linear infinite;
}
@container (max-width:880px) {
  .label {
    display: none;
  }
  .chat-tools {
    padding: 10px 14px;
  }
  .model-holder {
    max-width: 45%;
  }
  .chat-tools .project {
    display: none;
  }
}
@container (max-width:650px) {
  .state,
  .choose .badge {
    display: none;
  }
  .editor,
  .welcome .editor,
  .recent {
    width: calc(100% - 28px);
  }
}
@media (max-height: 735px) {
  .welcome {
    padding-bottom: 44px;
  }
  .recent {
    margin-top: 22px;
  }
  .hero {
    margin-bottom: 18px;
  }
}
</style>
