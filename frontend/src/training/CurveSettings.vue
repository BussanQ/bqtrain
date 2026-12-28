<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { SlidersHorizontal } from 'lucide-vue-next'
import { api, notify } from '../api'
import { label } from '../words'
import { defaultCurves, type CurveSettings } from './curve'
const settings = defineModel<CurveSettings>({ required: true })
const endpoint = '/api/settings/training-charts'
const axes = [
  ['loss', '损失轴'],
  ['grad_norm', '梯度范数轴'],
  ['lr', '学习率轴'],
] as const
const saving = ref(false),
  problem = ref('')
const valid = computed(
  () =>
    Number.isSafeInteger(settings.value.window) &&
    settings.value.window >= 0 &&
    settings.value.window <= 1000000 &&
    (settings.value.raw || settings.value.smooth)
)
onMounted(async () => {
  const initial = JSON.stringify(settings.value)
  try {
    const next = await api<CurveSettings>(endpoint)
    if (JSON.stringify(settings.value) === initial) settings.value = next
  } catch {
    problem.value = label('图表偏好暂时无法读取，已使用默认值。')
  }
})
async function save() {
  if (!valid.value || saving.value) return
  saving.value = true
  try {
    await api(endpoint, settings.value, 'PUT')
    problem.value = ''
    notify('已保存图表设置')
  } catch (e) {
    problem.value = String(e)
  } finally {
    saving.value = false
  }
}
</script>
<template>
  <details class="curves">
    <summary class="ft-row">
      <SlidersHorizontal :size="15" />
      图表设置
    </summary>
    <div class="curve-body">
      <div class="ft-row range">
        <label>
          最近步数
          <input type="number" min="0" max="1000000" step="1" v-model.number="settings.window" />
        </label>
        <div class="ft-pills">
          <button
            type="button"
            v-for="n in [0, 100, 500, 1000]"
            :key="n"
            :class="{ active: settings.window === n }"
            @click="settings.window = n"
          >
            {{ n || '全部' }}
          </button>
        </div>
      </div>
      <div class="ft-wrap">
        <label class="ft-check">
          <input type="checkbox" v-model="settings.raw" :disabled="!settings.smooth" />
          显示原始损失
        </label>
        <label class="ft-check">
          <input type="checkbox" v-model="settings.smooth" :disabled="!settings.raw" />
          显示平滑损失
        </label>
        <label class="ft-check">
          <input type="checkbox" v-model="settings.average" />
          显示平均线
        </label>
      </div>
      <label class="smoothing">
        指数平滑系数
        <input
          type="range"
          v-model.number="settings.smoothing"
          min="0"
          max="0.99"
          step="0.01"
          :disabled="!settings.smooth"
        />
        <output>{{ settings.smoothing.toFixed(2) }}</output>
      </label>
      <div class="axis" v-for="[key, title] in axes" :key="key">
        <b>{{ label(title) }}</b>
        <select :aria-label="label(title)" v-model="settings[key].log">
          <option :value="false">线性</option>
          <option :value="true">对数</option>
        </select>
        <select :aria-label="label(title) + ' · ' + label('异常值')" v-model="settings[key].clip">
          <option :value="0">不裁剪</option>
          <option :value="99">裁剪 p99</option>
          <option :value="95">裁剪 p95</option>
        </select>
      </div>
      <p class="ft-note">平均线使用显示范围内的原始数据。对数轴跳过非正值。裁剪只影响图表，导出的数据保留原值。</p>
      <p class="ft-note" v-if="!valid">步数限 0 到 1000000，0 表示全部。</p>
      <p class="ft-note" role="alert" v-if="problem">{{ problem }}</p>
      <div class="ft-row">
        <button type="button" class="secondary" @click="settings = defaultCurves()">恢复默认值</button>
        <button type="button" class="primary" :disabled="saving || !valid" @click="save">保存图表设置</button>
      </div>
    </div>
  </details>
</template>
<style scoped>
.curves {
  font-size: 13px;
}
.curves summary {
  cursor: pointer;
  color: var(--muted);
  width: fit-content;
}
.curve-body {
  display: grid;
  gap: 14px;
  background: var(--soft);
  border-radius: 10px;
  margin-top: 8px;
  padding: 14px;
}
.range {
  flex-wrap: wrap;
}
.range label,
.smoothing {
  display: flex;
  align-items: center;
  gap: 10px;
}
.range input {
  width: 106px;
}
.smoothing input {
  min-width: 0;
  flex: 1;
}
.smoothing output {
  font-variant-numeric: tabular-nums;
}
.axis {
  display: grid;
  grid-template-columns: 1fr minmax(66px, 1fr) minmax(92px, 1.2fr);
  align-items: center;
  gap: 6px;
}
.axis select {
  min-width: 0;
  width: 100%;
}
</style>
