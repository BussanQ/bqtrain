<script setup lang="ts">
import { label as translateUI } from '../words'
import { browserMode } from '../web'
import { ref, onMounted } from 'vue'
import { FolderOpen, FolderPlus, RefreshCw, Trash2, Clipboard, Trash } from 'lucide-vue-next'
import { api, confirmAction, copy, engine, notify, pick } from '../api'
import { errorText, size } from './catalog'
import CatalogDialog from './CatalogDialog.vue'
import FolderBrowser from './FolderBrowser.vue'

interface Folder {
  id: number
  path: string
  recursive: boolean
  status: string
}
interface CopyInfo {
  repo_id: string
  cache_path?: string
  cache_ref?: string
  size_bytes: number
}
defineProps<{ roots: string[] }>()
const emit = defineEmits<{ close: []; changed: [] }>()
const folders = ref<Folder[]>([])
const orphan = ref<CopyInfo[]>()
const path = ref('')
const recursive = ref(true)
const browse = ref(false)
const recommended = ref<string[]>()
async function suggest() {
  busy.value = true
  error.value = ''
  try {
    recommended.value = (await api<{ folders: string[] }>('/api/models/recommended-folders')).folders
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
const busy = ref(false)
const error = ref('')
const labels: Record<string, string> = {
  ok: '可读取',
  missing: '找不到目录',
  permission_denied: '无访问权限',
  unreadable: '不可读取',
  partial: '部分可用',
  slow: '读取缓慢',
}
async function read() {
  error.value = ''
  try {
    folders.value = (await api('/api/hub/scan-folders')).folders
  } catch (e) {
    error.value = errorText(e)
  }
}
async function choose() {
  if (!browserMode && engine.value?.platform === 'windows') {
    browse.value = true
    return
  }
  try {
    path.value = (await pick('directory', '选择模型扫描目录')) || path.value
  } catch (e) {
    notify(errorText(e), 'error')
  }
}
async function update(value: string, deep: boolean, reset = false) {
  busy.value = true
  try {
    await api('/api/hub/scan-folders', { path: value, recursive: deep })
    if (reset) path.value = ''
    await read()
    emit('changed')
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
async function remove(folder: Folder) {
  if (!(await confirmAction('不再扫描 ' + folder.path + '？原始文件将保留。', '移除扫描目录'))) return
  busy.value = true
  try {
    await api('/api/hub/scan-folders/' + folder.id, undefined, 'DELETE')
    await read()
    emit('changed')
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
async function orphans() {
  busy.value = true
  try {
    orphan.value = (await api('/api/hub/orphan-companions')).companions
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
async function clean(item: CopyInfo) {
  const cache_path = item.cache_path || item.cache_ref
  if (
    !cache_path ||
    !(await confirmAction(
      '将永久删除 ' + item.repo_id + ' 的依赖文件（' + size(item.size_bytes) + '）。\n' + cache_path,
      '清理未使用的依赖'
    ))
  )
    return
  busy.value = true
  try {
    await api('/api/hub/delete-cached', { repo_id: item.repo_id, cache_path, only_if_orphan: true }, 'DELETE')
    await orphans()
    emit('changed')
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
onMounted(read)
</script>
<template>
  <CatalogDialog title="模型扫描目录" :width="730" :locked="busy" @close="emit('close')">
    <div class="stack">
      <div v-if="error" class="error-box">{{ error }}</div>
      <div>
        <form class="row" @submit.prevent="update(path.trim(), recursive, true)">
          <input
            class="push"
            v-model="path"
            aria-label="扫描位置"
            placeholder="输入模型目录或权重文件的完整路径"
          />
          <button class="secondary" type="button" @click="choose">
            <FolderOpen :size="15" />
            选择
          </button>
          <button class="primary" :disabled="!path.trim() || busy">
            <FolderPlus :size="15" />
            添加
          </button>
        </form>
        <div class="wrap-row recursion">
          <label class="check">
            <input type="checkbox" v-model="recursive" />
            同时扫描子目录
          </label>
          <span class="push" />
          <button class="link" @click="browse = !browse">浏览服务端</button>
          <button class="link" :disabled="busy" @click="suggest">查找推荐位置</button>
        </div>
      </div>
      <FolderBrowser
        v-if="browse"
        allow-create
        :initial="path.trim()"
        @close="browse = false"
        @select="
          ($event) => {
            path = $event
            browse = false
          }
        "
      />
      <div v-if="recommended" class="wrap-row">
        <p v-if="!recommended.length" class="hint">没有找到含模型的推荐位置。</p>
        <button v-for="dir in recommended" :key="dir" class="pill" :title="dir" @click="path = dir">
          <span class="truncate">{{ dir }}</span>
        </button>
      </div>
      <div class="row">
        <h3 class="push">自定义位置</h3>
        <button class="icon" title="刷新" aria-label="刷新" :disabled="busy" @click="read">
          <RefreshCw :size="15" />
        </button>
      </div>
      <p v-if="!folders.length" class="hint">没有自定义位置。添加后，模型仍会保存在原目录中。</p>
      <div v-for="folder in folders" :key="folder.id" class="location">
        <div class="row">
          <span class="path push">{{ folder.path }}</span>
          <button class="icon" title="复制路径" aria-label="复制路径" @click="copy(folder.path)">
            <Clipboard :size="14" />
          </button>
          <button
            class="icon danger"
            title="移除扫描位置"
            aria-label="移除扫描位置"
            :disabled="busy"
            @click="remove(folder)"
          >
            <Trash2 :size="14" />
          </button>
        </div>
        <div class="meta">
          <span>{{ translateUI(labels[folder.status] || folder.status) }}</span>
          <label class="check">
            <input
              type="checkbox"
              :checked="folder.recursive"
              :disabled="busy"
              @click.prevent="update(folder.path, !folder.recursive)"
            />
            包括子目录
          </label>
        </div>
      </div>
      <details v-if="roots.length">
        <summary>默认扫描位置</summary>
        <p v-for="root in [...new Set(roots)]" :key="root" class="path">{{ root }}</p>
      </details>
      <div class="row">
        <h3 class="push">未使用的模型依赖</h3>
        <button class="secondary" :disabled="busy" @click="orphans">检查可清理文件</button>
      </div>
      <p v-if="orphan && !orphan.length" class="hint">未发现可清理的依赖文件。</p>
      <div v-for="item in orphan" :key="item.cache_path || item.cache_ref || item.repo_id" class="row">
        <div class="push">
          <strong>{{ item.repo_id }}</strong>
          <p class="path">{{ item.cache_path }}</p>
        </div>
        <span class="hint">{{ size(item.size_bytes) }}</span>
        <button
          class="icon danger"
          :disabled="busy || !(item.cache_path || item.cache_ref)"
          title="清理"
          aria-label="清理"
          @click="clean(item)"
        >
          <Trash :size="15" />
        </button>
      </div>
    </div>
  </CatalogDialog>
</template>
<style scoped>
.location {
  padding: 11px 13px;
  border: var(--cat-line);
  border-radius: 10px;
}
.recursion,
.location .meta {
  margin-top: 10px;
}
</style>
