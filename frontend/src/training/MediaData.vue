<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref, shallowRef, watch } from 'vue'
import {
  BookImage,
  ChevronLeft,
  ChevronRight,
  FolderOpen,
  LoaderCircle,
  PencilLine,
  Plus,
  Save,
  Trash2,
  Upload,
} from 'lucide-vue-next'
import { alertError, api, blobURL, confirmAction, notify, pick, upload } from '../api'
import type { Family, MediaDataset, MediaInfo, TrainForm } from './config'
import { size } from './metrics'
import { enc, message } from './session'

interface Example {
  id: string
  label: string
  repo: string
  description: string
  license: string
  image_cap: number
  suggested_trigger?: string
}
interface Picture {
  filename: string
  caption?: string
  caption_source?: 'sidecar' | 'metadata' | 'none'
  kind: string
  width: number
  height: number
  size_bytes: number
}
const props = defineProps<{ form: TrainForm; info?: MediaInfo; family?: Family }>()
const emit = defineEmits<{ reload: [] }>()
const m = computed(() => props.form.media)
const chosen = computed(() =>
  props.info?.datasets.find((d) => d.name === m.value.data_dir || d.path === m.value.data_dir)
)
const uploading = ref(false)
const name = ref('')
const files = ref<HTMLInputElement>()
const selectedFiles = shallowRef<File[]>([])
const useExisting = ref(false)
const mode = ref<'select' | 'upload' | 'example'>('select')
const error = ref('')
const examples = ref<Example[]>([])
const exampleID = ref('')
const example = computed(() => examples.value.find((item) => item.id === exampleID.value))
const gallery = ref<Picture[]>([])
const unlabelled = ref(false)
const images = computed(() => gallery.value.filter((pic) => !unlabelled.value || !pic.caption))
const selected = ref('')
const selectedItem = computed(() => gallery.value.find((item) => item.filename === selected.value))
const caption = ref('')
const page = ref(0)
const pageSize = 12
const visible = computed(() => images.value.slice(page.value * pageSize, (page.value + 1) * pageSize))
const loading = ref(false)
const editing = ref(false)
const saving = ref(false)
const base = '/api/train/diffusion'
const galleryPath = computed(() => base + '/dataset/' + enc(chosen.value?.name || ''))
let loadId = 0
watch(
  () => chosen.value?.name,
  () => {
    loadId++
    loading.value = false
    gallery.value = []
    selected.value = ''
    page.value = 0
    if (chosen.value && editing.value) void inspect()
  }
)
watch(unlabelled, () => {
  page.value = 0
})
watch(mode, async (value) => {
  error.value = ''
  if (value === 'example' && !examples.value.length) {
    try {
      examples.value = (await api<{ examples: Example[] }>(base + '/dataset-examples')).examples
      exampleID.value = examples.value[0]?.id || ''
    } catch (e) {
      error.value = message(e)
    }
  }
})
async function inspect() {
  if (!chosen.value) return
  const i = ++loadId
  loading.value = true
  try {
    const response = await api<{ images: Picture[] }>(
      galleryPath.value + '/images?caption_column=' + enc(m.value.caption_column || 'text')
    )
    if (i !== loadId) return
    gallery.value = response.images
    selected.value = ''
    page.value = 0
    if (visible.value[0]) selectImage(visible.value[0])
  } catch (e) {
    if (i === loadId) alertError(e)
  } finally {
    if (i === loadId) loading.value = false
  }
}
function selectImage(item: Picture) {
  selected.value = item.filename
  caption.value = item.caption || ''
}
async function saveCaption() {
  const item = selectedItem.value
  if (!item || saving.value) return
  const i = loadId
  saving.value = true
  try {
    const updated = await api<Picture>(
      galleryPath.value + '/caption/' + enc(item.filename),
      { caption: caption.value },
      'PUT'
    )
    if (i !== loadId) return
    Object.assign(item, updated)
    if (selected.value === item.filename) caption.value = item.caption || ''
    emit('reload')
    notify('标注已更新')
  } catch (e) {
    alertError(e)
  } finally {
    saving.value = false
  }
}
async function remove() {
  const item = selectedItem.value
  const i = loadId
  if (
    !item ||
    saving.value ||
    !(await confirmAction('将删除 ' + item.filename + ' 及关联标注，无法撤销。', '删除该素材？')) ||
    i !== loadId
  )
    return
  saving.value = true
  try {
    await api(galleryPath.value + '/image/' + enc(item.filename), undefined, 'DELETE')
    if (i !== loadId) return
    gallery.value = gallery.value.filter((pic) => pic.filename !== item.filename)
    selected.value = ''
    page.value = Math.max(0, Math.min(page.value, Math.ceil(images.value.length / pageSize) - 1))
    emit('reload')
    notify('已删除素材')
  } catch (e) {
    alertError(e)
  } finally {
    saving.value = false
  }
}
async function choose() {
  try {
    const path = await pick('directory', '选择训练媒体目录')
    if (path) m.value.data_dir = path
  } catch (e) {
    alertError(e)
  }
}
async function add() {
  const isExample = mode.value === 'example'
  const ex = example.value
  const folder = name.value.trim()
  if (isExample) {
    if (
      !ex ||
      !(await confirmAction(
        '在当前工作区生成 ' + ex.image_cap + ' 张几何图形和对应标注。不会下载外部文件。',
        '导入示例数据集？'
      ))
    )
      return
  } else {
    if (!/^[A-Za-z0-9][A-Za-z0-9._ -]{0,127}$/.test(folder) || folder.includes('..') || folder.endsWith('.')) {
      error.value = '目录名请使用英文字母、数字、空格、点、下划线或短横线，且以字母或数字开头。'
      return
    }
    if (
      useExisting.value &&
      !(await confirmAction(
        '将向 ' + folder + ' 添加 ' + selectedFiles.value.length + ' 个文件。',
        '追加训练文件？'
      ))
    )
      return
  }
  error.value = ''
  uploading.value = true
  try {
    let r: MediaDataset
    if (isExample && ex) {
      r = await api<MediaDataset>(base + '/dataset/import-example', { id: ex.id, name: folder || undefined })
      if (ex.suggested_trigger && !m.value.instance_prompt) m.value.instance_prompt = ex.suggested_trigger
    } else {
      const data = new FormData()
      data.set('name', folder)
      data.set('create_only', String(!useExisting.value))
      selectedFiles.value.forEach((file) => data.append('files', file, file.name))
      r = await upload<MediaDataset>(base + '/dataset', data)
    }
    m.value.data_dir = r.name
    name.value = ''
    selectedFiles.value = []
    mode.value = 'select'
    useExisting.value = false
    emit('reload')
    if (editing.value && chosen.value?.name === r.name) await inspect()
    notify('数据集已保存')
  } catch (e) {
    error.value = message(e)
  } finally {
    uploading.value = false
  }
}
</script>
<template>
  <section class="ft-main panel">
    <div class="ft-split">
      <h2 class="ft-caption">
        <BookImage :size="18" />
        训练素材
      </h2>
      <div class="ft-tabs">
        <button :disabled="uploading" :class="{ active: mode === 'select' }" @click="mode = 'select'">
          已有素材
        </button>
        <button :disabled="uploading" :class="{ active: mode === 'upload' }" @click="mode = 'upload'">上传</button>
        <button
          v-if="!family?.is_video"
          :disabled="uploading"
          :class="{ active: mode === 'example' }"
          @click="mode = 'example'"
        >
          示例集
        </button>
      </div>
    </div>
    <template v-if="mode === 'select'">
      <label class="ft-label">
        数据目录
        <select v-if="info?.datasets.length" v-model="m.data_dir">
          <option value="">选择数据集</option>
          <option v-for="d in info.datasets" :key="d.path" :value="m.data_dir === d.path ? d.path : d.name">
            {{ d.name }} · {{ d.image_count }} 张图 · {{ d.clip_count }} 个视频 · {{ d.caption_count }} 条标注
          </option>
        </select>
      </label>
      <div class="ft-row">
        <input
          v-model.trim="m.data_dir"
          aria-label="素材文件夹"
          placeholder="数据集名称或服务端目录"
          spellcheck="false"
        />
        <button class="secondary" @click="choose">
          <FolderOpen :size="15" />
          选择
        </button>
      </div>
      <p v-if="info" class="ft-note">已管理目录位于 {{ info.datasets_root }}</p>
      <p v-if="chosen?.clip_count && !family?.is_video" class="ft-warn">
        当前图像模型只会读取图片，视频训练请选择 Wan 2.1。
      </p>
      <p v-if="chosen && chosen.clip_count > 0 && chosen.image_count > 0" class="ft-warn">
        建议拆分为单独的图片集与视频集，避免混合输入。
      </p>
    </template>
    <template v-else>
      <template v-if="mode === 'example'">
        <label class="ft-label">
          示例数据
          <select v-model="exampleID">
            <option v-for="item in examples" :key="item.id" :value="item.id">{{ item.label }}</option>
          </select>
        </label>
        <div v-if="example" class="ft-info">
          <p>{{ example.description }}</p>
          <p class="ft-note">{{ example.repo }} · {{ example.license }} · 最多 {{ example.image_cap }} 张</p>
        </div>
      </template>
      <label v-else class="ft-check">
        <input v-model="useExisting" type="checkbox" />
        追加到已有数据集
      </label>
      <label class="ft-label">
        目标目录名
        <select v-if="useExisting && mode === 'upload'" v-model="name">
          <option value="">选择现有目录</option>
          <option
            v-for="v in [
              ...(info?.datasets.map((d) => d.name) || []),
              ...(info?.continuation_dataset_names || []),
            ]"
            :key="v"
          >
            {{ v }}
          </option>
        </select>
        <input
          v-else
          v-model.trim="name"
          :placeholder="mode === 'example' ? exampleID || '使用默认名称' : 'style-photos'"
          maxlength="128"
        />
      </label>
      <template v-if="mode === 'upload'">
        <input
          ref="files"
          type="file"
          accept=".png,.jpg,.jpeg,.webp,.bmp,.mp4,.mov,.mkv,.webm,.m4v,.avi,.txt,.caption,.jsonl"
          hidden
          multiple
          @change="selectedFiles = Array.from(files?.files || [])"
        />
        <button class="pick" @click="files?.click()">
          <Plus :size="20" />
          {{
            selectedFiles.length ? '已选择 ' + selectedFiles.length + ' 个文件' : '选择图片、视频与同名标注文件'
          }}
          <small>支持图片、视频和同名 .txt 或 .caption 标注，也可以上传 metadata.jsonl</small>
        </button>
      </template>
      <button
        class="primary"
        :disabled="uploading || (mode === 'upload' ? !selectedFiles.length || !name : !example)"
        @click="add"
      >
        <component :is="uploading ? LoaderCircle : Upload" :class="{ 'ft-spin': uploading }" :size="15" />
        {{ uploading ? '导入中…' : '导入素材' }}
      </button>
    </template>
    <p v-if="error" class="ft-error">{{ translateUI(error) }}</p>
    <hr class="ft-line" />
    <label class="ft-label">
      默认提示词
      <textarea v-model="m.instance_prompt" placeholder="用于没有单独标注的素材" />
    </label>
    <label class="ft-label">
      元数据标注列
      <input v-model.trim="m.caption_column" placeholder="text" />
    </label>
  </section>
  <section v-if="chosen?.image_count || chosen?.clip_count" class="panel ft-main">
    <div class="ft-split">
      <h2 class="ft-caption">
        <PencilLine :size="18" />
        素材标注
      </h2>
      <button
        class="secondary"
        @click="
          () => {
            editing = !editing
            editing && inspect()
          }
        "
      >
        {{ editing ? '收起' : '浏览与编辑' }}
      </button>
    </div>
    <template v-if="editing">
      <div class="ft-split">
        <label class="ft-check">
          <input v-model="unlabelled" type="checkbox" />
          仅看未标注
        </label>
        <div class="ft-row">
          <button class="icon" :disabled="!page" title="上一页" @click="page--"><ChevronLeft :size="15" /></button>
          <span class="ft-note">{{ page + 1 }} / {{ Math.max(1, Math.ceil(images.length / pageSize)) }}</span>
          <button class="icon" :disabled="(page + 1) * pageSize >= images.length" title="下一页" @click="page++">
            <ChevronRight :size="15" />
          </button>
        </div>
      </div>
      <p v-if="loading" class="ft-note">加载素材列表…</p>
      <p v-else-if="!visible.length" class="ft-note">当前筛选条件下没有素材。</p>
      <div v-else class="thumbs">
        <button
          v-for="img in visible"
          :key="img.filename"
          :title="img.filename"
          :class="{ active: selected === img.filename }"
          @click="selectImage(img)"
        >
          <span v-if="img.kind === 'clip'" class="clip-label">视频 · {{ img.filename }}</span>
          <img
            v-else
            :src="blobURL(galleryPath + '/image/' + enc(img.filename) + '?thumb=180')"
            :alt="img.filename"
            loading="lazy"
          />
          <i v-if="img.caption" />
        </button>
      </div>
      <template v-if="selectedItem">
        <div class="ft-row">
          <video
            v-if="selectedItem.kind === 'clip'"
            class="large"
            controls
            muted
            preload="metadata"
            :src="blobURL(galleryPath + '/image/' + enc(selectedItem.filename))"
          />
          <img
            v-else
            class="large"
            :src="blobURL(galleryPath + '/image/' + enc(selectedItem.filename) + '?thumb=640')"
            :alt="selectedItem.filename"
          />
          <label class="ft-label ft-rest">
            <span class="truncate">{{ selectedItem.filename }}</span>
            <small>
              <span v-if="selectedItem.width">{{ selectedItem.width }} × {{ selectedItem.height }} ·</span>
              {{ size(selectedItem.size_bytes) }}
            </small>
            <small v-if="selectedItem.caption_source === 'metadata'">标注来自数据集元数据。</small>
            <textarea v-model="caption" maxlength="2000" rows="4" placeholder="输入标注，留空可清除" />
          </label>
        </div>
        <div class="ft-split">
          <button class="danger" :disabled="saving" @click="remove">
            <Trash2 :size="15" />
            删除素材
          </button>
          <button
            class="primary"
            :disabled="saving || caption === (selectedItem.caption || '')"
            @click="saveCaption"
          >
            <Save :size="15" />
            保存标注
          </button>
        </div>
      </template>
    </template>
  </section>
</template>
<style scoped>
.clip-label {
  display: block;
  line-height: 1.5;
  font-size: 12px;
  word-break: break-all;
  padding: 6px;
}
.pick {
  border: 1px dashed var(--border);
  background: var(--soft);
  flex-direction: column;
  padding: 28px;
  white-space: normal;
}
.thumbs {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: 6px;
}
.thumbs button {
  position: relative;
  aspect-ratio: 1;
  padding: 2px;
  border: 2px solid transparent;
  overflow: hidden;
}
.thumbs img {
  width: 100%;
  height: 100%;
  object-fit: cover;
  border-radius: 5px;
}
.thumbs button.active {
  border-color: var(--accent);
}
.thumbs i {
  position: absolute;
  bottom: 7px;
  right: 7px;
  border-radius: 50%;
  background: var(--accent);
  border: 1px solid var(--surface);
  width: 10px;
  height: 10px;
}
.large {
  width: 38%;
  max-height: 220px;
  object-fit: contain;
  border-radius: 9px;
  background: var(--soft);
}
</style>
