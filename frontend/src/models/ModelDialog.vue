<script setup lang="ts">
import { useCapacity } from './useCapacity'
import { fitsQuant } from './capacity'
import { chatDisplay } from '../chat/conversation'
import { computed, onMounted, ref, watch } from 'vue'
import {
  ArrowDownToLine,
  ArrowUpRight,
  Box,
  ChevronRight,
  Copy,
  Cpu,
  FileText,
  FolderOpen,
  LoaderCircle,
  MessageSquare,
  RefreshCw,
  ShieldAlert,
  SlidersHorizontal,
  Trash2,
  Wrench,
} from 'lucide-vue-next'
import { api, confirmAction, copy, engine, navigate, notify } from '../api'
import {
  errorText,
  fmtCount,
  isGGUF,
  modelCache,
  modelPath,
  query,
  repoId,
  selectedVariant,
  size,
  sources,
  taskName,
  when,
  type DownloadInput,
  type HubRecord,
  type ModelInfo,
  type Variants,
} from './catalog'
import { catalogError, hubDetail, viewRepo } from './hub'
import type { Transfers } from './transfers'
import CatalogDialog from './CatalogDialog.vue'
import DownloadDialog from './DownloadDialog.vue'
import ModelLauncher from './ModelLauncher.vue'

interface DeleteImpact {
  blocked_by: string[]
  reclaimed_bytes: number
  retained_companions: { repo_id: string }[]
  freeable_companions: { repo_id: string }[]
  delete_with: { repo_id: string; cache_path?: string; cache_ref?: string }[]
}
const props = defineProps<{ model: ModelInfo; queue: Transfers }>()
const emit = defineEmits<{ close: []; changed: []; preferences: []; download: [] }>()
const local = props.model.local
const repo = props.model.repo || ''
const id = modelPath(props.model)
const remote = ref<HubRecord | undefined>(props.model.remote)
const cached = local?.source === 'hf_cache'
const outside =
  local &&
  (cached
    ? local.active_cache === false || engine.value?.config.shareHub || !!engine.value?.config.cacheDir
    : ['lmstudio', 'omlx', 'ollama', 'hermes', 'custom'].includes(local.source))
const cache = local && modelCache(local)
const variants = ref<Variants>()
const quant = ref('')
const capacity = useCapacity()
const matching = computed(
  () => variants.value?.variants.filter((v) => !chatDisplay.fitOnly || fitsQuant(capacity.value?.total, v)) || []
)
watch(matching, (items) => {
  if (!variants.value || !chatDisplay.fitOnly || !capacity.value) return
  if (!items.some((v) => v.quant === quant.value))
    quant.value = items.length ? selectedVariant({ ...variants.value, variants: items }, '') : ''
})
const engram = ref('')
const error = ref('')
const detailsError = ref('')
const file = ref('')
const sdxl = ref<boolean>()
const files = computed(
  () =>
    remote.value?.siblings?.filter(
      (s) => s.rfilename?.toLowerCase().endsWith('.safetensors') && !/-\d+-of-\d+\.safetensors/.test(s.rfilename)
    ) || []
)
const busy = ref('')
const ready = ref(false)
const launcher = ref(false)
const request = ref<DownloadInput>()
const update = ref(false)
const checkedUpdates = ref(false)
const selected = computed(() => variants.value?.variants.find((v) => v.quant === quant.value))
const task = computed(() => local?.task || remote.value?.pipeline_tag || '')
const gguf = computed(
  () =>
    !!isGGUF({ ...props.model, remote: remote.value }) ||
    (!local && !!variants.value?.variants.length && variants.value.variant_format !== 'mlx')
)
const mediaType = computed(() => {
  if (/video/.test(task.value)) return 'video'
  if (/speech|audio|music/.test(task.value)) return 'audio'
  if (
    sdxl.value ||
    remote.value?.library_name === 'diffusers' ||
    /to-image|image-generation|inpaint|diffusion/.test(task.value) ||
    local?.artifact_kind?.includes('diffusers')
  )
    return 'image'
  return ''
})
const requireVariant = computed(() => !!local?.capabilities?.requires_variant || (!local && gguf.value))
const incomplete = computed(() => (selected.value ? !selected.value.downloaded : !!local?.partial))
const canUse = computed(
  () =>
    ready.value &&
    !busy.value &&
    !selected.value?.cleanable &&
    (!requireVariant.value || !!quant.value) &&
    (!local || !incomplete.value)
)
const canTrain = computed(
  () =>
    !gguf.value &&
    (local ? local.capabilities?.can_train : !['text-to-video', 'image-to-video'].includes(task.value))
)
const visibleRepo = !!repoId(repo)
const canDownload = computed(
  () =>
    !!repo &&
    !selected.value?.cleanable &&
    (!local || cached) &&
    (!requireVariant.value || !!quant.value) &&
    (!local ||
      incomplete.value ||
      update.value ||
      selected.value?.update_available ||
      (!!engram.value && !selected.value?.engram_ready?.includes(engram.value)))
)
const downloadBytes = computed(
  () =>
    selected.value?.download_size_bytes ||
    selected.value?.size_bytes ||
    (!quant.value ? remote.value?.usedStorage : undefined)
)
const onlineLabel = computed(() =>
  update.value || selected.value?.update_available
    ? '更新'
    : selected.value?.partial_resumable || local?.partial_resumable
      ? '续传'
      : '下载'
)
watch(quant, () => {
  engram.value = ''
})
function train() {
  const params: Record<string, string> = {
    model: id,
    model_format: local?.model_format || (gguf.value ? 'gguf' : 'safetensors'),
  }
  if (quant.value) params.gguf_variant = quant.value
  if (local?.source === 'hf_cache' && local.path) params.model_local_path = local.path
  if (mediaType.value === 'image') params.mode = 'diffusion'
  else if (mediaType.value === 'audio') params.mode = 'audio'
  else if (task.value === 'image-text-to-text') params.mode = 'vision'
  else if (task.value === 'feature-extraction' || task.value === 'sentence-similarity') params.mode = 'embedding'
  navigate('train', params)
}
function useModel() {
  if (mediaType.value)
    navigate('media', {
      model: id,
      type: mediaType.value,
      gguf_variant: quant.value,
      gguf_filename: selected.value?.filename || file.value,
    })
  else {
    const params: Record<string, string> = { model: id, new: '1' }
    if (quant.value) params.gguf_variant = quant.value
    if (local?.model_format === 'adapter' || remote.value?.library_name === 'peft') params.is_lora = '1'
    navigate('chat', params)
  }
}
async function startDownload() {
  if (
    !local &&
    !quant.value &&
    detailsError.value &&
    !(await confirmAction(
      '未能读取仓库文件清单。继续可能下载整个仓库及其中所有量化版本。确认下载完整仓库？',
      '检查下载范围'
    ))
  )
    return
  request.value = {
    repo_id: repo,
    hub_source: remote.value?.nativeSource,
    revision: remote.value?.nativeSource ? remote.value.sha : undefined,
    gguf_variant: quant.value || undefined,
    engram_precision: engram.value || undefined,
    update_cache_path: cached && (update.value || selected.value?.update_available) ? cache : undefined,
  }
}
async function action(label: string, fn: () => Promise<void>) {
  if (busy.value) return
  busy.value = label
  error.value = ''
  try {
    await fn()
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = ''
  }
}
function checkSDXL() {
  if (!file.value) return
  return action('sdxl', async () => {
    sdxl.value = await api<boolean>(
      '/api/hub/sdxl-checkpoint?' +
        query({ repo_id: repo, filename: file.value, hub_source: remote.value?.nativeSource })
    )
  })
}
async function variantsFor(online = false) {
  const parameters =
    local && !online
      ? { repo_id: id, prefer_local_cache: true, offline: true }
      : { repo_id: repo, local_path: cached ? local?.path : undefined }
  const result = await api<Variants>(
    '/api/hub/gguf-variants?' + query({ ...parameters, include_cache_locations: true })
  ).catch((e) => {
    if (local && !online) throw e
    throw catalogError(e)
  })
  variants.value = result
  quant.value = selectedVariant(result, quant.value || local?.format_variant)
}
function updateCheck() {
  return action('checking', async () => {
    if (gguf.value || variants.value?.variants.length) await variantsFor(true)
    else
      update.value = !!(await api('/api/hub/checkpoint-update?' + query({ repo_id: repo, load_path: id })))
        .update_available
    checkedUpdates.value = true
    if (!update.value && !variants.value?.variants.some((v) => v.update_available))
      notify('当前未发现可用的更新。', 'info')
  })
}
async function remoteInfo() {
  if (!visibleRepo) return
  try {
    remote.value = await hubDetail('models', repo)
    detailsError.value = ''
  } catch (e) {
    detailsError.value = '仓库详情读取失败。' + errorText(e)
  }
}
async function read() {
  await action('scan', async () => {
    if (!local) await remoteInfo()
    const possibleVariant =
      gguf.value ||
      requireVariant.value ||
      /[-/]mlx(?:-|$)/i.test(repo) ||
      remote.value?.library_name === 'mlx' ||
      remote.value?.siblings?.some((s) =>
        /^(mlx[-_]?)?([0-9]{1,2}[-_]?bits?([-_][a-z0-9]+)*|bf16|fp16|f16|fp32|f32|fp8|mxfp4|nvfp4)\/config\.json$/i.test(
          s.rfilename
        )
      ) ||
      remote.value?.siblings?.some((s) => s.rfilename?.toLowerCase().endsWith('.gguf'))
    if (possibleVariant) await variantsFor()
    else quant.value = ''
  })
  ready.value = true
}
function reveal() {
  if (!local) return
  return action('reveal', async () => {
    if (cached)
      await api('/api/models/reveal-cached-model', {
        repo_id: repo,
        cache_path: cache,
        variant: quant.value || undefined,
      })
    else await api('/api/hub/local/reveal', { path: local.path, id: local.id })
  })
}
function remove(variant?: string) {
  if (!local) return
  return action('remove', async () => {
    if (cached) {
      if (!repo || !cache) throw new Error('无法明确此缓存副本的位置，请重新扫描。')
      const body = { repo_id: repo, cache_path: cache, variant }
      const impact = await api<DeleteImpact>('/api/hub/delete-impact', body)
      if (impact.blocked_by.length) throw new Error(impact.blocked_by.join('、'))
      const copies = impact.delete_with.map((v) => ({
        repo_id: v.repo_id,
        cache_path: v.cache_path || v.cache_ref,
      }))
      const affected = copies.length
        ? '\n同时删除依赖副本：' + copies.map((v) => v.repo_id + ' · ' + (v.cache_path || '活动缓存')).join('\n')
        : ''
      if (
        !(await confirmAction(
          '永久删除 ' +
            repo +
            (variant ? ' · ' + variant : ' 的整个缓存副本') +
            '？\n' +
            cache +
            affected +
            (outside ? '\n这份缓存可能由多个应用共用，删除后会影响使用它的其他应用。' : '') +
            '\n预计释放 ' +
            size(impact.reclaimed_bytes) +
            '。',
          '确认删除权重'
        ))
      )
        return
      await api('/api/hub/delete-cached', { ...body, delete_with: copies }, 'DELETE')
    } else {
      const warning =
        '此操作会永久删除所选模型的权重文件及其分片。目录中的配置和其他资料会保留。\n来源：' +
        (sources[local.source] || local.source) +
        '\n' +
        local.path
      if (!(await confirmAction(warning, '确认删除模型文件'))) return
      if (
        !(await confirmAction(
          '确认从磁盘删除 ' + local.display_name + '？其他使用此位置的应用也将无法访问该模型。',
          '永久删除，无法撤销'
        ))
      )
        return
      await api('/api/hub/local/delete', { path: local.path, id: local.id }, 'DELETE')
    }
    notify('已删除模型文件。')
    emit('changed')
  })
}
function removeTable(precision: string) {
  return action('remove', async () => {
    if (!(await confirmAction('永久删除 ' + repo + ' 的独立 Engram 表 ' + precision + '？'))) return
    await api('/api/hub/engram-table', { repo_id: repo, precision }, 'DELETE')
    notify('已删除独立 Engram 表。')
    await variantsFor()
  })
}
onMounted(read)
</script>
<template>
  <CatalogDialog
    v-if="!launcher && !request"
    title="模型详情"
    :width="765"
    :locked="busy === 'remove'"
    @close="emit('close')"
  >
    <div class="stack">
      <div class="row summary">
        <span class="mark"><Box :size="21" /></span>
        <div class="push">
          <h2>{{ model.name }}</h2>
          <div class="meta">
            <span v-if="local">{{ sources[local.source] || local.source }}</span>
            <span v-if="local?.model_format" class="pill">{{ local.model_format.toUpperCase() }}</span>
            <span v-if="local?.engine">{{ local.engine }}</span>
            <span v-if="local?.context_length">
              上下文 {{ local.context_estimated ? '约' : '' }}{{ local.context_length.toLocaleString() }}
            </span>
            <span v-if="local?.capabilities?.tools" class="pill positive">工具调用</span>
            <span v-else-if="local?.capabilities?.template_tools">模板含工具定义</span>
            <span v-if="local?.runtime">{{ local.runtime }}</span>
            <span v-if="local?.size_bytes">{{ size(local.size_bytes) }}</span>
            <span v-if="task">{{ taskName(task) }}</span>
            <span v-if="variants?.has_vision || local?.capabilities?.supports_vision" class="pill positive">
              {{ local?.model_format === 'mlx' ? '含视觉配置，独立 MLX 不支持' : '支持视觉' }}
            </span>
            <span v-if="remote?.safetensors?.total">{{ fmtCount(remote.safetensors.total) }} 参数</span>
            <span v-if="remote?.downloads">{{ fmtCount(remote.downloads) }} 次下载</span>
          </div>
        </div>
        <button v-if="visibleRepo" class="secondary" @click="action('link', () => viewRepo('models', repo))">
          仓库
          <ArrowUpRight :size="14" />
        </button>
      </div>
      <div v-if="error" class="error-box">
        <ShieldAlert :size="16" />
        <span class="push">{{ error }}</span>
        <button class="link" @click="read">重新读取</button>
      </div>
      <p class="hint" v-if="detailsError">{{ detailsError }}</p>
      <div v-if="local" class="location">
        <p v-if="outside" class="hint">正在使用已有位置的权重。删除文件会影响同样使用该位置的其他应用。</p>
        <div class="row">
          <span class="path push">{{ local.path }}</span>
          <button class="icon" aria-label="复制路径" title="复制路径" @click="copy(local.path)">
            <Copy :size="15" />
          </button>
          <button
            v-if="local.source !== 'bqtrain'"
            class="icon"
            title="在文件管理器中显示"
            aria-label="在文件管理器中显示"
            @click="reveal"
          >
            <FolderOpen :size="16" />
          </button>
        </div>
        <div class="meta" v-if="local.base_model || local.updated_at">
          <span v-if="local.base_model">基座 {{ local.base_model }}</span>
          <span v-if="local.updated_at">更新于 {{ when(local.updated_at, true) }}</span>
        </div>
      </div>
      <template v-if="remote">
        <div v-if="remote.tags?.length" class="wrap-row">
          <span v-for="tag in remote.tags.slice(0, 10)" :key="tag" class="pill">{{ tag }}</span>
        </div>
        <p v-if="remote.gated || remote.private" class="note">
          <ShieldAlert :size="15" />
          访问受限。请确保已在仓库中申请访问权限，并在设置中配置令牌。
        </p>
        <details v-if="remote.siblings?.length">
          <summary>仓库文件（{{ remote.siblings.length }}）</summary>
          <div class="file-list">
            <div v-for="file in remote.siblings" :key="file.rfilename" class="row">
              <FileText :size="13" />
              <span class="path push">{{ file.rfilename }}</span>
              <span class="hint">{{ size(file.size) }}</span>
            </div>
          </div>
        </details>
      </template>
      <div v-if="!local && files.length && (mediaType === 'image' || !task)" class="stack">
        <label class="field">
          图像检查点（可选）
          <select v-model="file" :disabled="!!busy" @change="sdxl = undefined">
            <option value="">自动选择</option>
            <option v-for="f in files" :key="f.rfilename" :value="f.rfilename">{{ f.rfilename }}</option>
          </select>
        </label>
        <div v-if="file" class="row">
          <button class="link" :disabled="!!busy" @click="checkSDXL">检查 SDXL 兼容性</button>
          <span v-if="sdxl != null" class="hint">{{ sdxl ? '可作为 SDXL 加载' : '未识别为 SDXL' }}</span>
        </div>
      </div>
      <p v-if="busy === 'scan'" class="row hint">
        <LoaderCircle class="spin" :size="16" />
        正在读取模型信息…
      </p>
      <template v-else-if="variants?.variants.length">
        <div class="row">
          <h3 class="push">
            {{ variants.variant_format === 'mlx' ? 'MLX 精度' : '量化版本' }} · {{ matching.length }}
          </h3>
          <button v-if="cached && !checkedUpdates" class="link" :disabled="!!busy" @click="updateCheck">
            <RefreshCw :size="13" :class="{ spin: busy === 'checking' }" />
            在线检查更新
          </button>
        </div>
        <button
          v-if="matching.length < variants.variants.length"
          class="link"
          @click="chatDisplay.fitOnly = false"
        >
          已按设备容量隐藏 {{ variants.variants.length - matching.length }} 个版本 · 全部显示
        </button>
        <div class="options">
          <label v-for="v in matching" :key="v.quant" class="option" :class="{ selected: quant === v.quant }">
            <input type="radio" v-model="quant" :value="v.quant" :disabled="!!busy" />
            <div class="push">
              <b>{{ v.display_label || v.quant }}</b>
              <p class="hint truncate" :title="v.filename">{{ v.filename }}</p>
            </div>
            <span v-if="v.quant === variants.default_variant" class="pill">推荐</span>
            <span v-if="v.update_available" class="pill pending">可更新</span>
            <span v-else-if="v.downloaded" class="pill positive">已下载</span>
            <span v-else-if="v.cleanable" class="pill pending">空目录</span>
            <span v-else-if="v.partial" class="pill pending">{{ v.partial_resumable ? '可续传' : '未完成' }}</span>
            <span class="hint">{{ size(v.size_bytes) }}</span>
          </label>
        </div>
        <p v-if="selected?.estimated_resident_gb" class="hint">
          预计常驻 {{ selected.estimated_resident_gb }} GB
          <span v-if="selected.lookup_table_bytes">，查找表 {{ size(selected.lookup_table_bytes) }}</span>
        </p>
        <p v-if="selected?.pending_drafter_filename" class="hint">
          另需草稿模型 {{ selected.pending_drafter_filename }} · {{ size(selected.pending_drafter_size_bytes) }}
        </p>
        <p v-if="selected?.download_remaining_bytes" class="hint">
          剩余下载量 {{ size(selected.download_remaining_bytes) }}
        </p>
        <div v-if="selected?.engram_precision && variants.engram_tables?.length" class="stack">
          <label class="field">
            Engram 表精度
            <select v-model="engram" :disabled="variants.engram_supported === false">
              <option value="">默认（{{ selected.engram_precision }}）</option>
              <option v-for="t in variants.engram_tables" :key="t.precision" :value="t.precision">
                {{ t.precision }} · {{ size(t.size_bytes) }} {{ t.downloaded ? '已下载' : '' }}
              </option>
            </select>
          </label>
          <template v-if="cached && local?.active_cache">
            <button
              class="danger"
              v-for="t in variants.engram_tables.filter((t) => t.deletable)"
              :key="t.precision"
              @click="removeTable(t.precision)"
            >
              移除 {{ t.precision }} 独立表
            </button>
          </template>
        </div>
      </template>
      <div class="row" v-else-if="cached && !checkedUpdates && !local?.partial">
        <button class="link" :disabled="!!busy" @click="updateCheck">
          <RefreshCw :size="13" :class="{ spin: busy === 'checking' }" />
          在线检查更新
        </button>
      </div>
      <div class="note" v-if="ready && requireVariant && !variants?.variants.length">
        <span class="push">尚未发现可选的量化版本。</span>
        <button class="link" v-if="cached" @click="updateCheck">查询在线版本</button>
      </div>
      <details v-if="local?.capabilities?.train_block_reason">
        <summary>训练兼容性</summary>
        <p class="hint">{{ local.capabilities.train_block_reason }}</p>
      </details>
      <div v-if="local?.source === 'bqtrain'" class="row">
        <button class="link" @click="navigate('export', { checkpoint: id })">
          打开导出面板
          <ChevronRight :size="15" />
        </button>
      </div>
      <details v-if="local?.capabilities?.can_delete && local.source !== 'bqtrain'" class="delete">
        <summary>磁盘清理</summary>
        <div class="wrap-row">
          <button
            v-if="cached && selected && (selected.downloaded || selected.partial || selected.cleanable)"
            class="danger"
            :disabled="!!busy"
            @click="remove(quant)"
          >
            <Trash2 :size="14" />
            删除选中版本
          </button>
          <button class="danger" :disabled="!!busy" @click="remove()">
            <Trash2 :size="14" />
            {{ cached ? '删除整个缓存副本' : '从磁盘删除模型' }}
          </button>
        </div>
      </details>
    </div>
    <template #footer>
      <button v-if="canTrain" class="secondary" :disabled="!canUse" @click="train">
        <Wrench :size="14" />
        用于训练
      </button>
      <span class="push" />
      <span v-if="local?.engine === 'DFlash2'" class="hint">DFlash2 草稿，加载配套主模型时自动使用</span>
      <button class="secondary" v-else-if="!mediaType" :disabled="!canUse" @click="launcher = true">
        <SlidersHorizontal :size="15" />
        加载设置
      </button>
      <button
        v-if="mediaType || !local || local.capabilities?.can_chat"
        :class="canDownload ? 'secondary' : 'primary'"
        :disabled="!canUse"
        @click="useModel"
      >
        <component :is="mediaType ? Cpu : MessageSquare" :size="15" />
        {{ mediaType ? '用于生成' : '开始对话' }}
      </button>
      <button v-if="canDownload" class="primary" :disabled="!ready || !!busy" @click="startDownload">
        <ArrowDownToLine :size="15" />
        {{ onlineLabel }}{{ downloadBytes ? ' ' + size(downloadBytes) : '' }}
      </button>
    </template>
  </CatalogDialog>
  <ModelLauncher
    :key="id + '/' + quant"
    v-if="launcher"
    :name="model.name"
    :model="id"
    :variant="quant"
    :engram="engram"
    :isGGUF="gguf"
    :format="local?.model_format"
    :quantized="local?.capabilities?.quantized"
    :vision="local?.capabilities?.supports_vision || task === 'image-text-to-text'"
    @changed="emit('preferences')"
    :is-lora="local?.model_format === 'adapter' || remote?.library_name === 'peft'"
    :remote="!local"
    :local-path="local?.path"
    @close="launcher = false"
    @loaded="emit('changed')"
  />
  <DownloadDialog
    v-if="request"
    kind="models"
    :input="request"
    :bytes="downloadBytes"
    :queue="queue"
    @close="request = undefined"
    @started="emit('download')"
  />
</template>
<style scoped>
.summary {
  gap: 14px;
}
.summary .mark {
  width: 44px;
  height: 44px;
}
.summary h2 {
  overflow-wrap: anywhere;
  line-height: 1.4;
  margin-bottom: 5px;
}
.location {
  padding: 12px;
  border-radius: 10px;
  background: var(--soft);
}
.location .meta {
  margin-top: 5px;
}
.file-list,
.options {
  max-height: 285px;
  overflow: auto;
  border: var(--cat-line);
  border-radius: 10px;
}
.file-list .row {
  padding: 7px 12px;
}
.option {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 14px;
  cursor: pointer;
  font-size: 13px;
}
.option:hover {
  background: var(--hover);
}
.option.selected {
  background: var(--tint);
}
.option + .option,
.file-list .row + .row,
.delete {
  border-top: var(--cat-line);
}
.option input {
  width: 15px;
  height: 15px;
  margin: 0;
  accent-color: var(--accent);
  flex-shrink: 0;
}
.option > span {
  flex-shrink: 0;
}
.delete {
  padding-top: 14px;
}
</style>
