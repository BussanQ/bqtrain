<script setup lang="ts">
import { onBeforeUnmount, onDeactivated, reactive, ref, watch } from 'vue'
import {
  AudioLines,
  ChartNoAxesCombined,
  CircleStop,
  Mic,
  PencilLine,
  Plus,
  Save,
  Scissors,
  Trash2,
  Upload,
  X,
} from 'lucide-vue-next'
import { alertError, api, blobURL, confirmAction, nativeOwner, notify } from '../api'
import { audioPath, audioTime, sourcePath, sourceRef, type Source, type Voice, type AudioInfo } from './audio'
import { useRecorder } from './recorder'
import Dialog from './Dialog.vue'

const props = defineProps<{ title: string; voices: Voice[] }>()
const emit = defineEmits<{ refresh: []; busy: [value: boolean] }>()
const source = defineModel<Source>()
const file = ref<HTMLInputElement>()
const busy = ref(false)
const drag = ref(false)
const trim = ref<{ start: number; end: number }>()
const sampleRate = ref(0),
  channels = ref(0),
  normalize = ref(false),
  lufs = ref(-16)
const transcribing = ref(false)
let transcriber: AbortController | undefined
onBeforeUnmount(() => transcriber?.abort())
async function voiceTranscript() {
  const clip = source.value
  const form = voiceForm.value
  if (!clip || !form || busy.value) return
  busy.value = true
  transcribing.value = true
  transcriber = new AbortController()
  const { signal } = transcriber
  try {
    const reply = await api<{ text: string; language?: string }>(
      sourcePath(clip) + '/transcribe',
      { language: form.language },
      'POST',
      undefined,
      signal
    )
    if (!signal.aborted && form === voiceForm.value && clip === source.value) {
      if (!reply.text?.trim()) throw new Error('没有识别到语音，请选择其他录音。')
      form.transcript = reply.text
      if (!form.language && reply.language) form.language = reply.language
    }
  } catch (e) {
    if (!signal.aborted) alertError(e)
  } finally {
    transcribing.value = false
    busy.value = false
    transcriber = undefined
  }
}

const uploaded = ref<Source[]>()
const native = nativeOwner()
async function previous() {
  if (uploaded.value) {
    uploaded.value = undefined
    return
  }
  busy.value = true
  try {
    uploaded.value = (await api<{ inputs: Source[] }>(audioPath + '/inputs?limit=250')).inputs
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
function chooseInput(event: Event) {
  const id = (event.target as HTMLSelectElement).value
  const item = uploaded.value?.find((v) => v.id === id)
  if (item) source.value = { ...item, kind: 'input' }
  uploaded.value = undefined
}
async function crop() {
  if (!source.value || !trim.value || busy.value) return
  busy.value = true
  try {
    const record = await api<Source>(audioPath + '/inputs/trim', {
      source: sourceRef(source.value),
      start_s: trim.value.start,
      end_s: trim.value.end,
      sample_rate: sampleRate.value || undefined,
      channels: channels.value || undefined,
      normalize_lufs: normalize.value ? lufs.value : undefined,
    })
    source.value = { ...record, kind: 'input' }
    notify('已另存片段并选作输入')
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
const voiceForm = ref<{ name: string; transcript: string; language: string }>()
watch(voiceForm, () => {
  if (!voiceForm.value) transcriber?.abort()
})
const stats = ref<AudioInfo>()
const mic = reactive(useRecorder(upload))
watch([busy, () => mic.recording], () => emit('busy', busy.value || mic.recording))
watch(source, () => {
  stats.value = undefined
  trim.value = undefined
  sampleRate.value = 0
  channels.value = 0
  normalize.value = false
  uploaded.value = undefined
})
onDeactivated(() => {
  voiceForm.value = undefined
})

function chooseVoice(event: Event) {
  const id = (event.target as HTMLSelectElement).value
  const voice = props.voices.find((v) => v.id === id)
  if (voice) source.value = { ...voice, kind: 'voice' }
}
async function upload(input?: File) {
  if (!input || busy.value) return
  busy.value = true
  try {
    const record = await api<Source>(audioPath + '/inputs?name=' + encodeURIComponent(input.name), input)
    source.value = { ...record, kind: 'input' }
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
function onFile(event: Event) {
  const el = event.target as HTMLInputElement
  void upload(el.files?.[0])
  el.value = ''
}
async function clear(removeFile = false) {
  const s = source.value
  if (!s) return
  if (
    native &&
    removeFile &&
    s.kind === 'input' &&
    !(await confirmAction('从本机删除这份已上传的音频？已保存的音色和转写文本将保留。'))
  )
    return
  if (removeFile && s.kind === 'voice' && !(await confirmAction('删除音色「' + s.name + '」及其参考音频？')))
    return
  busy.value = true
  try {
    if ((!native && s.kind === 'input') || removeFile) await api(sourcePath(s), undefined, 'DELETE')
    source.value = undefined
    if (removeFile && s.kind === 'voice') emit('refresh')
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
async function analyze() {
  if (!source.value) return
  busy.value = true
  try {
    stats.value = await api<AudioInfo>(audioPath + '/analyze', sourceRef(source.value))
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
function editVoice() {
  const s = source.value
  if (s)
    voiceForm.value = {
      name: s.name.replace(/\.[a-z0-9]{2,5}$/i, ''),
      transcript: s.transcript || '',
      language: s.language || '',
    }
}
async function saveVoice() {
  const s = source.value
  const form = voiceForm.value
  if (!form?.name.trim() || !s) return
  busy.value = true
  const payload = { name: form.name.trim(), transcript: form.transcript.trim(), language: form.language.trim() }
  try {
    const voice = await (s.kind === 'voice'
      ? api<Voice>(sourcePath(s), payload, 'PATCH')
      : api<Voice>(audioPath + '/voices', { ...payload, source: sourceRef(s) }))
    source.value = { ...voice, kind: 'voice' }
    voiceForm.value = undefined
    emit('refresh')
    notify('音色已保存')
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <section class="sample">
    <div class="row title">
      <span>{{ title }}</span>
      <select
        v-if="voices.length"
        :value="source?.kind === 'voice' ? source.id : ''"
        aria-label="选择已存音色"
        :disabled="busy || mic.recording"
        @change="chooseVoice"
      >
        <option value="" disabled>音色库</option>
        <option v-for="v in voices" :key="v.id" :value="v.id">{{ v.name }}</option>
      </select>
    </div>
    <input ref="file" type="file" hidden accept="audio/*,.m4a,.mp3,.wav,.flac,.ogg,.opus" @change="onFile" />
    <div v-if="source" class="selected">
      <div class="row">
        <AudioLines :size="15" />
        <span class="truncate" :title="source.name">{{ source.name }}</span>
        <small v-if="source.duration_s">{{ audioTime(source.duration_s) }}</small>
        <button class="icon" title="移除音频" :disabled="busy" @click="clear()">
          <X :size="15" />
        </button>
      </div>
      <audio controls preload="metadata" :src="blobURL(sourcePath(source) + '/file')"></audio>
      <div class="row tools">
        <button :disabled="busy" @click="analyze">
          <ChartNoAxesCombined :size="14" />
          分析
        </button>
        <button
          v-if="native"
          :disabled="busy"
          @click="trim = trim ? undefined : { start: 0, end: Math.min(30, source.duration_s || 30) }"
        >
          <Scissors :size="14" />
          裁剪
        </button>
        <button :disabled="busy" @click="editVoice">
          <component :is="source.kind === 'voice' ? PencilLine : Plus" :size="14" />
          {{ source.kind === 'voice' ? '编辑音色' : '存入音色库' }}
        </button>
        <button
          v-if="source.kind === 'voice' || (native && source.kind === 'input')"
          class="danger icon"
          :disabled="busy"
          :title="source.kind === 'voice' ? '删除音色' : '删除上传的音频'"
          @click="clear(true)"
        >
          <Trash2 :size="14" />
        </button>
      </div>
      <div v-if="trim" class="columns">
        <label class="field">
          起点（秒）
          <input type="number" min="0" step="0.01" v-model.number="trim.start" />
        </label>
        <label class="field">
          终点（秒）
          <input type="number" min="0" step="0.01" v-model.number="trim.end" />
        </label>
        <label class="field">
          采样率
          <select v-model="sampleRate" aria-label="片段采样率">
            <option :value="0">原采样率</option>
            <option v-for="n of [16000, 22050, 24000, 44100, 48000]" :value="n">{{ n }} Hz</option>
          </select>
        </label>
        <label class="field">
          声道
          <select v-model="channels" aria-label="片段声道">
            <option :value="0">原声道</option>
            <option :value="1">单声道</option>
            <option :value="2">立体声</option>
          </select>
        </label>
        <label class="row">
          <input type="checkbox" v-model="normalize" />
          响度标准化
        </label>
        <label v-if="normalize" class="field">
          目标 LUFS
          <input v-model.number="lufs" type="number" min="-40" max="-5" step="1" />
        </label>
        <small v-if="normalize">保留至少 1 dB 峰值余量，实际响度可能低于目标。</small>
        <button class="secondary" :disabled="busy || !(trim.end > trim.start)" @click="crop">另存片段</button>
        <button @click="trim = undefined">取消</button>
      </div>
      <small v-if="stats">
        {{ stats.duration_s.toFixed(1) }} 秒 · {{ stats.sample_rate }} Hz · {{ stats.channels }} 声道
        <template v-if="stats.integrated_lufs != null">· {{ stats.integrated_lufs.toFixed(1) }} LUFS</template>
        <template v-if="stats.true_peak_dbtp != null">
          · 估计真峰值 {{ stats.true_peak_dbtp.toFixed(1) }} dBTP
        </template>
        <template v-if="stats.peak_dbfs != null">· 峰值 {{ stats.peak_dbfs.toFixed(1) }} dBFS</template>
        <template v-if="stats.rms_dbfs != null">· RMS {{ stats.rms_dbfs.toFixed(1) }} dBFS</template>
        · {{ stats.clipped_samples }} 个削波采样
      </small>
      <button
        v-if="stats?.speech_start_s != null && stats.speech_end_s != null"
        @click="trim = { start: stats.speech_start_s, end: stats.speech_end_s }"
      >
        裁去首尾静音 · {{ stats.speech_start_s.toFixed(2) }} – {{ stats.speech_end_s.toFixed(2) }} 秒
      </button>
    </div>
    <div
      v-else
      class="chooser"
      :class="{ drag }"
      @dragover.prevent="drag = true"
      @dragleave="drag = false"
      @drop.prevent="
        ($event) => {
          drag = false
          !mic.recording && upload($event.dataTransfer?.files[0])
        }
      "
    >
      <button :disabled="busy || mic.recording" @click="file?.click()">
        <Upload :size="15" />
        {{ busy ? '准备中…' : '选择或拖入音频' }}
      </button>
      <button :disabled="busy || mic.requesting" :class="{ danger: mic.recording }" @click="mic.toggle">
        <component :is="mic.recording ? CircleStop : Mic" :size="15" />
        {{ mic.recording ? audioTime(mic.seconds) : '录音' }}
      </button>
      <button v-if="native && !mic.recording" :disabled="busy" @click="previous">已上传</button>
      <button v-if="mic.recording" class="icon" title="放弃录音" @click="mic.cancel"><X :size="15" /></button>
    </div>
    <template v-if="native && uploaded && !source && !mic.recording">
      <select v-if="uploaded.length" aria-label="选择已上传的音频" @change="chooseInput" :disabled="busy">
        <option value="" disabled selected>已上传的音频</option>
        <option v-for="item in uploaded" :key="item.id" :value="item.id">
          {{ item.name }} · {{ audioTime(item.duration_s) }}
        </option>
      </select>
      <small v-else>没有已上传的音频。</small>
    </template>
    <Dialog
      v-if="voiceForm"
      :title="source?.kind === 'voice' ? '编辑音色' : '存入音色库'"
      @close="voiceForm = undefined"
    >
      <div class="stack voice">
        <label>
          名称
          <input autofocus v-model="voiceForm.name" maxlength="80" />
        </label>
        <label>
          语言
          <input v-model="voiceForm.language" maxlength="64" placeholder="可选，例如 zh 或 en" />
        </label>
        <label>
          参考文本
          <textarea
            v-model="voiceForm.transcript"
            maxlength="4000"
            rows="5"
            placeholder="与音频内容一致的文字，供克隆模型参考"
          ></textarea>
        </label>
        <div class="row">
          <button v-if="!transcribing" class="secondary" :disabled="busy" @click="voiceTranscript">
            用本地模型转写
          </button>
          <button v-else class="secondary" @click="transcriber?.abort()">取消转写</button>
          <span class="muted">请仅保存和使用有权使用的声音。</span>
        </div>
      </div>
      <template #footer>
        <button @click="voiceForm = undefined">取消</button>
        <button class="primary" :disabled="busy || !voiceForm.name.trim()" @click="saveVoice">
          <Save :size="15" />
          保存
        </button>
      </template>
    </Dialog>
  </section>
</template>
<style scoped>
.sample {
  display: grid;
  gap: 8px;
  min-width: 0;
}
.title {
  justify-content: space-between;
}
.title select {
  font-size: 12px;
  padding: 3px 24px 3px 8px;
  background-position: right 6px center;
  background-size: 12px;
  width: auto;
  max-width: 49%;
}
.chooser {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-wrap: wrap;
  gap: 4px;
  border: 1px dashed var(--border);
  padding: 11px 6px;
  border-radius: 10px;
  background: var(--bg);
}
.chooser.drag {
  border-color: var(--accent);
  background: var(--tint);
}
.chooser button,
.tools button {
  padding: 6px 7px;
  color: var(--muted);
}
.chooser button.danger,
.tools button.danger {
  color: var(--danger);
}
.chooser button:hover,
.tools button:hover {
  color: var(--accent);
}
.selected {
  min-width: 0;
  display: grid;
  gap: 8px;
  border: 1px solid var(--border);
  padding: 8px 10px;
  border-radius: 10px;
}
.selected .truncate {
  flex: 1;
}
.selected audio {
  width: 100%;
  height: 34px;
}
.tools {
  flex-wrap: wrap;
  gap: 4px;
}
.voice label {
  display: grid;
  gap: 6px;
}
</style>
