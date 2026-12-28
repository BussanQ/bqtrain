<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref, watch } from 'vue'
import { AudioLines, Image, Video, Box, WandSparkles } from 'lucide-vue-next'
import { browserMode } from '../web'
import { api, navigate, nativeOwner, route, engine, copy } from '../api'
import { type Medium } from './media'
import VisualWorkspace from './VisualWorkspace.vue'
import AudioWorkspace from './AudioWorkspace.vue'
import Restyle from './Restyle.vue'

const tools = ref<Record<string, boolean>>({})
const problem = ref('')
async function inspect() {
  if (!nativeOwner()) return
  try {
    tools.value = await api('/api/inference/media/engines')
    problem.value = ''
  } catch (e) {
    problem.value = e instanceof Error ? e.message : String(e)
  }
}
const kind = ref<Medium | 'restyle'>('image')
const codecTip = computed(
  () =>
    !browserMode &&
    engine.value?.platform === 'linux' &&
    ['video', 'restyle'].includes(kind.value) &&
    !document.createElement('video').canPlayType('video/mp4; codecs="avc1.42E01E, mp4a.40.2"')
)
const tabs = [
  { id: 'image', name: '图片', icon: Image },
  { id: 'video', name: '视频', icon: Video },
  { id: 'restyle', name: '风格迁移', icon: WandSparkles },
  { id: 'audio', name: '音频', icon: AudioLines },
] as const
watch(
  () => route.key,
  () => {
    if (route.page !== 'media') return
    const value = tabs.find((t) => t.id === route.params.type)
    kind.value = value?.id || 'image'
  },
  { immediate: true }
)
</script>
<template>
  <div class="media page">
    <div class="page-head">
      <h1>多媒体</h1>
      <button class="secondary" @click="navigate('models')">
        <Box :size="15" />
        模型库
      </button>
    </div>
    <details
      v-if="nativeOwner()"
      class="tools panel"
      @toggle="($event.target as HTMLDetailsElement).open && inspect()"
    >
      <summary>本机引擎与连接</summary>
      <div class="row">
        <span v-for="(ok, tool) in tools" :key="tool" class="badge">
          {{ tool }} · {{ ok ? '已找到' : '未找到' }}
        </span>
        <button @click="inspect">重新检查</button>
      </div>
      <p class="danger" v-if="problem">{{ problem }}</p>
      <p>
        图像和视频支持 Diffusers 管线和 stable-diffusion.cpp 的 sd-cli，转写可使用 whisper.cpp 的 whisper-cli。
        视频图库可以用训练环境中的 PyAV。sd-cli 视频、风格迁移和长片导出需要 FFmpeg 和 ffprobe。macOS
        可直接使用系统语音。
      </p>
      <p>
        将所需程序放入系统 PATH、Homebrew 的 bin 目录或启动时用 BQTRAIN_MEDIA_BIN 指向的目录。
        本机模型按任务启动，处理完成后释放内存。
      </p>
      <p>
        可连接支持图片、视频、语音或转写的 OpenAI 兼容服务。 独立 audio.cpp 和风格迁移用的 sd-server
        请添加自定义连接，地址用 http://127.0.0.1:端口/v1。
      </p>
      <button class="secondary" @click="navigate('settings', { tab: 'providers' })">配置模型提供商</button>
    </details>
    <nav class="tabs" aria-label="媒体类型">
      <button
        v-for="t in tabs"
        :key="t.id"
        :class="{ current: kind === t.id }"
        :aria-pressed="kind === t.id"
        @click="kind !== t.id && navigate('media', { type: t.id })"
      >
        <component :is="t.icon" :size="16" />
        {{ translateUI(t.name) }}
      </button>
    </nav>
    <div v-if="codecTip" class="tools panel" role="status">
      <b>部分视频可能无法在此窗口播放</b>
      <p>
        当前窗口未报告 H.264 和 AAC 播放支持。请检查系统的 GStreamer 解码器，安装后重新启动
        BQTrain，或先下载视频再播放。
      </p>
      <div v-if="engine?.videoHelp" class="row">
        <code>{{ engine.videoHelp }}</code>
        <button class="secondary" @click="copy(engine!.videoHelp!)">复制安装命令</button>
      </div>
    </div>
    <KeepAlive>
      <AudioWorkspace v-if="kind === 'audio'" />
      <Restyle v-else-if="kind === 'restyle'" />
      <VisualWorkspace v-else :key="kind" :kind="kind" />
    </KeepAlive>
  </div>
</template>
<style scoped>
.media {
  max-width: 1540px;
}
.tools {
  font-size: 13px;
  line-height: 1.6;
  padding: 12px 16px;
  margin-bottom: 12px;
}
.tools p,
.tools .row,
.tools .secondary {
  margin-top: 10px;
}
.tools p {
  color: var(--muted);
}
.tools .row {
  flex-wrap: wrap;
}
.tools summary {
  cursor: pointer;
}
.tabs {
  display: flex;
  gap: 16px;
  border-bottom: 1px solid var(--border);
  margin-bottom: 20px;
}
.tabs button {
  position: relative;
  color: var(--muted);
  padding: 8px 9px 13px;
  font-weight: 500;
}
.tabs .current {
  color: var(--accent);
}
.tabs .current::after {
  content: '';
  position: absolute;
  left: 2px;
  right: 2px;
  bottom: -1px;
  height: 2px;
  background: currentColor;
  border-radius: 2px;
}
.media :deep(.media-workspace) {
  display: grid;
  grid-template-columns: minmax(310px, 36%) minmax(0, 1fr);
  gap: 20px;
  align-items: start;
}
.media :deep(.controls) {
  display: grid;
  gap: 15px;
  min-width: 0;
  font-size: 13px;
}
.media :deep(.controls fieldset) {
  padding: 0;
  border: none;
  margin: 0;
  min-width: 0;
  display: grid;
  gap: 14px;
}
.media :deep(.controls .field) {
  display: grid;
  gap: 7px;
  min-width: 0;
  color: var(--text);
}
.media :deep(.controls .columns) {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 12px;
}
.media :deep(.controls small),
.media :deep(.hint) {
  line-height: 1.55;
  color: var(--muted);
  font-size: 12px;
  overflow-wrap: anywhere;
}
.media :deep(.controls .button-row) {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
.media :deep(.controls button) {
  font-size: 13px;
}
.media :deep(.controls textarea) {
  line-height: 1.65;
}
.media :deep(.controls select) {
  text-overflow: ellipsis;
}
.media :deep(.controls details) {
  border-top: 1px solid var(--border);
  padding-top: 12px;
}
.media :deep(.controls summary) {
  cursor: pointer;
  font-weight: 550;
  color: var(--text);
  font-size: 13px;
}
.media :deep(.controls details[open] summary) {
  margin-bottom: 14px;
}
.media :deep(.controls .submit) {
  padding: 10px 12px;
  font-size: 14px;
  flex: 1;
}
.media :deep(.viewer) {
  display: grid;
  min-width: 0;
  gap: 20px;
  align-content: start;
}
.media :deep(.output) {
  min-height: 294px;
  display: grid;
  align-content: center;
  justify-items: center;
  gap: 13px;
  text-align: center;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 14px;
  padding: 22px;
  overflow: hidden;
  color: var(--muted);
}
.media :deep(.output h3) {
  font-size: 15px;
  color: var(--text);
  font-weight: 550;
  overflow-wrap: anywhere;
}
.media :deep(.output p) {
  max-width: 400px;
  font-size: 13px;
  overflow-wrap: anywhere;
}
.media :deep(.output progress) {
  width: min(320px, 100%);
  height: 6px;
}
.media :deep(.output .empty-icon) {
  background: var(--soft);
  display: grid;
  place-items: center;
  width: 54px;
  height: 54px;
  border-radius: 16px;
  color: var(--accent);
}
.media :deep(.issue) {
  color: var(--danger);
  overflow-wrap: anywhere;
  white-space: pre-wrap;
  padding: 12px 14px;
  background: color-mix(in srgb, var(--danger) 6%, var(--surface));
  font-size: 13px;
  border-radius: 10px;
  user-select: text;
}
@container (max-width:850px) {
  .media :deep(.media-workspace) {
    grid-template-columns: minmax(285px, 42%) minmax(0, 1fr);
    gap: 14px;
  }
  .media :deep(.controls) {
    padding: 16px;
  }
}
@container (max-width:655px) {
  .media :deep(.media-workspace) {
    grid-template-columns: 1fr;
  }
}
</style>
