<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref } from 'vue'
import { Check, FolderOpen, PackageOpen } from 'lucide-vue-next'
import { alertError, api, pick } from '../api'
import {
  calibrating,
  canNpu,
  canReap,
  compressionMethods,
  formats,
  ggufTypes,
  needsMatrix,
  type Analysis,
  type ExportForm,
  type Method,
  type Platform,
  type Probe,
} from './exporting'
const props = defineProps<{ f: ExportForm; platform?: Platform; analysis?: Analysis }>()
const more = ref(false)
const probing = ref(false)
const compression = ref<Probe>()
const methods = computed<Method[]>(() => {
  if (decision.value) return ['fp16']
  const available: Method[] = cuda.value ? ['fp16', 'fp4'] : ['fp16']
  return available.concat(
    compressionMethods.filter((m) => compression.value?.methods?.includes(m) || props.f.methods.includes(m))
  )
})
async function inspectCompression() {
  probing.value = true
  try {
    const data = await api<Probe>('/api/export/llm-compressor-probe')
    compression.value = data
    props.f.methods = props.f.methods.filter((m) => !compressionMethods.includes(m) || data.methods?.includes(m))
  } catch (err) {
    alertError(err)
  } finally {
    probing.value = false
  }
}
const cuda = computed(() => props.platform?.device_backend === 'cuda')
const quants = computed(() => ggufTypes.filter((q, i) => more.value || i < 6 || props.f.quants.includes(q)))
const decision = computed(() => props.analysis?.decision)
const mlx = computed(() => props.platform?.device_backend === 'mlx')
const adapterOnly = computed(
  () => props.platform?.export_supported === false && props.platform?.adapter_export_supported
)
function toggle(key: 'gguf' | 'merged' | 'adapter') {
  const f = props.f
  if (f.original) {
    f.original = false
    f.gguf = f.adapter = f.merged = false
  }
  f[key] = !f[key]
}
function toggleOption<T extends string>(array: T[], option: T) {
  const pos = array.indexOf(option)
  if (pos === -1) array.push(option)
  else array.splice(pos, 1)
}
async function matrix() {
  try {
    const path = await pick('file', '选择 GGUF 重要性矩阵')
    if (path) props.f.imatrixPath = path
  } catch (e) {
    alertError(e)
  }
}
async function calibration(quantize = false) {
  try {
    const path = await pick('dataset', '选择校准数据')
    if (path) props.f[quantize ? 'calibrationFile' : 'dataset'] = path
  } catch (e) {
    alertError(e)
  }
}
</script>
<template>
  <section class="ft-main panel formats">
    <div class="ft-split">
      <h2 class="ft-caption">
        <PackageOpen :size="17" />
        导出格式
      </h2>
      <span v-if="decision" class="badge">决策模型 · {{ decision.layout }}</span>
      <span v-else-if="!f.original" class="ft-note">可多选，按顺序导出</span>
    </div>
    <p v-if="decision" class="ft-info">
      导出时会保留决策头。{{ decision.adapter ? '可选择原生适配器或合并权重。' : '请选择合并权重。' }}
    </p>
    <label v-if="!decision && !adapterOnly" class="ft-check">
      <input v-model="f.original" type="checkbox" />
      导出完整模型（不合并适配器）
    </label>
    <template v-if="!f.original">
      <div class="ft-choice">
        <button
          v-if="!decision || decision.adapter"
          :class="{ selected: f.adapter }"
          :aria-pressed="f.adapter"
          @click="toggle('adapter')"
        >
          <strong>
            LoRA
            <Check v-if="f.adapter" :size="15" />
          </strong>
          <small>仅保存适配器权重</small>
        </button>
        <button
          :disabled="adapterOnly"
          :class="{ selected: f.merged }"
          :aria-pressed="f.merged"
          @click="toggle('merged')"
        >
          <strong>
            合并模型
            <Check v-if="f.merged" :size="15" />
          </strong>
          <small>合并权重并选择精度</small>
        </button>
        <button
          v-if="!decision"
          :disabled="adapterOnly"
          :class="{ selected: f.gguf }"
          :aria-pressed="f.gguf"
          @click="toggle('gguf')"
        >
          <strong>
            GGUF
            <Check v-if="f.gguf" :size="15" />
          </strong>
          <small>llama.cpp 本地推理</small>
        </button>
      </div>
      <template v-if="f.adapter && !decision">
        <div class="ft-grid adapter-options">
          <label class="ft-label">
            适配器格式
            <select v-model="f.adapterFormat" :disabled="f.adapterGguf">
              <option value="">原生格式{{ mlx ? ' · MLX' : '' }}</option>
              <option value="peft">PEFT</option>
              <option v-if="mlx" value="mlx">MLX</option>
            </select>
          </label>
          <label class="ft-check">
            <input v-model="f.adapterGguf" type="checkbox" @change="f.adapterGguf && (f.adapterFormat = 'peft')" />
            同时导出 GGUF LoRA
          </label>
          <label v-if="f.adapterGguf" class="ft-label">
            GGUF LoRA 精度
            <select v-model="f.adapterType">
              <option v-for="q in ['q8_0', 'f16', 'bf16', 'f32']" :key="q" :value="q">
                {{ q.toUpperCase() }}
              </option>
            </select>
          </label>
          <small v-if="f.adapterGguf">GGUF LoRA 以 PEFT 为源，可配合 llama-cli --lora 使用。</small>
        </div>
      </template>
      <div v-if="f.merged" class="ft-column ft-detail">
        <div class="ft-split">
          <h3>合并精度</h3>
          <button v-if="!decision" class="ft-link" :disabled="probing" @click="inspectCompression">
            {{ probing ? '检查中…' : '检查压缩格式' }}
          </button>
        </div>
        <div class="ft-pills">
          <button
            v-for="m in methods"
            :key="m"
            :class="{ active: f.methods.includes(m) }"
            :aria-pressed="f.methods.includes(m)"
            @click="toggleOption(f.methods, m)"
          >
            {{ translateUI(formats[m]) }}
          </button>
        </div>
        <small v-if="compression && !decision">
          {{
            compression.ready
              ? '已列出可用压缩格式。批量转换会临时保存一份 16 位权重。'
              : '当前环境缺少可用的压缩库。'
          }}
          {{ compression.blocked_reason || '' }}
        </small>
        <div v-if="calibrating(f)" class="ft-grid">
          <label class="ft-label">
            量化校准样本数
            <input type="number" min="8" max="4096" step="1" v-model.number="f.calibrationSamples" />
          </label>
          <div class="ft-label ft-wide">
            本地量化校准数据
            <div class="ft-row">
              <input
                readonly
                aria-label="本地量化校准数据"
                :value="f.calibrationFile"
                placeholder="选择包含文本或对话的文件"
              />
              <button class="secondary" @click="calibration(true)">
                <FolderOpen :size="15" />
                选择
              </button>
            </div>
          </div>
        </div>
        <p v-if="analysis?.diffusion_lm?.reason" class="ft-warn">{{ analysis.diffusion_lm.reason }}</p>
      </div>
      <div v-if="f.gguf" class="ft-column ft-detail">
        <div class="ft-split">
          <h3>GGUF 量化</h3>
          <button v-if="!decision" class="ft-link" @click="more = !more">
            {{ more ? '收起量化选项' : '全部量化选项' }}
          </button>
        </div>
        <div class="ft-pills">
          <button
            v-for="q in quants"
            :key="q"
            :class="{ active: f.quants.includes(q) }"
            :aria-pressed="f.quants.includes(q)"
            @click="toggleOption(f.quants, q)"
          >
            {{ q }}
          </button>
        </div>
        <p class="ft-note" v-if="!cuda">
          Apple Silicon 可以直接转换部分 Llama 模型。其他模型需要配置 llama.cpp 源码目录。量化另需 llama-quantize。
        </p>
        <label v-if="platform?.q4nx_converter" class="ft-check">
          <input v-model="f.npu" type="checkbox" :disabled="!f.npu && (!canNpu(f) || f.push)" />
          同时转换 AMD Q4NX（本地 Q4_0、Q4_1 或 Q4_K_M）
        </label>
        <template v-if="!decision && !cuda">
          <label class="ft-check">
            <input
              type="checkbox"
              :checked="f.imatrix || needsMatrix(f)"
              :disabled="needsMatrix(f)"
              @change="f.imatrix = !f.imatrix"
            />
            使用重要性矩阵（imatrix）
          </label>
          <div v-if="f.imatrix || needsMatrix(f)" class="ft-label">
            <span class="ft-row">
              <input v-model="f.imatrixPath" aria-label="重要性矩阵文件" placeholder="选择已有的重要性矩阵文件" />
              <button class="secondary" @click="matrix">
                <FolderOpen :size="15" />
                选择
              </button>
            </span>
            <small v-if="needsMatrix(f)">IQ 量化需要重要性矩阵。</small>
          </div>
        </template>
      </div>
    </template>
    <div v-if="!decision && canReap(f)" class="ft-column ft-detail">
      <label class="ft-check">
        <input v-model="f.reap" type="checkbox" />
        REAP 专家裁剪（MoE 模型）
      </label>
      <template v-if="f.reap">
        <p class="ft-note">
          使用 Unsloth 核心库逐层校准。仅修改导出的模型，保留原始检查点。请为完整的 16 位模型预留内存。
        </p>
        <div class="ft-grid">
          <label class="ft-label">
            裁剪比例
            <input v-model.number="f.sparsity" type="number" min="0.01" max="0.99" step="0.01" />
          </label>
          <label class="ft-label">
            校准样本数
            <input v-model.number="f.samples" type="number" min="8" max="4096" step="1" />
          </label>
        </div>
        <div class="ft-row">
          <input
            v-model.trim="f.dataset"
            aria-label="REAP 校准数据"
            placeholder="选择本地数据或填写 Hub 数据集 ID"
          />
          <button class="secondary" @click="calibration()">
            <FolderOpen :size="15" />
            选择
          </button>
        </div>
        <small>支持含 text、messages 或 input_ids 的样本。GGUF 还需独立 llama.cpp 转换器。</small>
      </template>
    </div>
  </section>
</template>
<style scoped>
.formats .ft-choice strong {
  display: flex;
  align-items: center;
  gap: 7px;
}
.adapter-options {
  align-items: center;
}
.formats .ft-column {
  gap: 12px;
}
.formats details > summary {
  font-size: 13px;
  cursor: pointer;
  line-height: 1.5;
}
.formats details .ft-pills {
  margin: 10px 0;
}
</style>
