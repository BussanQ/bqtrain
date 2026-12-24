<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ArrowUp, Check, ChevronRight, Folder, FolderPlus, LoaderCircle, RefreshCw } from 'lucide-vue-next'
import { api } from '../api'
import { errorText, query } from './catalog'
interface Listing {
  current: string
  parent?: string
  entries: { name: string; has_models: boolean; hidden: boolean }[]
  places: { path: string; label: string; kind: string }[]
  model_files_here: number
  truncated: boolean
}
const props = defineProps<{ initial?: string; create?: boolean }>()
const emit = defineEmits<{ select: [path: string]; close: [] }>()
const url = '/api/models/browse-folders'
const listing = ref<Listing>()
const hidden = ref(false)
const busy = ref(false)
const error = ref('')
const name = ref('')
const filter = ref('')
const newFolder = ref(false)
const visible = computed(
  () =>
    listing.value?.entries.filter((entry) => entry.name.toLowerCase().includes(filter.value.toLowerCase())) || []
)
function child(name: string) {
  const current = listing.value?.current || ''
  const sep = current.includes('\\') ? '\\' : '/'
  return current.replace(/[/\\]$/, '') + sep + name
}
async function browse(path = '', making = false) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    listing.value = making
      ? await api(url, { parent: listing.value?.current, name: name.value.trim() })
      : await api(url + '?' + query({ path, show_hidden: hidden.value, model_hints: !props.create }))
    name.value = filter.value = ''
    newFolder.value = false
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
onMounted(() => browse(props.initial))
</script>
<template>
  <div class="browser">
    <div class="row">
      <button
        type="button"
        class="icon"
        title="上级目录"
        :disabled="busy || !listing?.parent"
        @click="browse(listing?.parent)"
      >
        <ArrowUp :size="15" />
      </button>
      <span class="path push">{{ listing?.current || initial || '服务端主目录' }}</span>
      <button type="button" class="icon" title="刷新" :disabled="busy" @click="browse(listing?.current)">
        <component :is="busy ? LoaderCircle : RefreshCw" :class="{ spin: busy }" :size="14" />
      </button>
    </div>
    <div class="wrap-row">
      <button type="button" v-if="!listing" class="link" :disabled="busy" @click="browse()">打开主目录</button>
      <button
        type="button"
        v-for="p in listing?.places"
        :key="p.path"
        class="pill"
        :title="p.path"
        :disabled="busy"
        @click="browse(p.path)"
      >
        {{ p.label }}
      </button>
    </div>
    <div v-if="error" class="error-box">{{ error }}</div>
    <template v-if="listing">
      <div class="row">
        <input type="search" class="push" v-model="filter" placeholder="筛选子目录" />
        <label class="check">
          <input type="checkbox" v-model="hidden" :disabled="busy" @change="browse(listing?.current)" />
          隐藏目录
        </label>
        <button
          v-if="create"
          type="button"
          class="icon"
          title="新建目录"
          :disabled="busy"
          @click="newFolder = !newFolder"
        >
          <FolderPlus :size="15" />
        </button>
      </div>
      <form v-if="newFolder" class="row" @submit.prevent="browse('', true)">
        <input required maxlength="255" class="push" placeholder="新目录名称" v-model="name" />
        <button class="secondary" :disabled="!name.trim() || busy">创建</button>
      </form>
      <div class="dirs">
        <button type="button" v-for="e in visible" :key="e.name" :disabled="busy" @click="browse(child(e.name))">
          <Folder :size="14" />
          <span class="truncate push">{{ e.name }}</span>
          <span v-if="e.has_models" class="pill positive">含模型</span>
          <ChevronRight :size="14" />
        </button>
        <p v-if="!visible.length" class="hint">没有匹配的子目录。</p>
      </div>
      <p v-if="listing.truncated" class="hint">服务端仅列出部分目录，可直接输入完整路径。</p>
    </template>
    <div class="row">
      <span class="hint push">
        {{ listing?.model_files_here ? '当前目录有 ' + listing.model_files_here + ' 个模型文件' : '' }}
      </span>
      <button type="button" @click="emit('close')">返回</button>
      <button
        type="button"
        class="secondary"
        :disabled="busy || !listing"
        @click="listing && emit('select', listing.current)"
      >
        <Check :size="15" />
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
}
.dirs {
  max-height: 220px;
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
.dirs p {
  padding: 12px;
  text-align: center;
}
.browser .pill {
  background: var(--surface);
}
.browser button.pill:hover {
  color: var(--accent);
}
</style>
