<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, defineAsyncComponent, nextTick, reactive, ref, shallowRef, watch } from 'vue'
import {
  ArrowLeft,
  ArrowRight,
  Check,
  ChevronRight,
  CircleAlert,
  FileJson,
  History,
  LoaderCircle,
  Play,
  RotateCcw,
  Waypoints,
} from 'lucide-vue-next'
import { alertError, api, confirmAction, engine, navigate, notify, route } from '../api'
import {
  applyFields,
  applyRoute,
  dataName,
  isRL,
  id,
  type MediaInfo,
  modes,
  newForm,
  objectives,
  shortName,
  type TrainForm,
} from './config'
import { fmt } from './metrics'
import { fromRecord, getDetail } from './records'
import { message, useTraining } from './session'
import { validate } from './validation'
import { trainingBackend, discreteDevice } from './resources'
import DevicePanel from './DevicePanel.vue'
import ModelStep from './ModelStep.vue'
import SourceSummary from './SourceSummary.vue'
import { user } from '../web'
import './training.css'
const DataStep = defineAsyncComponent(() => import('./DataStep.vue'))
const TuneStep = defineAsyncComponent(() => import('./TuneStep.vue'))
const RuntimeStep = defineAsyncComponent(() => import('./RuntimeStep.vue'))
const MediaStep = defineAsyncComponent(() => import('./MediaStep.vue'))
const Presets = defineAsyncComponent(() => import('./Presets.vue'))
const Monitor = defineAsyncComponent(() => import('./Monitor.vue'))

const names = ['基础模型', '训练数据', '训练参数', '运行设置']
import ComputePlan from './ComputePlan.vue'
const releaseModels = ref<{ id: string; pid: number }[]>([])
const s = reactive(useTraining())
const form = ref(newForm())
const p = computed(() => form.value.p)
const m = computed(() => form.value.media)
const media = computed(() => form.value.mode === 'diffusion')
const info = shallowRef<MediaInfo>()
const mediaError = ref('')
const host = ref<HTMLElement>()
const step = ref(0)
const presets = ref(false)
const attempted = ref(false)
const uploading = ref(false)
const generation = ref(0)
const restoring = ref(false)
let revision = 0
watch([form, releaseModels], () => revision++, { deep: true, flush: 'sync' })
const backend = computed(() => trainingBackend(form.value, s.device))
const issues = computed(() =>
  validate(form.value, backend.value, s.capability, s.features, info.value, !!user.value && !user.value.owner)
)
const modelName = computed(() => (media.value ? m.value.base_model : p.value.model_name))
const selectedData = computed(() => dataName(form.value))
const sampleRows = ref<number>()
watch(
  () => [
    form.value,
    form.value.source,
    p.value.hf_dataset,
    p.value.dataset_local_path,
    p.value.subset,
    p.value.train_split,
    p.value.dataset_streaming,
    p.value.local_datasets.join('\0'),
  ],
  () => {
    sampleRows.value = undefined
  },
  { flush: 'sync' }
)
const batch = computed(() =>
  media.value
    ? m.value.train_batch_size * m.value.gradient_accumulation_steps * m.value.num_gpus
    : p.value.batch_size * p.value.gradient_accumulation_steps
)
const worldSize = computed(() => {
  if (media.value || !['text', 'vision'].includes(form.value.mode) || isRL(form.value.objective)) return 1
  const pms = p.value
  const workers = discreteDevice(backend.value)
    ? pms.gpu_ids.length || s.capability?.gpus.length || 1
    : pms.cpu_processes
  if (['ddp', 'fsdp2', 'ep'].includes(pms.parallel_mode)) return workers
  if (pms.parallel_mode !== 'custom') return 1
  const modelRanks = pms.parallel_spec.split(/[,;]/).reduce((n, s) => {
    const [key, value] = s.split('=')
    return ['tp', 'cp', 'pp'].includes(
      key
        .trim()
        .toLowerCase()
        .replace(/_size$/, '')
    )
      ? n * (Number(value) || 1)
      : n
  }, 1)
  return Math.max(1, Math.floor(workers / modelRanks))
})
const length = computed(() =>
  form.value.bySteps
    ? fmt(media.value ? m.value.train_steps : p.value.max_steps) + translateUI(' 步')
    : fmt(media.value ? m.value.num_epochs : p.value.num_epochs) + translateUI(' 轮')
)
const restricted = computed(() => s.health?.chat_only && !s.health.hardware_detecting && !s.health.cpu_training)
const currentIssues = computed(() => issues.value.filter((i) => i.step === step.value))
const statusReady = computed(() => !!s.llm && !!s.media && !s.connection && !s.health?.hardware_detecting)
const showingMonitor = computed(
  () => !!s.showing && !(s.pending && !s.llm?.is_training_running && !s.media?.active)
)
let mediaVersion = 0
async function loadMedia() {
  const v = ++mediaVersion
  mediaError.value = ''
  try {
    const result = await api<MediaInfo>('/api/train/diffusion/info')
    if (v !== mediaVersion) return
    info.value = result
    const values = m.value
    const family = result.families.find(
      (c) => c.base_repos.includes(values.base_model) || c.default_base === values.base_model
    )
    if (!values.model_family && !values.base_model && s.device) {
      const selected =
        (['cpu', 'mlx'].includes(s.device) ? result.families.find((c) => c.name === 'sdxl') : undefined) ||
        result.families.find((c) => c.params) ||
        result.families[0]
      if (!selected) return
      applyFields(values, selected.defaults)
      values.model_family = selected.name
      values.base_model = selected.default_base
      values.base_precision = selected.recommended_precision || 'nf4'
      if (selected.name === 'sdxl' && ['cpu', 'mlx', 'xpu'].includes(s.device)) values.mixed_precision = 'no'
    } else if (family && !values.model_family) values.model_family = family.name
    if (!values.output_dir) values.output_dir = 'lora-' + id().slice(-8)
  } catch (e) {
    if (v === mediaVersion) mediaError.value = message(e)
  }
}
function scroll() {
  void nextTick(() => host.value?.closest('.pane')?.scrollTo({ top: 0, behavior: 'instant' }))
}
function move(n: number) {
  if (uploading.value && n !== step.value) {
    notify('请先完成或取消数据文件上传。', 'info')
    return
  }
  step.value = n
  scroll()
}
function replace(next: TrainForm) {
  generation.value++
  form.value = next
  attempted.value = false
  presets.value = false
  s.error = ''
  if (!s.active) s.showing = ''
  move(0)
}
async function reset() {
  if (
    await confirmAction(
      '将清空未保存的当前配置、临时令牌和恢复标识。已保存的预设与训练记录不受影响。',
      '重置训练配置？'
    )
  )
    replace(newForm())
}
function next() {
  attempted.value = true
  if (currentIssues.value.length) {
    notify(currentIssues.value[0].message, 'error')
    return
  }
  attempted.value = false
  move(step.value + 1)
}
async function submit() {
  if (uploading.value) {
    notify('请先完成或取消数据文件上传。', 'info')
    return
  }
  attempted.value = true
  if (issues.value.length) {
    move(issues.value[0].step)
    notify(issues.value[0].message, 'error')
    return
  }
  if (s.pending || s.active || restricted.value || !statusReady.value) return
  try {
    const snapshot = revision
    await s.start(form.value, releaseModels.value, () => snapshot === revision)
    if (s.showing || s.error) scroll()
  } catch (e) {
    alertError(e)
  }
}
watch(
  () => form.value.mode,
  (mode, old) => {
    const f = form.value
    if (old && mode !== 'text') {
      if (
        ['grpo', 'kto', 'dpo', 'orpo'].includes(f.objective) ||
        (['decision', 'embedding'].includes(mode) && f.objective === 'cpt')
      )
        f.objective = 'sft'
      f.p.dataset_streaming = false
      f.drafter.enabled = false
      if (mode === 'decision' && !f.decisionLayout && !f.resume) f.p.load_in_4bit = false
    }
    if (mode === 'diffusion') void loadMedia()
  },
  { immediate: true }
)
watch(
  () => engine.value?.base,
  (next, prior) => {
    if (!prior || next === prior) return
    const f = form.value
    f.hfToken = f.wandbToken = f.trustFingerprint = f.s3.access_key_id = f.s3.secret_access_key = ''
    f.resume = f.parent = f.datasetSnapshot = f.modelSnapshot = ''
    generation.value++
    mediaVersion++
    info.value = undefined
    if (next && media.value) void loadMedia()
  }
)
watch(
  () => s.device,
  (device) => {
    if (device && media.value && !m.value.base_model && !m.value.model_family) void loadMedia()
  }
)
watch(
  () => s.showing,
  (next, prev) => {
    if (next !== prev) scroll()
  }
)
watch(
  () => route.key,
  async (key) => {
    if (route.page !== 'train') return
    const params = route.params
    if (params.fresh && !s.active) {
      if (
        (!modelName.value && !selectedData.value) ||
        (await confirmAction('将清空未保存的训练配置。', '新建训练？'))
      )
        replace(newForm())
    } else if (params.run) {
      restoring.value = true
      const host = engine.value?.base
      const snapshot = revision
      try {
        const detail = await getDetail(params.run, params.mode === 'diffusion')
        if (route.key !== key || engine.value?.base !== host) return
        if (snapshot !== revision) throw new Error('训练草稿已变更，已保留你的最新编辑。请重新选择历史记录。')
        const resume = params.restore === 'resume'
        replace(fromRecord(detail, resume))
        if (media.value && !m.value.output_dir) m.value.output_dir = 'lora-' + id().slice(-8)
        notify(resume ? '已载入检查点参数，请确认后启动。' : '已复制训练参数，请核对数据与令牌。', 'info')
      } catch (e) {
        alertError(e)
      } finally {
        restoring.value = false
      }
    } else if (params.model || params.dataset || params.mode) {
      try {
        if ((params.model || params.dataset) && form.value.resume) replace(newForm())
        applyRoute(form.value, params)
        if (!s.active) s.showing = ''
        step.value = params.dataset && modelName.value ? 1 : 0
        attempted.value = false
      } catch (e) {
        alertError(e)
      }
    }
  },
  { immediate: true }
)
</script>

<template>
  <div ref="host" class="ft page">
    <header class="page-head">
      <div>
        <h1>{{ showingMonitor ? '训练监控' : form.resume ? '恢复训练' : '新建训练' }}</h1>
        <p v-if="!showingMonitor">选择基础模型和数据集，配置微调任务。</p>
      </div>
      <div class="ft-wrap">
        <template v-if="!showingMonitor">
          <button class="icon" title="重置配置" :disabled="s.active" @click="reset">
            <RotateCcw :size="16" />
          </button>
          <button class="secondary" :disabled="s.active" @click="presets = !presets">
            <FileJson :size="15" />
            训练预设
          </button>
          <button v-if="s.lastKind" class="secondary" @click="s.showing = s.lastKind">最近任务</button>
        </template>
        <button
          class="secondary"
          @click="navigate('runs', s.job ? { run: s.job, mode: s.monitorMedia ? 'diffusion' : 'text' } : {})"
        >
          <History :size="15" />
          训练记录
        </button>
      </div>
    </header>
    <div v-if="s.connection" class="ft-warn banner ft-split">
      <span>状态同步失败 · {{ s.connection }}</span>
      <button @click="s.refresh">重试</button>
    </div>
    <Monitor v-if="showingMonitor" :s="s" />
    <section v-else-if="s.pending || restoring" class="ft-empty panel">
      <LoaderCircle class="ft-spin" :size="28" />
      <h2>{{ restoring ? '载入历史配置' : '正在准备训练' }}</h2>
      <p v-if="s.pending">正在验证资源、模型与数据集。任务创建后会自动进入监控。</p>
      <button v-if="s.pendingID" class="secondary" @click="s.stop(false)">取消启动</button>
    </section>
    <template v-else>
      <Presets v-if="presets" :form="form" @apply="replace" @close="presets = false" />
      <div v-if="restricted" class="ft-warn banner">
        <strong>当前服务没有可用的训练环境</strong>
        <p>
          {{
            translateUI(s.health?.chat_only_hint || s.health?.chat_only_detail || s.health?.chat_only_reason || '')
          }}
        </p>
        <button class="ft-link" @click="navigate('runtime')">查看运行环境</button>
        <button class="ft-link" @click="s.detect(true)">重新检测</button>
      </div>
      <div v-if="form.resume" class="ft-info banner">
        <strong>从检查点恢复</strong>
        <p class="ft-note">{{ form.resume }}</p>
        <span>保留原始资源和适配器配置。恢复时总步数包含已完成步数，请重新输入需要的访问令牌。</span>
      </div>
      <div v-if="s.error" class="ft-error banner" role="alert">{{ s.error }}</div>
      <div class="ft-layout">
        <main class="ft-column">
          <nav class="steps" aria-label="训练配置步骤">
            <button
              v-for="(label, index) in names"
              :key="label"
              :class="{ current: step === index, done: step > index && !issues.some((i) => i.step === index) }"
              :aria-current="step === index ? 'step' : undefined"
              @click="move(index)"
            >
              <span>
                <Check v-if="step > index && !issues.some((i) => i.step === index)" :size="13" />
                <template v-else>{{ index + 1 }}</template>
              </span>
              {{ translateUI(label) }}
            </button>
          </nav>
          <div v-if="attempted && currentIssues.length" class="ft-warn">
            <p v-for="item in currentIssues" :key="item.message" class="ft-caption">
              <CircleAlert :size="15" />
              {{ item.message }}
            </p>
          </div>
          <template v-if="media">
            <div v-if="mediaError" class="ft-error">
              {{ mediaError }}
              <button class="ft-link" @click="loadMedia">重试</button>
            </div>
            <MediaStep
              :gpu-count="s.capability?.gpus.length"
              :key="generation"
              :form="form"
              :step="step"
              :device="s.device"
              :info="info"
              @reload="loadMedia"
            />
          </template>
          <template v-else>
            <KeepAlive :key="generation">
              <ModelStep
                v-if="step === 0"
                :form="form"
                :host="s.device"
                :cards="s.capability?.gpus"
                :device="form.mode === 'decision' ? s.device : backend"
              />
              <DataStep
                v-else-if="step === 1"
                :form="form"
                @rows="sampleRows = $event"
                @uploading="uploading = $event"
              />
              <TuneStep
                v-else-if="step === 2"
                :form="form"
                :device="backend"
                :rows="sampleRows"
                :parallel="worldSize"
                @inspect="move(1)"
              />
              <RuntimeStep
                v-else
                :form="form"
                :device="backend"
                :capability="s.capability"
                :features="s.features"
              />
            </KeepAlive>
          </template>
          <div class="ft-split bottom">
            <button v-if="step" @click="move(step - 1)">
              <ArrowLeft :size="15" />
              上一步
            </button>
            <span v-else />
            <button v-if="step < 3" class="secondary" :disabled="uploading" @click="next">
              下一步
              <ChevronRight :size="15" />
            </button>
            <button
              v-else
              class="primary"
              :disabled="uploading || !statusReady || restricted || s.active"
              @click="submit"
            >
              <Play :size="15" />
              {{ form.resume ? '恢复训练' : '开始训练' }}
            </button>
          </div>
        </main>
        <aside class="ft-rail">
          <section class="panel ft-column">
            <div class="ft-split">
              <h3 class="ft-caption">
                <Waypoints :size="16" />
                训练概览
              </h3>
              <span class="badge">{{ media ? 'LoRA' : objectives[form.objective] }}</span>
            </div>
            <dl class="ft-values">
              <dt>类型</dt>
              <dd>{{ translateUI(modes[form.mode]) }}</dd>
              <dt>模型</dt>
              <dd :class="{ 'ft-neutral': !modelName }" :title="modelName">
                {{ modelName ? shortName(modelName) : '待选择' }}
              </dd>
              <dt>数据集</dt>
              <dd :class="{ 'ft-neutral': !selectedData }" :title="selectedData">
                {{ selectedData ? shortName(selectedData).replace(/^[0-9a-f]{32}_/i, '') : '待选择' }}
              </dd>
            </dl>
            <hr class="ft-line" />
            <dl class="ft-values">
              <dt>计算后端</dt>
              <dd>{{ backend.toUpperCase() || '检测中' }}</dd>
              <dt>训练长度</dt>
              <dd>{{ length }}</dd>
              <dt>学习率</dt>
              <dd>{{ media ? m.learning_rate : p.learning_rate }}</dd>
              <dt>每步样本数</dt>
              <dd>{{ fmt(batch * worldSize) }}</dd>
              <template v-if="worldSize > 1">
                <dt>数据并行</dt>
                <dd>{{ worldSize }} 进程 × {{ fmt(batch) }}</dd>
              </template>
              <template v-if="!media">
                <dt>序列长度</dt>
                <dd>{{ fmt(p.max_seq_length) }}</dd>
              </template>
            </dl>
            <SourceSummary v-if="!media" :form="form" :issues="issues.length" :backend="backend" />
            <button v-if="step < 3" class="primary ft-fill" :disabled="uploading" @click="next">
              {{ translateUI(names[step + 1]) }}
              <ArrowRight :size="15" />
            </button>
            <button
              v-else
              class="primary ft-fill"
              :disabled="uploading || !statusReady || restricted || s.active"
              @click="submit"
            >
              <Play :size="15" />
              {{ form.resume ? '恢复训练' : '开始训练' }}
            </button>
            <button
              v-if="step < 3"
              class="ft-link"
              :disabled="uploading || !statusReady || restricted || s.active"
              @click="submit"
            >
              <Play :size="13" />
              {{ form.resume ? '按当前配置恢复' : '按当前配置启动' }}
            </button>
            <p v-if="s.health?.hardware_detecting" class="ft-note">正在检测可用训练环境…</p>
          </section>
          <ComputePlan v-model="releaseModels" :model="modelName" />
          <DevicePanel
            :hardware="s.hardware"
            :device="s.device"
            :name="s.summary?.gpu?.gpu_name"
            :free="s.summary?.gpu?.vram_free_gb"
          />
        </aside>
      </div>
    </template>
  </div>
</template>
<style scoped>
.banner {
  margin-bottom: 15px;
}
.steps {
  display: flex;
  gap: 6px;
  align-items: center;
  border-bottom: 1px solid var(--border);
}
.steps button {
  color: var(--muted);
  font-weight: 500;
  flex: 1;
  padding: 10px 4px 12px;
  border-radius: 0;
  border-bottom: 2px solid transparent;
  margin-bottom: -1px;
}
.steps button span {
  display: grid;
  place-items: center;
  width: 20px;
  height: 20px;
  border-radius: 50%;
  background: var(--soft);
  color: var(--muted);
  font-size: 11px;
  font-weight: 620;
}
.steps .current {
  color: var(--accent);
  border-bottom-color: var(--accent);
}
.steps .current span {
  color: var(--surface);
  background: var(--accent);
}
.steps .done span {
  background: var(--tint);
  color: var(--accent);
}
.bottom {
  padding-top: 2px;
}
.ft-values dd {
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}
@container (max-width:900px) {
  .ft-layout {
    display: flex;
    flex-direction: column;
    align-items: stretch;
  }
  .bottom button:last-child {
    background: var(--accent);
    color: var(--surface);
  }
}
</style>
