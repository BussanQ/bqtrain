<script setup lang="ts">
import { computed } from 'vue'
import { budgetStatus, type Footprint } from './catalog'
import { fmt } from './metrics'
const props = defineProps<{ estimate?: Footprint; budget?: { key: keyof Footprint; limit?: number } }>()
const needed = computed(() => props.budget && props.estimate?.[props.budget.key])
const status = computed(() => budgetStatus(needed.value, props.budget?.limit))
</script>
<template>
  <span
    v-if="needed && budget"
    class="estimate"
    :class="status"
    title="按权重和优化器状态估算，不含激活值和临时工作区。实际需求受模型架构和训练参数影响。"
  >
    {{ budget.key === 'full' ? 'Full' : budget.key === 'qlora' ? 'QLoRA' : 'LoRA' }} ≈ {{ fmt(needed, 2) }} GiB
    <template v-if="budget.limit">/ {{ fmt(budget.limit, 1) }} GiB</template>
    <strong v-if="status === 'over'">预计超出显存</strong>
    <strong v-if="status === 'tight'">显存偏紧</strong>
  </span>
</template>
<style scoped>
.estimate {
  color: var(--muted);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}
.estimate.over {
  color: var(--danger);
}
.estimate.tight {
  color: var(--warning, var(--text));
}
</style>
