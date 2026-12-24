<script setup lang="ts">
import { computed, ref } from 'vue'
import { Check, FolderOpen, PackageOpen } from 'lucide-vue-next'
import { alertError, pick } from '../api'
import {
  canNpu,
  canReap,
  cudaMethods,
  formats,
  ggufTypes,
  needsMatrix,
  torchMethods,
  type Analysis,
  type ExportForm,
  type Method,
  type Platform,
} from './exporting'
const props = defineProps<{ f: ExportForm; platform?: Platform; analysis?: Analysis }>()
const more = ref(false)
const methods: Method[] = ['fp16', 'fp4', ...torchMethods]
const cuda = computed(() => props.platform?.device_backend === 'cuda')
const quants = computed(
  () =>
    props.analysis?.decision?.quantizations ||
    ggufTypes.filter((q, i) => more.value || i < 6 || props.f.quants.includes(q))
)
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
</script>
<template>
  <section class="ft-main panel formats">
    <div class="ft-split">
      <h2 class="ft-caption">
        <PackageOpen :size="17" />
        导出格式
      </h2>
      <span v-if="decision" class="badge">决策模型 · {{ decision.layout }}</span>
      <span v-else-if="!f.original" class="ft-note">可多选，共用一次加载</span>
    </div>
    <p v-if="decision" class="ft-info">
      {{ decision.reason || '将按训练目录中的配置转换为 GGUF。' }}
      <br />
      输出到 {{ decision.output_dir }}
    </p>
    <label v-if="!decision && !adapterOnly" class="ft-check">
      <input v-model="f.original" type="checkbox" />
      完整模型原样导出（无适配器）
    </label>
    <template v-if="!f.original">
      <div v-if="!decision" class="ft-choice">
        <button :class="{ selected: f.adapter }" :aria-pressed="f.adapter" @click="toggle('adapter')">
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
      <template v-if="f.adapter">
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
        <h3>合并精度</h3>
        <div class="ft-pills">
          <button
            v-for="m in methods"
            :key="m"
            :class="{ active: f.methods.includes(m) }"
            :aria-pressed="f.methods.includes(m)"
            :disabled="torchMethods.includes(m) && platform?.torchao_export_supported === false"
            @click="toggleOption(f.methods, m)"
          >
            {{ formats[m] }}
          </button>
        </div>
        <p v-if="f.methods.includes('qat')" class="ft-note">
          仅适用于使用量化感知训练的适配器，完成其他格式后再执行 QAT 导出。
        </p>
        <details>
          <summary>压缩张量 · NVIDIA CUDA</summary>
          <div class="ft-pills">
            <button
              v-for="m in cudaMethods"
              :key="m"
              :class="{ active: f.methods.includes(m) }"
              :aria-pressed="f.methods.includes(m)"
              :disabled="!cuda && !f.methods.includes(m)"
              @click="toggleOption(f.methods, m)"
            >
              {{ formats[m] }}
            </button>
          </div>
          <p class="ft-note">
            {{
              cuda
                ? '导出前检查 llm-compressor，缺少依赖时会先征求安装许可。'
                : '当前设备不支持 CUDA 压缩张量导出。'
            }}
          </p>
        </details>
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
        <template v-if="!decision">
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
              <input v-model="f.imatrixPath" aria-label="重要性矩阵文件" placeholder="留空会自动下载预置矩阵" />
              <button class="secondary" @click="matrix">
                <FolderOpen :size="15" />
                选择
              </button>
            </span>
            <small v-if="needsMatrix(f)">IQ 量化需要重要性矩阵。</small>
          </div>
          <label class="ft-check">
            <input v-model="f.npu" type="checkbox" :disabled="!canNpu(f) && !f.npu" />
            另存 AMD Ryzen AI NPU 的 Q4NX 副本
          </label>
        </template>
      </div>
    </template>
    <details v-if="canReap(f) && !decision" class="ft-detail">
      <summary>混合专家裁剪 · REAP{{ f.reap ? ' · 已启用' : '' }}</summary>
      <div class="ft-column">
        <label class="ft-check">
          <input v-model="f.reap" type="checkbox" />
          通过校准样本裁剪低贡献的专家
        </label>
        <p class="ft-note">
          {{
            analysis?.num_experts
              ? '专家数 ' +
                analysis.num_experts +
                '，每个词元路由至 ' +
                (analysis.top_k || '未知数量的') +
                ' 个专家。'
              : '适用于 MoE 模型。可通过上方的模型检查获取专家数量。'
          }}
        </p>
        <div v-if="f.reap" class="ft-grid">
          <label class="ft-label">
            裁剪比例
            <input v-model.number="f.sparsity" type="number" min="0.01" max="0.99" step=".01" />
          </label>
          <label class="ft-label">
            校准样本数
            <input v-model.number="f.samples" type="number" min="8" max="4096" />
          </label>
          <label class="ft-label ft-wide">
            校准数据集
            <input v-model.trim="f.dataset" placeholder="可选，填写 Hugging Face 数据集 ID" />
          </label>
          <p class="ft-note ft-wide">校准可能需要下载数据集，额外占用显存与时间。</p>
        </div>
      </div>
    </details>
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
