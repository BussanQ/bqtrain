<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { useLoad, bytes } from '../workspace/common'
import { RefreshCw } from 'lucide-vue-next'

type Model = { id: string; pid: number; active: number; bytes: number }
type Plan = { resident: Model[]; jobs: unknown[]; available_bytes?: number; weight_bytes?: number }
const selected = defineModel<{ id: string; pid: number }[]>({ required: true })
const props = defineProps<{ model: string }>()
const plan = ref<Plan>()
const selectedBytes = computed(() => plan.value?.resident.filter(chosen).reduce((acc, m) => acc + m.bytes, 0) || 0)
const { reload, error, loading } = useLoad(async () => {
  const result = await api<Plan>('/api/resources/plan', { model_name: props.model })
  plan.value = result
  selected.value = result.resident.filter((row) => !row.active && chosen(row)).map(({ id, pid }) => ({ id, pid }))
})
watch(
  () => props.model,
  () => {
    selected.value = []
    void reload()
  }
)
function chosen(m: Model) {
  return selected.value.some((x) => x.id === m.id && x.pid === m.pid)
}
function toggle(m: Model) {
  selected.value = chosen(m)
    ? selected.value.filter((x) => x.id !== m.id)
    : [...selected.value, { id: m.id, pid: m.pid }]
}
</script>
<template>
  <section v-if="plan || error" class="panel ft-column compute-plan">
    <div class="ft-split">
      <h3>计算资源</h3>
      <button type="button" title="刷新资源计划" class="icon" :disabled="loading" @click="reload()">
        <RefreshCw :size="14" />
      </button>
    </div>
    <p v-if="error" class="ft-error">{{ error }}</p>
    <template v-if="plan">
      <dl class="ft-values">
        <dt>可用内存</dt>
        <dd>{{ bytes(plan.available_bytes || 0) }}</dd>
        <template v-if="plan.weight_bytes">
          <dt>权重大小</dt>
          <dd>{{ bytes(plan.weight_bytes) }}</dd>
        </template>
        <dt>计算任务</dt>
        <dd>{{ plan.jobs.length }}</dd>
      </dl>
      <template v-if="plan.resident.length">
        <p class="ft-note">勾选要在开始前卸载的模型。正在使用的模型会保留。</p>
        <label class="ft-check" v-for="m in plan.resident" :key="m.id">
          <input type="checkbox" :checked="chosen(m)" :disabled="m.active > 0" @change="toggle(m)" />
          <span class="truncate" :title="m.id">{{ m.id }}</span>
          <small>{{ m.active ? '忙碌' : bytes(m.bytes) }}</small>
        </label>
        <span v-if="selectedBytes" class="ft-note">预计回收 {{ bytes(selectedBytes) }}</span>
      </template>
    </template>
  </section>
</template>
<style scoped>
.compute-plan {
  margin-top: 12px;
}
.ft-check small {
  margin-left: auto;
  white-space: nowrap;
}
</style>
