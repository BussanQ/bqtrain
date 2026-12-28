<script setup lang="ts">
import { computed } from 'vue'
import { Grid2X2 } from 'lucide-vue-next'
type Axis = { field: string; text: string; index: number }
const props = defineProps<{ x: Axis; y: Axis; pipeline: boolean; loras: { id: string; weight: number }[] }>()
const enabled = defineModel<boolean>({ required: true })
const options = computed(() => [
  ['steps', '采样步数', '8, 12, 20'],
  ['guidance', '引导强度', '3, 5, 7'],
  ['seed', '种子', '17, 23, 31'],
  ['prompt_sr', '替换提示词', 'red, blue'],
  ['sampler', '采样器', 'euler, dpmpp_2m'],
  ['schedule_type', '调度器', 'uniform, karras'],
  ['strength', '重绘强度', '0.4, 0.8'],
  ['clip_skip', '跳过 CLIP 层数', '1, 2'],
  ['cfg_rescale', 'CFG 重缩放', '0.1, 0.5'],
  ...(props.loras.length ? [['lora_weight', 'LoRA 权重', '0.4, 0.8']] : []),
  ...(props.pipeline
    ? [
        ['shift', '固定偏移', '1, 3'],
        ['base_shift', '基础偏移', '0.5, 0.8'],
        ['max_shift', '最大偏移', '1, 1.5'],
        ['variation_seed', '变体种子', '4, 19'],
        ['variation_strength', '变体强度', '0.2, 0.6'],
      ]
    : []),
])
const axes = computed(() => [props.x, props.y])
const n = computed(() =>
  axes.value.reduce(
    (total, axis) => total * (axis.field ? axis.text.split(/[,，\n]/).filter((x) => x.trim()).length : 1),
    1
  )
)
function change(a: Axis) {
  a.text = options.value.find((i) => i[0] === a.field)?.[2] || ''
}
</script>
<template>
  <div class="stack plot">
    <label class="row">
      <input v-model="enabled" type="checkbox" />
      <Grid2X2 :size="14" />
      参数对照网格
    </label>
    <template v-if="enabled">
      <div class="axis" v-for="(axis, i) of axes" :key="i">
        <select :aria-label="i ? '纵轴' : '横轴'" v-model="axis.field" @change="change(axis)">
          <option v-if="i" value="">不设纵轴</option>
          <option v-for="[key, name] of options" :value="key" :key="key">
            {{ i ? '纵' : '横' }} · {{ name }}
          </option>
        </select>
        <input
          v-if="axis.field"
          v-model="axis.text"
          :aria-label="i ? '纵轴值' : '横轴值'"
          placeholder="多个值用逗号分隔"
        />
        <select v-if="axis.field === 'lora_weight'" v-model.number="axis.index" aria-label="对照适配器">
          <option v-for="(l, j) in loras" :key="l.id" :value="j">{{ l.id }}</option>
        </select>
      </div>
      <small :class="{ danger: n > 64 || !n }">
        共 {{ n }} 个组合，最多 64 个。每格保存原图，另存一张对照总览。未指定种子时，整组使用同一个随机种子。
      </small>
      <small v-if="axes.some((a) => a.field === 'prompt_sr')">
        第一项应与提示词中的原文相同，其余项依次替换它。
      </small>
    </template>
  </div>
</template>
<style scoped>
.plot small {
  font-size: 12px;
  color: var(--muted);
  line-height: 1.6;
}
.plot .danger {
  color: var(--danger);
}
.axis {
  display: grid;
  grid-template-columns: minmax(108px, 42%) minmax(0, 1fr);
  gap: 8px;
}
.axis > * {
  min-width: 0;
}
.axis > *:nth-child(3) {
  grid-column: 1/-1;
}
</style>
