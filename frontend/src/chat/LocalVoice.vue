<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { api, navigate, confirmAction, notify } from '../api'
import { useLoad, useAction } from '../workspace/common'
import { audioPath as root, type Voice, type Source } from './audio'
import type { CharacterVoice } from './people'
import type { CatalogItem } from './media'
import { prepareVoice } from './voiceOptions'
import AudioInput from './AudioInput.vue'

const props = defineProps<{ voice: CharacterVoice; showLink?: boolean }>()
const catalog = ref<CatalogItem[]>([])
const saved = ref<Voice[]>([])
const devices = ref<{ id: string; name: string }[]>([])
const current = ref('')
const loadId = ref('')
const currentVariant = ref('')
const row = computed(() => catalog.value.find((m) => m.id === (props.voice.localModel || current.value)))
const canClone = computed(() => row.value?.workflows?.includes('clone'))
const canSpeak = computed(() => row.value?.workflows?.includes('speak'))
const active = computed(
  () =>
    !!row.value &&
    row.value.id === current.value &&
    (!props.voice.localModelVariant || currentVariant.value === props.voice.localModelVariant)
)
const adding = ref(false)
const sample = ref<Source>()
let control: AbortController | undefined
const { loading, reload, error } = useLoad(async () => {
  const [status, list, voices, system] = await Promise.all([
    api<{ model_identifier?: string; load_id?: string; audio_options?: { variant?: string } }>(root + '/status'),
    api<{ models: CatalogItem[] }>(root + '/catalog'),
    api<{ voices: Voice[] }>(root + '/voices'),
    api<{ id: string; name: string }[]>(root + '/system-voices').catch(() => []),
  ])
  current.value = status.model_identifier || ''
  loadId.value = status.load_id || ''
  currentVariant.value = status.audio_options?.variant || ''
  catalog.value = list.models.filter((m) => m.workflows?.some((w) => w === 'speak' || w === 'clone'))
  saved.value = voices.voices || []
  devices.value = system
})
const { busy, perform } = useAction()
function manage() {
  const wasActive = active.value
  void perform(async () => {
    const id = current.value
    const token = loadId.value
    if (wasActive) {
      if (!(await confirmAction('在多媒体中取消选用 ' + id + '？下载的文件将保留。'))) return
      await api(root + '/unload', { model_path: id, load_id: token })
    } else {
      control = new AbortController()
      if (!(await prepareVoice({ ...props.voice }, control.signal, true))) return
    }
    await reload()
    notify(wasActive ? '已取消选用' : '已选用语音模型')
  }).finally(() => (control = undefined))
}
function added() {
  if (sample.value?.kind === 'voice') {
    props.voice.localVoiceId = sample.value.id
    sample.value = undefined
    adding.value = false
  }
  void reload()
}
onBeforeUnmount(() => control?.abort())
</script>
<template>
  <div class="stack local-voice">
    <p v-if="error" class="failure">{{ error }}</p>
    <label>
      本机语音模型
      <select
        v-model="voice.localModel"
        :disabled="loading || busy"
        aria-label="本机朗读模型"
        @change="
          () => {
            voice.localVoiceId = ''
            voice.localModelVariant = ''
            adding = false
          }
        "
      >
        <option value="">使用音频工作区当前模型</option>
        <option v-for="item of catalog" :value="item.id">
          {{ item.display_name }}{{ item.downloaded ? ' · 本地可用' : '' }}
        </option>
      </select>
    </label>
    <label v-if="row?.variants?.length && voice.localModel">
      语音精度
      <select v-model="voice.localModelVariant" :disabled="busy" aria-label="朗读精度">
        <option value="">默认 · {{ row.variants[0].toUpperCase() }}</option>
        <option v-for="variant of row.variants" :value="variant">{{ variant.toUpperCase() }}</option>
      </select>
    </label>
    <label v-if="row?.family === 'say' || row?.voices?.length || canClone">
      音色
      <select v-model="voice.localVoiceId" aria-label="朗读音色">
        <option value="">{{ canSpeak ? '模型默认音色' : '选择音色样本' }}</option>
        <template v-if="row?.family === 'say'">
          <option v-for="v of devices" :value="v.id">{{ v.name }}</option>
        </template>
        <option v-for="id of row?.voices" :value="id">{{ id }}</option>
        <optgroup v-if="canClone && saved.length" label="已保存的音色">
          <option v-for="item of saved" :value="item.id">{{ item.name }}</option>
        </optgroup>
      </select>
    </label>
    <label v-if="['voxcpm2', 'firered_audio', 'qwen3_tts'].includes(row?.family || '')">
      声音描述
      <textarea v-model.trim="voice.providerInstructions" rows="2" placeholder="描述希望使用的语气与风格" />
    </label>
    <div class="row" v-if="canClone">
      <button type="button" class="secondary" @click="adding = !adding">
        {{ adding ? '收起样本' : '添加声音样本' }}
      </button>
      <small>只使用你有权使用的录音。</small>
    </div>
    <AudioInput
      v-if="adding && canClone"
      v-model="sample"
      title="保存音色后使用该样本"
      :voices="[]"
      @refresh="added"
    />
    <p class="hint">当前选用 · {{ current || '无' }}。朗读按需使用独立进程，保留对话模型和音频工作区的选择。</p>
    <div class="tools">
      <button
        type="button"
        class="secondary"
        v-if="row && (voice.localModel || active)"
        :disabled="busy || loading"
        @click="manage"
      >
        {{ busy ? '正在准备…' : active ? '取消选用' : '立即选用' }}
      </button>
      <button v-if="busy && control" type="button" @click="control?.abort()">停止</button>
      <button
        type="button"
        class="secondary"
        v-if="showLink"
        @click="
          navigate('media', {
            type: 'audio',
            workflow: canSpeak ? 'speak' : 'clone',
            model: voice.localModel || '',
            gguf_variant: voice.localModelVariant || '',
          })
        "
      >
        管理朗读模型
      </button>
    </div>
  </div>
</template>
<style scoped>
.local-voice {
  min-width: 0;
  display: grid;
  gap: 12px;
}
.local-voice select {
  min-width: 0;
  max-width: 100%;
}
.local-voice :deep(button) {
  font-size: 13px;
}
</style>
