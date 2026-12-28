<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowRight, Check, Image, Upload } from 'lucide-vue-next'
import { api, canManageHost, navigate, notify } from '../api'
import { profilePath, setProfile, refreshProfile, type Profile } from '../profile'
import {
  appearance,
  refreshAppearance,
  saveAppearance,
  resetLive,
  acceptStyle,
  backdrop,
  savedStyle,
  stylePath,
  type AppearanceState,
} from '../appearance'
import { bytes, useLoad, useAction } from './common'
import { label } from '../words'
import LanguageSelect from './LanguageSelect.vue'
import ProfileImage from './ProfileImage.vue'
import Sheet from './Sheet.vue'
const emit = defineEmits<{ close: [] }>()
const step = ref(0)
const titles = ['个人资料', '选择外观', '设备与连接', '准备就绪']
const user = ref<Profile>()
const photo = ref<HTMLInputElement>(),
  wallpaper = ref<HTMLInputElement>()
const hardware = ref<{
  cpu_count: number
  backend: string
  unified: boolean
  ram_bytes?: number
  devices: { name: string; vram_gb: number }[]
  training?: boolean
  llama?: { available: boolean }
}>()
const { perform, busy } = useAction()
const { error, loading, reload } = useLoad(async () => {
  const [u, info] = await Promise.all([refreshProfile(), api('/api/settings/about'), refreshAppearance()])
  user.value = { ...u }
  hardware.value = info
})
const pictures = ['default', 'leaf', 'moon', 'star', 'mountain', 'flame'] as const
const colors = [
  ['teal', '#116951', '松石绿'],
  ['ocean', '#1972b5', '海蓝'],
  ['indigo', '#7353bf', '靛紫'],
  ['clay', '#ab4833', '陶红'],
  ['winter', '#24627c', '冬日'],
  ['mono', '#38393c', '黑白'],
]
const themes = { system: '跟随系统', light: '浅色', dark: '深色' }
const shade = ref(false)
watch(
  () => appearance.glass,
  (v) => {
    shade.value = v > 0
  },
  { immediate: true }
)
const hasWallpaper = computed(() => !!backdrop.value)
function file(event: Event, kind: 'avatar' | 'background') {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file || !user.value) return
  perform(async () => {
    if (file.size > 10 * 1024 * 1024 || !/^image\/(png|jpeg|webp|gif)$/.test(file.type))
      throw new Error(label('请使用不超过 10 MiB 的 PNG、JPEG、WebP 或 GIF'))
    if (kind === 'avatar') {
      const data = await api<Profile>(
        profilePath + '/avatar?revision=' + encodeURIComponent(user.value!.revision),
        file,
        'PUT'
      )
      setProfile(data)
      Object.assign(user.value!, { avatar_rev: data.avatar_rev, picture: data.picture, revision: data.revision })
    } else {
      const before = {
        theme: appearance.theme,
        accent: appearance.accent,
        light_accent: appearance.light_accent,
        dark_accent: appearance.dark_accent,
        glass: appearance.glass,
      }
      const params = new URLSearchParams({ kind, name: file.name, revision: savedStyle.value?.revision || '' })
      acceptStyle(await api<AppearanceState>(stylePath + '/asset?' + params, file, 'POST'))
      Object.assign(appearance, before, { background: true })
    }
    notify('图片已保存')
  })
}
function next() {
  perform(async () => {
    if (step.value === 0 && user.value) {
      const saved = await api<Profile>(profilePath, user.value, 'PUT')
      user.value = { ...saved }
      setProfile(saved)
    }
    if (step.value === 1) await saveAppearance()
    step.value++
  })
}
function back() {
  if (step.value === 1) resetLive()
  step.value = Math.max(0, step.value - 1)
}
function leave() {
  if (busy.value) return
  if (step.value === 1) resetLive()
  emit('close')
}
function complete(page: string, params: Record<string, string> = {}) {
  perform(async () => {
    if (step.value === 1) resetLive()
    await api('/api/chat/settings', { setupComplete: true }, 'PUT')
    emit('close')
    navigate(page, params)
  })
}
</script>
<template>
  <Sheet title="设置工作区" :width="622" :busy="busy" @close="leave">
    <section class="stack setup-guide">
      <div class="steps">
        <span v-for="(name, index) in titles" :class="{ active: step === index, done: step > index }">
          <Check v-if="step > index" :size="12" />
          {{ label(name) }}
        </span>
      </div>
      <div class="failure" v-if="error">
        {{ error }}
        <button @click="reload()">重试</button>
      </div>
      <template v-else-if="user && hardware">
        <template v-if="step === 0">
          <h2>欢迎使用 BQTrain</h2>
          <LanguageSelect simple />
          <div class="row">
            <ProfileImage :data="user" :size="48" />
            <label class="col fill">
              显示名称
              <input v-model.trim="user.name" maxlength="80" placeholder="仅用于显示" />
            </label>
          </div>
          <div class="tools">
            <button
              v-for="id of pictures"
              class="icon"
              :aria-label="id"
              :aria-pressed="user.picture === id"
              @click="user.picture = id"
            >
              <ProfileImage :data="{ ...user, picture: id }" :size="24" />
            </button>
            <input
              hidden
              type="file"
              ref="photo"
              accept="image/png,image/jpeg,image/webp,image/gif"
              @change="file($event, 'avatar')"
            />
            <button :disabled="busy" @click="photo?.click()">
              <Upload :size="14" />
              上传头像
            </button>
          </div>
          <p class="hint">图片选定后立即保存。显示名称只用于界面，可以稍后在个人资料中修改。</p>
        </template>
        <template v-if="step === 1">
          <h2>选择主题和聊天背景</h2>
          <div class="tools">
            <button
              v-for="(name, id) of themes"
              :aria-pressed="id === appearance.theme"
              @click="appearance.theme = id"
            >
              {{ label(name) }}
            </button>
          </div>
          <div class="tools">
            <button
              class="tint"
              v-for="[id, hex, name] of colors"
              :aria-pressed="id === appearance.accent"
              :title="label(name)"
              @click="
                () => {
                  appearance.accent = id
                  appearance.dark_accent = ''
                  appearance.light_accent = ''
                }
              "
            >
              <i :style="{ background: hex }" />
              {{ label(name) }}
            </button>
          </div>
          <div class="tools">
            <input
              type="file"
              hidden
              ref="wallpaper"
              accept="image/png,image/jpeg,image/webp,image/gif"
              @change="file($event, 'background')"
            />
            <button @click="wallpaper?.click()" :disabled="busy">
              <Image :size="14" />
              上传聊天背景
            </button>
            <label v-if="hasWallpaper" class="row">
              <input type="checkbox" v-model="appearance.background" />
              显示背景图片
            </label>
            <label class="row">
              <input type="checkbox" :checked="shade" @change="appearance.glass = shade ? 0 : 18" />
              半透明面板
            </label>
          </div>
          <p class="hint">可随时在外观设置中更换配色、字体和背景。上传图片会立即替换原有图片。</p>
        </template>
        <template v-if="step === 2">
          <h2>当前设备</h2>
          <div class="devices">
            <div>
              <b>{{ hardware.backend.toUpperCase() }}</b>
              <small>计算后端</small>
            </div>
            <div>
              <b>{{ hardware.cpu_count }}</b>
              <small>逻辑处理器</small>
            </div>
            <div>
              <b>{{ bytes(hardware.ram_bytes) }}</b>
              <small>{{ hardware.unified ? '统一内存' : '系统内存' }}</small>
            </div>
          </div>
          <div v-for="device in hardware.devices" class="between">
            <strong>{{ device.name }}</strong>
            <code>{{ device.vram_gb }} GiB</code>
          </div>
          <p class="hint" v-if="hardware.backend === 'cpu'">
            已选择 CPU 计算。大模型和媒体生成可能需要较多时间与内存。
          </p>
          <p v-if="hardware.llama?.available">llama.cpp 已就绪，可在模型库选择 GGUF 权重。</p>
          <p v-if="hardware.training === false">训练和导出需要独立的 Python 计算环境，可稍后在运行环境中安装。</p>
          <p class="hint">也可以使用 ChatGPT、Claude Code 或兼容接口。外部连接需要单独配置和授权。</p>
        </template>
        <template v-if="step === 3">
          <h2>选择接下来要做的事</h2>
          <div class="quick">
            <button @click="complete('chat', { tour: '1' })">浏览工作台导览</button>
            <button @click="complete('models')">选择本机模型</button>
            <button @click="complete('settings', { tab: 'providers' })">连接模型提供商</button>
            <button v-if="canManageHost()" @click="complete('runtime', { section: 'install' })">
              准备计算环境
            </button>
            <button @click="complete('media', { type: 'image' })">生成图片</button>
            <button @click="complete('train')">配置训练</button>
          </div>
        </template>
      </template>
      <div class="between">
        <button class="secondary" :disabled="busy" @click="complete('chat')">跳过设置</button>
        <div class="row">
          <button v-if="step" class="secondary" @click="back" :disabled="busy">上一步</button>
          <button v-if="step < 3" class="primary" :disabled="busy || loading || !!error" @click="next">
            {{ step < 2 ? '保存并继续' : '继续' }}
            <ArrowRight :size="15" />
          </button>
          <button v-else class="primary" @click="complete('chat')" :disabled="busy">开始对话</button>
        </div>
      </div>
    </section>
  </Sheet>
</template>
<style scoped>
.setup-guide {
  min-height: 330px;
  gap: 18px;
  font-size: 14px;
  justify-content: center;
}
.steps,
.devices,
.quick {
  display: grid;
  gap: 8px;
}
.steps {
  grid-template-columns: repeat(4, 1fr);
  font-size: 12px;
  color: var(--muted);
}
.steps span {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 4px;
  border-top: 3px solid var(--border);
  padding-top: 6px;
}
.steps .active,
.steps .done {
  border-color: var(--accent);
  color: var(--accent-text);
}
.devices {
  grid-template-columns: repeat(3, 1fr);
}
.devices div {
  border-radius: 12px;
  background: var(--soft);
  padding: 14px;
  display: grid;
  gap: 5px;
}
.devices b {
  font-size: 18px;
}
.devices small {
  color: var(--muted);
}
.quick {
  grid-template-columns: repeat(auto-fit, minmax(min(210px, 100%), 1fr));
}
.quick button {
  min-height: 50px;
  text-align: left;
}
.tint i {
  display: block;
  width: 13px;
  height: 13px;
  border-radius: 50%;
}
[aria-pressed='true'] {
  border-color: var(--accent);
  color: var(--accent-text);
  box-shadow: 0 0 0 1px var(--accent);
}
</style>
