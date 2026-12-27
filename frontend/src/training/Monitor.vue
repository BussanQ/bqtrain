<script setup lang="ts">
import { computed, defineAsyncComponent, nextTick, ref, watch } from 'vue'
import {
  Activity,
  ArrowLeft,
  Check,
  CircleAlert,
  Download,
  History,
  LoaderCircle,
  Save,
  Square,
  Terminal,
  X,
} from 'lucide-vue-next'
import { navigate, saveText } from '../api'
import { duration, fmt, metrics, pct, phases, size } from './metrics'
import type { useTraining } from './session'
import type { UnwrapNestedRefs } from 'vue'
import DevicePanel from './DevicePanel.vue'
import { modes } from './resources'
import Samples from './Samples.vue'

const props = defineProps<{ s: UnwrapNestedRefs<ReturnType<typeof useTraining>> }>()
const Trend = defineAsyncComponent(() => import('./Trend.vue'))
const chart = computed(() => metrics(props.s.snapshot?.metric_history, props.s.point))
const error = computed(() =>
  props.s.llm?.error && !props.s.monitorMedia
    ? props.s.llm.error
    : ['error', 'failed'].includes(props.s.phase || '')
      ? props.s.snapshot?.message
      : ''
)
const step = computed(() => props.s.point?.step || 0)
const total = computed(() => props.s.point?.total_steps || 0)
const percent = computed(() => pct(step.value, total.value))
const peaks = computed(() => props.s.point?.memory_peaks || props.s.snapshot?.memory_peaks)
const output = computed(() => props.s.point?.output_dir)
const elapsed = computed(() =>
  props.s.monitorMedia && props.s.media?.started_at
    ? (props.s.media.updated_at || Date.now() / 1000) - props.s.media.started_at
    : props.s.point?.elapsed_seconds
)
const eta = computed(() =>
  props.s.monitorMedia && elapsed.value && step.value
    ? ((total.value - step.value) / step.value) * elapsed.value
    : props.s.point?.eta_seconds
)
const values = computed(() => [
  ['当前损失', fmt(props.s.point?.loss, 5)],
  ['学习率', fmt(props.s.point?.learning_rate, 7)],
  ['累计用时', duration(elapsed.value)],
  ['预计剩余', props.s.active ? duration(eta.value) : '—'],
])
const log = ref<HTMLElement>()
watch(
  () => props.s.history,
  async () => {
    const el = log.value
    if (!el || el.scrollHeight - el.scrollTop - el.clientHeight > 45) return
    await nextTick()
    el.scrollTop = el.scrollHeight
  }
)
function exportRun() {
  const s = props.s
  navigate(
    'export',
    s.monitorMedia
      ? { mode: 'diffusion', checkpoint: s.media?.catalog_path || s.media?.lora_path || '' }
      : { checkpoint: output.value || '' }
  )
}
</script>
<template>
  <div class="ft-layout">
    <div class="ft-column">
      <section class="panel ft-column">
        <div class="ft-split">
          <h2 class="ft-caption">
            <LoaderCircle v-if="s.active" class="ft-spin" :size="19" />
            <CircleAlert v-else-if="error" :size="19" />
            <Check v-else :size="19" />
            {{ phases[s.phase || ''] || s.phase || '准备中' }}
          </h2>
          <span class="ft-note">
            {{ s.monitorMedia ? '图像与视频' : '模型微调' }} ·
            {{ s.point?.backend?.toUpperCase() || s.device.toUpperCase() }} · {{ s.job }}
          </span>
        </div>
        <p v-if="error" class="ft-error">{{ error }}</p>
        <p v-else class="ft-note">{{ s.snapshot?.message }}</p>
        <div v-if="s.monitorMedia && s.media?.download_progress" class="ft-info">
          {{ s.media.download_progress.label }} · {{ size(s.media.download_progress.bytes_done) }} /
          {{ size(s.media.download_progress.bytes_total) }}
        </div>
        <div v-if="s.monitorMedia && s.media?.model_load_progress" class="ft-note">
          {{ s.media.model_load_progress.label }} · {{ s.media.model_load_progress.done }} /
          {{ s.media.model_load_progress.total }}
        </div>
        <div v-if="!s.monitorMedia && s.llm?.warnings?.length" class="ft-warn">
          <p v-for="w in s.llm.warnings" :key="w">{{ w }}</p>
        </div>
        <div class="ft-info ft-column" v-if="s.point?.drafter">
          <div class="ft-split">
            <strong>草稿模型 · {{ s.point.drafter.strategy.toUpperCase() }}</strong>
            <span>损失 {{ fmt(s.point.drafter.loss) }}</span>
          </div>
          <div class="ft-row">
            <span>{{ phases[s.point.drafter.status] || s.point.drafter.status }}</span>
            <span v-if="s.point.drafter.total_steps">
              {{ fmt(s.point.drafter.step) }} / {{ fmt(s.point.drafter.total_steps) }} 步
            </span>
          </div>
          <div class="ft-meter">
            <i :style="{ width: pct(s.point.drafter.step, s.point.drafter.total_steps) + '%' }" />
          </div>
        </div>
        <div class="progress">
          <div class="ft-split">
            <strong>
              {{ s.point?.drafter ? '主模型 · ' : '' }}第 {{ fmt(step) }} 步
              <span v-if="total">/ {{ fmt(total) }}</span>
            </strong>
            <strong>{{ total ? fmt(percent, 1) + '%' : '等待步数' }}</strong>
          </div>
          <div
            class="ft-meter"
            role="progressbar"
            aria-label="训练进度"
            :aria-valuenow="percent"
            aria-valuemin="0"
            aria-valuemax="100"
          >
            <i :style="{ width: percent + '%' }" />
          </div>
        </div>
        <div class="values">
          <div v-for="[label, value] in values" :key="label">
            <small>{{ label }}</small>
            <strong>{{ value }}</strong>
          </div>
        </div>
        <div class="ft-wrap ft-note">
          <span v-if="s.point?.epoch != null">轮次 {{ fmt(s.point.epoch, 3) }}</span>
          <span v-if="s.point?.num_tokens">Token {{ fmt(s.point.num_tokens) }}</span>
          <span v-if="s.point?.grad_norm != null">梯度范数 {{ fmt(s.point.grad_norm, 4) }}</span>
          <span v-if="s.point?.eval_loss != null">验证损失 {{ fmt(s.point.eval_loss, 4) }}</span>
          <span v-if="s.monitorMedia && s.media?.samples_per_second != null">
            {{ fmt(s.media.samples_per_second, 2) }} 样本/秒
          </span>
        </div>
      </section>
      <Trend :data="chart" :name="s.job || 'metrics'" />
      <Samples v-if="s.monitorMedia && s.media?.samples.length" :samples="s.media.samples" :id="s.media.job_id" />
      <section class="panel ft-column">
        <div class="ft-split">
          <h3 class="ft-caption">
            <Terminal :size="16" />
            训练事件
          </h3>
          <button
            class="icon"
            :disabled="!s.history.length"
            title="保存当前事件"
            @click="saveText((s.job || 'training') + '.log', s.history.join('\n'))"
          >
            <Download :size="15" />
          </button>
        </div>
        <pre ref="log" class="ft-code">{{ s.history.join('\n') || '等待训练事件…' }}</pre>
      </section>
    </div>
    <aside class="ft-rail">
      <section class="panel ft-column">
        <h3 class="ft-caption">
          <Activity :size="16" />
          任务操作
        </h3>
        <template v-if="s.active">
          <template v-if="s.llm?.start_request_state === 'pending' || s.pendingID">
            <button class="secondary ft-fill" :disabled="!!s.stopping" @click="s.stop(false)">
              <X :size="15" />
              取消启动
            </button>
          </template>
          <template v-else>
            <button class="secondary ft-fill" :disabled="!!s.stopping" @click="s.stop(true)">
              <Save :size="15" />
              {{ s.stopping ? '停止中…' : '停止并保存' }}
            </button>
            <button class="danger ft-fill" :disabled="!!s.stopping && !s.saving" @click="s.stop(false)">
              <Square :size="14" />
              {{ s.saving ? '立即停止，不再等候保存' : '停止且不保存' }}
            </button>
          </template>
        </template>
        <template v-else>
          <button
            v-if="s.monitorMedia ? s.media?.catalog_path || s.media?.lora_path : output"
            class="primary ft-fill"
            @click="exportRun"
          >
            <Download :size="15" />
            导出成果
          </button>
          <button class="secondary ft-fill" @click="s.back">
            <ArrowLeft :size="15" />
            返回配置
          </button>
        </template>
        <button class="ft-link" @click="navigate('runs', s.job ? { run: s.job } : {})">
          <History :size="15" />
          查看训练记录
        </button>
        <button v-if="!s.active && !s.monitorMedia && s.job" class="ft-link reset" @click="s.clearMonitor">
          清空监控状态
        </button>
        <p v-if="!s.active && output" class="ft-note">
          输出目录
          <br />
          {{ output }}
        </p>
      </section>
      <DevicePanel
        :hardware="s.hardware"
        :device="s.device"
        :name="s.summary?.gpu?.gpu_name"
        :free="s.summary?.gpu?.vram_free_gb"
      />
      <section v-if="peaks" class="panel ft-column">
        <h3>进程峰值</h3>
        <dl class="ft-values">
          <dt>分配显存</dt>
          <dd>{{ size(peaks.gpu_peak_allocated_bytes) }}</dd>
          <dt>保留显存</dt>
          <dd>{{ size(peaks.gpu_peak_reserved_bytes) }}</dd>
          <dt>驻留内存</dt>
          <dd>{{ size(peaks.host_peak_rss_bytes) }}</dd>
        </dl>
      </section>
      <section v-if="!s.monitorMedia && s.llm?.parallel" class="panel ft-column">
        <h3>设备分配</h3>
        <dl class="ft-values">
          <dt>策略</dt>
          <dd>{{ modes[s.llm.parallel.mode] || s.llm.parallel.mode }} {{ s.llm.parallel.distributed_backend }}</dd>
          <dt>计算进程</dt>
          <dd>{{ s.llm.parallel.world_size }}</dd>
          <template v-if="s.llm.parallel.gpu_ids?.length">
            <dt>显卡</dt>
            <dd>GPU {{ s.llm.parallel.gpu_ids.join('、') }}</dd>
          </template>
          <template v-if="s.active && s.offload?.active">
            <dt>卸载层数</dt>
            <dd>{{ s.offload.layers }}</dd>
            <dt>优化器卸载</dt>
            <dd>{{ s.offload.optimizer ? '已开启' : '未开启' }}</dd>
          </template>
        </dl>
      </section>
    </aside>
  </div>
</template>
<style scoped>
.ft button.ft-link.reset {
  color: var(--muted);
  font-size: 12px;
}
.progress {
  display: grid;
  gap: 9px;
}
.progress strong:first-child {
  font-size: 13px;
  font-weight: 500;
}
.progress strong:first-child span {
  color: var(--muted);
}
.progress strong:last-child {
  color: var(--accent);
  font-variant-numeric: tabular-nums;
}
.values {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 9px;
}
.values > div {
  display: grid;
  gap: 4px;
}
.values strong {
  font-size: clamp(14px, 1.6cqw, 19px);
  font-weight: 580;
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}
pre.ft-code {
  max-height: 205px;
}
details summary {
  cursor: pointer;
  margin-bottom: 10px;
}
@container (max-width:710px) {
  .values {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
