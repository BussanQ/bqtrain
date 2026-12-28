<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Folder, Play, RefreshCw } from 'lucide-vue-next'
import { api, pick, navigate, notify } from '../api'
import { browserMode } from '../web'
import { useLoad, useAction } from '../workspace/common'
import { engineNames, type NPUModel, type RuntimeStatus } from './managed'
import { size } from './catalog'
import ModelLauncher from './ModelLauncher.vue'
const { runtimes } = defineProps<{ runtimes: RuntimeStatus[] }>()
const available = computed(() => runtimes.filter((i) => i.ready && ['flm', 'lemonade'].includes(i.id)))
const { busy, perform } = useAction()
const list = ref<NPUModel[]>([])
const term = ref(''),
  source = ref(''),
  vision = ref(false),
  downloaded = ref(false)
const current = ref<NPUModel>()
const folder = ref(''),
  family = ref('')
const { reload, loading, error } = useLoad(async () => {
  if (available.value.length) list.value = (await api<{ models: NPUModel[] }>('/api/inference/npu-models')).models
})
watch(() => available.value.map((i) => i.id + i.current?.dir).join(), reload)
const matches = computed(() =>
  list.value.filter(
    (v) =>
      (!source.value || v.engine === source.value) &&
      (!vision.value || v.labels.includes('vision')) &&
      (!downloaded.value || v.downloaded) &&
      [v.tag, v.name, v.repo, v.family].join(' ').toLowerCase().includes(term.value.trim().toLowerCase())
  )
)
function selectFolder() {
  void perform(async () => {
    const dir = await pick('directory', '选择包含 model.q4nx 的目录')
    if (dir) folder.value = dir
  })
}
function openFolder() {
  if (!folder.value.trim() || !family.value.trim()) return notify('请填写目录和系列标识。', 'info')
  current.value = {
    id: folder.value.trim(),
    tag: '',
    engine: 'flm',
    name: folder.value.trim().split(/[\\/]/).at(-1) || 'Q4NX',
    repo: '',
    family: family.value.trim(),
    labels: [],
    size: 0,
    context: 0,
    prefill: 0,
    downloaded: true,
  }
}
function loaded() {
  current.value = undefined
  void reload()
  notify('NPU 模型已加载，可在对话中选择。')
}
</script>
<template>
  <section v-if="available.length" class="stack npu">
    <div class="row">
      <b class="push">AMD NPU 模型</b>
      <button class="link" @click="navigate('chat')">打开对话</button>
      <button class="icon" title="刷新 NPU 列表" :disabled="loading" @click="reload">
        <RefreshCw :size="15" :class="{ spin: loading }" />
      </button>
    </div>
    <p class="hint">
      使用当前运行时提供的聊天模型。首次加载可触发模型和驱动组件下载。请先确认本机具备 AMD XDNA 2 NPU 和对应驱动。
    </p>
    <div class="wrap-row">
      <input class="push" type="search" v-model="term" placeholder="搜索系列、模型和仓库" />
      <select v-model="source" aria-label="NPU 引擎">
        <option value="">全部</option>
        <option v-for="i in available" :value="i.id" :key="i.id">{{ engineNames[i.id] }}</option>
      </select>
      <label class="row">
        <input type="checkbox" v-model="vision" />
        视觉
      </label>
      <label class="row">
        <input type="checkbox" v-model="downloaded" />
        已缓存 Q4NX
      </label>
    </div>
    <div class="error-box" v-if="error">{{ error }}</div>
    <div class="npu-list">
      <div v-for="v of matches" :key="v.id" class="wrap-row model">
        <div class="push">
          <b>{{ v.tag }}</b>
          · {{ v.family }}
          <span v-if="v.downloaded" class="pill">已缓存</span>
          <div class="hint">
            {{ v.repo }} · {{ size(v.size) }}{{ v.context ? ' · ' + v.context + ' 上下文' : ''
            }}{{ v.labels.includes('vision') ? ' · 视觉' : '' }}
          </div>
        </div>
        <button class="secondary" @click="current = v">
          <Play :size="14" />
          运行设置
        </button>
      </div>
      <p class="hint" v-if="!loading && !matches.length">没有符合条件的模型。</p>
    </div>
    <details v-if="available.some((i) => i.id === 'flm')">
      <summary>本地 Q4NX 目录</summary>
      <div class="wrap-row folder">
        <input v-model="folder" class="push" placeholder="包含 model.q4nx 的绝对路径" />
        <button v-if="!browserMode" class="icon" :disabled="busy" title="选择 Q4NX 目录" @click="selectFolder">
          <Folder :size="15" />
        </button>
        <input v-model="family" placeholder="系列，例如 qwen3vl" maxlength="128" />
        <button class="secondary" @click="openFolder">运行设置</button>
      </div>
    </details>
    <ModelLauncher
      v-if="current"
      :key="current.id"
      :model="current.id"
      :name="current.name"
      :npu="current"
      :format="current.engine === 'flm' ? 'q4nx' : 'onnx'"
      @close="current = undefined"
      @loaded="loaded"
    />
  </section>
</template>
<style scoped>
.npu {
  border-top: 1px solid var(--line);
  padding-top: 14px;
}
.npu-list {
  max-height: 390px;
  overflow: auto;
}
.model {
  padding: 10px 6px;
  border-top: 1px solid var(--line);
  overflow-wrap: anywhere;
}
.folder {
  margin-top: 12px;
}
</style>
