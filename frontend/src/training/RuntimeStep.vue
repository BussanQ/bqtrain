<script setup lang="ts">
import { diagnostic } from '../words'
import { label as translateUI } from '../words'
import { computed, ref, watch } from 'vue'
import { BarChart3, Cpu, HardDrive, LoaderCircle, Workflow } from 'lucide-vue-next'
import { api, confirmAction } from '../api'
import { type Capability, quantEnabled, headers, isRL, type Plan, type TrainForm, trainPayload } from './config'
import {
  type DeviceFeatures,
  asyncUnavailable,
  deviceProblems,
  discreteDevice,
  ggufModel,
  modes,
  resetDeviceChoices,
} from './resources'
import { fmt, pct } from './metrics'
import { enc, message } from './session'
import Numbers from './Numbers.vue'

const props = defineProps<{
  form: TrainForm
  device: string
  capability?: Capability
  features?: DeviceFeatures
}>()
const f = computed(() => props.form)
const p = computed(() => f.value.p)
const full = computed(() => f.value.objective === 'full')
const rl = computed(() => isRL(f.value.objective))
const discrete = computed(() => discreteDevice(props.device))
const quant = computed(() => discrete.value && quantEnabled(f.value) && !ggufModel(f.value))
const issues = computed(() => deviceProblems(f.value, props.device, props.capability, props.features))
const support = computed(() => props.features?.lora_precision_support)
const perGpu = computed(() => p.value.offload_vram_gb_per_device.some((v) => v != null))
const int8 = computed(() => props.device === 'cuda' && props.features?.int8_full_finetuning !== false)
const singleOnly = computed(() => rl.value || !['text', 'vision'].includes(f.value.mode))
const single = computed(() => singleOnly.value || p.value.parallel_mode === 'single')
const variants = ['default', 'fp8', 'fp8_block', 'fp8_lora']
const schemes = ['int4', 'int8', 'int8-int4', 'fp8-int4', 'fp8-fp8', 'nvfp4', 'mxfp8', 'cactus']
async function reset() {
  if (
    await confirmAction(
      '将恢复自动选择的显卡、并行策略和精度，关闭设备不兼容的加速设置并清除显存预算。',
      '恢复设备默认设置？'
    )
  )
    resetDeviceChoices(f.value, props.device)
}
function toggleGpu(index: number) {
  const ids = p.value.gpu_ids
  p.value.gpu_ids = ids.includes(index) ? ids.filter((i) => i !== index) : single.value ? [index] : [...ids, index]
}
const layouts = computed(
  () => props.capability?.modes || ['auto', 'single'].map((mode) => ({ mode, available: true, reason: '' }))
)
const plan = ref<Plan>()
const probing = ref(false)
const error = ref('')
const drafterCapability = ref<{
  supported: boolean
  reason?: string
  strategy?: string
  has_native_mtp?: boolean
  dspark?: boolean
  eagle3?: boolean
}>()
const drafterReading = ref(false)
let version = 0
watch(
  () => props.form,
  () => {
    version++
    plan.value = undefined
    probing.value = false
    error.value = ''
    drafterReading.value = false
  },
  { deep: true }
)
watch(
  () => p.value.model_name,
  () => {
    drafterCapability.value = undefined
  }
)
const offload = computed({
  get: () =>
    p.value.offload_layers == null
      ? 'default'
      : p.value.offload_layers === 'auto'
        ? 'auto'
        : p.value.offload_layers === 0
          ? 'off'
          : 'count',
  set: (mode: string) => {
    p.value.offload_layers = mode === 'default' ? null : mode === 'auto' ? 'auto' : mode === 'off' ? 0 : 1
  },
})
async function probe() {
  const v = version
  probing.value = true
  error.value = ''
  try {
    const payload = trainPayload(f.value)
    if (f.value.resume && f.value.modelSnapshot) payload.model_local_path = f.value.modelSnapshot
    const fields = [
      'model_name',
      'model_format',
      'model_local_path',
      'gguf_variant',
      'training_type',
      'training_backend',
      'rl_method',
      'load_in_4bit',
      'batch_size',
      'max_seq_length',
      'lora_r',
      'target_modules',
      'gradient_checkpointing',
      'optim',
      'gpu_ids',
      'parallel_mode',
      'cpu_processes',
      'parallel_spec',
      'fsdp2_row_sharded_embedding',
      'offload_layers',
      'packing',
      'is_dataset_image',
      'is_dataset_audio',
      'is_embedding',
      'is_decision',
      'decision_head',
      'drafter',
    ]
    const data = Object.fromEntries(fields.map((k) => [k, payload[k]]))
    const r = await api<Plan>('/api/train/parallel/plan', data, 'POST', headers(f.value.hfToken))
    if (v === version) plan.value = r
  } catch (e) {
    if (v === version) error.value = message(e)
  } finally {
    if (v === version) probing.value = false
  }
}
async function checkDrafter() {
  const v = version
  drafterReading.value = true
  error.value = ''
  try {
    const r = await api(
      '/api/train/drafter-capability?model_name=' +
        enc(p.value.model_name) +
        (p.value.model_local_path ? '&local_path=' + enc(p.value.model_local_path) : ''),
      undefined,
      'GET',
      headers(f.value.hfToken)
    )
    if (v === version) drafterCapability.value = r
  } catch (e) {
    if (v === version) error.value = message(e)
  } finally {
    if (v === version) drafterReading.value = false
  }
}
function setBudget(index: number, event: Event) {
  const value = (event.target as HTMLInputElement).value
  p.value.offload_vram_gb_per_device[index] = value ? Number(value) : null
}
function precision() {
  if (p.value.qat_scheme || (!full.value && p.value.lora_base_precision !== 'default'))
    p.value.load_in_4bit = false
}
</script>
<template>
  <section class="panel ft-main">
    <div class="ft-split">
      <h2 class="ft-caption">
        <Cpu :size="18" />
        设备与显存
      </h2>
      <button class="secondary" :disabled="!p.model_name || probing" @click="probe">
        <LoaderCircle v-if="probing" class="ft-spin" :size="15" />
        {{ probing ? '检查中…' : '检查分配' }}
      </button>
    </div>
    <div v-if="issues.length || (f.drafter.enabled && !discrete && capability?.device !== 'mlx')" class="ft-warn">
      <p v-for="issue in issues" :key="issue">{{ diagnostic(issue) }}</p>
      <button class="ft-link" @click="reset">恢复设备默认设置</button>
    </div>
    <div class="ft-grid">
      <label class="ft-label">
        并行策略
        <select v-if="singleOnly" disabled>
          <option>单设备</option>
        </select>
        <select v-else v-model="p.parallel_mode">
          <option v-for="m in layouts" :key="m.mode" :title="m.reason" :value="m.mode" :disabled="!m.available">
            {{ translateUI(modes[m.mode] || m.mode) }}
          </option>
        </select>
      </label>
      <label v-if="!singleOnly && p.parallel_mode === 'ddp' && !discrete" class="ft-label">
        CPU 进程数
        <input v-model.number="p.cpu_processes" type="number" min="2" :max="capability?.max_cpu_processes || 8" />
      </label>
      <p v-if="!singleOnly && p.parallel_mode === 'ddp'" class="ft-note ft-wide">
        {{
          discrete
            ? '每张选定显卡运行一个 ' + (capability?.distributed_backend || '分布式') + ' 进程。'
            : '使用 PyTorch 和 Gloo 在 CPU 上同步梯度。'
        }}每个进程都会加载完整模型，总批次随进程数增加。
      </p>
      <label class="ft-label">
        梯度检查点
        <select v-model="p.gradient_checkpointing">
          <option value="unsloth">{{ discrete ? 'Unsloth' : '启用' }}</option>
          <option value="true">标准</option>
          <option value="none">关闭</option>
        </select>
      </label>
      <label v-if="p.parallel_mode === 'custom' && !rl" class="ft-label ft-wide">
        自定义布局
        <input v-model.trim="p.parallel_spec" maxlength="200" placeholder="dp=2,tp=2" />
      </label>
      <label v-if="!rl && ['fsdp2', 'custom'].includes(p.parallel_mode)" class="ft-check ft-wide">
        <input v-model="p.fsdp2_row_sharded_embedding" type="checkbox" />
        FSDP2 按行分片输入嵌入
      </label>
    </div>
    <p v-if="discrete && capability?.multi_process_reason" class="ft-note">
      {{ capability.multi_process_reason }}
    </p>
    <div v-if="capability?.gpus.length" class="ft-column">
      <div class="ft-split">
        <h3>指定显卡</h3>
        <button class="ft-link" @click="p.gpu_ids = []">恢复自动分配</button>
      </div>
      <div v-for="gpu in capability.gpus" :key="gpu.index" class="gpu">
        <div class="ft-split">
          <label class="ft-check">
            <input :checked="p.gpu_ids.includes(gpu.index)" type="checkbox" @change="toggleGpu(gpu.index)" />
            GPU {{ gpu.index }} · {{ gpu.name }}
          </label>
          <span class="ft-note">{{ fmt(gpu.free_gb, 1) }} / {{ fmt(gpu.total_gb, 1) }} GiB 可用</span>
          <input
            v-if="!rl && p.offload_layers === 'auto'"
            class="budget"
            :aria-label="'GPU ' + gpu.index + ' 显存上限'"
            :value="p.offload_vram_gb_per_device[gpu.index]"
            type="number"
            min="0.01"
            max="4096"
            step="any"
            placeholder="显存上限 GiB"
            @input="setBudget(gpu.index, $event)"
          />
        </div>
        <div v-if="gpu.total_gb" class="ft-meter">
          <i :style="{ width: pct(gpu.total_gb - gpu.free_gb, gpu.total_gb) + '%' }" />
        </div>
      </div>
      <p class="ft-note">
        {{
          p.gpu_ids.length
            ? '分配顺序 · GPU ' + p.gpu_ids.join(' → GPU ')
            : !['auto', 'single'].includes(p.parallel_mode) && !singleOnly
              ? '将使用所有可见显卡。'
              : '默认使用第一张可见显卡。'
        }}
      </p>
    </div>
    <div v-if="plan" class="ft-column ft-info">
      <div class="ft-split">
        <strong>{{ translateUI(modes[plan.mode] || plan.mode) }} · {{ plan.world_size }} 进程</strong>
        <span>
          {{
            plan.estimate?.required_gb
              ? '预计 ' + fmt(plan.estimate.required_gb, 1) + ' GiB'
              : plan.backend?.toUpperCase()
          }}
        </span>
      </div>
      <div class="ft-wrap">
        <span v-if="plan.is_moe" class="badge">MoE</span>
        <span v-if="plan.distributed_backend" class="badge">{{ plan.distributed_backend }}</span>
        <span v-if="plan.gpu_ids?.length" class="badge">GPU {{ plan.gpu_ids.join('、') }}</span>
        <span v-if="plan.spec" class="ft-code">{{ plan.spec }}</span>
      </div>
      <p v-if="plan.error?.message" class="ft-error">{{ diagnostic(plan.error.message) }}</p>
      <p class="ft-note">{{ plan.reason }}</p>
      <p v-for="text in plan.warnings" :key="text" class="ft-warn">{{ diagnostic(text) }}</p>
      <p v-for="text in plan.notes" :key="text" class="ft-note">{{ text }}</p>
      <dl v-if="discrete && plan.estimate?.per_gpu_gb" class="ft-values">
        <template v-for="(gb, k) in plan.estimate.per_gpu_gb" :key="k">
          <dt>{{ translateUI(modes[k] || k) }}</dt>
          <dd>{{ gb == null ? '启动时估算' : fmt(gb, 1) + ' GiB / GPU' }}</dd>
        </template>
      </dl>
      <details v-if="discrete && plan.modes?.length">
        <summary>此模型的并行选项</summary>
        <div v-for="m in plan.modes" :key="m.mode" class="ft-split mode">
          <span>{{ translateUI(modes[m.mode] || m.mode) }}</span>
          <small v-if="!m.available" :title="m.reason">{{ m.reason || '不可用' }}</small>
          <button
            v-else
            class="ft-link"
            :disabled="rl || m.mode === p.parallel_mode"
            @click="p.parallel_mode = m.mode"
          >
            {{ m.mode === p.parallel_mode ? '已选择' : '选择' }}
          </button>
        </div>
      </details>
    </div>
    <p v-if="error" class="ft-error">{{ error }}</p>
    <details v-if="discrete" class="ft-detail">
      <summary>内存卸载与性能分析</summary>
      <div class="ft-grid">
        <template v-if="!rl">
          <label class="ft-label">
            卸载层数
            <select v-model="offload">
              <option value="default">后端默认</option>
              <option value="auto">自动</option>
              <option value="off">关闭</option>
              <option value="count">固定层数</option>
            </select>
          </label>
          <Numbers v-if="offload === 'count'" :target="p" :fields="[['offload_layers', '层数', 1, 1024]]" />
          <label v-if="offload === 'auto' || offload === 'count'" class="ft-label">
            预取深度
            <select v-model="p.prefetch_depth">
              <option value="auto">自动</option>
              <option v-for="n in 8" :key="n" :value="n">{{ n }}</option>
            </select>
          </label>
          <Numbers
            v-if="offload === 'auto' && !perGpu"
            :target="p"
            :fields="[['offload_vram_gb', '显存上限（GiB）', 0.01, 4096, 'any']]"
          />
          <p v-if="offload === 'auto' && perGpu" class="ft-note">
            已使用各卡显存预算。
            <button class="ft-link" @click="p.offload_vram_gb_per_device = []">恢复统一上限</button>
          </p>
          <label v-if="offload === 'auto'" class="ft-check ft-wide">
            <input v-model="p.offload_expert_lora_lower_rank" type="checkbox" />
            内存不足时降低专家层 LoRA 的秩
          </label>
        </template>
        <label v-if="ggufModel(f)" class="ft-label">
          GGUF 基座 INT8
          <select v-model="p.gguf_int8_base">
            <option value="auto">自动</option>
            <option
              value="on"
              :disabled="support?.gguf_int8_base?.supported === false"
              :title="support?.gguf_int8_base?.reason"
            >
              启用
            </option>
            <option value="off">关闭</option>
          </select>
        </label>
        <label class="ft-label">
          CUDA 图
          <select v-model="p.block_cuda_graphs">
            <option value="auto">自动</option>
            <option
              value="on"
              :disabled="support?.gguf_int8_base?.supported === false"
              :title="support?.gguf_int8_base?.reason"
            >
              启用
            </option>
            <option value="off">关闭</option>
          </select>
        </label>
        <label class="ft-check">
          <input v-model="p.offload_optimizer_state" type="checkbox" />
          卸载优化器状态
        </label>
        <label class="ft-check">
          <input v-model="p.nvtx_ranges" type="checkbox" />
          NVTX 性能标记
        </label>
        <label class="ft-check ft-wide">
          <input v-model="p.fp8_experts_keep_sm80" type="checkbox" />
          在 SM80 上保留 FP8 专家权重
        </label>
      </div>
    </details>
    <details v-if="quant" class="ft-detail">
      <summary>低精度与量化感知训练</summary>
      <div class="ft-grid">
        <label v-if="full" class="ft-label">
          全量微调精度
          <select v-model="p.full_finetuning_precision" :disabled="!!p.qat_scheme">
            <option value="default">默认</option>
            <option value="int8" :disabled="!int8">INT8{{ int8 ? '' : ' · 当前设备不可用' }}</option>
          </select>
        </label>
        <label v-else class="ft-label">
          LoRA 基座精度
          <select v-model="p.lora_base_precision" :disabled="!!p.qat_scheme" @change="precision">
            <option
              v-for="v in variants"
              :key="v"
              :title="support?.[v]?.reason"
              :disabled="support?.[v]?.supported === false"
            >
              {{ v }}
            </option>
          </select>
        </label>
        <label class="ft-label">
          量化感知训练（QAT）
          <select
            v-model="p.qat_scheme"
            :disabled="full ? p.full_finetuning_precision !== 'default' : p.lora_base_precision !== 'default'"
            @change="precision"
          >
            <option value="">关闭</option>
            <option v-for="v in schemes" :key="v">{{ v }}</option>
          </select>
        </label>
        <p v-if="support?.fp8_lora?.supported === false && !full" class="ft-wide ft-note">
          FP8 LoRA · {{ support.fp8_lora.reason }}
        </p>
        <Numbers v-if="p.qat_scheme && !full" :target="p" :fields="[['qat_distill', '自蒸馏系数', 0, 1, 'any']]" />
      </div>
    </details>
  </section>
  <section class="panel ft-main">
    <h2 class="ft-caption">
      <HardDrive :size="18" />
      检查点
    </h2>
    <div class="ft-grid">
      <Numbers
        :target="p"
        :fields="[
          ['save_steps', '保存间隔（步）', 0, 1000000],
          ['save_total_limit', '最多保留数量', 0, 100],
        ]"
      />
    </div>
    <p class="ft-note">间隔为 0 时关闭定期保存。保留数量为 0 时保留所有检查点。</p>
    <label v-if="discrete" class="ft-check">
      <input
        v-model="p.async_checkpoint"
        type="checkbox"
        :disabled="!p.async_checkpoint && (!p.save_steps || asyncUnavailable(p.parallel_mode))"
      />
      异步写入定期检查点
    </label>
  </section>
  <section
    v-if="(discrete || capability?.device === 'mlx') && f.mode === 'text' && !rl && f.objective !== 'cpt'"
    class="panel ft-main"
  >
    <div class="ft-split">
      <h2 class="ft-caption">
        <Workflow :size="18" />
        推测解码草稿模型
      </h2>
      <label class="ft-check">
        <input v-model="f.drafter.enabled" type="checkbox" />
        微调后训练
      </label>
    </div>
    <template v-if="f.drafter.enabled">
      <p class="ft-note">
        主模型保存后，Go 会单独启动草稿训练。需要支持相应策略的 unsloth_zoo。{{
          capability?.device === 'mlx' ? '本机使用 CPU 训练草稿，需要为完整目标模型预留内存和临时磁盘空间。' : ''
        }}
      </p>
      <div class="ft-grid">
        <label class="ft-label">
          策略
          <select v-model="f.drafter.strategy">
            <option value="auto">自动</option>
            <option value="mtp" :disabled="drafterCapability?.has_native_mtp === false">MTP</option>
            <option value="eagle3" :disabled="drafterCapability?.eagle3 === false">EAGLE-3</option>
            <option value="dspark" :disabled="drafterCapability?.dspark === false">DSpark</option>
          </select>
        </label>
        <label class="ft-label">
          数据来源
          <select v-model="f.drafter.data_source">
            <option value="dataset">训练数据集</option>
            <option value="regenerate">重新生成</option>
          </select>
        </label>
        <Numbers
          :target="f.drafter"
          :fields="[
            ['max_examples', '样本上限', 1, 100000],
            ['epochs', '轮次', 0.1, 20, 'any'],
            ['learning_rate', '学习率', 1e-12, 1, 'any'],
            ['draft_steps', '草稿步数', 1, 8],
          ]"
        />
      </div>
      <div class="ft-split">
        <p v-if="drafterCapability" class="ft-note">
          {{ drafterCapability.reason || drafterCapability.strategy }}
        </p>
        <button class="secondary" :disabled="!p.model_name || drafterReading" @click="checkDrafter">
          {{ drafterReading ? '检查中…' : '检查支持情况' }}
        </button>
      </div>
    </template>
  </section>
  <section class="panel ft-main">
    <h2 class="ft-caption">
      <BarChart3 :size="18" />
      实验跟踪
    </h2>
    <div class="ft-wrap">
      <label class="ft-check">
        <input v-model="p.enable_tensorboard" type="checkbox" />
        TensorBoard
      </label>
      <label class="ft-check">
        <input v-model="p.enable_wandb" type="checkbox" />
        Weights &amp; Biases
      </label>
    </div>
    <label v-if="p.enable_tensorboard" class="ft-label">
      TensorBoard 日志目录
      <input v-model.trim="p.tensorboard_dir" placeholder="runs" />
    </label>
    <template v-if="p.enable_wandb">
      <label class="ft-label">
        W&amp;B 项目
        <input v-model.trim="p.wandb_project" placeholder="llm-finetuning" />
      </label>
      <label class="ft-label">
        W&amp;B 令牌
        <input v-model.trim="f.wandbToken" type="password" autocomplete="off" placeholder="仅用于本次会话" />
      </label>
      <p class="ft-warn">启动后会将训练指标发送至 W&amp;B。仅在允许外部记录时启用。</p>
    </template>
  </section>
</template>
<style scoped>
.gpu {
  display: grid;
  gap: 7px;
}
.gpu .ft-meter {
  height: 4px;
}
.gpu .budget {
  max-width: 165px;
}
.mode {
  padding: 5px 0;
  border-bottom: 1px solid var(--border);
}
.mode small {
  max-width: 68%;
  text-align: right;
}
.ft-info details summary {
  cursor: pointer;
}
</style>
