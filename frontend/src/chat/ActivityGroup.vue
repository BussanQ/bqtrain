<script setup lang="ts">
import { Layers } from 'lucide-vue-next'
defineProps<{ count: number; expanded: boolean }>()
</script>
<template>
  <details v-if="count > 1" class="activity-group" :open="expanded">
    <summary>
      <Layers :size="14" />
      思考与工具活动
      <span>{{ count }}</span>
    </summary>
    <div><slot /></div>
  </details>
  <slot v-else />
</template>
<style scoped>
summary {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--muted);
  font-size: 13px;
  cursor: pointer;
  padding: 5px 0;
}
summary span {
  border-radius: 7px;
  background: var(--soft);
  padding: 0 6px;
}
.activity-group > div {
  display: grid;
  gap: 10px;
  margin: 8px 0;
  padding-left: 14px;
  border-left: 2px solid var(--border);
}
</style>
