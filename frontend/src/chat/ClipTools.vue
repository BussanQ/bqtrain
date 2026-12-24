<script setup lang="ts">
import { computed, ref } from 'vue'
import { AudioLines, Download, Film, WandSparkles } from 'lucide-vue-next'
import { api, blobURL, download, navigate, notify } from '../api'
import { galleryPath, type MediaRecord } from './media'
import { sourcePath, type Source } from './audio'
import { useAction } from '../workspace/common'

const props = defineProps<{ item: MediaRecord }>()
const emit = defineEmits<{ close: [] }>()
const { busy, perform } = useAction()
const start = ref(0),
  end = ref<number | ''>(''),
  position = ref(0),
  show = ref(false)
const base = computed(() => galleryPath('video', props.item.id))
const frame = computed(() => base.value + '/frame?at=' + Number(position.value || 0).toFixed(3))
const audio = ref<Source>()
function save(format: 'gif' | 'webm' | 'png') {
  perform(() =>
    download(
      format === 'png' ? frame.value : base.value + '/export?format=' + format,
      props.item.id + (format === 'png' ? '-' + position.value : '') + '.' + format
    )
  )
}
function extract() {
  perform(async () => {
    if (!(Number.isFinite(start.value) && start.value >= 0) || (end.value !== '' && end.value <= start.value))
      throw new Error('请检查音频的起止时间。')
    const record = await api<Source>(base.value + '/audio-input', {
      start_s: start.value,
      end_s: end.value === '' ? null : end.value,
    })
    audio.value = { ...record, kind: 'input' }
    notify('已提取音频')
  })
}
function transfer() {
  emit('close')
  navigate('media', { type: 'restyle', video: props.item.id })
}
function transcribe() {
  if (!audio.value) return
  emit('close')
  navigate('media', { type: 'audio', workflow: 'transcribe', input: audio.value.id, name: audio.value.name })
}
</script>
<template>
  <details class="clip" @toggle="show = ($event.target as HTMLDetailsElement).open">
    <summary>视频工具与导出</summary>
    <template v-if="show">
      <div class="buttons">
        <button class="secondary" @click="transfer">
          <WandSparkles :size="14" />
          风格迁移
        </button>
        <button v-for="f in ['webm', 'gif'] as const" class="secondary" :disabled="busy" @click="save(f)">
          <Download :size="14" />
          导出 {{ f.toUpperCase() }}
        </button>
      </div>
      <div class="frame">
        <img :src="blobURL(frame + '&max_px=320')" alt="单帧预览" />
        <div class="stack">
          <div class="between">
            <span class="row">
              <Film :size="15" />
              提取单帧
            </span>
            <span>{{ position.toFixed(2) }} 秒</span>
          </div>
          <input
            aria-label="帧位置"
            type="range"
            min="0"
            :max="Math.max(0, (item.duration_s || 1) - 1 / (item.fps || 30))"
            :step="1 / (item.fps || 30)"
            v-model.number.lazy="position"
          />
          <button class="secondary" :disabled="busy" @click="save('png')">保存原尺寸 PNG</button>
        </div>
      </div>
      <div class="buttons">
        <label>
          开始时间（秒）
          <input type="number" step="0.01" min="0" :max="item.duration_s || 3600" v-model.number="start" />
        </label>
        <label>
          结束时间（秒）
          <input
            type="number"
            step="0.01"
            min="0"
            :max="item.duration_s || 3600"
            v-model.number="end"
            placeholder="到结尾"
          />
        </label>
        <button class="secondary" :disabled="busy" @click="extract">
          <AudioLines :size="14" />
          提取音频
        </button>
      </div>
      <div class="buttons" v-if="audio">
        <audio :src="blobURL(sourcePath(audio) + '/file')" controls />
        <button class="secondary" @click="download(sourcePath(audio) + '/file', audio.name)">保存音频</button>
        <button class="secondary" @click="transcribe">前往转写</button>
      </div>
    </template>
  </details>
</template>
<style scoped>
.clip {
  border: 1px solid var(--border);
  border-radius: 12px;
  padding: 12px 15px;
  font-size: 13px;
}
.buttons,
.frame {
  display: flex;
  gap: 10px;
  margin-top: 14px;
  align-items: end;
  flex-wrap: wrap;
}
.buttons label,
.buttons audio {
  flex: 1;
  min-width: 130px;
  display: grid;
  gap: 5px;
}
.buttons audio {
  height: 36px;
}
.frame {
  align-items: center;
  padding-block: 12px;
  border-block: 1px solid var(--border);
  gap: 20px;
}
.frame img {
  width: 36%;
  max-height: 150px;
  object-fit: contain;
  border-radius: 8px;
}
.frame .stack {
  min-width: 120px;
  flex: 1;
}
.frame input {
  padding: 0;
}
</style>
