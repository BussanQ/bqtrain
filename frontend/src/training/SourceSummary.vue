<script setup lang="ts">
import { computed, ref, watch, onBeforeUnmount, onDeactivated } from 'vue'
import { CheckCircle2, LoaderCircle } from 'lucide-vue-next'
import { api, canManageHost } from '../api'
import { user } from '../web'
import { label } from '../words'
import { localPath, repositoryName } from './catalog'
import { settings, headers, force16Bit, type TrainForm } from './config'
import { size } from './metrics'
const props = defineProps<{ form: TrainForm; backend: string; issues: number }>()
type CacheState = 'missing' | 'cached' | 'partial' | 'unknown'
type Snapshot = {
  model: CacheState
  dataset: CacheState
  model_partial_bytes?: number
  dataset_partial_bytes?: number
  source: string
}
const status = ref<Snapshot>(),
  checking = ref(false)
const p = computed(() => props.form.p)
const model = computed(() =>
  p.value.model_local_path || localPath(p.value.model_name) ? '' : repositoryName(p.value.model_name, 'models')
)
const dataset = computed(() =>
  props.form.source !== 'hub' || p.value.dataset_streaming || p.value.dataset_local_path
    ? ''
    : repositoryName(p.value.hf_dataset, 'datasets')
)
watch(
  [model, dataset],
  ([model, dataset], _, cleanup) => {
    status.value = undefined
    checking.value = false
    if (!model && !dataset) return
    const controller = new AbortController()
    checking.value = true
    const handle = window.setTimeout(async () => {
      try {
        const response = await api<Snapshot>(
          '/api/train/source-status',
          { model, dataset },
          'POST',
          {},
          controller.signal
        )
        if (!controller.signal.aborted) status.value = response
      } catch {
        /* Cache information is advisory. The scheduler rechecks pinned files. */
      } finally {
        if (!controller.signal.aborted) checking.value = false
      }
    }, 360)
    cleanup(() => {
      clearTimeout(handle)
      controller.abort()
    })
  },
  { immediate: true }
)
type Access = { id: string; revision: string; restricted: boolean }
const onlineDataset = computed(() =>
  props.form.source === 'hub' && (!p.value.dataset_local_path || p.value.dataset_streaming)
    ? repositoryName(p.value.hf_dataset, 'datasets')
    : ''
)
const access = ref<Partial<Record<'model' | 'dataset', Access>>>()
const verificationError = ref('')
const verifying = ref(false)
let verifyRequest: AbortController | undefined
function resetVerification() {
  verifyRequest?.abort()
  verifyRequest = undefined
  verifying.value = false
  access.value = undefined
  verificationError.value = ''
}
watch([model, onlineDataset, () => props.form.hfToken, () => status.value?.source], resetVerification, {
  flush: 'sync',
})
onBeforeUnmount(resetVerification)
onDeactivated(resetVerification)
async function verify() {
  resetVerification()
  const request = new AbortController()
  verifyRequest = request
  verifying.value = true
  try {
    const result = await api<NonNullable<typeof access.value>>(
      '/api/train/verify-sources',
      { model: model.value, dataset: onlineDataset.value },
      'POST',
      headers(props.form.hfToken),
      request.signal
    )
    if (!request.signal.aborted) access.value = result
  } catch (e) {
    if (!request.signal.aborted) verificationError.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (verifyRequest === request) verifying.value = false
  }
}
function location(key: 'model' | 'dataset') {
  if (user.value && !user.value.owner) return label('请选择账号内的缓存')
  const state = status.value?.[key]
  if (state === 'cached') return label('已有缓存，启动时核对缺失文件')
  if (state === 'missing') return label('启动时按需下载')
  if (state === 'partial')
    return (
      label('未完成下载') +
      ' · ' +
      size(status.value?.[(key + '_partial_bytes') as 'model_partial_bytes' | 'dataset_partial_bytes'])
    )
  return label('启动时核对仓库')
}
const initial = settings()
const advanced = [
  'optim',
  'lr_scheduler_type',
  'weight_decay',
  'warmup_steps',
  'warmup_ratio',
  'random_seed',
  'save_steps',
  'save_total_limit',
  'eval_steps',
  'early_stopping_patience',
  'max_grad_norm',
  'adam_beta1',
  'adam_beta2',
  'packing',
  'train_on_completions',
  'gradient_checkpointing',
  'label_smoothing_factor',
  'neftune_noise_alpha',
  'lora_r',
  'lora_alpha',
  'lora_dropout',
  'loraplus_lr_ratio',
  'target_modules',
  'parallel_mode',
  'offload_layers',
  'offload_vram_gb',
  'prefetch_depth',
  'offload_optimizer_state',
  'async_checkpoint',
  'qat_scheme',
  'enable_wandb',
  'enable_tensorboard',
] as const
const changed = computed(() => advanced.filter((k) => JSON.stringify(initial[k]) !== JSON.stringify(p.value[k])))
function display(v: unknown) {
  return v == null || v === ''
    ? '—'
    : typeof v === 'boolean'
      ? label(v ? '开启' : '关闭')
      : Array.isArray(v)
        ? v.join(', ')
        : String(v)
}
</script>
<template>
  <div class="summary ft-note">
    <div class="ft-split">
      <strong v-if="!issues">
        <CheckCircle2 :size="13" />
        表单已就绪
      </strong>
      <strong v-else>待检查 {{ issues }} 项</strong>
      <LoaderCircle v-if="checking" :size="14" class="ft-spin" />
    </div>
    <dl class="ft-values">
      <template v-if="model">
        <dt>模型来源</dt>
        <dd>{{ location('model') }}</dd>
      </template>
      <template v-else-if="p.model_name">
        <dt>模型来源</dt>
        <dd>{{ label(p.model_local_path ? '指定缓存' : localPath(p.model_name) ? '本地文件' : '请核对标识') }}</dd>
      </template>
      <template v-if="p.gguf_variant">
        <dt>GGUF</dt>
        <dd>{{ p.gguf_variant }}</dd>
      </template>
      <template v-if="form.source === 'hub' && p.hf_dataset">
        <dt>数据来源</dt>
        <dd>
          {{
            p.dataset_streaming
              ? label('流式读取')
              : p.dataset_local_path
                ? label('指定缓存')
                : dataset
                  ? location('dataset')
                  : label('请核对标识')
          }}
        </dd>
      </template>
      <template v-if="form.source === 'local' && p.local_datasets.length">
        <dt>训练文件</dt>
        <dd>{{ p.local_datasets.length }}</dd>
      </template>
      <template v-if="form.source === 'local' && p.eval_steps && p.local_eval_datasets.length">
        <dt>验证文件</dt>
        <dd>{{ p.local_eval_datasets.length }}</dd>
      </template>
      <template v-if="form.hfToken.trim()">
        <dt>Hub</dt>
        <dd>已填写本次令牌</dd>
      </template>
      <template v-if="p.gpu_ids.length">
        <dt>GPU</dt>
        <dd>{{ p.gpu_ids.join(', ') }}</dd>
      </template>
    </dl>
    <p v-if="(model || dataset) && status?.source === 'modelscope'" class="ft-warn">
      当前目录源为 ModelScope。请先将模型或数据集下载到本地，或在设置中切换至 Hugging Face。
    </p>
    <div class="access" v-if="(model || onlineDataset) && canManageHost() && status?.source !== 'modelscope'">
      <button
        type="button"
        class="ft-link"
        :disabled="checking"
        @click="verifying ? resetVerification() : verify()"
      >
        {{ verifying ? '取消访问检查' : '检查在线仓库访问权限' }}
      </button>
      <p v-if="verificationError" class="ft-error" role="alert">{{ verificationError }}</p>
      <template v-else-if="access">
        <p class="ft-note" v-for="(entry, key) in access" :key="key">
          <template v-if="entry">
            <CheckCircle2 :size="13" />
            {{ entry.id }} ·
            <span :title="entry.revision">{{ entry.revision.slice(0, 10) }}</span>
          </template>
        </p>
      </template>
      <p v-else class="ft-note">只核对仓库版本和读取权限，不下载权重或样本。</p>
    </div>
    <p v-if="force16Bit(form) && backend !== 'cpu'">此训练方式会关闭 4 位基座加载。</p>
    <details v-if="changed.length" class="ft-detail">
      <summary>已调整的高级设置 · {{ changed.length }}</summary>
      <dl class="ft-values">
        <template v-for="key in changed" :key="key">
          <dt>{{ key }}</dt>
          <dd>{{ display(initial[key]) }} → {{ display(p[key]) }}</dd>
        </template>
      </dl>
    </details>
  </div>
</template>
<style scoped>
.summary {
  display: grid;
  gap: 8px;
  line-height: 1.5;
}
.summary strong {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.summary .ft-values {
  margin: 0;
  font-size: 12px;
}
.summary .ft-values dd,
.summary .ft-values dt {
  overflow-wrap: anywhere;
  white-space: normal;
}
.summary details {
  max-height: 230px;
  overflow: auto;
}
</style>
