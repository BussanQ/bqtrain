<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { Mic, Plus, Trash2 } from 'lucide-vue-next'
import { api, navigate, notify } from '../api'
import { user } from '../web'
import { audioPath as root } from '../chat/audio'
import { useSpeech } from '../chat/speech'
import {
  browserRecognizer,
  changeMicrophone,
  defaultVoice,
  inputDevice,
  refreshVoice,
  voiceOptions,
  type VoicePreferences,
} from '../chat/voiceOptions'
import type { Provider } from '../chat/protocol'
import LocalVoice from '../chat/LocalVoice.vue'
import SettingsHead from './SettingsHead.vue'
import DictationHistory from './DictationHistory.vue'
import { useAction, useLoad } from './common'

const tabs = { dictation: '听写', speech: '朗读', dictionary: '专用词表', history: '历史记录' }
const tab = ref<keyof typeof tabs>('dictation')
const input = ref(inputDevice.value)
const microphones = ref<{ id: string; name: string }[]>([])
const form = ref<VoicePreferences>(defaultVoice())
const providers = ref<Provider[]>([])
const activeSTT = ref('')
const device = ref('auto')
const owner = !user.value || user.value.owner
const devicePath = '/api/settings/stt-device'
const providerModels = ref<string[]>([])
const providerVoices = ref<{ id: string; name: string }[]>([])
const voices = shallowRef<SpeechSynthesisVoice[]>([])
const sampleText = computed(() => translateUI('你好，这是我的朗读示例。'))
const preview = ref(sampleText.value)
watch(sampleText, (next, old) => {
  if (preview.value === old) preview.value = next
})
const { voiceId, stop, audio } = useSpeech(() => undefined)
const { busy, perform } = useAction()
const sttModels = computed(() => providers.value.find((p) => p.id === form.value.sttProvider)?.models || [])
const ttsModels = computed(() =>
  Array.from(
    new Set([
      ...(providers.value.find((p) => p.id === form.value.providerId)?.models || []),
      ...providerModels.value,
    ])
  )
)
const readVoices = () => {
  voices.value = window.speechSynthesis?.getVoices() || []
}
readVoices()
window.speechSynthesis?.addEventListener('voiceschanged', readVoices)
onBeforeUnmount(() => window.speechSynthesis?.removeEventListener('voiceschanged', readVoices))
function reset() {
  form.value = JSON.parse(JSON.stringify(voiceOptions))
  form.value.systemVoiceURI ??= ''
  form.value.localModel ??= ''
  form.value.localVoiceId ??= ''
  form.value.localModelVariant ??= ''
  input.value = inputDevice.value
}
const { loading, error, reload } = useLoad(async () => {
  const [stt, sources, preference] = await Promise.all([
    api<Record<string, { loaded_model?: string }>>(root + '/stt/status'),
    api<Provider[]>('/api/inference/media/providers'),
    owner ? api<{ device: string }>(devicePath) : undefined,
    refreshVoice(),
  ])
  device.value = preference?.device || 'auto'
  providers.value = sources
  activeSTT.value = Object.values(stt).find((v) => v?.loaded_model)?.loaded_model || ''
  reset()
})
function save() {
  void perform(async () => {
    const data = form.value
    if (data.recognizer === 'browser' && !browserRecognizer)
      throw new Error('此浏览器不支持系统听写，请选用本地模型或提供商')
    await refreshVoice({ ...data, dictionary: data.dictionary.filter((t) => t.heard.trim() || t.written.trim()) })
    changeMicrophone(input.value)
    reset()
    notify('语音设置已保存')
  })
}
async function detect() {
  await perform(async () => {
    if (!navigator.mediaDevices?.getUserMedia)
      throw new Error('当前环境无法选择麦克风，请使用桌面版、localhost 或 HTTPS')
    const stream = await navigator.mediaDevices.getUserMedia({ audio: true })
    try {
      microphones.value = (await navigator.mediaDevices.enumerateDevices())
        .filter((d) => d.kind === 'audioinput' && d.deviceId && d.deviceId !== 'default')
        .map((d, i) => ({ id: d.deviceId, name: d.label || translateUI('麦克风') + ' ' + (i + 1) }))
    } finally {
      stream.getTracks().forEach((t) => t.stop())
    }
  })
}
function changeDevice(e: Event) {
  const el = e.target as HTMLSelectElement
  void perform(async () => {
    device.value = (await api<{ device: string }>(devicePath, { device: el.value }, 'PUT')).device
    notify('新的设备偏好将在下次加载语音模型时生效')
  }).finally(() => (el.value = device.value))
}
function discover(voice = false) {
  const id = form.value.providerId,
    model = form.value.providerModel
  if (!id) return
  const path = '/api/providers/' + encodeURIComponent(id)
  void perform(async () => {
    if (voice && model) {
      const data = await api<{ id: string; name: string }[]>(path + '/voices?model=' + encodeURIComponent(model))
      if (form.value.providerId === id && form.value.providerModel === model) providerVoices.value = data
    } else {
      const data = await api<{ id: string }[]>(path + '/speech-models')
      if (form.value.providerId === id) providerModels.value = data.map((m) => m.id)
    }
  })
}
watch(
  () => form.value.providerId,
  () => (providerModels.value = [])
)
watch(
  () => [form.value.providerId, form.value.providerModel],
  () => (providerVoices.value = [])
)
watch(tab, stop)
function play() {
  if (voiceId.value) {
    stop()
    return
  }
  void audio(
    {
      id: 'preview',
      createdAt: Date.now(),
      role: 'assistant',
      threadId: 'preview',
      content: [{ type: 'text', text: preview.value }],
    },
    { ...form.value }
  )
}
</script>
<template>
  <div class="stack voice">
    <SettingsHead title="语音与听写" :loading="loading" :errors="error ? { 语音: error } : {}" @refresh="reload" />
    <div class="tabs-row">
      <button v-for="(name, key) in tabs" :class="{ active: tab === key }" @click="tab = key">
        {{ translateUI(name) }}
      </button>
    </div>
    <DictationHistory v-if="tab === 'history'" />
    <template v-else>
      <section class="panel stack" v-if="tab === 'dictation'">
        <h2>对话输入</h2>
        <label>
          麦克风按钮
          <select aria-label="麦克风按钮" v-model="form.dictate">
            <option :value="false">录制语音附件</option>
            <option :value="true">听写到草稿</option>
          </select>
        </label>
        <div class="grid2">
          <label>
            听写来源
            <select aria-label="听写来源" v-model="form.recognizer">
              <option value="local">本地模型</option>
              <option value="browser" :disabled="!browserRecognizer">
                浏览器识别{{ browserRecognizer ? '' : '（当前不可用）' }}
              </option>
              <option value="custom">模型提供商</option>
            </select>
          </label>
          <label>
            识别语言
            <input v-model.trim="form.language" list="voice-languages" placeholder="自动检测，例如 zh 或 en" />
            <datalist id="voice-languages">
              <option v-for="lang of ['zh', 'en', 'ja', 'ko', 'fr', 'de', 'es', 'ru', 'it', 'pt']" :value="lang" />
            </datalist>
          </label>
        </div>
        <template v-if="form.recognizer === 'local'">
          <div class="between">
            <p class="hint">当前模型 · {{ activeSTT || '尚未选择' }}。未加载模型时保留录音附件。</p>
            <button class="secondary" @click="navigate('media', { type: 'audio', workflow: 'transcribe' })">
              管理转写模型
            </button>
          </div>
          <div v-if="owner" class="between">
            <p class="hint">本地转写默认设备，切换后在下次加载时生效。</p>
            <select
              aria-label="本地转写默认设备"
              :value="device"
              :disabled="busy || loading"
              @change="changeDevice"
            >
              <option value="auto">自动选择</option>
              <option value="cpu">仅使用 CPU</option>
            </select>
          </div>
        </template>
        <template v-else-if="form.recognizer === 'custom'">
          <div class="grid2">
            <label>
              听写提供商
              <select v-model="form.sttProvider" @change="form.sttModel = ''">
                <option value="">请选择</option>
                <option v-for="p of providers" :value="p.id">{{ p.display_name }}</option>
              </select>
            </label>
            <label>
              转写模型
              <input list="dictation-models" v-model.trim="form.sttModel" placeholder="模型 ID" />
              <datalist id="dictation-models"><option v-for="id of sttModels" :value="id" /></datalist>
            </label>
          </div>
          <p class="hint">
            每次发送录音前都会请你确认。
            <button @click="navigate('settings', { tab: 'providers' })">管理提供商</button>
          </p>
        </template>
        <p class="hint" v-else>浏览器使用系统默认麦克风，可能将音频发送到云端识别。每次启用前都会请你确认。</p>
        <label>
          当前设备的录音输入
          <span class="row">
            <select v-model="input" class="fill" aria-label="录音输入">
              <option value="">系统默认麦克风</option>
              <option v-if="input && !microphones.some((m) => m.id === input)" :value="input">
                已保存的麦克风
              </option>
              <option v-for="mic of microphones" :value="mic.id">{{ mic.name }}</option>
            </select>
            <button class="secondary" :disabled="busy" @click.prevent="detect">
              <Mic :size="15" />
              检测麦克风
            </button>
          </span>
        </label>
        <p class="hint">检测时会短暂申请麦克风权限来读取设备名称，不会保存或发送录音。</p>
        <label class="check">
          <input type="checkbox" v-model="form.remember" />
          保留听写记录
        </label>
        <p class="hint">默认不保存。开启后只记住非临时对话的听写文本，可在历史记录中管理。</p>
      </section>
      <section class="panel stack" v-else-if="tab === 'speech'">
        <h2>回复朗读</h2>
        <div class="tools">
          <label class="check">
            <input type="checkbox" v-model="form.button" />
            显示朗读按钮
          </label>
          <label class="check">
            <input type="checkbox" v-model="form.automatic" />
            自动朗读新回复
          </label>
        </div>
        <p class="hint">角色对话优先使用角色自己的声音和自动朗读设置。</p>
        <label>
          朗读引擎
          <select v-model="form.engine">
            <option value="system">系统朗读</option>
            <option value="local">本机语音模型</option>
            <option value="custom">模型提供商</option>
          </select>
        </label>
        <template v-if="form.engine === 'system'">
          <label>
            系统声音
            <select v-model="form.systemVoiceURI">
              <option value="">跟随语言自动选择</option>
              <option v-for="v in voices" :value="v.voiceURI">
                {{ v.name }} · {{ v.lang }}{{ v.localService ? '' : ' · 在线' }}
              </option>
            </select>
          </label>
          <p class="hint" v-if="!voices.length">当前系统尚未提供声音列表，可使用本机模型或配置提供商。</p>
        </template>
        <LocalVoice v-else-if="form.engine === 'local'" :voice="form" show-link />
        <template v-else>
          <div class="between">
            <h3>外部语音连接</h3>
            <button @click="navigate('settings', { tab: 'providers' })">管理提供商</button>
          </div>
          <label>
            朗读提供商
            <select
              v-model="form.providerId"
              @change="
                () => {
                  form.providerModel = ''
                  form.providerVoice = ''
                }
              "
            >
              <option value="">请选择</option>
              <option v-for="p of providers" :value="p.id">{{ p.display_name }}</option>
            </select>
          </label>
          <label>
            语音模型
            <span class="row">
              <input class="fill" list="voice-models" v-model.trim="form.providerModel" placeholder="模型 ID" />
              <button class="secondary" :disabled="busy || !form.providerId" @click.prevent="discover()">
                查询模型
              </button>
            </span>
            <datalist id="voice-models"><option v-for="id of ttsModels" :value="id" /></datalist>
          </label>
          <label>
            音色 ID
            <span class="row">
              <input class="fill" list="voice-choices" v-model.trim="form.providerVoice" placeholder="alloy" />
              <button class="secondary" :disabled="busy || !form.providerModel" @click.prevent="discover(true)">
                查询音色
              </button>
            </span>
            <datalist id="voice-choices">
              <option v-for="v of providerVoices" :value="v.id">{{ v.name }}</option>
            </datalist>
          </label>
          <label>
            朗读要求
            <textarea rows="2" v-model.trim="form.providerInstructions" placeholder="例如，语调自然、语速平缓" />
          </label>
          <p class="hint">每次将文本发送给提供商前都会请你确认。</p>
        </template>
        <div class="ranges">
          <label>
            语速 · {{ form.rate }}×
            <input type="range" v-model.number="form.rate" min="0.25" max="4" step="0.05" />
          </label>
          <label v-if="form.engine === 'system'">
            音调 · {{ form.pitch }}
            <input type="range" v-model.number="form.pitch" min="0" max="2" step="0.05" />
          </label>
          <label>
            音量 · {{ Math.round(form.volume * 100) }}%
            <input type="range" v-model.number="form.volume" min="0" max="1" step="0.01" />
          </label>
        </div>
        <div class="row">
          <input aria-label="试听文本" class="fill" v-model="preview" maxlength="500" />
          <button :disabled="!preview.trim() && !voiceId" class="secondary" @click="play">
            {{ voiceId ? '停止试听' : '试听' }}
          </button>
        </div>
      </section>
      <section class="panel stack" v-else>
        <div class="between">
          <h2>专用词表</h2>
          <span class="badge">{{ form.dictionary.length }} / 256</span>
        </div>
        <p class="hint">
          把容易听错的词统一成指定写法。留空左侧可统一大小写，短语按长度优先匹配。词表只在工作区应用。
        </p>
        <div class="row" v-for="(item, i) in form.dictionary" :key="i">
          <input v-model="item.heard" aria-label="识别结果" placeholder="识别结果，如 bee queue" />
          <span>→</span>
          <input v-model="item.written" aria-label="指定写法" placeholder="指定写法，如 BQ" />
          <button class="icon" title="删除词条" @click="form.dictionary.splice(i, 1)">
            <Trash2 :size="15" />
          </button>
        </div>
        <div>
          <button
            class="secondary"
            :disabled="form.dictionary.length >= 256"
            @click="form.dictionary.push({ heard: '', written: '' })"
          >
            <Plus :size="15" />
            添加词条
          </button>
        </div>
      </section>
      <div class="tools end">
        <button :disabled="busy || loading" @click="reset">放弃修改</button>
        <button class="primary" :disabled="busy || loading || !!error" @click="save">保存语音设置</button>
      </div>
    </template>
  </div>
</template>
<style scoped>
.voice .ranges {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(135px, 1fr));
  gap: 16px;
}
.voice input[type='range'] {
  padding: 0;
  width: 100%;
  accent-color: var(--accent);
}
.end {
  justify-content: flex-end;
}
.voice .hint {
  overflow-wrap: anywhere;
}
</style>
