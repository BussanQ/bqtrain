<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import {
  Search,
  Blocks,
  Check,
  Cloud,
  Cpu,
  Folder,
  HardDrive,
  LoaderCircle,
  RefreshCw,
  Plus,
  Settings2,
  ArrowUpRight,
  Image,
  Wrench,
} from 'lucide-vue-next'
import { api, navigate, pick } from '../api'
import { ensureModelStudio } from './models'
import { humanError, modelKey, shortName } from './protocol'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'

const { chat } = defineProps<{ chat: Chat }>()
const query = ref('')
const provider = ref('')
const refreshing = ref('')
onBeforeUnmount(() => { refreshing.value = '' })
const manual = ref(false)
const variant = ref('')
const modelId = ref('')
const localLora = ref(false)
const selected = computed(() => chat.lanes[chat.chooser]?.model)
const filter = computed(() => query.value.toLowerCase().trim())
const groups = computed(() => {
  const groups = [
    { key: 'local', label: '本地模型' },
    ...chat.models.providers.map((p) => ({ key: p.id, label: p.display_name })),
  ]
  return groups
    .filter((group) => !provider.value || group.key === provider.value)
    .map((group) => ({
      ...group,
      models: chat.models.choices.filter(
        (m) =>
          (m.provider?.id || 'local') === group.key &&
          [m.name, m.id, m.quant, m.format, m.engine, m.provider?.display_name].join(' ').toLowerCase().includes(filter.value)
      ),
    }))
})
const matches = computed(() => groups.value.reduce((n, g) => n + g.models.length, 0))
const chosenProvider = computed(() => chat.models.providers.find((p) => p.id === provider.value))

async function refreshRemote(id: string) {
  const p = chat.models.providers.find((provider) => provider.id === id)
  if (!p || refreshing.value) return
  refreshing.value = id
  try {
    if (p.native === false && !(await ensureModelStudio('同步提供商模型', () => chat.panel === 'choose' && refreshing.value === id))) return
    const found = await api<{ id: string }[]>('/api/providers/models', {
      provider_id: id,
      provider_type: p.provider_type,
      api_type: p.api_type,
    })
    if (refreshing.value !== id) return
    p.models = Array.from(new Set([...(p.models || []), ...found.map((m) => m.id)]))
  } catch (error) {
    chat.report(humanError(error))
  } finally {
    refreshing.value = ''
  }
}
async function browse(kind: 'directory' | 'file') {
  try {
    const path = await pick(kind, kind === 'file' ? '选择 GGUF 模型' : '选择模型目录')
    if (path) modelId.value = path
  } catch (e) {
    chat.report(e)
  }
}
function selectManual() {
  const id = modelId.value.trim()
  if (id)
    chat.select({
      id,
      name: shortName(id),
      provider: chosenProvider.value,
      quant: chosenProvider.value ? undefined : variant.value.trim() || undefined,
      isLora: !chosenProvider.value && localLora.value,
    })
}
function chooseFirst() {
  const model = groups.value.find((g) => g.models.length)?.models[0]
  if (model) chat.select(model)
}
function go(page: string, p?: Record<string, string>) {
  chat.close()
  navigate(page, p)
}
</script>

<template>
  <Dialog
    :title="chat.compare ? '选择模型 ' + (chat.chooser ? 'B' : 'A') : '选择模型'"
    :width="620"
    @close="chat.close"
  >
    <div class="filters">
      <div class="query">
        <Search :size="16" />
        <input
          v-model="query"
          type="search"
          autofocus
          placeholder="搜索模型或量化版本"
          @keydown.enter.prevent="chooseFirst"
        />
      </div>
      <select v-model="provider" aria-label="筛选来源">
        <option value="">全部来源</option>
        <option value="local">本地</option>
        <option v-for="p in chat.models.providers" :key="p.id" :value="p.id">{{ p.display_name }}</option>
      </select>
      <button
        class="icon secondary"
        aria-label="刷新列表"
        :disabled="chat.models.scanning"
        @click="chat.models.refresh()"
      >
        <RefreshCw :class="{ spinning: chat.models.scanning }" :size="15" />
      </button>
    </div>
    <p v-if="chat.models.error" class="warning">{{ chat.models.error }}</p>
    <div v-if="!manual" class="options">
      <div v-for="group in groups" :key="group.key">
        <div v-if="group.models.length || group.key !== 'local'" class="group">
          <component :is="group.key === 'local' ? HardDrive : Cloud" :size="14" />
          {{ group.label }}
          <span>{{ group.models.length }}</span>
          <small v-if="group.key === 'local'">未缓存的权重会在加载时下载</small>
          <button v-if="group.key !== 'local'" :disabled="!!refreshing" @click="refreshRemote(group.key)">
            <LoaderCircle v-if="refreshing === group.key" class="spinning" :size="13" />
            同步模型
          </button>
        </div>
        <button v-for="m in group.models" :key="modelKey(m)" class="model" :title="m.id" @click="chat.select(m)">
          <div class="model-symbol"><component :is="m.provider ? Cloud : Cpu" :size="17" /></div>
          <div class="name">
            <b class="truncate">{{ m.name }}</b>
            <small class="truncate">{{ m.id }}</small>
          </div>
          <span class="flags">
            <Image v-if="m.capabilities?.vision" :size="14" aria-label="可输入图像" />
            <Wrench v-if="m.capabilities?.tools" :size="14" aria-label="支持工具" />
            <span v-if="m.engine" class="badge" :title="m.engineReason">{{ m.engine === 'splash' ? 'Splash' : m.engine }}</span>
            <span v-if="m.format" class="badge" :title="m.engine">{{ m.format.toUpperCase() }}</span>
            <span v-if="m.quant" class="badge">{{ m.quant }}</span>
            <span v-if="m.context">{{ m.contextEstimated ? '约' : '' }}{{ m.context.toLocaleString() }}</span>
            <span v-if="m.loaded" class="loaded">已加载</span>
          </span>
          <Check v-if="selected && modelKey(selected) === modelKey(m)" :size="16" class="loaded" />
        </button>
      </div>
      <div v-if="!matches" class="empty">
        <LoaderCircle v-if="chat.models.scanning" :size="24" class="spinning" />
        <Blocks v-else :size="25" />
        <p>{{ chat.models.scanning ? '正在读取模型' : filter ? '没有匹配的模型' : '当前来源还没有可用模型' }}</p>
        <button v-if="!chat.models.scanning" class="secondary" @click="go('models')">
          前往模型库
          <ArrowUpRight :size="14" />
        </button>
      </div>
    </div>
    <form v-else class="stack manual" @submit.prevent="selectManual">
      <label>
        {{ chosenProvider ? chosenProvider.display_name + ' 的模型 ID' : '模型仓库 ID 或本地路径' }}
        <input
          v-model="modelId"
          required
          :placeholder="chosenProvider ? '输入模型 ID' : '组织/仓库名 或 /path/to/model.gguf'"
        />
      </label>
      <div v-if="!chosenProvider" class="row">
        <button type="button" class="secondary" @click="browse('file')">
          <HardDrive :size="15" />
          GGUF 文件
        </button>
        <button type="button" class="secondary" @click="browse('directory')">
          <Folder :size="15" />
          模型目录
        </button>
        <label class="row">
          <input v-model="localLora" type="checkbox" />
          LoRA 适配器
        </label>
      </div>
      <label v-if="!chosenProvider">
        量化版本（可选）
        <input v-model="variant" placeholder="Q4_K_M" />
      </label>
      <p class="muted">
        {{
          chosenProvider
            ? '请求将发往所选服务提供商。'
            : '推理时可能需要下载权重。自定义加载参数可在模型库中配置。'
        }}
      </p>
      <button class="primary" :disabled="!modelId.trim()">选择此模型</button>
    </form>
    <template #footer>
      <button
        class="manual-switch"
        @click="
          () => {
            manual = !manual
            modelId = query
          }
        "
      >
        <Plus v-if="!manual" :size="15" />
        {{ manual ? '返回列表' : '手动指定' }}
      </button>
      <button @click="go('settings', { tab: 'providers' })">
        <Settings2 :size="15" />
        连接服务
      </button>
      <button class="secondary" @click="go('models')">
        <Blocks :size="15" />
        模型库
      </button>
    </template>
  </Dialog>
</template>

<style scoped>
.filters {
  display: grid;
  grid-template-columns: minmax(150px, 1fr) 130px 34px;
  gap: 8px;
  align-items: center;
  margin-bottom: 12px;
}
.query {
  position: relative;
}
.query svg {
  position: absolute;
  left: 11px;
  top: 50%;
  transform: translateY(-50%);
  color: var(--muted);
}
.query input {
  padding-left: 34px;
}
.options {
  max-height: min(490px, 53dvh);
  overflow-y: auto;
  min-height: 180px;
}
.group,
.flags {
  display: flex;
  align-items: center;
  gap: 7px;
  font-size: 12px;
  color: var(--muted);
}
.group {
  padding: 12px 8px 7px;
  font-weight: 500;
}
.group button {
  font-size: 12px;
  margin-left: auto;
  padding: 4px 7px;
}
.model {
  width: 100%;
  text-align: left;
  justify-content: flex-start;
  padding: 10px 9px;
  gap: 10px;
  border-radius: 10px;
}
.model-symbol {
  width: 35px;
  height: 35px;
  display: grid;
  place-items: center;
  flex: none;
  background: var(--soft);
  color: var(--accent);
  border-radius: 10px;
}
.name {
  display: grid;
  gap: 3px;
  flex: 1;
  min-width: 0;
}
.name b {
  font-weight: 550;
}
.name small {
  color: var(--muted);
  font-size: 11.5px;
}
.loaded {
  color: var(--accent);
  font-weight: 550;
}
.empty {
  display: grid;
  justify-items: center;
  gap: 12px;
  padding: 35px 0;
  color: var(--muted);
  font-size: 13px;
}
.warning {
  color: var(--danger);
  overflow-wrap: anywhere;
  font-size: 12px;
}
.manual {
  padding: 8px 0;
  font-size: 13px;
}
.manual label:not(.row) {
  display: grid;
  gap: 8px;
}
.manual-switch {
  margin-right: auto;
  color: var(--accent);
}
@keyframes rotate {
  to {
    transform: rotate(360deg);
  }
}
.spinning {
  animation: rotate 1.2s linear infinite;
}
</style>
