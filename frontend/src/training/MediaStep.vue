<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { BookImage, Box, Cpu, FolderOpen, Image, Save, SlidersHorizontal } from 'lucide-vue-next'
import { alertError, pick } from '../api'
import {
  applyFields,
  diffusion,
  modes,
  schedulers,
  type Family,
  type MediaInfo,
  type TrainForm,
  unique,
} from './config'
import Numbers from './Numbers.vue'
import RemoteCode from './RemoteCode.vue'
import MediaData from './MediaData.vue'
import MediaPresets from './MediaPresets.vue'
import { suggestedSteps } from './media'

const props = defineProps<{ form: TrainForm; info?: MediaInfo; step: number; device: string; gpuCount?: number }>()
const emit = defineEmits<{ reload: [] }>()
const m = computed(() => props.form.media)
const family = computed(() => props.info?.families.find((item) => item.name === m.value.model_family))
const dataset = computed(() => props.info?.datasets.find((d) => [d.name, d.path].includes(m.value.data_dir)))
const hint = computed(() => suggestedSteps(props.form, family.value, dataset.value))
const spec = computed(() => family.value?.base_specs?.[m.value.base_model])
const sdxl = computed(() => ['sdxl', 'sd15'].includes(family.value?.name || ''))
const mediaCPU = computed(() => ['cpu', 'mlx'].includes(props.device))
const swap = computed({
  get: () =>
    m.value.block_swap == null ? 'default' : typeof m.value.block_swap === 'number' ? 'count' : m.value.block_swap,
  set: (value: string) => {
    m.value.block_swap = value === 'default' ? null : value === 'auto' ? 'auto' : value === 'off' ? 'off' : 1
  },
})
const shift = computed({
  get: () => (m.value.flow_shift == null ? 'default' : m.value.flow_shift === 'auto' ? 'auto' : 'fixed'),
  set: (value: string) => {
    m.value.flow_shift = value === 'default' ? null : value === 'auto' ? 'auto' : 1
  },
})
const moduleText = ref(m.value.lora_target_modules.join(', '))
watch(
  () => m.value.model_family,
  () => {
    moduleText.value = m.value.lora_target_modules.join(', ')
  }
)
function setFamily(f?: Family) {
  props.form.trustFingerprint = ''
  if (!f) {
    m.value.model_family = ''
    return
  }
  const fresh = diffusion()
  applyFields(fresh, f.defaults)
  Object.assign(m.value, fresh, {
    model_family: f.name,
    base_model: f.default_base,
    base_precision: f.recommended_precision || fresh.base_precision,
    data_dir: m.value.data_dir,
    output_dir: m.value.output_dir,
    instance_prompt: m.value.instance_prompt,
    mixed_precision: ['cpu', 'mlx'].includes(props.device) ? 'no' : fresh.mixed_precision,
  })
  moduleText.value = m.value.lora_target_modules.join(', ')
}
async function browse() {
  try {
    const result = await pick('directory', '选择扩散模型目录')
    if (result) m.value.base_model = result
  } catch (e) {
    alertError(e)
  }
}
</script>
<template>
  <template v-if="step === 0">
    <section class="panel ft-main">
      <h2 class="ft-caption">
        <Box :size="18" />
        生成模型
      </h2>
      <div class="ft-grid">
        <label class="ft-label">
          任务类型
          <select v-model="form.mode">
            <option v-for="(name, key) in modes" :key="key" :value="key">{{ name }}</option>
          </select>
        </label>
        <label class="ft-label">
          模型系列
          <select
            :value="m.model_family"
            @change="setFamily(info?.families.find((v) => v.name === ($event.target as HTMLSelectElement).value))"
          >
            <option value="">自动识别</option>
            <option v-for="item in info?.families" :key="item.name" :value="item.name">
              {{ item.label }}{{ item.is_video ? ' · 视频' : '' }}
            </option>
          </select>
        </label>
        <div class="ft-label ft-wide">
          基础模型
          <div class="ft-row">
            <input
              v-model.trim="m.base_model"
              spellcheck="false"
              placeholder="模型标识或本地目录"
              list="ft-diffusion-bases"
              aria-label="基础模型"
            />
            <datalist id="ft-diffusion-bases">
              <option v-for="repo in family?.base_repos" :key="repo" :value="repo" />
            </datalist>
            <button class="secondary" title="选择目录" @click="browse"><FolderOpen :size="16" /></button>
          </div>
          <small>选择系列会填入基座和推荐参数，切换系列会重置训练参数。</small>
        </div>
        <label class="ft-label ft-wide">
          输出目录
          <input v-model.trim="m.output_dir" placeholder="例如 landscape-lora" />
          <small v-if="info">使用 {{ info.outputs_root }} 内的独立子目录。</small>
        </label>
        <label class="ft-label ft-wide">
          Hugging Face 令牌
          <input
            v-model.trim="form.hfToken"
            autocomplete="off"
            type="password"
            :placeholder="family?.gated ? '需要已获访问授权的令牌' : '可选'"
          />
        </label>
      </div>
      <div v-if="family" class="ft-wrap">
        <span v-if="spec?.params || family.params" class="badge">{{ spec?.params || family.params }}</span>
        <span v-if="spec?.qlora_vram_gb || family.qlora_vram_gb" class="badge">
          QLoRA 约 {{ spec?.qlora_vram_gb || family.qlora_vram_gb }} GiB
        </span>
        <span v-if="family.gated" class="badge">需访问授权</span>
      </div>
      <p v-if="spec?.vram_note || family?.vram_note" class="ft-info">{{ spec?.vram_note || family?.vram_note }}</p>
      <p v-if="family?.note" class="ft-note">{{ family.note }}</p>
      <p v-if="mediaCPU" class="ft-warn">
        当前服务在这台设备上使用 CPU 和 FP32 训练扩散模型，训练与预览可能耗时较长。
      </p>
      <RemoteCode
        v-if="m.model_family === 'moss-image'"
        v-model="form.trustFingerprint"
        :name="m.base_model"
        :token="form.hfToken"
      />
      <MediaPresets :form="form" :info="info" />
    </section>
  </template>
  <MediaData v-else-if="step === 1" :form="form" :info="info" :family="family" @reload="emit('reload')" />
  <template v-else-if="step === 2">
    <section class="panel ft-main">
      <div class="ft-split">
        <h2 class="ft-caption">
          <SlidersHorizontal :size="18" />
          训练参数
        </h2>
        <div class="ft-tabs">
          <button :class="{ active: form.bySteps }" @click="form.bySteps = true">按步数</button>
          <button :class="{ active: !form.bySteps }" @click="form.bySteps = false">按轮次</button>
        </div>
      </div>
      <div class="ft-grid">
        <Numbers v-if="form.bySteps" :target="m" :fields="[['train_steps', '目标总步数', 1, 100000]]" />
        <Numbers v-else :target="m" :fields="[['num_epochs', '目标轮数', 1, 1000]]" />
        <Numbers
          :target="m"
          :fields="[
            ['learning_rate', '学习率', 1e-12, 0.999999, 'any'],
            ['train_batch_size', '每批样本数', 1, family?.max_train_batch_size || 64],
            ['gradient_accumulation_steps', '梯度累积步数', 1, 256],
            ['resolution', '分辨率', 64, 2048, family?.resolution_multiple || 8],
            ['seed', '随机种子'],
            ['max_grad_norm', '梯度范数上限', 0, undefined, 'any'],
            ['lr_warmup_steps', '预热步数', 0],
          ]"
        />
        <Numbers
          v-if="family?.is_video"
          :target="m"
          :fields="[
            [
              'num_frames',
              '每段视频采样帧数',
              family.min_frames || 5,
              129,
              family.frame_stride || 4,
              '从 ' + (family.min_frames || 5) + ' 帧开始，每次增加 ' + (family.frame_stride || 4) + ' 帧。',
            ],
          ]"
        />
        <label class="ft-label">
          调度器
          <select v-model="m.lr_scheduler">
            <option v-for="key in schedulers" :key="key">{{ key }}</option>
          </select>
        </label>
        <Numbers
          v-if="sdxl"
          :target="m"
          :fields="[['snr_gamma', 'Min-SNR γ', 1e-12, undefined, 'any', '留空时关闭']]"
        />
      </div>
      <p v-if="hint && form.bySteps" class="ft-info">
        按模型系列的参考样本量、当前批次与素材数量估算，建议从 {{ hint }} 步开始。
        <button class="ft-link" @click="m.train_steps = hint">应用建议</button>
      </p>
      <div class="ft-wrap">
        <label class="ft-check">
          <input v-model="m.center_crop" type="checkbox" />
          居中裁剪
        </label>
        <label class="ft-check">
          <input v-model="m.random_flip" type="checkbox" />
          随机水平翻转
        </label>
        <label class="ft-check">
          <input v-model="m.cache_latents" type="checkbox" />
          缓存潜变量
        </label>
      </div>
      <div class="ft-grid">
        <label v-if="family?.supports_bucketing !== false" class="ft-label">
          宽高比分桶
          <select v-model="m.bucketing">
            <option :value="null">默认</option>
            <option :value="true">开启</option>
            <option :value="false">关闭</option>
          </select>
        </label>
        <Numbers v-if="m.cache_latents" :target="m" :fields="[['cache_variants', '每张图的缓存变体', 1, 16]]" />
      </div>
    </section>
    <section class="panel ft-main">
      <h2 class="ft-caption">
        <BookImage :size="18" />
        LoRA 适配器
      </h2>
      <div class="ft-grid three">
        <Numbers
          :target="m"
          :fields="[
            ['lora_rank', '秩 Rank', 1, 320],
            ['lora_alpha', '缩放 Alpha', 1, 640],
            ['lora_dropout', '随机失活', 0, 0.999999, 'any'],
          ]"
        />
      </div>
      <label class="ft-label">
        目标模块
        <input
          v-model="moduleText"
          spellcheck="false"
          @input="m.lora_target_modules = unique(($event.target as HTMLInputElement).value.split(/[\s,，]+/))"
        />
      </label>
      <details v-if="!sdxl" class="ft-detail">
        <summary>DiT 训练参数</summary>
        <div class="ft-grid">
          <Numbers
            :target="m"
            :fields="[
              ['ema_decay', 'EMA 衰减', 0, 0.999999, 'any'],
              ['cfg_dropout', '丢弃提示词的概率', 0, 1, 'any'],
            ]"
          />
          <label class="ft-label">
            损失加权
            <select v-model="m.weighting_scheme">
              <option value="none">无</option>
              <option value="bell">钟形</option>
            </select>
          </label>
          <label class="ft-label">
            时间步偏移
            <select v-model="shift">
              <option value="default">默认</option>
              <option value="auto">自动</option>
              <option value="fixed">固定值</option>
            </select>
          </label>
          <Numbers
            v-if="shift === 'fixed'"
            :target="m"
            :fields="[['flow_shift', '偏移值', 0.0001, undefined, 'any']]"
          />
        </div>
      </details>
    </section>
  </template>
  <template v-else>
    <section class="panel ft-main">
      <h2 class="ft-caption">
        <Cpu :size="18" />
        计算设备
      </h2>
      <div class="ft-grid">
        <p v-if="mediaCPU" class="ft-note">当前系列使用 CPU 和 FP32，服务会忽略混合精度。</p>
        <label v-else class="ft-label">
          混合精度
          <select v-model="m.mixed_precision">
            <option value="fp16">FP16</option>
            <option value="bf16">BF16</option>
            <option value="no">关闭</option>
          </select>
        </label>
        <Numbers
          v-if="gpuCount && gpuCount > 1 && !mediaCPU"
          :target="m"
          :fields="[
            [
              'num_gpus',
              '并行加速卡数',
              1,
              gpuCount,
              1,
              '按设备顺序使用前 N 张卡。DDP 在每张卡上加载一份完整基座。',
            ],
          ]"
        />
        <label v-if="device === 'cuda' && family && family.precision_modes.length > 1" class="ft-label">
          基座精度
          <select v-model="m.base_precision">
            <option v-for="key in family.precision_modes" :key="key">{{ key }}</option>
          </select>
        </label>
        <template v-if="!sdxl">
          <label v-if="family?.supports_compile" class="ft-label">
            编译 Transformer
            <select v-model="m.compile_transformer">
              <option value="auto">自动</option>
              <option value="on">开启</option>
              <option value="off">关闭</option>
            </select>
          </label>
          <template v-if="!mediaCPU && m.base_precision === 'bf16' && family?.supports_block_swap">
            <label class="ft-label">
              层交换
              <select v-model="swap">
                <option value="default">默认</option>
                <option value="auto">自动</option>
                <option value="off">关闭</option>
                <option value="count">指定层数</option>
              </select>
            </label>
            <Numbers v-if="swap === 'count'" :target="m" :fields="[['block_swap', '卸载层数', 0, 1024]]" />
          </template>
        </template>
        <label class="ft-check">
          <input v-model="m.gradient_checkpointing" type="checkbox" />
          梯度检查点
        </label>
        <label v-if="device === 'cuda'" class="ft-check">
          <input v-model="m.enable_tf32" type="checkbox" />
          启用 TF32
        </label>
      </div>
    </section>
    <section v-if="family?.supports_checkpoints !== false" class="panel ft-main">
      <h2 class="ft-caption">
        <Save :size="18" />
        检查点
      </h2>
      <div class="ft-grid">
        <Numbers
          :target="m"
          :fields="[
            ['save_steps', '保存间隔（步）', 0, 100000],
            ['save_total_limit', '最多保留数量', 0, 100],
          ]"
        />
      </div>
      <p class="ft-note">间隔为 0 时不定期保存。保留数量为 0 时保留全部检查点。</p>
    </section>
    <section v-if="family?.supports_samples" class="panel ft-main">
      <h2 class="ft-caption">
        <Image :size="18" />
        生成训练样张
      </h2>
      <Numbers :target="m" :fields="[['sample_every', '生成间隔（步）', 0, 100000]]" />
      <label v-if="m.sample_every" class="ft-label">
        预览提示词
        <textarea
          :value="m.sample_prompts.join('\n')"
          rows="4"
          placeholder="每行一条，最多 4 条"
          @input="m.sample_prompts = ($event.target as HTMLTextAreaElement).value.split('\n')"
        />
      </label>
    </section>
  </template>
</template>
