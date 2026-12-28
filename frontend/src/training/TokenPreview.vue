<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ChevronLeft, ChevronRight, Copy, LoaderCircle, ScanText } from 'lucide-vue-next'
import { api, copy } from '../api'
import { canMask, customMap, dataName, headers, type TrainForm } from './config'
import { message } from './session'
type TokenSample = {
  tokens: [number, string, boolean][]
  input_ids: number[]
  text: string
  num_tokens: number
  num_trained: number
  num_hidden: number
  truncated_from?: number
}
type Result = {
  samples: TokenSample[]
  vocab_size: number
  bos_token?: string
  eos_token?: string
  final_format?: string
  example_text?: string
  masking?: { notes?: string[]; applied: boolean }
}
const props = defineProps<{ form: TrainForm }>()
const text = ref('')
const sampleCount = ref(3)
const seed = ref(0)
const target = ref<'dataset' | 'text'>(props.form.source === 's3' ? 'text' : 'dataset')
const result = ref<Result>()
const current = ref(0)
const sample = computed(() => result.value?.samples[current.value])
const loading = ref(false)
const issue = ref('')
let ticket = 0
watch(
  () => [props.form, text.value, target.value, sampleCount.value, seed.value],
  () => {
    ticket++
    loading.value = false
    result.value = undefined
    issue.value = ''
    if (props.form.source === 's3') target.value = 'text'
  },
  { deep: true }
)
async function preview() {
  const t = ++ticket
  const f = props.form,
    p = f.p
  issue.value = ''
  loading.value = true
  result.value = undefined
  try {
    const source = target.value === 'dataset' ? dataName(f) : undefined
    const r = await api<Result>(
      '/api/train/token-preview',
      {
        model_name: p.model_name.trim(),
        trust_remote_code: !!f.trustFingerprint,
        approved_remote_code_fingerprint: f.trustFingerprint,
        model_type: f.mode,
        model_local_path: p.model_local_path || undefined,
        model_known_cached: !!p.model_local_path,
        model_format: p.model_format || undefined,
        gguf_variant: p.gguf_variant || undefined,
        load_in_4bit:
          p.load_in_4bit && f.objective !== 'full' && !p.qat_scheme && p.lora_base_precision === 'default',
        dataset_name: source,
        dataset_local_path:
          source && f.source === 'hub' && !p.dataset_streaming ? p.dataset_local_path || undefined : undefined,
        dataset_known_cached: !!(source && f.source === 'hub' && !p.dataset_streaming && p.dataset_local_path),
        subset: f.source === 'hub' ? p.subset || undefined : undefined,
        train_split: f.source === 'hub' ? p.train_split || 'train' : 'train',
        format_type: p.format_type,
        custom_format_mapping: customMap(f),
        train_on_completions: canMask(f) && p.train_on_completions,
        is_cpt: f.objective === 'cpt',
        max_seq_length: p.max_seq_length,
        num_samples: sampleCount.value,
        seed: seed.value,
        text: target.value === 'text' ? text.value : undefined,
      },
      'POST',
      headers(f.hfToken)
    )
    if (t === ticket) {
      result.value = r
      current.value = 0
    }
  } catch (e) {
    if (t === ticket) issue.value = message(e)
  } finally {
    if (t === ticket) loading.value = false
  }
}
</script>
<template>
  <section class="panel ft-main">
    <div class="ft-split">
      <h2 class="ft-caption">
        <ScanText :size="18" />
        分词与损失掩码
      </h2>
      <div class="ft-tabs">
        <button
          :class="{ active: target === 'dataset' }"
          :disabled="form.source === 's3'"
          @click="target = 'dataset'"
        >
          训练样本
        </button>
        <button :class="{ active: target === 'text' }" @click="target = 'text'">输入文本</button>
      </div>
    </div>
    <div v-if="target === 'dataset'" class="ft-grid">
      <label class="ft-label">
        样本数
        <input v-model.number="sampleCount" type="number" min="1" max="8" />
      </label>
      <label class="ft-label">
        抽样种子
        <input v-model.number="seed" type="number" min="0" />
      </label>
    </div>
    <textarea
      v-else
      v-model="text"
      maxlength="200000"
      rows="3"
      placeholder="输入要预览的文本"
      aria-label="分词文本"
    />
    <div class="ft-split">
      <span class="ft-note">仅读取分词器，不加载模型权重。</span>
      <button
        class="secondary"
        :disabled="loading || !form.p.model_name.trim() || !(target === 'text' ? text.trim() : dataName(form))"
        @click="preview"
      >
        <LoaderCircle v-if="loading" class="ft-spin" :size="15" />
        {{ loading ? '分词中…' : '预览 Token' }}
      </button>
    </div>
    <p v-if="issue" class="ft-error">{{ issue }}</p>
    <template v-if="result && sample">
      <div class="ft-split">
        <div class="ft-wrap ft-note">
          <span class="ft-ok">计入训练 {{ sample.num_trained }}</span>
          <span>掩码 {{ sample.num_tokens - sample.num_trained }}</span>
          <span>合计 {{ sample.num_tokens }}</span>
        </div>
        <div class="ft-row">
          <button class="icon" :disabled="!current" title="上一条" @click="current--">
            <ChevronLeft :size="15" />
          </button>
          <small>{{ current + 1 }} / {{ result.samples.length }}</small>
          <button class="icon" :disabled="current >= result.samples.length - 1" title="下一条" @click="current++">
            <ChevronRight :size="15" />
          </button>
          <button class="icon" title="复制 Token ID" @click="copy(JSON.stringify(sample.input_ids))">
            <Copy :size="15" />
          </button>
        </div>
      </div>
      <div class="tokens ft-scroll">
        <span
          v-for="([id, piece, trained], i) in sample.tokens"
          :key="i"
          :title="'Token ' + id + (trained ? ' · 参与训练' : ' · 已掩码')"
          :class="{ trained }"
        >
          {{ piece }}
        </span>
      </div>
      <p v-if="sample.truncated_from" class="ft-warn">
        序列已从 {{ sample.truncated_from }} 截断至 {{ sample.num_tokens }} 个 Token。
      </p>
      <p class="ft-note">
        词表 {{ result.vocab_size }} · BOS {{ result.bos_token || '—' }} · EOS {{ result.eos_token || '—' }} ·
        {{ result.final_format || '文本'
        }}{{ sample.num_hidden ? ' · 隐藏 ' + sample.num_hidden + ' 个 Token' : '' }}
      </p>
      <p v-for="note in result.masking?.notes" :key="note" class="ft-note">{{ note }}</p>
      <details class="ft-detail">
        <summary>序列化文本</summary>
        <pre class="ft-code">{{ sample.text }}</pre>
      </details>
    </template>
  </section>
</template>
<style scoped>
.tokens {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  line-height: 2;
  font-family: var(--mono);
  font-size: 13px;
}
.tokens span {
  color: var(--muted);
  background: var(--soft);
  padding: 2px;
  margin: 1px;
  border-radius: 3px;
}
.tokens span.trained {
  color: var(--accent);
  background: var(--tint);
}
.tokens span:hover {
  outline: 1px solid currentColor;
}
</style>
