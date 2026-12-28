<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { Bot, ImagePlus, Plus, Save, Trash2, UserRound, X } from 'lucide-vue-next'
import { alertError, api, blobURL, confirmAction, notify } from '../api'
import { useModels } from './models'
import { keyOf } from './protocol'
import type { Person, CharacterVoice } from './people'
import type { Knowledge, Mcp } from './useChat'
import LocalVoice from './LocalVoice.vue'
import { useSpeech } from './speech'
import Dialog from './Dialog.vue'

import Lorebook from './Lorebook.vue'
const props = defineProps<{ item?: Person; assistant: boolean }>()
const emit = defineEmits<{ close: []; saved: [item: Person] }>()
const title = props.assistant ? '助手' : '角色'
const saving = ref(false)
const original = props.item
const value = reactive<Person>(JSON.parse(JSON.stringify(original || { id: '', name: '' })))
const assistant = reactive(value.assistant || {})
const voice = reactive<CharacterVoice>(value.voice || {})
const depth = reactive(value.depthPrompt || { role: 'system', depth: 4, prompt: '' })
const model = reactive(value.model || { id: assistant.preferredModel || '', variant: '' })
const options = reactive(useModels())
const tags = ref((value.tags || []).join('，'))
const greetings = ref(value.alternateGreetings || [])
const starters = ref(assistant.starters || [])
const book = ref(value.characterBook ? JSON.stringify(value.characterBook, null, 2) : '')
const avatar = ref<File>()
const preview = ref('')
const removeAvatar = ref(false)
const file = ref<HTMLInputElement>()
const sources = ref<Knowledge[]>([])
const servers = ref<Mcp[]>([])
const narrator = useSpeech(() => undefined)
const tryVoice = () =>
  narrator.audio(
    {
      id: 'preview',
      threadId: 'preview',
      createdAt: Date.now(),
      role: 'assistant',
      content: [
        { type: 'text', text: (value.firstMes || '你好，我是' + (value.name || '你的助手') + '。').slice(0, 450) },
      ],
    },
    voice.engine ? { ...voice } : undefined
  )
const systemVoices = ref<SpeechSynthesisVoice[]>([])
const pane = ref('basic')
const sections = computed(() => [
  { id: 'basic', name: '基本信息' },
  { id: 'speech', name: props.assistant ? '开场建议' : '情景与开场' },
  { id: 'behavior', name: props.assistant ? '模型与工具' : '模型与设定' },
  { id: 'voice', name: '朗读音色' },
  ...(!props.assistant ? [{ id: 'metadata', name: '卡片信息' }] : []),
])
const switches = {
  webSearch: '联网搜索',
  webFetch: '抓取网页',
  deepResearch: '深入研究',
  codeTools: '代码工具',
  mcpTools: 'MCP 工具',
  thinking: '思考模式',
} as const
const sampling = [
  { key: 'temperature', name: '温度', min: 0, max: 2, step: 0.05 },
  { key: 'topP', name: 'Top P', min: 0, max: 1, step: 0.01 },
  { key: 'topK', name: 'Top K', min: -1, max: 100, step: 1 },
  { key: 'minP', name: 'Min P', min: 0, max: 1, step: 0.01 },
  { key: 'repetitionPenalty', name: '重复惩罚', min: 1, max: 2, step: 0.01 },
  { key: 'presencePenalty', name: '存在惩罚', min: 0, max: 2, step: 0.01 },
] as const
const root = '/api/characters'
const url = (id: string) => root + '/' + encodeURIComponent(id)
const image = computed(
  () =>
    preview.value ||
    (!removeAvatar.value && value.hasAvatar
      ? blobURL(url(value.id) + '/avatar?rev=' + (value.avatarRev || 0))
      : '')
)
const config = () =>
  JSON.stringify([
    value,
    assistant,
    depth,
    voice,
    model,
    tags.value,
    greetings.value,
    starters.value,
    book.value,
    avatar.value?.name,
    removeAvatar.value,
  ])
const initial = config()
function fetchDevices() {
  systemVoices.value = window.speechSynthesis?.getVoices() || []
}
onMounted(async () => {
  fetchDevices()
  window.speechSynthesis?.addEventListener('voiceschanged', fetchDevices)
  void options.refresh()
  const [kb, mcp] = await Promise.allSettled([
    api<{ knowledgeBases: Knowledge[] }>('/api/rag/knowledge-bases'),
    api<Mcp[]>('/api/mcp/servers/'),
  ])
  if (kb.status === 'fulfilled') sources.value = kb.value.knowledgeBases
  if (mcp.status === 'fulfilled') servers.value = mcp.value.filter((m) => m.is_enabled)
})
onBeforeUnmount(() => {
  if (preview.value) URL.revokeObjectURL(preview.value)
  window.speechSynthesis?.removeEventListener('voiceschanged', fetchDevices)
})
function useAvatar(f?: File) {
  if (f && f.size > 20 * 1024 * 1024) {
    notify('头像最多支持 20 MB。', 'error')
    return
  }
  if (preview.value) URL.revokeObjectURL(preview.value)
  avatar.value = f
  preview.value = f ? URL.createObjectURL(f) : ''
  removeAvatar.value = !f && !!value.hasAvatar
}
function avatarChosen(e: Event) {
  const input = e.target as HTMLInputElement
  if (input.files?.[0]) useAvatar(input.files[0])
  input.value = ''
}
async function close() {
  if (saving.value) return
  if (config() === initial || (await confirmAction('关闭编辑器会放弃当前修改。', '放弃修改？'))) emit('close')
}
function toggleServer(id: string) {
  const current = assistant.mcpServers || []
  assistant.mcpServers = current.includes(id) ? current.filter((x) => x !== id) : [...current, id]
}
function compact(obj: object) {
  return Object.fromEntries(Object.entries(obj).filter(([, v]) => v !== undefined && v !== null && v !== ''))
}
function payload() {
  let characterBook: Person['characterBook']
  if (book.value.trim()) {
    characterBook = JSON.parse(book.value)
    if (!characterBook || !Array.isArray(characterBook.entries)) throw new Error('世界书需要包含 entries 数组。')
  }
  const clear: string[] = []
  const modelId = model.id.trim()
  const speaker = voice.engine ? compact(voice) : undefined
  const language = props.assistant ? assistant.replyLanguage : undefined
  if (!speaker && original?.voice) clear.push('voice')
  if (!modelId && original?.model) clear.push('model')
  if (!depth.prompt.trim() && original?.depthPrompt) clear.push('depthPrompt')
  if (!characterBook && original?.characterBook) clear.push('characterBook')
  return {
    name: value.name.trim(),
    description: value.description,
    systemPrompt: value.systemPrompt,
    tags: tags.value
      .split(/[,，、\n]/)
      .map((s) => s.trim())
      .filter(Boolean),
    creatorNotes: value.creatorNotes,
    favorite: value.favorite,
    creator: value.creator,
    characterVersion: value.characterVersion,
    model: modelId ? { id: modelId, variant: model.variant?.trim() || undefined } : undefined,
    voice: speaker,
    clear: value.id ? clear : undefined,
    ...(props.assistant
      ? {
          firstMes: value.firstMes,
          assistant: compact({
            ...assistant,
            emoji: assistant.emoji?.trim(),
            starters: starters.value.filter((s) => s.trim()),
            replyLanguage: language?.trim(),
            preferredModel: modelId || undefined,
          }),
        }
      : {
          personality: value.personality,
          scenario: value.scenario,
          firstMes: value.firstMes,
          mesExample: value.mesExample,
          postHistoryInstructions: value.postHistoryInstructions,
          alternateGreetings: greetings.value.filter((s) => s.trim()),
          characterBook,
          depthPrompt: depth.prompt.trim() ? depth : undefined,
          talkativeness: value.talkativeness,
        }),
  }
}
async function save() {
  if (saving.value || !value.name.trim()) return
  saving.value = true
  try {
    let saved = await api<Person>(value.id ? url(value.id) : root, payload(), value.id ? 'PATCH' : 'POST')
    value.id = saved.id
    if (avatar.value || removeAvatar.value) {
      try {
        saved = await api<Person>(url(saved.id) + '/avatar', avatar.value, avatar.value ? 'PUT' : 'DELETE')
      } catch (e) {
        notify('信息已保存，头像未更新。请重试。', 'info')
        throw e
      }
    }
    notify(title + '已保存')
    emit('saved', saved)
  } catch (e) {
    alertError(e)
  } finally {
    saving.value = false
  }
}
</script>
<template>
  <Dialog :title="(value.id ? '编辑' : '新建') + title" :width="730" @close="close">
    <div class="form" @keydown.meta.s.prevent="save()" @keydown.ctrl.s.prevent="save()">
      <nav>
        <button
          v-for="s in sections"
          :key="s.id"
          :aria-pressed="pane === s.id"
          :class="{ selected: pane === s.id }"
          @click="pane = s.id"
        >
          {{ s.name }}
        </button>
      </nav>
      <fieldset v-if="pane === 'basic'" :disabled="saving">
        <div class="row introduction">
          <button class="avatar" title="更换头像" @click="file?.click()">
            <img v-if="image" :src="image" alt="头像" />
            <span v-else-if="props.assistant && assistant.emoji">{{ assistant.emoji }}</span>
            <component v-else :is="props.assistant ? Bot : UserRound" :size="28" :stroke-width="1.6" />
          </button>
          <div>
            <div class="row">
              <button class="secondary" @click="file?.click()">
                <ImagePlus :size="14" />
                上传头像
              </button>
              <button v-if="image" class="icon danger" title="移除头像" @click="useAvatar()">
                <Trash2 :size="14" />
              </button>
            </div>
            <input ref="file" type="file" accept="image/png,image/jpeg,image/webp" hidden @change="avatarChosen" />
          </div>
          <label class="row favorite">
            <input v-model="value.favorite" type="checkbox" />
            收藏
          </label>
        </div>
        <div class="row names">
          <label>
            名称
            <input autofocus v-model="value.name" maxlength="200" :placeholder="title + '名称'" />
          </label>
          <label v-if="props.assistant">
            图标
            <input v-model="assistant.emoji" maxlength="16" placeholder="Emoji" />
          </label>
        </div>
        <label v-if="props.assistant">
          简介
          <input v-model="value.creatorNotes" placeholder="描述助手的用途" />
        </label>
        <label>
          {{ props.assistant ? '助手指令' : '角色描述' }}
          <textarea
            v-model="value.description"
            :rows="props.assistant ? 7 : 4"
            maxlength="200000"
            :placeholder="props.assistant ? '说明职责、工作方式、输出格式和限制。' : '介绍角色的背景与身份。'"
          ></textarea>
        </label>
        <label v-if="!props.assistant">
          性格
          <textarea v-model="value.personality" rows="3" maxlength="200000"></textarea>
        </label>
        <label>
          标签
          <input v-model="tags" placeholder="多个标签用逗号分隔" />
        </label>
      </fieldset>
      <fieldset v-if="pane === 'speech'" :disabled="saving">
        <template v-if="props.assistant">
          <label>
            回复语言
            <input v-model="assistant.replyLanguage" maxlength="200" placeholder="跟随提问语言" />
          </label>
          <div class="between">
            <b>开场建议 · {{ starters.length }} / 8</b>
            <button class="secondary" :disabled="starters.length >= 8" @click="starters.push('')">
              <Plus :size="14" />
              添加
            </button>
          </div>
          <label>
            开场白
            <textarea v-model="value.firstMes" rows="3" placeholder="新对话中助手发送的第一条消息"></textarea>
          </label>
          <p class="hint" v-if="!starters.length">开场建议会显示在新对话的输入框下方。</p>
          <div v-for="(_, i) in starters" :key="i" class="row">
            <textarea
              v-model="starters[i]"
              :aria-label="'开场建议 ' + (i + 1)"
              maxlength="500"
              rows="2"
              placeholder="示例问题"
            ></textarea>
            <button class="icon" title="移除建议" @click="starters.splice(i, 1)"><X :size="14" /></button>
          </div>
        </template>
        <template v-else>
          <p class="hint" v-pre>在描述、场景和开场白中，可用 {{ char }} 指代角色，{{ user }} 指代你的身份。</p>
          <label>
            场景
            <textarea v-model="value.scenario" rows="3"></textarea>
          </label>
          <label>
            开场白
            <textarea v-model="value.firstMes" rows="4"></textarea>
          </label>
          <div class="between">
            <b>备选开场白</b>
            <button class="secondary" :disabled="greetings.length >= 64" @click="greetings.push('')">
              <Plus :size="14" />
              添加
            </button>
          </div>
          <div v-for="(_, i) in greetings" :key="i" class="row">
            <textarea v-model="greetings[i]" :aria-label="'备选开场白 ' + (i + 1)" rows="3"></textarea>
            <button class="icon" title="移除" @click="greetings.splice(i, 1)"><X :size="14" /></button>
          </div>
          <label>
            示例对话
            <textarea v-model="value.mesExample" rows="5"></textarea>
          </label>
          <label>
            发言频率 {{ value.talkativeness ?? 0.5 }}
            <input v-model.number="value.talkativeness" type="range" min="0" max="1" step=".05" />
          </label>
        </template>
      </fieldset>
      <fieldset v-if="pane === 'behavior'" :disabled="saving">
        <div class="models">
          <label>
            首选模型
            <input v-model="model.id" list="person-models" maxlength="1000" placeholder="沿用当前模型" />
          </label>
          <label>
            量化版本
            <input v-model="model.variant" placeholder="自动" />
          </label>
        </div>
        <datalist id="person-models">
          <option v-for="m in options.choices" :key="keyOf(m) + (m.quant || '')" :value="keyOf(m)">
            {{ m.provider?.display_name || m.name }} {{ m.quant }}
          </option>
        </datalist>
        <label>
          系统提示词
          <textarea v-model="value.systemPrompt" rows="3"></textarea>
        </label>
        <template v-if="props.assistant">
          <div class="triple">
            <label v-for="s in sampling" :key="s.key">
              {{ s.name }}
              <input
                v-model.number="assistant[s.key]"
                type="number"
                :min="s.min"
                :max="s.max"
                :step="s.step"
                placeholder="默认"
              />
            </label>
            <label>
              上下文消息数
              <input
                v-model.number="assistant.contextMessages"
                type="number"
                min="1"
                max="200"
                placeholder="默认"
              />
            </label>
            <label>
              知识库
              <select v-model="assistant.knowledgeBaseId">
                <option value="">无</option>
                <option v-for="s in sources" :key="s.id" :value="s.id">{{ s.name }}</option>
              </select>
            </label>
            <label>
              思考强度
              <select v-model="assistant.thinkingEffort">
                <option :value="undefined">默认</option>
                <option v-for="k in ['minimal', 'low', 'medium', 'high', 'xhigh', 'max']" :key="k">{{ k }}</option>
              </select>
            </label>
          </div>
          <div class="triple">
            <label v-for="(name, key) in switches" :key="key">
              {{ name }}
              <select v-model="assistant[key]">
                <option :value="undefined">默认</option>
                <option :value="true">开启</option>
                <option :value="false">关闭</option>
              </select>
            </label>
          </div>
          <div v-if="assistant.mcpTools" class="servers">
            <label v-for="server in servers" :key="server.id" class="row">
              <input
                type="checkbox"
                :checked="assistant.mcpServers?.includes(server.id)"
                @change="toggleServer(server.id)"
              />
              {{ server.display_name }}
            </label>
            <p class="hint" v-if="!servers.length">请先在连接器中启用 MCP 服务。</p>
          </div>
        </template>
        <template v-else>
          <label>
            对话后指令
            <textarea v-model="value.postHistoryInstructions" rows="3"></textarea>
          </label>
          <label>
            固定深度提示词
            <textarea v-model="depth.prompt" rows="3"></textarea>
          </label>
          <div class="models">
            <label>
              身份
              <select v-model="depth.role">
                <option value="system">系统</option>
                <option value="user">用户</option>
                <option value="assistant">助手</option>
              </select>
            </label>
            <label>
              深度
              <input v-model.number="depth.depth" type="number" min="0" max="100" />
            </label>
          </div>
          <Lorebook v-model="book" />
        </template>
      </fieldset>
      <fieldset v-if="pane === 'voice'" :disabled="saving">
        <label>
          朗读引擎
          <select v-model="voice.engine">
            <option :value="undefined">默认</option>
            <option value="system">系统语音</option>
            <option value="local">本地语音模型</option>
            <option value="custom">已连接的服务商</option>
          </select>
        </label>
        <label v-if="voice.engine === 'system'">
          系统声音
          <select v-model="voice.systemVoiceURI">
            <option value="">跟随系统</option>
            <option v-for="v in systemVoices" :key="v.voiceURI" :value="v.voiceURI">
              {{ v.name }} · {{ v.lang }}
            </option>
          </select>
        </label>
        <LocalVoice v-if="voice.engine === 'local'" :voice="voice" />
        <template v-if="voice.engine === 'custom'">
          <label>
            服务商
            <select v-model="voice.providerId">
              <option v-for="p in options.providers" :key="p.id" :value="p.id">{{ p.display_name }}</option>
            </select>
          </label>
          <label>
            模型 ID
            <input v-model="voice.providerModel" />
          </label>
          <label>
            音色 ID
            <input v-model="voice.providerVoice" />
          </label>
          <label>
            朗读要求
            <textarea v-model="voice.providerInstructions" rows="2"></textarea>
          </label>
        </template>
        <div v-if="voice.engine" class="models">
          <label>
            语速
            <input v-model.number="voice.rate" type="number" min=".5" max="2" step=".1" placeholder="1.0" />
          </label>
          <label v-if="voice.engine === 'system'">
            音高
            <input v-model.number="voice.pitch" type="number" min="0" max="2" step=".1" placeholder="1.0" />
          </label>
        </div>
        <div class="row">
          <button type="button" class="secondary" @click="tryVoice">
            {{ narrator.voiceId.value ? '停止试听' : '试听角色声音' }}
          </button>
        </div>
      </fieldset>
      <fieldset v-if="pane === 'metadata'" :disabled="saving">
        <label>
          创建者
          <input v-model="value.creator" maxlength="200" />
        </label>
        <label>
          版本
          <input v-model="value.characterVersion" maxlength="200" />
        </label>
        <label>
          备注
          <textarea v-model="value.creatorNotes" rows="7"></textarea>
        </label>
      </fieldset>
    </div>
    <template #footer>
      <button @click="close">取消</button>
      <button class="primary" :disabled="!value.name.trim() || saving" @click="save">
        <Save :size="15" />
        保存{{ title }}
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.form {
  display: grid;
  gap: 20px;
  min-height: min(390px, 54vh);
  align-content: start;
}
nav {
  display: flex;
  gap: 5px;
  flex-wrap: wrap;
  border-bottom: 1px solid var(--border);
  padding-bottom: 11px;
}
nav button {
  font-size: 13px;
  padding: 7px 10px;
  color: var(--muted);
}
nav .selected {
  background: var(--tint);
  color: var(--accent);
}
fieldset {
  min-width: 0;
  padding: 0;
  margin: 0;
  border: none;
  display: grid;
  gap: 15px;
  font-size: 13px;
}
label:not(.row) {
  display: grid;
  min-width: 0;
  gap: 7px;
}
.names label:first-child {
  flex: 1;
}
.names label:nth-child(2) {
  width: 120px;
}
textarea {
  font-size: 14px;
  line-height: 1.65;
}
.hint {
  font-size: 12px;
  color: var(--muted);
  line-height: 1.7;
}
.avatar {
  padding: 0;
  width: 62px;
  height: 62px;
  color: var(--accent);
  background: var(--tint);
  border-radius: 18px;
  font-size: 29px;
  overflow: hidden;
}
.avatar img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.introduction {
  gap: 14px;
}
.favorite {
  margin-left: auto;
}
.triple,
.models {
  display: grid;
  gap: 12px;
  grid-template-columns: repeat(3, minmax(0, 1fr));
}
.models {
  grid-template-columns: 2fr 1fr;
}
.mono {
  font: 12px/1.6 var(--mono);
}
.servers {
  display: flex;
  gap: 12px;
  flex-wrap: wrap;
}
@media (max-width: 600px) {
  .triple,
  .models {
    grid-template-columns: 1fr 1fr;
  }
}
</style>
