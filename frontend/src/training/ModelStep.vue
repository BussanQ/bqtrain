<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref, watch } from 'vue'
import {
  Box,
  Check,
  File,
  FolderOpen,
  HardDrive,
  LoaderCircle,
  Search,
  Settings2,
  Workflow,
  SlidersHorizontal,
  Layers3,
  BookOpen,
} from 'lucide-vue-next'
import { alertError, api, navigate, notify, pick } from '../api'
import {
  applyFields,
  force16Bit,
  headers,
  isRL,
  modes,
  variants,
  type Objective,
  objectives,
  type Json,
  type LocalModel,
  type TrainForm,
} from './config'
import { ggufModel, variantProblem } from './resources'
import { fmt, size } from './metrics'
import { enc, message } from './session'
import RemoteCode from './RemoteCode.vue'

import TrainingHub from './TrainingHub.vue'
import TrainingMemory from './TrainingMemory.vue'
import { modelBudget, repositoryName, type CatalogRow, type Footprint } from './catalog'
import type { Capability } from './config'
const props = defineProps<{ form: TrainForm; device: string; host: string; cards?: Capability['gpus'] }>()
const budget = computed(() => modelBudget(props.form, props.device, props.cards))
const selectedEstimate = ref<Footprint>()
const selectedName = ref('')
const sources: Record<string, string> = {
  bqtrain: '训练与导出',
  models_dir: '模型文件夹',
  hf_cache: 'Hub 缓存',
  lmstudio: 'LM Studio',
  ollama: 'Ollama',
  omlx: 'oMLX',
  hermes: 'Hermes',
  custom: '自定义目录',
}
const locationFilter = ref('')
function chooseOnline(row: CatalogRow) {
  changeModel(row.id)
  selectedName.value = row.id
  selectedEstimate.value = row.memory
  if (row.format === 'gguf') p.value.model_format = 'gguf'
}
const f = computed(() => props.form)
const p = computed(() => f.value.p)
type ModelInfo = {
  repo_id?: string
  memory?: Footprint
  is_vision?: boolean
  is_audio?: boolean
  is_embedding?: boolean
  is_decision?: boolean
  is_lora?: boolean
  model_type?: string
  max_position_embeddings?: number
  model_size_bytes?: number
  training_gguf_quant?: string
  base_model?: string
  bnb_4bit?: boolean
  config?: { training?: Json; lora?: Json; logging?: Json }
  decision_checkpoints?: { subfolder: string; name: string; description?: string }[]
  decision_layout?: string
  audio_type?: string
  has_audio_input?: boolean
  training_gguf_file?: string
}
const info = ref<ModelInfo>()
const replacements = ref<{ key: string; from: string; to: string }[]>([])
function shown(value: unknown) {
  return typeof value === 'string' ? value : (JSON.stringify(value) ?? '—')
}
const reading = ref(false)
const failure = ref('')
const locals = ref<LocalModel[]>([])
const localError = ref('')
const search = ref('')
const browsing = ref(false)
const scanning = ref(false)
const options = computed(() =>
  locals.value.filter(
    (m) =>
      (!locationFilter.value || m.source === locationFilter.value) &&
      [m.display_name, m.path, m.model_id].join(' ').toLowerCase().includes(search.value.trim().toLowerCase())
  )
)
const gguf = computed(() => ggufModel(f.value))
const longContext = computed(
  () => !!info.value?.max_position_embeddings && p.value.max_seq_length > info.value.max_position_embeddings
)
const advanced = computed(() => !['cpu', 'mlx'].includes(props.device))
const methods = [
  { key: 'sft', icon: SlidersHorizontal, note: '仅训练适配器，减少显存占用。' },
  { key: 'full', icon: Layers3, note: '更新全部权重，内存需求较高。' },
  { key: 'cpt', icon: BookOpen, note: '用领域语料继续训练模型。' },
] as const
const alignment = ['dpo', 'orpo', 'kto', 'grpo'] as const
let readSeq = 0
watch(
  () => [p.value.model_name, p.value.model_local_path, f.value.hfToken],
  () => {
    readSeq++
    replacements.value = []
    failure.value = ''
    info.value = undefined
    reading.value = false
  },
  { flush: 'sync' }
)
function changeModel(name: string, item?: LocalModel) {
  if (!item && name.startsWith('https://')) name = repositoryName(name, 'models') || name
  selectedName.value = name
  selectedEstimate.value = item?.memory
  Object.assign(p.value, {
    model_name: name,
    model_local_path: item?.source === 'hf_cache' ? item.path : '',
    model_format: item?.model_format || '',
    gguf_variant: item?.model_format === 'gguf' ? item.format_variant || '' : '',
    model_subfolder: '',
    decision_head: '',
  })
  f.value.trustFingerprint = ''
  f.value.decisionLayout = ''
  browsing.value = false
}
async function browse(kind: 'directory' | 'file') {
  try {
    const path = await pick(kind, kind === 'file' ? '选择 GGUF 模型文件' : '选择模型目录')
    if (path) changeModel(path)
  } catch (e) {
    alertError(e)
  }
}
async function local() {
  browsing.value = !browsing.value
  if (!browsing.value) return
  scanning.value = true
  localError.value = ''
  try {
    const result = await api<{ models: LocalModel[] }>('/api/train/local-models')
    locals.value = result.models
    if (!locals.value.some((m) => m.source === locationFilter.value)) locationFilter.value = ''
  } catch (e) {
    localError.value = message(e)
  } finally {
    scanning.value = false
  }
}
async function read() {
  const s = ++readSeq
  reading.value = true
  failure.value = ''
  const current = p.value
  const params = new URLSearchParams()
  if (current.model_local_path) {
    params.set('prefer_local_cache', 'true')
    params.set('local_path', current.model_local_path)
  }
  if (f.value.mode === 'decision') params.set('as_decision', 'true')
  try {
    const response = await api<ModelInfo>(
      '/api/models/config/' + enc(current.model_name.trim()) + '?' + params,
      undefined,
      'GET',
      headers(f.value.hfToken)
    )
    if (s !== readSeq || current !== p.value) return
    if (
      !current.model_local_path &&
      !current.model_name.includes('/') &&
      response.repo_id &&
      repositoryName(response.repo_id, 'models')
    ) {
      selectedName.value = current.model_name = response.repo_id
    }
    info.value = response
    f.value.decisionLayout = response.decision_layout || ''
    if (f.value.mode === 'decision' && response.decision_layout === 'clef')
      current.decision_head = 'clef_checkpoint'
    if (f.value.mode === 'decision' && response.decision_layout === 'laya') current.decision_head = 'laya'
    if (response.training_gguf_quant && !current.gguf_variant) current.gguf_variant = response.training_gguf_quant
  } catch (e) {
    if (s === readSeq) failure.value = message(e)
  } finally {
    if (s === readSeq) reading.value = false
  }
}
function apply() {
  const cfg = info.value
  if (!cfg) return
  const training = cfg.config?.training || {}
  const adapter = cfg.config?.lora || {}
  const current = f.value
  const snapshot = () =>
    ({
      ...current.p,
      mode: current.mode,
      variant: current.variant,
      bySteps: current.bySteps,
      warmupBySteps: current.warmupBySteps,
    }) as Json
  const before = snapshot()
  if (cfg.is_decision) {
    current.mode = 'decision'
    if (cfg.decision_layout === 'laya') current.p.decision_head = 'laya'
    if (cfg.decision_layout === 'clef') current.p.decision_head = 'clef_checkpoint'
  } else if (cfg.is_embedding) current.mode = 'embedding'
  else if (cfg.is_vision) current.mode = 'vision'
  else if (cfg.is_audio) current.mode = 'audio'
  // Recommendations come from training recipes and may include inference settings.
  // Only import actual training and adapter parameters. Never change the source or telemetry.
  const allowed = [
    'max_seq_length',
    'num_epochs',
    'learning_rate',
    'batch_size',
    'gradient_accumulation_steps',
    'warmup_steps',
    'warmup_ratio',
    'max_steps',
    'save_steps',
    'weight_decay',
    'random_seed',
    'packing',
    'train_on_completions',
    'gradient_checkpointing',
    'optim',
    'lr_scheduler_type',
    'lora_r',
    'lora_alpha',
    'lora_dropout',
    'target_modules',
    'finetune_attention_modules',
    'finetune_mlp_modules',
    'finetune_vision_layers',
    'finetune_language_layers',
    'max_grad_norm',
    'adam_beta1',
    'adam_beta2',
  ]
  const recommended = { ...training, ...adapter }
  applyFields(current.p, Object.fromEntries(allowed.map((key) => [key, recommended[key]])))
  const method = (Object.keys(variants) as TrainForm['variant'][]).find((k) => adapter[k] === true)
  if (method && !variantProblem(current, props.device, method)) current.variant = method
  if (training.max_steps || training.num_epochs) current.bySteps = Number(training.max_steps) > 0
  if (training.warmup_steps != null || training.warmup_ratio != null)
    current.warmupBySteps = training.warmup_steps != null
  if (!current.p.num_epochs) current.p.num_epochs = 1
  if (!current.p.max_steps) current.p.max_steps = 30
  if (isRL(current.objective)) current.p.learning_rate = '5e-6'
  if (current.objective === 'full') current.p.learning_rate = current.mode === 'decision' ? '2.5e-5' : '2e-5'
  if (force16Bit(current)) current.p.load_in_4bit = false
  else if (cfg.bnb_4bit) current.p.load_in_4bit = true
  const after = snapshot()
  replacements.value = Object.entries(after)
    .filter(([k, v]) => shown(before[k]) !== shown(v))
    .map(([key, v]) => ({ key, from: shown(before[key]), to: shown(v) }))
  notify('已应用模型建议的参数')
}
function objective(obj: Objective) {
  const current = f.value
  if (current.objective === obj) return
  const old = current.objective
  if ((isRL(obj) && !isRL(old)) || obj === 'full')
    current.p.learning_rate = obj === 'full' ? (current.mode === 'decision' ? '2.5e-5' : '2e-5') : '5e-6'
  else if (!isRL(obj) && (isRL(old) || old === 'full')) current.p.learning_rate = '2e-4'
  if (isRL(obj)) {
    current.p.dataset_streaming = false
    current.preference.loss_type = ''
    current.drafter.enabled = false
  }
  if (obj === 'cpt') current.drafter.enabled = false
  current.objective = obj
}
</script>
<template>
  <section class="ft-main panel">
    <div class="ft-split">
      <h2 class="ft-caption">
        <Box :size="19" />
        基础模型
      </h2>
      <button class="ft-link" @click="navigate('models')">
        <Search :size="15" />
        打开模型库
      </button>
    </div>
    <div class="ft-grid">
      <label class="ft-label">
        训练项目
        <input v-model.trim="p.project_name" maxlength="80" placeholder="留空时自动命名" />
      </label>
      <label class="ft-label">
        任务类型
        <select v-model="f.mode">
          <option v-for="(name, key) in modes" :key="key" :value="key">{{ translateUI(name) }}</option>
        </select>
      </label>
      <label
        v-if="['mlx', 'rocm', 'cuda', 'xpu'].includes(host) && f.mode === 'text' && !isRL(f.objective)"
        class="ft-label ft-wide"
      >
        文本训练后端
        <select v-model="p.training_backend" @change="p.gpu_ids = []">
          <option value="auto">
            {{
              p.parallel_mode === 'ddp' && host === 'mlx' ? 'PyTorch · CPU 分布式' : '自动 · ' + host.toUpperCase()
            }}
          </option>
          <option value="cpu">PyTorch · CPU</option>
        </select>
      </label>
      <div class="ft-label ft-wide">
        <span>模型标识或本地路径</span>
        <div class="ft-row">
          <input
            :value="p.model_name"
            spellcheck="false"
            placeholder="组织名/模型名，或选择本地模型"
            aria-label="基础模型"
            @input="changeModel(($event.target as HTMLInputElement).value)"
            @keydown.enter.prevent="p.model_name.trim() && read()"
          />
          <button class="secondary" title="选择模型文件夹" @click="browse('directory')">
            <FolderOpen :size="16" />
          </button>
          <button class="secondary" title="选择 GGUF 文件" @click="browse('file')"><File :size="16" /></button>
        </div>
        <div class="ft-split">
          <button class="ft-link" :aria-expanded="browsing" @click="local">
            <HardDrive :size="15" />
            {{ browsing ? '收起本机模型' : '选择本机模型' }}
          </button>
          <button class="ft-link" :disabled="!p.model_name.trim() || reading" @click="read">
            <component :is="reading ? LoaderCircle : Settings2" :class="{ 'ft-spin': reading }" :size="15" />
            {{ reading ? '读取中…' : '读取推荐配置' }}
          </button>
        </div>
      </div>
      <TrainingHub kind="models" :token="f.hfToken" :budget="budget" @choose="chooseOnline" />
      <TrainingMemory
        :budget="budget"
        :estimate="info?.memory || (selectedName === p.model_name ? selectedEstimate : undefined)"
      />
      <div v-if="browsing" class="ft-wide ft-box ft-column">
        <select v-model="locationFilter" aria-label="筛选本机模型位置">
          <option value="">所有本机位置</option>
          <option v-for="source in new Set(locals.map((m) => m.source))" :key="source" :value="source">
            {{ translateUI(sources[source] || source) }}
          </option>
        </select>
        <input v-model="search" type="search" placeholder="搜索本机模型名称或路径" aria-label="搜索本机模型" />
        <p v-if="localError" class="ft-error">{{ localError }}</p>
        <p v-else-if="scanning" class="ft-note">正在扫描模型…</p>
        <p v-else-if="!options.length" class="ft-note">没有找到匹配模型。</p>
        <div v-else class="ft-scroll list">
          <button
            v-for="m in options"
            :key="m.path + m.id"
            :title="m.capabilities?.train_block_reason ? translateUI(m.capabilities.train_block_reason) : m.path"
            :disabled="m.capabilities?.can_train === false"
            @click="changeModel(m.load_id || m.id, m)"
          >
            <div class="local-line">
              <span class="truncate">{{ m.display_name }}</span>
              <small>{{ translateUI(sources[m.source] || m.source) }}</small>
              <small v-if="m.capabilities?.train_block_reason">
                {{ translateUI(m.capabilities.train_block_reason) }}
              </small>
              <TrainingMemory v-else :budget="budget" :estimate="m.memory" />
            </div>
            <span class="badge">{{ m.model_format }}</span>
            <small>{{ size(m.size_bytes) }}</small>
          </button>
        </div>
      </div>
      <p v-if="failure" class="ft-error ft-wide">{{ failure }}</p>
      <div v-if="info" class="ft-wide ft-info ft-split">
        <div>
          <p>
            {{ info.model_type || '模型' }} · {{ size(info.model_size_bytes) }} · 上下文
            {{ fmt(info.max_position_embeddings) }}
          </p>
          <p v-if="info.decision_layout" class="ft-note">决策模型 · {{ info.decision_layout }}</p>
          <p v-if="info.audio_type" class="ft-note">
            音频格式 · {{ info.audio_type }} · {{ info.has_audio_input ? '支持音频输入' : '音频生成' }}
          </p>
          <p v-if="info.training_gguf_file" class="ft-note">训练文件 · {{ info.training_gguf_file }}</p>
          <p v-if="info.is_lora" class="ft-note">适配器基座 {{ info.base_model }}</p>
          <p v-if="info.config?.training" class="ft-note">
            推荐学习率 {{ info.config.training.learning_rate }} · 每批 {{ info.config.training.batch_size }} 条
          </p>
        </div>
        <button class="secondary" @click="apply">
          <Check :size="15" />
          应用推荐
        </button>
      </div>
      <details class="ft-wide ft-detail" v-if="replacements.length">
        <summary>应用推荐后已变更的参数 · {{ replacements.length }}</summary>
        <dl class="ft-values">
          <template v-for="field in replacements" :key="field.key">
            <dt>{{ field.key }}</dt>
            <dd>{{ field.from }} → {{ field.to }}</dd>
          </template>
        </dl>
      </details>
      <p v-if="device === 'mlx' && f.mode === 'text' && f.objective === 'full'" class="ft-warn ft-wide">
        MLX 全量微调使用 FP32 保存训练参数和优化器状态。请使用未量化基座，并为梯度、优化器及激活值预留统一内存。
      </p>
      <p v-if="longContext" class="ft-warn ft-wide">
        当前序列长度超过模型标注的上下文长度，请确认支持长上下文扩展。
      </p>
      <label class="ft-label">
        最大序列长度
        <input v-model.number="p.max_seq_length" type="number" min="2" max="2000000" />
      </label>
      <label v-if="gguf" class="ft-label">
        GGUF 量化版本或文件名
        <input v-model.trim="p.gguf_variant" placeholder="自动选择" />
      </label>
      <label v-else-if="force16Bit(f)" class="ft-label">
        加载精度
        <input value="由训练框架以非 QLoRA 方式加载" disabled />
      </label>
      <label
        v-else-if="
          !advanced &&
          (isRL(f.objective) ||
            device === 'cpu' ||
            (f.mode !== 'text' && !(f.mode === 'decision' && p.decision_head)))
        "
        class="ft-label"
      >
        加载精度
        <input disabled value="CPU · 原始权重" />
      </label>
      <label v-else-if="f.objective !== 'full'" class="ft-label">
        加载精度
        <select v-model="p.load_in_4bit" :disabled="!!p.qat_scheme || p.lora_base_precision !== 'default'">
          <option :value="true">4 位 · QLoRA</option>
          <option :value="false">16 位 · LoRA</option>
        </select>
      </label>
      <label v-if="f.mode === 'vision'" class="ft-label">
        图像长边上限
        <input
          v-model.number="p.vision_image_size"
          type="number"
          min="256"
          max="2048"
          placeholder="沿用模型默认值"
        />
      </label>
      <template v-if="f.mode === 'decision'">
        <label class="ft-label">
          决策任务
          <select v-model="p.decision_head">
            <option value="">标签分类 · Transformers</option>
            <option value="laya" :disabled="device === 'cpu'">Laya · 结构化决策</option>
            <option value="clef" :disabled="device === 'cpu'">新增 Clef 决策头</option>
            <option value="clef_checkpoint" :disabled="device === 'cpu'">已有本机 Clef 检查点</option>
            <option value="d1" :disabled="device !== 'mlx'">d1 · MLX</option>
          </select>
        </label>
        <label v-if="p.decision_head === 'clef'" class="ft-label">
          决策头宽度
          <input
            v-model.number="p.decision_head_width"
            type="number"
            min="64"
            max="4096"
            step="64"
            placeholder="自动"
          />
        </label>
        <label class="ft-label">
          模型子目录
          <input v-model.trim="p.model_subfolder" placeholder="可选，填写相对路径" />
        </label>
        <p v-if="p.decision_head" class="ft-note ft-wide">
          使用 Unsloth 的结构化决策接口，按每条记录中的问题和候选项训练。d1 需要兼容的 LFM3 模型。
        </p>
        <p v-else class="ft-note ft-wide">
          使用序列分类模型和整数标签。选择结构化任务时，需要支持 FastDecisionModel 的 Unsloth 核心库。
        </p>
      </template>
    </div>
    <p v-if="gguf" class="ft-note">GGUF 是否可训练取决于设备、模型架构及量化方式，服务会在启动前校验。</p>
    <details class="ft-detail">
      <summary>访问令牌与自定义代码</summary>
      <div class="ft-column">
        <label class="ft-label">
          Hugging Face 令牌
          <input v-model.trim="f.hfToken" type="password" autocomplete="off" placeholder="可选，仅用于本次会话" />
        </label>
        <RemoteCode
          v-model="f.trustFingerprint"
          :name="p.model_name"
          :token="f.hfToken"
          :path="p.model_local_path"
        />
      </div>
    </details>
  </section>
  <section class="ft-main panel">
    <h2 class="ft-caption">
      <Workflow :size="18" />
      训练方法
    </h2>
    <div class="ft-choice">
      <button
        v-for="m in methods"
        :key="m.key"
        :class="{ selected: f.objective === m.key }"
        :disabled="m.key === 'cpt' && ['decision', 'embedding'].includes(f.mode)"
        @click="objective(m.key)"
      >
        <component :is="m.icon" :size="17" />
        <strong>{{ translateUI(objectives[m.key]) }}</strong>
        <small>{{ translateUI(m.note) }}</small>
      </button>
    </div>
    <template v-if="f.mode === 'text'">
      <div class="ft-split">
        <span class="ft-note">偏好与强化学习</span>
        <div class="ft-pills">
          <button
            v-for="key in alignment"
            :key="key"
            :class="{ active: f.objective === key }"
            @click="objective(key)"
          >
            {{ objectives[key] }}
          </button>
        </div>
      </div>
      <p v-if="!advanced" class="ft-note">
        偏好与强化学习使用 PyTorch 和 TRL，在本机 CPU 上运行。请选用小型模型并留意内存，生成式训练可能较慢。
      </p>
    </template>
  </section>
</template>
<style scoped>
.list button {
  width: 100%;
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  text-align: left;
}
.local-line {
  display: grid;
  gap: 4px;
  min-width: 0;
}
.list button {
  height: auto;
  padding: 7px 9px;
}
.list small {
  color: var(--muted);
  font-size: 11px;
  white-space: normal;
}
</style>
