<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref } from 'vue'
import { LoaderCircle, Play, Rows3 } from 'lucide-vue-next'
import CatalogDialog from './CatalogDialog.vue'
import { clone, networkNotice, type Config, type RecipePayload } from './recipe'
const props = defineProps<{
  payload: RecipePayload
  name: string
  mode: 'preview' | 'full'
  busy: boolean
  loading?: { phase: string; fraction: number }
  error: string
}>()
const emit = defineEmits<{ cancelLoad: []; close: []; start: [config: Config] }>()
const run = ref<Config>(clone(props.payload.run))
const modelCount = props.payload.recipe.columns.filter((c) => c.model_alias).length
const endpoints = networkNotice(props.payload.recipe)
const form = ref<HTMLFormElement>()
const preview = computed(() => props.mode === 'preview')
run.value.run_config = {
  buffer_size: 1000,
  non_inference_max_parallel_workers: 4,
  shutdown_error_rate: 0.5,
  shutdown_error_window: 10,
  disable_early_shutdown: false,
  max_conversation_restarts: 5,
  max_conversation_correction_steps: 0,
  async_trace: false,
  ...run.value.run_config,
}
const settings = run.value.run_config
if (preview.value && run.value.execution_type === 'full') run.value.rows = Math.min(5, run.value.rows)
function start() {
  if (props.busy || !form.value?.reportValidity()) return
  emit('start', clone({ ...run.value, preview: preview.value, execution_type: props.mode }))
}
</script>
<template>
  <CatalogDialog :title="preview ? '运行预览' : '生成数据集'" :width="645" :locked="busy" @close="emit('close')">
    <form ref="form" class="stack" @submit.prevent="start">
      <div class="fields">
        <label class="field">
          任务名称
          <input maxlength="120" :placeholder="name" v-model.trim="run.run_name" />
        </label>
        <label class="field">
          目标行数
          <input required type="number" min="1" step="1" v-model.number="run.rows" />
        </label>
      </div>
      <p class="hint">
        {{
          preview
            ? '结果暂存在内存中，可导出 JSONL。启动新任务后会替换本次预览。'
            : '生成的 Parquet 文件保存在工作区，可在「数据集」中查看和用于训练。'
        }}
      </p>
      <label v-if="!preview" class="check">
        <input v-model="run.merge_batches" type="checkbox" />
        将多个批次合并为一个 Parquet 文件
      </label>
      <p v-if="modelCount" class="note">
        每行有 {{ modelCount }} 列调用模型，预计至少
        {{ modelCount * Number(run.rows || 0) }} 次生成请求。外部服务可能计费，重试或工具调用会增加用量。
      </p>
      <div class="row" v-if="loading">
        <span class="hint">{{ loading.phase }}</span>
        <progress :value="loading.fraction || undefined" max="1" />
        <button type="button" @click="emit('cancelLoad')">取消加载</button>
      </div>
      <p v-if="endpoints" class="note endpoints">{{ endpoints }}</p>
      <details>
        <summary>并行、重试与提前停止</summary>
        <div class="fields">
          <label class="field">
            缓冲区行数
            <input type="number" min="1" required v-model.number="settings.buffer_size" />
          </label>
          <label class="field">
            非推理并行数
            <input type="number" min="1" required v-model.number="settings.non_inference_max_parallel_workers" />
          </label>
          <label class="field">
            对话重试上限
            <input type="number" min="0" required v-model.number="settings.max_conversation_restarts" />
          </label>
          <label class="field">
            修正步数上限
            <input type="number" min="0" required v-model.number="settings.max_conversation_correction_steps" />
          </label>
          <label class="check">
            <input type="checkbox" v-model="settings.disable_early_shutdown" />
            禁用提前停止
          </label>
          <label class="check">
            <input type="checkbox" v-model="settings.async_trace" />
            追踪异步任务
          </label>
          <template v-if="!settings.disable_early_shutdown">
            <label class="field">
              停止错误率
              <input
                type="number"
                min="0"
                max="1"
                step="0.01"
                required
                v-model.number="settings.shutdown_error_rate"
              />
            </label>
            <label class="field">
              检测窗口
              <input type="number" min="1" required v-model.number="settings.shutdown_error_window" />
            </label>
          </template>
        </div>
      </details>
      <p v-if="error" class="error-box">{{ translateUI(error) }}</p>
    </form>
    <template #footer>
      <span class="hint">运行前将保存并校验当前配方。</span>
      <span class="push" />
      <button :disabled="busy" @click="emit('close')">取消</button>
      <button class="primary" :disabled="busy" @click="start">
        <LoaderCircle v-if="busy" :size="15" class="spin" />
        <Rows3 v-else-if="preview" :size="15" />
        <Play v-else :size="15" />
        {{ busy ? '正在准备' : preview ? '开始预览' : '开始生成' }}
      </button>
    </template>
  </CatalogDialog>
</template>
<style scoped>
.endpoints {
  white-space: pre-wrap;
  color: var(--warning);
}
.note,
.error-box {
  margin: 0;
}
</style>
