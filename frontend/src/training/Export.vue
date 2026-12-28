<script setup lang="ts">
import { label as translateUI } from '../words'
import {
  computed,
  onActivated,
  onBeforeUnmount,
  onDeactivated,
  onMounted,
  reactive,
  ref,
  shallowRef,
  watch,
} from 'vue'
import {
  ArrowUpRight,
  Boxes,
  CheckCircle2,
  CircleAlert,
  ClipboardCopy,
  CloudUpload,
  Download,
  FolderOpen,
  HardDrive,
  History,
  LoaderCircle,
  RefreshCw,
  ScanSearch,
  Square,
  Terminal,
} from 'lucide-vue-next'
import { alertError, api, copy, engine, navigate, pick, route, saveText } from '../api'
import { headers, shortName } from './config'
import {
  defaultDirectory,
  inputName,
  issue,
  localLoraId,
  options,
  plan,
  type Adapter,
  type Analysis,
  type CheckpointGroup,
  type Platform,
  type SourceKind,
} from './exporting'
import ComputePlan from './ComputePlan.vue'
const releaseModels = ref<{ id: string; pid: number }[]>([])
import { useExport } from './exportSession'
import { fmt, pct, size } from './metrics'
import { enc, message } from './session'
import Formats from './Formats.vue'
import { outputLabel } from './exporting'
import RemoteCode from './RemoteCode.vue'
import './training.css'

const sources = {
  text: '模型与检查点',
  diffusion: '图像与视频 LoRA',
  q4nx: 'AMD Q4NX',
}
const phases = {
  queued: '等待本机计算资源',
  loading: '加载检查点',
  exporting: '正在导出',
  success: '导出完成',
  error: '导出失败',
  cancelled: '导出已停止',
}
const f = reactive(options())
const s = reactive(useExport())
const platform = shallowRef<Platform>()
const text = computed(() => f.source === 'text')
const scanDir = ref('')
const scanRoot = ref('')
const groups = shallowRef<CheckpointGroup[]>([])
const catalog = shallowRef<Adapter[]>([])
const analysis = shallowRef<Analysis>()
const inspecting = ref(false)
const probeMessage = ref('')
const loading = ref(false)
const scanFailed = ref('')
const selected = computed(() => groups.value.find((g) => g.checkpoints.some((c) => c.path === f.checkpoint)))
const checkpoint = computed(() => selected.value?.checkpoints.find((c) => c.path === f.checkpoint))
const adapter = computed(() => catalog.value.find((a) => a.id === f.loraId))
const source = computed(() => inputName(f))
const items = computed(() => plan(f))
const error = computed(() => issue(f, platform.value, analysis.value))
const run = computed(() => s.run)
const decision = computed(() => analysis.value?.decision)
const directory = computed(() => defaultDirectory(f))
const disabled = computed(() => s.locked || !!s.unavailable || !s.status || !!error.value || inspecting.value)
const results = computed(
  () =>
    run.value?.outputs.map((o, i) => ({
      file: o?.output_path,
      label: run.value?.summary?.outputLabels?.[i] || '输出 ' + (i + 1),
      extra: o?.npu_q4nx || o?.drafter,
    })) || []
)
let live = false
let seq = 0,
  probeSeq = 0,
  seen = -1
function onSelected(path: string) {
  f.checkpoint = path
  if (!path) return
  const full = !selected.value?.peft_type && !selected.value?.adapter_bytes && !selected.value?.adapter_params
  f.original = full
  if (!full && !f.merged && !f.gguf) f.adapter = true
}
function changeSource(kind: SourceKind) {
  if (kind === f.source) return
  f.source = kind
  f.directory = ''
  f.push = false
  f.hf = ''
}
async function choose(key: 'checkpoint' | 'directory' | 'ggufFile' | 'base' | 'scanDir') {
  try {
    const path = await pick(
      key === 'ggufFile' ? 'file' : 'directory',
      key === 'directory'
        ? '选择导出目录'
        : key === 'ggufFile'
          ? '选择 GGUF 文件'
          : key === 'scanDir'
            ? '扫描包含训练结果的目录'
            : '选择模型目录'
    )
    if (!path) return
    if (key === 'scanDir') {
      scanDir.value = path
      await refresh()
    } else f[key] = path
  } catch (e) {
    alertError(e)
  }
}
function resetProbe() {
  probeSeq++
  probeMessage.value = ''
  analysis.value = undefined
  inspecting.value = false
  f.fingerprint = ''
}
watch(() => [f.source, f.checkpoint, f.hf], resetProbe, { flush: 'sync' })
async function inspect() {
  if (!f.checkpoint || !text.value) return
  const v = ++probeSeq
  const path = enc(f.checkpoint.trim())
  const h = headers(f.hf)
  inspecting.value = true
  probeMessage.value = ''
  try {
    const info = await api<Analysis>('/api/export/moe-info?model=' + path, undefined, 'GET', h)
    if (v !== probeSeq) return
    analysis.value = info
    if (info.decision) {
      f.original = f.gguf = f.reap = f.npu = f.push = f.imatrix = f.adapterGguf = false
      f.adapter = info.decision.adapter
      f.adapterFormat = ''
      f.merged = !info.decision.adapter
      f.methods = ['fp16']
    }
  } catch (e) {
    if (v === probeSeq) probeMessage.value = message(e)
  } finally {
    if (v === probeSeq) inspecting.value = false
  }
}
async function refresh() {
  const v = ++seq
  loading.value = true
  scanFailed.value = ''
  const [a, b, c] = await Promise.allSettled([
    api<{ models: CheckpointGroup[]; outputs_dir: string }>(
      '/api/models/checkpoints' + (scanDir.value ? '?outputs_dir=' + enc(scanDir.value) : '')
    ),
    api<{ loras: Adapter[] }>('/api/models/diffusion-loras'),
    api<Platform>('/api/system/hardware'),
    s.refresh(),
  ])
  if (!live || v !== seq) return
  loading.value = false
  if (a.status === 'fulfilled') {
    groups.value = a.value.models
    scanRoot.value = a.value.outputs_dir
  } else if (text.value) scanFailed.value = message(a.reason)
  if (b.status === 'fulfilled') {
    catalog.value = b.value.loras.filter((i) => i.source === 'local')
    if (f.source === 'diffusion' && f.loraId && !adapter.value && route.params.checkpoint)
      f.loraId = localLoraId(route.params.checkpoint, catalog.value)
  } else if (f.source === 'diffusion') scanFailed.value = message(b.reason)
  if (c.status === 'fulfilled') platform.value = c.value
  else if (!scanFailed.value) scanFailed.value = message(c.reason)
}
function applyParams() {
  if (seen === route.key || route.page !== 'export') return
  seen = route.key
  const { mode, checkpoint, model } = route.params
  const path = checkpoint || model
  if (!path || s.locked) return
  Object.assign(f, options())
  if (mode === 'diffusion') {
    f.source = 'diffusion'
    f.loraId = localLoraId(path, catalog.value)
  } else {
    f.checkpoint = path
    f.original = mode === 'base'
    if (mode === 'gguf') {
      f.adapter = false
      f.gguf = true
    }
  }
}
function enter() {
  if (live) return
  live = true
  applyParams()
  void refresh()
}
function leave() {
  live = false
  seq++
}
onMounted(enter)
onActivated(enter)
onDeactivated(leave)
onBeforeUnmount(leave)
watch(
  () => route.key,
  () => {
    if (live) applyParams()
  }
)
watch(
  () => engine.value?.base,
  () => {
    f.hf = ''
    f.fingerprint = ''
    f.push = false
    resetProbe()
    groups.value = []
    catalog.value = []
    scanDir.value = ''
    if (live) void refresh()
  }
)
async function exportLogs() {
  try {
    await saveText('export.log', s.logs.join('\n'))
  } catch (e) {
    alertError(e)
  }
}
</script>
<template>
  <div class="ft page">
    <header class="page-head">
      <div>
        <h1>导出模型</h1>
        <p>保存适配器、合并权重，或转换为本地推理格式。</p>
      </div>
      <div class="ft-row">
        <button class="icon" title="刷新检查点与状态" :disabled="loading" @click="refresh">
          <RefreshCw :size="16" :class="{ 'ft-spin': loading }" />
        </button>
        <button class="secondary" @click="navigate('runs')">
          <History :size="15" />
          训练记录
        </button>
      </div>
    </header>
    <div class="ft-layout">
      <fieldset class="ft-column form" :disabled="s.locked">
        <section class="ft-main panel">
          <div class="ft-split">
            <h2 class="ft-caption">
              <Boxes :size="18" />
              来源
            </h2>
            <div class="ft-tabs">
              <button
                v-for="(label, k) in sources"
                :key="k"
                :class="{ active: f.source === k }"
                :aria-pressed="f.source === k"
                @click="changeSource(k)"
              >
                {{ translateUI(label) }}
              </button>
            </div>
          </div>
          <p v-if="scanFailed" class="ft-warn">{{ scanFailed }}</p>
          <template v-if="text">
            <div class="ft-label">
              <span class="ft-split">
                <span>训练输出</span>
                <span class="ft-tight">
                  <button
                    v-if="scanDir"
                    class="ft-link"
                    @click="
                      () => {
                        scanDir = ''
                        refresh()
                      }
                    "
                  >
                    默认位置
                  </button>
                  <button class="ft-link" :title="scanRoot" @click="choose('scanDir')">
                    <FolderOpen :size="14" />
                    扫描目录
                  </button>
                </span>
              </span>
              <select
                aria-label="训练输出"
                :disabled="!groups.length"
                :value="selected ? f.checkpoint : ''"
                @change="onSelected(($event.target as HTMLSelectElement).value)"
              >
                <option value="">
                  {{
                    loading
                      ? '扫描中…'
                      : groups.length
                        ? '选择检查点，或在下方填写来源'
                        : '未找到检查点，可在下方填写来源'
                  }}
                </option>
                <optgroup
                  v-for="group in groups"
                  :key="group.checkpoints[0]?.path || group.name"
                  :label="group.name"
                >
                  <option v-for="c in group.checkpoints" :key="c.path" :value="c.path">
                    {{ c.display_name === group.name ? group.name : group.name + ' / ' + c.display_name
                    }}{{ c.loss != null ? '  ·  Loss ' + fmt(c.loss, 4) : '' }}
                  </option>
                </optgroup>
              </select>
            </div>
            <div class="ft-label">
              <span>模型、适配器或检查点</span>
              <div class="ft-row">
                <input
                  v-model.trim="f.checkpoint"
                  aria-label="模型来源"
                  placeholder="本地目录或 Hugging Face 模型 ID"
                  spellcheck="false"
                />
                <button class="secondary" @click="choose('checkpoint')">
                  <FolderOpen :size="15" />
                  选择
                </button>
              </div>
            </div>
            <div v-if="selected" class="ft-wrap">
              <span class="badge">{{ selected.peft_type || '完整模型' }}</span>
              <span v-if="selected.adapter_bytes" class="badge">{{ size(selected.adapter_bytes) }}</span>
              <span v-if="checkpoint?.loss != null" class="badge">Loss {{ fmt(checkpoint.loss, 5) }}</span>
              <span v-if="selected.lora_rank" class="badge">Rank {{ selected.lora_rank }}</span>
              <span v-if="selected.qat_scheme" class="badge">{{ selected.qat_scheme }}</span>
              <span v-if="selected.base_model" class="ft-note truncate" :title="selected.base_model">
                基础模型 · {{ shortName(selected.base_model) }}
              </span>
            </div>
            <div class="ft-split">
              <button class="secondary" :disabled="!f.checkpoint || inspecting" @click="inspect">
                <LoaderCircle v-if="inspecting" :size="15" class="ft-spin" />
                <ScanSearch v-else :size="15" />
                检查模型
              </button>
              <small v-if="analysis">
                权重大小 {{ analysis.fp16_bytes ? size(analysis.fp16_bytes) : '—' }} · 专家数
                {{ analysis.num_experts || '—' }} · Top K
                {{ analysis.top_k || '—' }}
              </small>
              <small v-else>检查本机权重或读取 Hub 模型配置</small>
            </div>
            <p v-if="probeMessage" class="ft-warn">{{ probeMessage }}</p>
            <p v-if="selected?.is_quantized || analysis?.mlx_4bit" class="ft-info">
              这个适配器使用 MLX 4 位基座训练。合并权重保留训练时的量化效果。转为 PEFT
              后，如果搭配原始精度基座，回答可能不同，请用同一批样本复验。
            </p>
            <details class="ft-detail">
              <summary>加载选项与代码检查</summary>
              <div class="ft-column">
                <div v-if="platform?.device_backend === 'cuda' || f.reap" class="ft-grid three">
                  <label class="ft-label">
                    最大序列长度
                    <input v-model.number="f.maxLength" type="number" min="128" max="32768" />
                  </label>
                  <label v-if="platform?.device_backend === 'cuda' && !f.reap" class="ft-label">
                    加载精度
                    <select v-model="f.precision">
                      <option value="auto">自动</option>
                      <option value="16">16 位</option>
                      <option value="4">4 位</option>
                    </select>
                  </label>
                  <label v-if="platform?.device_backend === 'cuda' && !f.reap" class="ft-label">
                    CPU 卸载
                    <select v-model="f.offload">
                      <option value="auto">自动</option>
                      <option value="off">关闭</option>
                      <option value="manual">指定层数</option>
                    </select>
                  </label>
                  <label
                    v-if="platform?.device_backend === 'cuda' && !f.reap && f.offload === 'manual'"
                    class="ft-label"
                  >
                    卸载层数
                    <input v-model.number="f.layers" type="number" min="0" max="1024" />
                  </label>
                </div>
                <label class="ft-label">
                  Hugging Face 令牌
                  <input
                    v-model.trim="f.hf"
                    type="password"
                    placeholder="可选，读取受限模型或上传时使用"
                    autocomplete="off"
                  />
                </label>
                <RemoteCode v-model="f.fingerprint" :name="f.checkpoint" :token="f.hf" />
              </div>
            </details>
          </template>
          <template v-else-if="f.source === 'diffusion'">
            <label class="ft-label">
              本地适配器
              <select v-if="catalog.length" v-model="f.loraId">
                <option value="">选择 LoRA</option>
                <option v-if="f.loraId && !adapter" :value="f.loraId">{{ f.loraId }}</option>
                <option v-for="a in catalog" :key="a.id" :value="a.id">
                  {{ a.display_name || a.id }} · {{ size(a.size_bytes) }}
                </option>
              </select>
              <input v-else v-model.trim="f.loraId" placeholder="输入本地 LoRA 目录中的适配器 ID" />
            </label>
            <div v-if="adapter" class="ft-row">
              <span class="badge">{{ adapter.format }}</span>
              <small>{{ adapter.families?.join(' · ') }}</small>
            </div>
            <p class="ft-note">复制本地适配器与配套元数据。无需加载模型或占用显存。</p>
            <button v-if="!catalog.length" class="secondary" @click="navigate('train', { mode: 'diffusion' })">
              训练图像或视频 LoRA
              <ArrowUpRight :size="15" />
            </button>
          </template>
          <template v-else>
            <p class="ft-info">
              将 Q4_0、Q4_1 或 Q4_K_M 量化的 GGUF 转换为 AMD Ryzen AI NPU 使用的 FastFlowLM 权重。
            </p>
            <p class="ft-warn" v-if="!platform?.q4nx_converter">
              请在启动前将 BQTRAIN_Q4NX_CONVERTER_DIR 指向 AMD 的 FLM_Q4NX_Converter 目录，并配置安装了转换依赖的
              Python。
            </p>
            <div class="ft-tabs stretch">
              <button :class="{ active: f.ggufFrom === 'local' }" @click="f.ggufFrom = 'local'">本地 GGUF</button>
              <button :class="{ active: f.ggufFrom === 'hub' }" @click="f.ggufFrom = 'hub'">Hugging Face</button>
            </div>
            <div v-if="f.ggufFrom === 'local'" class="ft-row">
              <input v-model.trim="f.ggufFile" placeholder="本地 .gguf 文件路径" aria-label="GGUF 文件" />
              <button class="secondary" @click="choose('ggufFile')">
                <FolderOpen :size="15" />
                选择
              </button>
            </div>
            <div v-else class="ft-grid">
              <label class="ft-label">
                GGUF 仓库
                <input v-model.trim="f.ggufRepo" placeholder="owner/model-GGUF" />
              </label>
              <label class="ft-label">
                文件名
                <input v-model.trim="f.ggufRepoFile" placeholder="model-Q4_K_M.gguf" />
              </label>
            </div>
            <div class="ft-label">
              <span>基础模型（配置与分词器）</span>
              <div class="ft-row">
                <input
                  v-model.trim="f.base"
                  aria-label="Q4NX 基础模型"
                  placeholder="本地目录或 Hugging Face 模型 ID"
                />
                <button class="secondary" @click="choose('base')">
                  <FolderOpen :size="15" />
                  选择
                </button>
              </div>
            </div>
            <label class="ft-label">
              Hugging Face 令牌
              <input v-model.trim="f.hf" type="password" placeholder="可选，用于受限仓库" autocomplete="off" />
            </label>
          </template>
        </section>
        <Formats v-if="text" :f="f" :platform="platform" :analysis="analysis" />
        <section class="ft-main panel">
          <h2 class="ft-caption">
            <HardDrive :size="17" />
            保存位置
          </h2>
          <div class="ft-row">
            <input
              v-model="f.directory"
              :placeholder="directory || '填写目录名或绝对路径'"
              aria-label="保存目录"
            />
            <button class="secondary" @click="choose('directory')">
              <FolderOpen :size="15" />
              选择
            </button>
          </div>
          <small>相对路径保存在 BQTrain 导出目录中。多种格式会分别写入子目录。</small>
          <template v-if="text && !decision">
            <label class="ft-check">
              <input v-model="f.push" type="checkbox" />
              <CloudUpload :size="16" />
              同步发布到 Hugging Face
            </label>
            <div v-if="f.push" class="ft-grid">
              <label class="ft-label">
                目标仓库
                <input v-model.trim="f.repo" placeholder="owner/repository" />
              </label>
              <label class="ft-label">
                访问令牌
                <input v-model.trim="f.hf" type="password" placeholder="需有写入权限" autocomplete="off" />
              </label>
              <label class="ft-label ft-wide">
                模型卡中的基础模型 ID
                <input v-model.trim="f.modelId" placeholder="可选，用于非 GGUF 模型" />
              </label>
              <label class="ft-check ft-wide">
                <input v-model="f.private" type="checkbox" />
                新建仓库设为私有
              </label>
              <p class="ft-note ft-wide">多种格式会自动追加仓库名后缀。发布到已有仓库时保留原有可见性。</p>
            </div>
          </template>
        </section>
      </fieldset>
      <aside class="ft-rail">
        <ComputePlan v-if="!s.busy" v-model="releaseModels" :model="source" />
        <section class="panel ft-column">
          <div class="ft-split">
            <h3>导出计划</h3>
            <span v-if="platform?.device_backend" class="badge">{{ platform.device_backend.toUpperCase() }}</span>
          </div>
          <dl class="ft-values">
            <dt>来源</dt>
            <dd class="truncate" :title="source">{{ source ? shortName(source) : '未选择' }}</dd>
            <dt>输出</dt>
            <dd>{{ items.length }} 组</dd>
          </dl>
          <div v-for="item in items" :key="item.key" class="item">
            <strong>{{ outputLabel(item.label) }}</strong>
            <small>{{ item.path || '等待选择来源' }}</small>
            <small v-if="item.repo" class="ft-ok">{{ item.repo }}</small>
          </div>
          <p v-if="s.unavailable || (s.failure && run?.error !== s.failure)" role="alert" class="ft-error">
            {{ s.unavailable || s.failure }}
          </p>
          <p v-if="error && !s.busy" class="ft-note">{{ translateUI(error) }}</p>
          <button class="primary ft-fill" :disabled="disabled" @click="s.start(f, releaseModels)">
            <LoaderCircle v-if="s.busy || s.asking" :size="16" class="ft-spin" />
            <Download v-else :size="16" />
            {{ s.busy ? '导出中…' : s.asking ? '正在准备…' : text && f.push ? '导出并发布' : '开始导出' }}
          </button>
          <button v-if="s.cancellable" class="danger secondary" :disabled="s.stopping" @click="s.cancel">
            <Square :size="14" />
            {{ s.stopping ? '正在停止…' : '停止导出' }}
          </button>
          <button
            v-if="s.status?.current_checkpoint && !s.busy"
            class="secondary"
            :disabled="s.cleaning"
            @click="s.cleanup"
          >
            释放导出内存
          </button>
        </section>
        <section v-if="run || s.busy" aria-live="polite" class="panel ft-column">
          <h3 class="ft-caption">
            <LoaderCircle v-if="s.busy" :size="17" class="ft-spin" />
            <CheckCircle2 v-else-if="run?.phase === 'success'" :size="17" />
            <CircleAlert v-else :size="17" />
            {{ translateUI(run ? phases[run.phase] : '正在导出') }}
          </h3>
          <template v-if="run">
            <div class="ft-split">
              <small class="truncate ft-rest" :title="run.summary?.model">
                {{ run.summary?.model || '最近一次导出' }}
              </small>
              <small>{{ run.steps_done }} / {{ run.steps_total }}</small>
            </div>
            <div class="ft-meter"><i :style="{ width: pct(run.steps_done, run.steps_total) + '%' }" /></div>
            <div v-for="(r, i) in results" :key="i" class="item">
              <div class="ft-row">
                <strong class="ft-rest">{{ outputLabel(r.label) }}</strong>
                <button v-if="r.file" class="icon" title="复制路径" @click="copy(r.file)">
                  <ClipboardCopy :size="14" />
                </button>
              </div>
              <small v-if="r.file">{{ r.file }}</small>
              <small v-if="r.extra">{{ r.extra }}</small>
            </div>
            <p v-if="run.error" class="ft-error">{{ translateUI(run.error) }}</p>
          </template>
          <details v-if="s.logs.length || s.logError" class="ft-detail">
            <summary>
              <Terminal :size="13" />
              导出日志
            </summary>
            <p v-if="s.logError" class="ft-warn">{{ s.logError }}</p>
            <pre class="ft-code logs" dir="ltr">{{ s.logs.join('\n') }}</pre>
            <button class="ft-link" @click="exportLogs">
              <Download :size="14" />
              保存日志
            </button>
          </details>
          <button v-if="run?.phase === 'success'" class="secondary" @click="navigate('models')">
            查看模型
            <ArrowUpRight :size="14" />
          </button>
        </section>
      </aside>
    </div>
  </div>
</template>
<style scoped>
.form {
  margin: 0;
  border: 0;
  padding: 0;
}
.form:disabled {
  opacity: 0.7;
}
.item {
  display: grid;
  gap: 4px;
  padding-top: 11px;
  border-top: 1px solid var(--border);
  min-width: 0;
  overflow-wrap: anywhere;
}
.item strong {
  font-size: 13px;
  line-height: 1.5;
}
.logs {
  font-size: 11px;
  max-height: 290px;
  line-height: 1.5;
}
.ft-rail {
  max-height: calc(100dvh - 90px);
  overflow: auto;
}
.ft-rail .ft-column {
  gap: 12px;
}
@container (max-width:900px) {
  .ft-rail {
    max-height: none;
    overflow: visible;
  }
  .ft-rail .panel:only-child {
    grid-column: 1/-1;
  }
}
</style>
