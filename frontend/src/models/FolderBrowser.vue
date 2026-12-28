<script setup lang="ts">
import { computed, onMounted, ref, nextTick, useId, watch } from 'vue'
import {
  ArrowUp,
  Check,
  ChevronLeft,
  ChevronRight,
  Folder,
  FolderPlus,
  LoaderCircle,
  RefreshCw,
} from 'lucide-vue-next'
import { api } from '../api'
import { label } from '../words'
import { errorText, query } from './catalog'
interface Listing {
  current: string
  parent?: string
  separator: string
  entries: { name: string; has_models: boolean; hidden: boolean }[]
  places: { path: string; label: string; kind: string }[]
  model_files_here: number
  truncated: boolean
}
const props = defineProps<{ initial?: string; create?: boolean; allowCreate?: boolean }>()
const emit = defineEmits<{ select: [path: string]; close: [] }>()
const url = '/api/models/browse-folders'
const listing = ref<Listing>()
const hidden = ref(false),
  busy = ref(false),
  error = ref('')
const name = ref(''),
  filter = ref(''),
  newFolder = ref(false)
const active = ref(-1),
  input = ref<HTMLInputElement>(),
  createInput = ref<HTMLInputElement>()
const back = ref<string[]>([]),
  listId = useId()
const places = computed(() => listing.value?.places.filter((p) => p.kind !== 'recent') || [])
const recent = computed(() => listing.value?.places.filter((p) => p.kind === 'recent') || [])
const absolute = computed(() => /^(?:[/\\]|~(?:[/\\]|$)|[A-Za-z]:[/\\])/.test(filter.value.trim()))
const visible = computed(() =>
  absolute.value
    ? []
    : listing.value?.entries.filter((e) => e.name.toLowerCase().includes(filter.value.toLowerCase())) || []
)
const canCreate = computed(() => !!listing.value && (props.create || props.allowCreate))
const suggestedName = computed(() =>
  filter.value.trim() && !/[\\/:]/.test(filter.value) && !absolute.value ? filter.value.trim() : ''
)
watch(filter, () => (active.value = -1))
function child(name: string) {
  const dir = listing.value!
  return dir.current.replace(/[/\\]$/, '') + dir.separator + name
}
async function browse(path = '', making = false, previous = false) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const before = listing.value?.current
    const target = url + '?' + query({ show_hidden: hidden.value, model_hints: !props.create })
    const result = making
      ? await api<Listing>(target, { parent: before, name: name.value.trim() })
      : await api<Listing>(target + '&' + query({ path }))
    if (previous) back.value.pop()
    else if (before && before !== result.current) back.value = [...back.value.slice(-29), before]
    listing.value = result
    active.value = -1
    name.value = filter.value = ''
    newFolder.value = false
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
    await nextTick()
    ;(newFolder.value ? createInput.value : input.value)?.focus()
  }
}
async function clearHistory() {
  if (busy.value || !listing.value) return
  busy.value = true
  try {
    await api(url, { action: 'clear' })
    listing.value.places = places.value
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
async function choose() {
  if (busy.value || !listing.value) return
  busy.value = true
  try {
    const result = await api<{ path: string }>(url, { action: 'select', path: listing.value.current })
    emit('select', result.path)
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
async function create() {
  newFolder.value = !newFolder.value
  if (newFolder.value) {
    name.value = suggestedName.value
    await nextTick()
    createInput.value?.focus()
  } else input.value?.focus()
}
function move(index: number) {
  const n = visible.value.length
  if (!n) return
  active.value = (index + n) % n
  document.getElementById(listId + '-' + active.value)?.scrollIntoView({ block: 'nearest' })
}
function keyboard(e: KeyboardEvent) {
  if (e.isComposing || e.ctrlKey || e.metaKey || busy.value) return
  const current = visible.value[active.value]
  const best = current || visible.value[0]
  const key = e.key
  if (key === 'ArrowDown') move(active.value + 1)
  else if (key === 'ArrowUp') move(active.value < 0 ? -1 : active.value - 1)
  else if (key === 'Backspace' && !filter.value && listing.value?.parent) void browse(listing.value.parent)
  else if (key === 'ArrowLeft' && e.altKey && back.value.length) void browse(back.value.at(-1), false, true)
  else if (key === 'Tab' && !e.shiftKey && best && filter.value && filter.value !== best.name)
    filter.value = best.name
  else if (key === 'Enter') {
    if (absolute.value) void browse(filter.value.trim())
    else if (best && (filter.value || current)) void browse(child(best.name))
    else if (!filter.value) void choose()
    else if (canCreate.value && suggestedName.value) void create()
  } else if (key === 'Escape' && filter.value) filter.value = ''
  else return
  e.preventDefault()
  e.stopPropagation()
}
onMounted(() => void browse(props.initial))
</script>
<template>
  <div class="browser" :aria-busy="busy">
    <div class="row">
      <button
        type="button"
        class="icon"
        title="上一个位置"
        :disabled="busy || !back.length"
        @click="browse(back.at(-1), false, true)"
      >
        <ChevronLeft :size="15" />
      </button>
      <button
        type="button"
        class="icon"
        title="上级目录"
        :disabled="busy || !listing?.parent"
        @click="browse(listing?.parent)"
      >
        <ArrowUp :size="15" />
      </button>
      <span class="path push" dir="auto">{{ listing?.current || initial || label('服务端主目录') }}</span>
      <button type="button" class="icon" title="刷新" :disabled="busy" @click="browse(listing?.current)">
        <component :is="busy ? LoaderCircle : RefreshCw" :class="{ spin: busy }" :size="14" />
      </button>
    </div>
    <div class="wrap-row">
      <button type="button" v-if="!listing" class="link" :disabled="busy" @click="browse()">打开主目录</button>
      <button
        type="button"
        v-for="p in places"
        :key="p.path"
        class="pill"
        :title="p.path"
        :disabled="busy"
        @click="browse(p.path)"
      >
        {{ p.kind === 'volume' ? p.label : label(p.label) }}
      </button>
    </div>
    <div v-if="recent.length" class="wrap-row">
      <span class="hint">最近</span>
      <button
        v-for="p in recent"
        :key="p.path"
        class="pill truncate"
        type="button"
        :title="p.path"
        :disabled="busy"
        @click="browse(p.path)"
      >
        {{ p.label }}
      </button>
      <button class="link" type="button" :disabled="busy" @click="clearHistory">清空最近位置</button>
    </div>
    <div v-if="error" class="error-box" role="alert">{{ error }}</div>
    <div class="row">
      <input
        type="search"
        class="push"
        ref="input"
        role="combobox"
        aria-autocomplete="list"
        :aria-expanded="!!listing"
        :aria-controls="listId"
        :aria-activedescendant="active >= 0 ? listId + '-' + active : undefined"
        aria-label="筛选子目录"
        v-model="filter"
        placeholder="筛选子目录或输入完整路径"
        @keydown="keyboard"
        :disabled="busy"
      />
      <label class="check">
        <input type="checkbox" v-model="hidden" :disabled="busy" @change="browse(listing?.current)" />
        显示隐藏项
      </label>
      <button v-if="canCreate" type="button" class="icon" title="新建目录" :disabled="busy" @click="create">
        <FolderPlus :size="15" />
      </button>
    </div>
    <div class="hint" v-if="absolute">按 Enter 打开此路径。</div>
    <div class="hint" v-else>方向键选择，Tab 补全，Enter 打开，输入框为空时按退格键返回上级。</div>
    <template v-if="listing">
      <form v-if="newFolder" class="row" @submit.prevent="browse('', true)">
        <input
          ref="createInput"
          required
          maxlength="255"
          class="push"
          placeholder="新目录名称"
          v-model="name"
          @keydown.esc.prevent.stop="create"
        />
        <button class="secondary" :disabled="!name.trim() || busy">创建</button>
      </form>
      <div class="dirs" role="listbox" :id="listId" v-if="!absolute">
        <button
          type="button"
          :id="listId + '-' + i"
          role="option"
          :aria-selected="active === i"
          v-for="(e, i) in visible"
          :key="e.name"
          :disabled="busy"
          @click="browse(child(e.name))"
        >
          <Folder :size="14" />
          <span class="truncate push">{{ e.name }}</span>
          <span v-if="e.has_models" class="pill positive">含模型</span>
          <ChevronRight :size="14" />
        </button>
        <p v-if="!visible.length" class="hint">没有匹配的子目录。</p>
      </div>
      <button
        type="button"
        class="link"
        v-if="!newFolder && !visible.length && canCreate && suggestedName"
        @click="create"
      >
        在此处新建 {{ suggestedName }}
      </button>
      <p v-if="listing.truncated" class="hint">服务端仅列出部分目录，可直接输入完整路径。</p>
    </template>
    <div class="row">
      <span class="hint push" aria-live="polite">
        <template v-if="listing?.model_files_here">当前目录有 {{ listing.model_files_here }} 个模型文件</template>
      </span>
      <button type="button" @click="emit('close')">返回</button>
      <button v-if="absolute" type="button" class="secondary" :disabled="busy" @click="browse(filter.trim())">
        打开路径
      </button>
      <button v-else type="button" class="secondary" :disabled="busy || !listing || newFolder" @click="choose">
        <Check :size="14" />
        使用当前目录
      </button>
    </div>
  </div>
</template>
<style scoped>
.browser {
  padding: 12px;
  display: grid;
  gap: 11px;
  background: var(--soft);
  border-radius: 11px;
  border: var(--cat-line);
  grid-template-columns: minmax(0, 1fr);
}
.dirs {
  max-height: min(35vh, 260px);
  overflow: auto;
  padding: 6px;
  background: var(--surface);
  border-radius: 8px;
}
.dirs button {
  width: 100%;
  text-align: left;
  justify-content: flex-start;
  padding: 7px;
  font-size: 13px;
}
.dirs button[aria-selected='true'] {
  background: color-mix(in srgb, var(--accent), transparent 86%);
  color: var(--accent);
}
.dirs p {
  padding: 12px;
  text-align: center;
}
.browser .pill {
  background: var(--surface);
  max-width: 100%;
}
.browser button.pill:hover {
  color: var(--accent);
}
.browser .path {
  overflow-wrap: anywhere;
  max-height: 5em;
  overflow-y: auto;
}
@media (max-width: 560px) {
  .browser .row {
    flex-wrap: wrap;
  }
  .browser .row input.push {
    min-width: 130px;
  }
}
</style>
