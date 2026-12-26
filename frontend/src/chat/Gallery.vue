<script setup lang="ts">
import { computed, onActivated, onMounted, ref, watch } from 'vue'
import {
  Archive,
  ArchiveRestore,
  ArrowDownToLine,
  ArrowUpRight,
  ChevronLeft,
  ChevronRight,
  Copy,
  FileImage,
  FileVideo,
  FolderPlus,
  Music2,
  Pin,
  PinOff,
  RefreshCw,
  RotateCcw,
  Trash2,
  Upload,
} from 'lucide-vue-next'
import { alertError, api, blobURL, confirmAction, copy, download, nativeOwner, notify } from '../api'
import type { Project } from './protocol'
import { assetPath, extension, galleryPath, mediaPath, mediumLabel, type Medium, type MediaRecord } from './media'
import Dialog from './Dialog.vue'
import ClipTools from './ClipTools.vue'

const props = defineProps<{ kind: Medium; revision: number; active?: boolean }>()
const emit = defineEmits<{ reuse: [record: MediaRecord]; use: [record: MediaRecord] }>()
const items = ref<MediaRecord[]>([])
const archived = ref(false)
const focus = ref<MediaRecord>()
const page = ref(0)
const more = ref(false)
const loading = ref(false)
const projects = ref<Project[]>([])
const project = ref('')
const adding = ref(false)
const error = ref('')
const limit = 24
const root = computed(() => mediaPath(props.kind) + '/gallery')
const label = computed(() => mediumLabel[props.kind])
const icon = computed(() => (props.kind === 'image' ? FileImage : props.kind === 'audio' ? Music2 : FileVideo))
const selected = computed(() => items.value.findIndex((r) => r.id === focus.value?.id))
const imported = ref<HTMLInputElement>()
const importing = ref(false)
async function importFile() {
  const input = imported.value
  const source = input?.files?.[0]
  if (!source || !input || importing.value) return
  input.value = ''
  importing.value = true
  try {
    const max = { image: 96, video: 512, audio: 256 }[props.kind]
    if (source.size > max * 1024 * 1024) throw new Error(label.value + '不能超过 ' + max + ' MiB。')
    await api(root.value + '/import?name=' + encodeURIComponent(source.name), source)
    archived.value = false
    page.value = 0
    await refresh()
    notify(label.value + '已导入')
  } catch (e) {
    alertError(e)
  } finally {
    importing.value = false
  }
}
let sequence = 0

function file(id: string) {
  return assetPath(props.kind, id)
}
async function refresh() {
  const ticket = ++sequence
  loading.value = true
  error.value = ''
  try {
    const value = await api(
      root.value + '?limit=' + limit + '&offset=' + page.value * limit + '&archived=' + archived.value
    )
    if (ticket !== sequence) return
    items.value = value.images || value.videos || value.audio || []
    more.value = !!value.has_more
    if (!items.value.length && page.value > 0) {
      page.value--
      return
    }
    if (focus.value) focus.value = items.value.find((i) => i.id === focus.value?.id)
  } catch (e) {
    if (ticket === sequence) error.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (ticket === sequence) loading.value = false
  }
}
watch(
  () => props.revision,
  () => {
    archived.value = false
    page.value = 0
    void refresh()
  }
)
watch([page, archived, () => props.kind], refresh)
watch(
  () => props.active,
  (a) => {
    if (a) void refresh()
  }
)
onMounted(refresh)
let initial = true
onActivated(() => {
  if (!initial) void refresh()
  initial = false
})
function details(item: MediaRecord) {
  return [
    item.width && item.height ? item.width + ' × ' + item.height : '',
    item.duration_s ? item.duration_s.toFixed(1) + ' s' : '',
    item.fps ? item.fps + ' fps' : '',
    item.steps ? item.steps + ' 步' : '',
    item.guidance != null ? 'CFG ' + item.guidance : '',
    item.seed != null ? '种子 ' + item.seed : '',
  ]
    .filter(Boolean)
    .join(' · ')
}
async function patch(record: MediaRecord, flags: Partial<MediaRecord>) {
  try {
    await api(galleryPath(props.kind, record.id), flags, 'PATCH')
    await refresh()
  } catch (e) {
    alertError(e)
  }
}
async function remove(record: MediaRecord) {
  if (
    !(await confirmAction(
      nativeOwner()
        ? '这会同时删除本机' + label.value + '文件、图库记录和资源库条目。已复制到项目的文件将保留。'
        : '将从运行环境中移除该' + label.value + '及其生成记录。',
      '删除' + label.value + '？'
    ))
  )
    return
  try {
    await api(galleryPath(props.kind, record.id), undefined, 'DELETE')
    focus.value = undefined
    await refresh()
  } catch (e) {
    alertError(e)
  }
}
async function chooseProject() {
  adding.value = !adding.value
  if (!adding.value) return
  try {
    projects.value = (await api('/api/chat/projects')).projects.filter((p: Project) => !p.archived)
  } catch (e) {
    alertError(e)
  }
}
async function add(record: MediaRecord) {
  try {
    await api(galleryPath(props.kind, record.id) + '/project', { project_id: project.value })
    adding.value = false
    notify('已复制到项目')
  } catch (e) {
    alertError(e)
  }
}
function save(record: MediaRecord) {
  void download(file(record.id), record.id + extension[props.kind]).catch(alertError)
}
function choose(record: MediaRecord) {
  adding.value = false
  focus.value = record
}
function use(record: MediaRecord, reuse = false) {
  if (reuse) emit('reuse', record)
  else emit('use', record)
  focus.value = undefined
}
</script>
<template>
  <section class="gallery">
    <div class="between head">
      <h3>{{ nativeOwner() ? label + '记录' : '生成记录' }}</h3>
      <div class="row">
        <button
          :class="{ enabled: !archived }"
          @click="
            () => {
              archived = false
              page = 0
            }
          "
        >
          最近
        </button>
        <button
          :class="{ enabled: archived }"
          @click="
            () => {
              archived = true
              page = 0
            }
          "
        >
          已归档
        </button>
        <template v-if="nativeOwner()">
          <input
            hidden
            type="file"
            ref="imported"
            :accept="kind === 'image' ? 'image/png,image/jpeg,image/gif,image/webp' : kind + '/*'"
            @change="importFile"
          />
          <button :disabled="importing" @click="imported?.click()" :title="'导入本机' + label">
            <Upload :size="13" />
            {{ importing ? '导入中' : '导入' }}
          </button>
        </template>
        <button class="icon" title="刷新生成记录" :disabled="loading" @click="refresh">
          <RefreshCw :size="14" :class="{ spin: loading }" />
        </button>
      </div>
    </div>
    <p v-if="error" class="danger">{{ error }}</p>
    <div v-else-if="!items.length" class="empty">
      <component :is="icon" :size="26" />
      <p>{{ loading ? '正在读取' : archived ? '没有已归档的' + label : '生成的' + label + '会保存在这里' }}</p>
    </div>
    <div v-else class="collection" :class="{ audio: kind === 'audio' }">
      <article v-for="r in items" :key="r.id" :title="r.prompt">
        <button v-if="kind !== 'audio'" class="thumb" :aria-label="'查看' + label" @click="choose(r)">
          <img v-if="kind === 'image'" :src="blobURL(file(r.id) + '?thumb=400')" :alt="r.prompt" loading="lazy" />
          <video v-else preload="metadata" :src="blobURL(file(r.id))" playsinline muted />
        </button>
        <div class="info">
          <button class="truncate" @click="choose(r)">{{ r.prompt || r.workflow || r.model }}</button>
          <button
            class="icon"
            :title="r.pinned ? '取消置顶' : '置顶'"
            :class="{ enabled: r.pinned }"
            @click="patch(r, { pinned: !r.pinned })"
          >
            <Pin :size="13" />
          </button>
        </div>
        <audio v-if="kind === 'audio'" controls :src="blobURL(file(r.id))" preload="none"></audio>
      </article>
    </div>
    <div v-if="page || more" class="pager row">
      <button :disabled="!page || loading" @click="page--">
        <ChevronLeft :size="15" />
        上一页
      </button>
      {{ page + 1 }}
      <button :disabled="!more || loading" @click="page++">
        下一页
        <ChevronRight :size="15" />
      </button>
    </div>
    <Dialog v-if="focus" :title="label + '详情'" :width="720" @close="focus = undefined">
      <div class="stack">
        <img v-if="kind === 'image'" class="preview" :src="blobURL(file(focus.id))" :alt="focus.prompt" />
        <video v-else-if="kind === 'video'" class="preview" controls :src="blobURL(file(focus.id))" playsinline />
        <audio v-else controls :src="blobURL(file(focus.id))" />
        <div class="row">
          <button class="icon" :disabled="selected < 1" @click="choose(items[selected - 1])">
            <ChevronLeft :size="16" />
          </button>
          <button class="icon" :disabled="selected >= items.length - 1" @click="choose(items[selected + 1])">
            <ChevronRight :size="16" />
          </button>
          <span class="truncate">{{ focus.model }}</span>
          <small class="muted">{{ details(focus) }}</small>
        </div>
        <div class="row" v-if="focus.prompt">
          <p class="prompt">{{ focus.prompt }}</p>
          <button class="icon" title="复制提示词" @click="copy(focus.prompt)"><Copy :size="14" /></button>
        </div>
        <ClipTools v-if="kind === 'video'" :key="focus.id" :item="focus" @close="focus = undefined" />
        <div v-if="adding" class="row">
          <select v-model="project">
            <option value="">选择项目</option>
            <option v-for="p in projects" :key="p.id" :value="p.id">{{ p.name }}</option>
          </select>
          <button class="secondary" :disabled="!project" @click="add(focus)">复制到项目</button>
        </div>
        <div class="row actions">
          <button @click="patch(focus, { pinned: !focus.pinned })">
            <component :is="focus.pinned ? PinOff : Pin" :size="14" />
            {{ focus.pinned ? '取消置顶' : '置顶' }}
          </button>
          <button @click="patch(focus, { archived: !archived })">
            <component :is="archived ? ArchiveRestore : Archive" :size="14" />
            {{ archived ? '恢复' : '归档' }}
          </button>
          <button @click="chooseProject">
            <FolderPlus :size="14" />
            添加到项目
          </button>
          <button class="danger" @click="remove(focus)">
            <Trash2 :size="14" />
            删除
          </button>
        </div>
      </div>
      <template #footer>
        <button v-if="focus.workflow !== 'import' && focus.workflow !== 'restyle'" @click="use(focus, true)">
          <RotateCcw :size="15" />
          复用参数
        </button>
        <button class="secondary" @click="use(focus)">
          <ArrowUpRight :size="15" />
          作为输入
        </button>
        <button class="primary" @click="save(focus)">
          <ArrowDownToLine :size="15" />
          保存文件
        </button>
      </template>
    </Dialog>
  </section>
</template>
<style scoped>
.gallery {
  display: flex;
  flex-direction: column;
  gap: 14px;
  min-width: 0;
}
.head button,
.pager,
.actions button {
  font-size: 12px;
  color: var(--muted);
}
.head .row {
  gap: 2px;
}
.head .enabled,
.info .enabled {
  color: var(--accent);
  background: var(--tint);
}
.empty {
  padding: 34px 18px;
  border: 1px dashed var(--border);
  border-radius: 12px;
  color: var(--muted);
  display: grid;
  justify-items: center;
  gap: 11px;
  text-align: center;
  font-size: 13px;
}
.collection {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(155px, 1fr));
  gap: 10px;
}
.collection.audio {
  grid-template-columns: repeat(auto-fill, minmax(min(250px, 100%), 1fr));
}
article {
  min-width: 0;
  overflow: hidden;
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: 12px;
}
.audio article {
  padding: 6px 10px 10px;
}
.thumb,
.thumb img,
.thumb video {
  display: block;
  height: auto;
  width: 100%;
  aspect-ratio: 1.2;
  padding: 0;
  background: var(--soft);
  object-fit: cover;
  border-radius: 0;
}
.info {
  display: flex;
  align-items: center;
  padding: 5px;
  width: 100%;
  font-size: 12px;
}
.info .truncate {
  display: block;
  flex: 1;
  text-align: left;
  padding: 5px;
}
.info .icon {
  color: var(--muted);
  height: 24px;
  width: 24px;
}
audio {
  width: 100%;
  max-height: 42px;
}
.preview {
  max-height: 48vh;
  width: 100%;
  object-fit: contain;
  background: var(--soft);
  border-radius: 11px;
}
.prompt {
  flex: 1;
  user-select: text;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  max-height: 160px;
  overflow: auto;
}
.pager {
  justify-content: center;
}
.actions {
  flex-wrap: wrap;
}
.actions .danger {
  margin-left: auto;
  color: var(--danger);
}
</style>
