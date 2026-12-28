<script setup lang="ts">
import { label as translateUI } from '../words'
import { ref, watch } from 'vue'
import { Copy, FileInput, FileOutput, Undo2 } from 'lucide-vue-next'
import { api, copy, download, notify, confirmAction } from '../api'
import { stylePath, savedStyle, acceptStyle, type Appearance, type AppearanceState } from '../appearance'
import { useAction } from './common'
import Sheet from './Sheet.vue'
const { dirty } = defineProps<{ dirty: boolean }>()
type Review = { name: string; stamp: string; settings: Appearance; changes: string[]; warnings: string[] }
const mode = ref<'import' | 'export' | ''>('')
const name = ref('BQTrain')
const includeLayout = ref(false),
  includeAssets = ref(false)
const file = ref<HTMLInputElement>()
const source = ref(''),
  fileName = ref('')
const review = ref<Review>()
const { busy, perform } = useAction()
const fieldNames: Record<string, string> = {
  theme: '明暗模式',
  accent: '配色主题',
  compact: '紧凑导航',
  light_accent: '浅色强调色',
  dark_accent: '深色强调色',
  light_background: '浅色背景',
  dark_background: '深色背景',
  light_foreground: '浅色文字',
  dark_foreground: '深色文字',
  width: '对话宽度',
  ui_font: '界面字体',
  chat_font: '聊天字体',
  code_font: '代码字体',
  heading_font: '标题字体',
  size: '字体大小',
  chat_size: '聊天字号',
  code_size: '代码字号',
  scale: '界面缩放',
  menu: '个人菜单',
  sidebar: '侧栏导航',
  contrast: '对比度',
  opacity: '图片不透明度',
  line_numbers: '代码行号',
  wrap: '代码换行',
  ligatures: '字体连字',
  background: '背景图片',
  glass: '透明效果',
  blur: '背景模糊',
}
watch([source, includeLayout, includeAssets], () => (review.value = undefined))
function start(value: 'import' | 'export') {
  includeLayout.value = false
  includeAssets.value = false
  review.value = undefined
  source.value = fileName.value = ''
  mode.value = value
}
function read(e: Event) {
  const input = e.target as HTMLInputElement
  const value = input.files?.[0]
  input.value = ''
  if (!value) return
  perform(async () => {
    if (value.size > 24 * 1024 * 1024) throw new Error('主题文件最大 24 MiB')
    source.value = await value.text()
    fileName.value = value.name
  })
}
function transfer() {
  perform(async () => {
    const options = {
      revision: savedStyle.value!.revision,
      assets: includeAssets.value,
      layout: includeLayout.value,
      content: source.value,
    }
    if (!review.value) {
      review.value = await api<Review>(stylePath + '/review', options)
      return
    }
    const result = await api<AppearanceState>(stylePath + '/import', {
      ...options,
      confirmed: true,
      stamp: review.value.stamp,
    })
    acceptStyle(result)
    mode.value = ''
    notify('主题已应用，可撤销上一次更改')
  })
}
function save(code = false) {
  perform(async () => {
    const params = new URLSearchParams({
      name: name.value.trim(),
      assets: String(includeAssets.value),
      layout: String(includeLayout.value),
      code: String(code),
    })
    const path = stylePath + '/export?' + params
    if (code) await copy((await api<{ code: string }>(path)).code)
    else await download(path, (name.value.trim().replace(/[\\/:*?"<>|]/g, '-') || 'BQTrain') + '.bqtheme.json')
    mode.value = ''
  })
}
function undo() {
  perform(async () => {
    if (!(await confirmAction('将恢复上一次保存或导入前的外观、布局和资源。', '撤销外观更改？'))) return
    acceptStyle(await api<AppearanceState>(stylePath + '/undo', { revision: savedStyle.value!.revision }))
    notify('已恢复之前的外观')
  })
}
</script>
<template>
  <div class="stack">
    <div class="tools">
      <button class="secondary" :disabled="busy || dirty" @click="start('import')">
        <FileInput :size="14" />
        导入主题
      </button>
      <button class="secondary" :disabled="busy || dirty" @click="start('export')">
        <FileOutput :size="14" />
        导出主题
      </button>
      <button v-if="savedStyle?.undo" :disabled="busy || dirty" @click="undo">
        <Undo2 :size="14" />
        撤销上次更改
      </button>
    </div>
    <p class="hint" v-if="dirty">请先保存或放弃预览，再导入、导出或撤销。</p>
    <Sheet v-if="mode" :busy="busy" @close="mode = ''" :title="mode === 'export' ? '导出主题' : '导入主题'">
      <div class="stack transfer">
        <label class="col" v-if="mode === 'export'">
          主题名称
          <input maxlength="80" v-model="name" />
        </label>
        <template v-else>
          <input type="file" ref="file" hidden accept=".json,.bqtheme" @change="read" />
          <div class="tools">
            <button class="secondary" @click="file?.click()">选择主题文件</button>
            <span class="hint" v-if="fileName">{{ fileName }}</span>
            <button v-if="fileName" @click="source = fileName = ''">清除文件</button>
          </div>
          <textarea
            v-if="!fileName"
            rows="4"
            v-model.trim="source"
            aria-label="主题代码"
            placeholder="粘贴 BQTHEME1 主题代码或主题 JSON"
          />
        </template>
        <label class="row">
          <input v-model="includeLayout" type="checkbox" />
          包含侧栏和个人菜单布局
        </label>
        <label class="row">
          <input v-model="includeAssets" type="checkbox" />
          包含背景图和使用中的导入字体
        </label>
        <p class="hint">
          {{
            mode === 'export'
              ? '背景图可能包含私人信息。分享字体前请确认允许分发。纯文本代码不包含资源。'
              : '请只导入可信的主题和字体。导入背景会替换当前背景，应用后可撤销。'
          }}
        </p>
        <div class="stack" v-if="mode === 'import' && review">
          <h3>{{ review.name || 'BQTrain' }} · {{ review.changes.length }} 项变更</h3>
          <div class="changes">
            <p v-for="key in review.changes" :key="key">
              {{ translateUI(fieldNames[key] || key) }}
              <span class="hint">{{ String(review.settings[key as keyof Appearance] ?? '') }}</span>
            </p>
          </div>
          <p v-for="warning of review.warnings" class="hint" :key="warning">{{ warning }}</p>
          <p v-if="!review.changes.length" class="hint">当前选择不会改变外观。</p>
        </div>
      </div>
      <template #footer>
        <button :disabled="busy" @click="mode = ''">取消</button>
        <template v-if="mode === 'export'">
          <button class="secondary" :disabled="busy || includeAssets" @click="save(true)">
            <Copy :size="14" />
            复制主题代码
          </button>
          <button class="primary" :disabled="busy" @click="save()">保存主题文件</button>
        </template>
        <button
          v-else
          class="primary"
          :disabled="busy || !source || review?.changes.length === 0"
          @click="transfer"
        >
          {{ review ? '应用主题' : '检查变更' }}
        </button>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
.transfer {
  font-size: 13px;
}
.changes {
  display: grid;
  gap: 7px;
  max-height: 30vh;
  overflow: auto;
  overflow-wrap: anywhere;
}
.changes p {
  padding: 7px;
  background: var(--soft);
  border-radius: 7px;
}
textarea {
  resize: vertical;
}
</style>
