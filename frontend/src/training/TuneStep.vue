<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref } from 'vue'
import { Blend, Plus, Settings2, SlidersHorizontal } from 'lucide-vue-next'
import {
  canMask,
  isRL,
  mlxSchedulers,
  schedulers,
  targetModules,
  unique,
  variants,
  type TrainForm,
} from './config'
import { variantProblem } from './resources'
import Alignment from './Alignment.vue'
import Numbers from './Numbers.vue'
import StepGuidance from './StepGuidance.vue'
const props = defineProps<{ form: TrainForm; device: string; rows?: number; parallel: number }>()
defineEmits<{ inspect: [] }>()
const f = computed(() => props.form)
const p = computed(() => f.value.p)
const mlx = computed(() => props.device === 'mlx' && !rl.value && f.value.mode === 'text')
const rl = computed(() => isRL(f.value.objective))
const optimizers = computed(() =>
  mlx.value
    ? ['adamw', 'adam', 'sgd', 'adafactor', 'muon', 'lion']
    : props.device === 'cpu' || props.device === 'mlx'
      ? ['adamw_torch', 'adafactor', 'sgd']
      : [
          'adamw_8bit',
          'adamw_bnb_8bit',
          'adamw_torch',
          'adamw_torch_fused',
          'adamw_4bit_unsloth',
          'adamw_torch_8bit',
          'adamw_torch_4bit',
          'paged_adamw_8bit',
          'paged_adamw_32bit',
          'lion_8bit',
          'ademamix_8bit',
          'muon_8bit',
          'adafactor',
          'sgd',
        ]
)
const optim = computed({
  get: () => (!optimizers.value.includes(p.value.optim) ? optimizers.value[0] : p.value.optim),
  set: (v) => (p.value.optim = v),
})
const custom = ref('')
const modules = computed(() => unique([...targetModules, 'embed_tokens', 'lm_head', ...p.value.target_modules]))
function toggle(name: string) {
  const selected = p.value.target_modules
  p.value.target_modules = selected.includes(name) ? selected.filter((x) => x !== name) : [...selected, name]
}
function add() {
  p.value.target_modules = unique([...p.value.target_modules, ...custom.value.split(/[\s,，]+/)])
  custom.value = ''
}
</script>
<template>
  <section class="ft-main panel">
    <div class="ft-split">
      <h2 class="ft-caption">
        <SlidersHorizontal :size="18" />
        训练参数
      </h2>
      <div class="ft-tabs">
        <button :class="{ active: f.bySteps }" @click="f.bySteps = true">按步数</button>
        <button :class="{ active: !f.bySteps }" :disabled="p.dataset_streaming" @click="f.bySteps = false">
          按轮次
        </button>
      </div>
    </div>
    <div class="ft-grid">
      <Numbers v-if="f.bySteps" :target="p" :fields="[['max_steps', '最大训练步数', 1, 1000000]]" />
      <Numbers v-else :target="p" :fields="[['num_epochs', '训练轮次', 1, 1000]]" />
      <label class="ft-label">
        学习率
        <input v-model.trim="p.learning_rate" spellcheck="false" placeholder="例如 2e-4" />
      </label>
      <Numbers
        :target="p"
        :fields="[
          ['batch_size', '每批样本数', 1, 4096],
          ['gradient_accumulation_steps', '梯度累积步数', 1, 4096],
        ]"
      />
      <label class="ft-label">
        优化器
        <select v-model="optim">
          <option v-for="k in optimizers" :key="k" :value="k">{{ k }}</option>
        </select>
      </label>
      <label class="ft-label">
        学习率调度
        <select v-model="p.lr_scheduler_type">
          <option v-for="k in mlx ? mlxSchedulers : schedulers" :key="k">{{ k }}</option>
        </select>
      </label>
      <Numbers
        :target="p"
        :fields="[
          ['weight_decay', '权重衰减', 0, 10, 'any'],
          ['random_seed', '随机种子', 0, 4294967295],
        ]"
      />
      <label class="ft-label">
        预热方式
        <select v-model="f.warmupBySteps">
          <option :value="false">按总步数比例</option>
          <option :value="true">固定步数</option>
        </select>
      </label>
      <Numbers v-if="f.warmupBySteps" :target="p" :fields="[['warmup_steps', '预热步数', 0, 1000000]]" />
      <Numbers v-else :target="p" :fields="[['warmup_ratio', '预热比例', 0, 1, 'any']]" />
      <Numbers
        v-if="f.objective === 'cpt'"
        :target="p"
        :fields="[['embedding_learning_rate', '嵌入层学习率', 1e-12, 0.999999, 'any']]"
      />
    </div>
    <div v-if="!rl && ['vision', 'text'].includes(f.mode)" class="ft-wrap">
      <label v-if="f.mode === 'text'" class="ft-check">
        <input v-model="p.packing" type="checkbox" />
        序列打包
      </label>
      <label v-if="canMask(f)" class="ft-check">
        <input v-model="p.train_on_completions" type="checkbox" />
        仅计算回答部分损失
      </label>
    </div>
    <StepGuidance :form="form" :rows="rows" :parallel="parallel" @inspect="$emit('inspect')" />
    <details class="ft-detail">
      <summary>梯度裁剪、优化器参数与正则化</summary>
      <div class="ft-grid">
        <Numbers
          :target="p"
          :fields="[
            ['max_grad_norm', '全局梯度范数上限', 0, undefined, 'any'],
            ['adam_beta1', 'Adam β₁', 0, 0.99999999, 'any'],
            ['adam_beta2', 'Adam β₂', 0, 0.99999999, 'any'],
          ]"
        />
        <template v-if="mlx">
          <Numbers
            :target="p"
            :fields="[
              ['max_grad_value', '梯度值上限', 0, undefined, 'any'],
              ['max_grad_leaf_norm', '单参数梯度范数上限', 0, undefined, 'any'],
            ]"
          />
          <label class="ft-check ft-wide">
            <input v-model="p.cast_norm_output_to_input_dtype" type="checkbox" />
            将归一化输出转回输入精度
          </label>
        </template>
        <Numbers
          v-else-if="!rl && !['decision', 'embedding'].includes(f.mode)"
          :target="p"
          :fields="[
            ['label_smoothing_factor', '标签平滑', 0, 0.999999, 'any'],
            ['neftune_noise_alpha', 'NEFTune 噪声强度', 0, 100, 'any'],
          ]"
        />
      </div>
    </details>
  </section>
  <section v-if="f.objective !== 'full'" class="ft-main panel">
    <div class="ft-split">
      <h2 class="ft-caption">
        <Blend :size="18" />
        LoRA 适配器
      </h2>
      <span class="ft-note">
        缩放系数
        {{
          p.lora_r
            ? Number((p.lora_alpha / (f.variant === 'use_rslora' ? Math.sqrt(p.lora_r) : p.lora_r)).toFixed(3))
            : '—'
        }}
      </span>
    </div>
    <div class="ft-grid three">
      <Numbers
        :target="p"
        :fields="[
          ['lora_r', '秩 Rank', 1, 16384],
          ['lora_alpha', '缩放 Alpha', 1, 32768],
          ['lora_dropout', '随机失活', 0, 0.999999, 'any'],
        ]"
      />
    </div>
    <div class="ft-pills">
      <button
        v-for="(label, key) in variants"
        :key="key"
        :disabled="!!variantProblem(f, device, key)"
        :title="translateUI(variantProblem(f, device, key) || '')"
        :class="{ active: f.variant === key }"
        @click="f.variant = key"
      >
        {{ translateUI(label) }}
      </button>
    </div>
    <Numbers
      v-if="!mlx && !['embedding', 'decision'].includes(f.mode)"
      :target="p"
      :fields="[['loraplus_lr_ratio', 'LoRA+ 学习率倍率', 0.00001, 1024, 'any', '留空时关闭']]"
    />
    <div class="ft-column">
      <div class="ft-split">
        <h3>目标模块</h3>
        <button class="ft-link" @click="p.target_modules = [...targetModules]">恢复默认</button>
      </div>
      <p v-if="f.objective === 'cpt'" class="ft-note">
        继续预训练时，可选 embed_tokens 或 lm_head 来更新词嵌入或输出层，并使用单独的嵌入层学习率。
      </p>
      <div class="ft-pills modules">
        <button
          v-for="name in modules"
          :key="name"
          :class="{ active: p.target_modules.includes(name) }"
          @click="toggle(name)"
        >
          {{ name }}
        </button>
      </div>
      <div class="ft-row">
        <input
          v-model="custom"
          spellcheck="false"
          placeholder="自定义模块，以逗号分隔"
          @keydown.enter.prevent="add"
        />
        <button class="secondary" :disabled="!custom.trim()" @click="add">
          <Plus :size="14" />
          添加
        </button>
      </div>
    </div>
    <template v-if="f.mode === 'vision'">
      <hr class="ft-line" />
      <h3 class="ft-caption">
        <Settings2 :size="16" />
        可训练层
      </h3>
      <div class="ft-grid">
        <label class="ft-check">
          <input v-model="p.finetune_vision_layers" type="checkbox" />
          视觉层
        </label>
        <label class="ft-check">
          <input v-model="p.finetune_language_layers" type="checkbox" />
          语言层
        </label>
        <label class="ft-check">
          <input v-model="p.finetune_attention_modules" type="checkbox" />
          注意力模块
        </label>
        <label class="ft-check">
          <input v-model="p.finetune_mlp_modules" type="checkbox" />
          MLP 模块
        </label>
      </div>
    </template>
  </section>
  <Alignment v-if="rl" :form="f" :device="device" />
</template>
<style scoped>
.modules button {
  font-family: var(--mono);
  white-space: normal;
  overflow-wrap: anywhere;
}
</style>
