<script setup lang="ts">
import { computed } from 'vue'
import { modelSegments, type DeviceCapacity, type MemoryEstimate } from '../models/capacity'
import { bytes } from '../workspace/common'
import { label } from '../language'
const { plan, capacity } = defineProps<{ plan: MemoryEstimate; capacity?: DeviceCapacity }>()
const total = computed(() => Math.max(plan.total_bytes || 0, plan.weights_bytes || 0))
const parts = computed(() => modelSegments(plan, capacity?.total))
const tooltip = computed(() =>
  [
    ...parts.value.map((p) => label(p.label) + ' ' + bytes(p.size)),
    plan.n_ctx && label('上下文') + ' ' + plan.n_ctx.toLocaleString(),
    plan.missing_base && label('缺少基座模型'),
    !plan.kv_estimable && label('KV 缓存大小未知'),
    plan.drafter_kv_unsized && label('未计入草稿模型的缓存'),
    capacity?.total && label('设备总容量') + ' ' + bytes(capacity.total),
  ]
    .filter(Boolean)
    .join('\n')
)
</script>
<template>
  <span v-if="total > 0" class="space-meter" :title="tooltip" :aria-label="tooltip">
    <span class="meter">
      <i v-for="p in parts" :key="p.key" :class="p.key" :style="{ width: p.width + '%' }" />
    </span>
    <small :class="{ large: capacity?.total && total > capacity.total }">约 {{ bytes(total) }}</small>
  </span>
</template>
<style scoped>
.space-meter {
  display: flex;
  gap: 9px;
  align-items: center;
  color: var(--muted);
  min-width: 0;
}
.meter {
  height: 5px;
  min-width: 35px;
  max-width: 250px;
  flex: 1;
  background: var(--soft);
  border-radius: 4px;
  display: flex;
  overflow: hidden;
}
.meter i {
  background: var(--accent);
}
.meter .kv {
  background: #468aca;
}
.meter .draft {
  background: #9964c4;
}
.meter .other {
  background: #bb9140;
}
small {
  font-size: 11px;
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}
.large {
  color: var(--danger);
}
</style>
