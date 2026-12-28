<script setup lang="ts">
import { computed, onBeforeUnmount, onDeactivated, ref } from 'vue'
import { Check, FolderOpen, RefreshCw, Trash2, Upload } from 'lucide-vue-next'
import { api, notify, confirmAction } from '../api'
import { browserMode } from '../web'
import { label } from '../language'
import {
  appearance as s,
  savedStyle,
  assets,
  assetURL,
  backdrop,
  stylePath,
  saveAppearance,
  refreshAppearance,
  acceptStyle,
  resetLive,
  fontError,
  type AppearanceState,
  type ColorKey,
  type FontRole,
  type Appearance,
} from '../appearance'
import { useAction, useLoad, bytes } from './common'
import NavigationLayout from './NavigationLayout.vue'
import ThemeTransfer from './ThemeTransfer.vue'
import LanguageSelect from './LanguageSelect.vue'
import SeasonSettings from './SeasonSettings.vue'
import Markdown from '../chat/Markdown.vue'
const { busy, perform } = useAction()
const { loading, error, reload } = useLoad(async () => {
  await refreshAppearance()
})
const dirty = computed(
  () =>
    !!savedStyle.value &&
    (Object.keys(s) as (keyof Appearance)[]).some(
      (k) => JSON.stringify(s[k]) !== JSON.stringify(savedStyle.value!.settings[k])
    )
)
const palettes: Record<string, string[]> = {
  teal: ['松石绿', '#116951'],
  ocean: ['海蓝', '#1972b5'],
  indigo: ['靛紫', '#7353bf'],
  clay: ['陶红', '#ab4833'],
  berry: ['莓果', '#a32e70'],
  gold: ['琥珀', '#8f590e'],
  winter: ['冬日', '#24627c'],
  forest: ['森林', '#4c681d'],
  mono: ['黑白', '#38393c'],
}
const colorModes = ['light', 'dark'] as const
const colorFields = ['accent', 'background', 'foreground'] as const
const colorLabels = { accent: '强调色', background: '背景色', foreground: '文字色' }
const fallback = ['#116951', '#fafbf9', '#1c2824', '#6ed4ae', '#161a19', '#e7eee9']
const colorKey = (mode: string, key: string) => (mode + '_' + key) as ColorKey
const fonts: Record<FontRole, string> = {
  ui_font: '界面字体',
  heading_font: '标题字体',
  chat_font: '聊天字体',
  code_font: '代码字体',
}
const typefaces = {
  default: '默认',
  system: 'System UI',
  sans: 'Sans Serif',
  serif: 'Serif',
  mono: 'Monospace',
  go: 'Go Regular',
  gobold: 'Go Bold',
  gomono: 'Go Mono',
}
const device = ref<string[]>([]),
  query = ref('')
const availableFonts = computed(() =>
  device.value.filter((name) => name.toLowerCase().includes(query.value.trim().toLowerCase()))
)
const imported = computed(() => assets.value.filter((v) => v.kind === 'font'))
const image = ref<HTMLInputElement>(),
  font = ref<HTMLInputElement>(),
  folder = ref<HTMLInputElement>()
const choices = [
  { key: 'size', title: '界面字号', min: 12, max: 20, unit: 'px' },
  { key: 'chat_size', title: '聊天字号', min: 12, max: 25, unit: 'px' },
  { key: 'code_size', title: '代码字号', min: 10, max: 24, unit: 'px' },
  { key: 'scale', title: '界面缩放', min: 80, max: 150, unit: '%' },
  { key: 'contrast', title: '对比度', min: 80, max: 140, unit: '%' },
  { key: 'glass', title: '面板透明度', min: 0, max: 90, unit: '%' },
] as const
const flags = {
  smooth: '字体平滑',
  pointer: '指针光标',
  reduced_motion: '减少动态效果',
  outline: '突出控件边框',
  wrap: '代码自动换行',
  ligatures: '代码连字',
  line_numbers: '代码行号',
  compact: '紧凑导航',
}
const preview = '```go\nmodel := "BQTrain"\nfmt.Println(model, "ready")\n```'
const revision = () => savedStyle.value?.revision || ''
function save() {
  perform(async () => {
    await saveAppearance()
    notify('外观已保存')
  })
}
onBeforeUnmount(resetLive)
onDeactivated(resetLive)
function palette(key: string) {
  s.accent = key
  s.light_accent = ''
  s.dark_accent = ''
}
function reset() {
  perform(async () => {
    if (!(await confirmAction('恢复配色、字体、代码和导航的默认值。已上传的资源会保留。', '重置外观？'))) return
    acceptStyle(await api<AppearanceState>(stylePath + '/reset', { revision: revision(), confirmed: true }))
  })
}
function listFonts() {
  perform(async () => {
    if (browserMode) {
      const access = (window as unknown as { queryLocalFonts?: () => Promise<{ family: string }[]> })
        .queryLocalFonts
      if (!access) throw new Error('当前浏览器不支持读取设备字体，请选择字体文件。')
      device.value = Array.from(new Set((await access.call(window)).map((v) => v.family)))
        .filter((v) => /^[\p{L}\p{M}\p{N} ._-]{1,120}$/u.test(v))
        .sort()
    } else device.value = (await api<{ families: string[] }>(stylePath + '/fonts', { confirmed: true })).families
    if (!device.value.length) notify('未找到设备字体，请直接导入字体文件。', 'info')
  })
}
async function prepare() {
  if (!dirty.value) return true
  if (!(await confirmAction('上传或移除资源前需要先保存当前外观。', '保存当前预览？'))) return false
  await saveAppearance()
  return true
}
function upload(event: Event, kind: 'font' | 'background') {
  const input = event.target as HTMLInputElement
  const files = Array.from(input.files || []).filter((f) => kind !== 'font' || /\.(woff2?|ttf|otf)$/i.test(f.name))
  input.value = ''
  if (!files.length) {
    notify('没有找到支持的文件。', 'info')
    return
  }
  perform(async () => {
    if (!(await prepare())) return
    let loaded = 0,
      failed = 0
    for (const file of files.slice(0, 120)) {
      if (kind === 'font' && imported.value.length >= 3) break
      if (kind === 'font') {
        try {
          if (file.size > 1536 * 1024) throw new Error('字体最大 1.5 MiB')
          await new FontFace('BQFontCheck', await file.arrayBuffer()).load()
        } catch {
          if (files.length === 1) throw new Error('无法读取该字体，请检查文件格式与大小限制。')
          failed++
          continue
        }
      } else if (file.size > 10 * 1024 * 1024) throw new Error('背景图片最大 10 MiB')
      const params = new URLSearchParams({ kind, name: file.name, revision: revision() })
      const before = imported.value.length
      const entry = await api<AppearanceState>(stylePath + '/asset?' + params, file, 'POST')
      acceptStyle(entry)
      if (kind === 'background' || imported.value.length > before) loaded++
    }
    if (kind === 'font')
      notify(
        '新增 ' +
          loaded +
          ' 个字体，跳过 ' +
          (files.length - loaded) +
          ' 个' +
          (failed ? '，其中 ' + failed + ' 个不可读' : '')
      )
    else notify('背景图片已保存')
  })
}
function remove(id: string) {
  perform(async () => {
    if (!(await confirmAction('移除后，使用此资源的选项会恢复默认。', '移除外观资源？')) || !(await prepare()))
      return
    acceptStyle(
      await api<AppearanceState>(
        stylePath + '/asset?id=' + encodeURIComponent(id) + '&revision=' + revision(),
        undefined,
        'DELETE'
      )
    )
  })
}
</script>
<template>
  <div class="stack style-page">
    <section class="panel stack">
      <div class="between">
        <h2>外观与布局</h2>
        <button class="icon" title="重新加载外观" :disabled="loading || busy" @click="reload">
          <RefreshCw :size="15" />
        </button>
      </div>
      <p v-if="error" role="alert">{{ error }}</p>
      <LanguageSelect />
      <ThemeTransfer v-if="savedStyle" :dirty="dirty" />
    </section>
    <template v-if="savedStyle">
      <div class="panel between controls">
        <span>{{ dirty ? '实时预览 · 离开前请保存' : '已同步当前账户' }}</span>
        <div class="tools">
          <button :disabled="busy" @click="reset">恢复默认</button>
          <button :disabled="busy || !dirty" @click="resetLive">放弃预览</button>
          <button class="primary" :disabled="busy || !dirty" @click="save">
            <Check :size="14" />
            保存外观
          </button>
        </div>
      </div>
      <section class="panel stack">
        <div class="between">
          <h2>主题与颜色</h2>
          <select v-model="s.theme" aria-label="明暗模式">
            <option value="system">跟随系统</option>
            <option value="light">浅色</option>
            <option value="dark">深色</option>
          </select>
        </div>
        <div class="tools swatches">
          <button
            v-for="([name, color], key) in palettes"
            :key="key"
            :aria-pressed="s.accent === key"
            @click="palette(key)"
          >
            <i :style="{ background: color }" />
            {{ label(name) }}
          </button>
        </div>
        <div class="two">
          <div class="stack preview" v-for="(mode, n) in colorModes" :key="mode">
            <h3>{{ mode === 'light' ? '浅色模式' : '深色模式' }}</h3>
            <div class="between" v-for="(color, i) in colorFields" :key="color">
              <label class="row">
                <input
                  type="color"
                  :value="s[colorKey(mode, color)] || fallback[n * 3 + i]"
                  @input="s[colorKey(mode, color)] = ($event.target as HTMLInputElement).value"
                />
                {{ label(colorLabels[color]) }}
              </label>
              <button :disabled="!s[colorKey(mode, color)]" @click="s[colorKey(mode, color)] = ''">
                {{ s[colorKey(mode, color)] || '默认' }}
              </button>
            </div>
          </div>
        </div>
        <div class="two">
          <label class="range" v-for="item in choices" :key="item.key">
            <span>{{ label(item.title) }}</span>
            <input type="range" v-model.number="s[item.key]" :min="item.min" :max="item.max" />
            <output>{{ s[item.key] }}{{ item.unit }}</output>
          </label>
        </div>
        <div class="two">
          <label class="row" v-for="(title, key) in flags" :key="key">
            <input type="checkbox" v-model="s[key]" />
            {{ label(title) }}
          </label>
        </div>
      </section>
      <section class="panel stack">
        <h2>字体与代码</h2>
        <div class="tools">
          <button class="secondary" :disabled="busy" @click="listFonts">读取设备字体</button>
          <button class="secondary" :disabled="busy || imported.length >= 3" @click="font?.click()">
            <Upload :size="14" />
            上传字体
          </button>
          <button class="secondary" :disabled="busy || imported.length >= 3" @click="folder?.click()">
            <FolderOpen :size="14" />
            选择字体文件夹
          </button>
          <input
            type="file"
            ref="font"
            hidden
            multiple
            accept=".ttf,.otf,.woff,.woff2"
            @change="upload($event, 'font')"
          />
          <input type="file" ref="folder" hidden multiple webkitdirectory @change="upload($event, 'font')" />
          <input v-if="device.length" type="search" v-model="query" placeholder="筛选设备字体" />
        </div>
        <p class="hint">可导入 3 个字体，每个最多 1.5 MiB。选择文件夹时按顺序导入至上限。只在当前工作区保存。</p>
        <div v-for="item in imported" :key="item.id" class="between">
          <span class="truncate">{{ item.name }} · {{ bytes(item.bytes) }}</span>
          <button class="icon" title="移除字体" @click="remove(item.id)"><Trash2 :size="14" /></button>
        </div>
        <p class="warning" v-if="fontError">{{ fontError }}</p>
        <div class="two">
          <label class="col" v-for="(name, key) in fonts" :key="key">
            {{ label(name) }}
            <select v-model="s[key]" :aria-label="label(name)">
              <optgroup label="内置字体">
                <option v-for="(text, id) in typefaces" :key="id" :value="id">{{ label(text) }}</option>
              </optgroup>
              <optgroup v-if="imported.length" label="已导入">
                <option v-for="f in imported" :key="f.id" :value="'asset:' + f.id">{{ f.name }}</option>
              </optgroup>
              <optgroup label="设备字体" v-if="device.length || s[key].startsWith('device:')">
                <option
                  v-if="s[key].startsWith('device:') && !availableFonts.includes(s[key].slice(7))"
                  :value="s[key]"
                >
                  {{ s[key].slice(7) }}
                </option>
                <option v-for="f in availableFonts" :key="f" :value="'device:' + f">{{ f }}</option>
              </optgroup>
            </select>
          </label>
        </div>
        <Markdown :text="preview" />
      </section>
      <section class="panel stack">
        <h2>聊天布局</h2>
        <div class="two">
          <label class="col">
            聊天宽度
            <select v-model="s.width">
              <option value="standard">标准</option>
              <option value="wide">宽</option>
              <option value="full">全宽</option>
            </select>
          </label>
          <label class="col">
            已发送的附件
            <select v-model="s.attachments">
              <option value="auto">超过六个时紧凑显示</option>
              <option value="list">标准</option>
              <option value="chips">紧凑</option>
            </select>
          </label>
        </div>
        <div class="tools">
          <button class="secondary" :disabled="busy" @click="image?.click()">
            <Upload :size="14" />
            上传聊天背景
          </button>
          <input
            type="file"
            hidden
            ref="image"
            accept="image/png,image/jpeg,image/gif,image/webp"
            @change="upload($event, 'background')"
          />
          <template v-if="backdrop">
            <label class="row">
              <input type="checkbox" v-model="s.background" />
              显示背景图片
            </label>
            <select v-model="s.background_fit" aria-label="图片填充方式">
              <option value="cover">铺满</option>
              <option value="contain">适应</option>
              <option value="tile">平铺</option>
            </select>
            <button @click="remove(backdrop.id)">移除背景</button>
          </template>
        </div>
        <template v-if="backdrop">
          <div class="two">
            <label class="range">
              不透明度
              <input type="range" min="0" max="100" v-model.number="s.opacity" />
              <output>{{ s.opacity }}%</output>
            </label>
            <label class="range">
              模糊
              <input type="range" min="0" max="28" v-model.number="s.blur" />
              <output>{{ s.blur }}px</output>
            </label>
          </div>
          <div class="sample-chat">
            <img
              v-if="s.background"
              :src="assetURL(backdrop.id)"
              alt=""
              :style="{ opacity: s.opacity / 100, filter: 'blur(' + s.blur + 'px)' }"
            />
            <b>聊天背景预览</b>
          </div>
        </template>
      </section>
      <SeasonSettings />
      <section class="panel stack"><NavigationLayout /></section>
      <section class="panel stack"><NavigationLayout menu /></section>
    </template>
  </div>
</template>
<style scoped>
.style-page {
  font-size: 13px;
}
.controls {
  position: sticky;
  top: 0;
  z-index: 3;
  padding: 11px 16px;
  box-shadow: var(--shadow-xs);
  gap: 7px;
  flex-wrap: wrap;
}
.controls span {
  font-size: 12px;
  color: var(--muted);
}
.two {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(215px, 100%), 1fr));
  gap: 13px 18px;
  align-items: center;
}
.two select {
  width: 100%;
  min-width: 0;
}
select {
  max-width: 100%;
  width: auto;
}
.swatches button {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 13px;
  padding: 6px 9px;
  border: 1px solid var(--border);
}
.swatches i {
  width: 15px;
  height: 15px;
  border-radius: 50%;
}
.swatches button[aria-pressed='true'] {
  border-color: var(--accent);
  color: var(--accent);
  background: var(--tint);
}
.preview {
  padding: 14px;
  background: var(--soft);
  border-radius: 12px;
  gap: 8px;
}
.preview button {
  font-size: 12px;
}
input[type='color'] {
  width: 27px;
  height: 27px;
  border: none;
  background: transparent;
  padding: 0;
}
.range {
  display: grid;
  grid-template-columns: auto minmax(55px, 1fr) 48px;
  align-items: center;
  gap: 7px;
}
.range output {
  justify-self: end;
  font-variant-numeric: tabular-nums;
}
input[type='range'] {
  width: 100%;
  min-width: 0;
  padding: 0;
  border: 0;
}
.sample-chat {
  min-height: 120px;
  overflow: hidden;
  border-radius: 12px;
  display: grid;
  place-items: center;
  position: relative;
  background: var(--bg);
}
.sample-chat img {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  object-fit: cover;
}
.sample-chat b {
  position: relative;
  font: var(--chat-size)/1.5 var(--chat-font, inherit);
}
.warning {
  color: var(--danger);
}
</style>
