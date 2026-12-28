<script setup lang="ts">
import { ref, computed, reactive, onMounted, onBeforeUnmount, onDeactivated } from 'vue'
import { WandSparkles } from 'lucide-vue-next'
import { useModels } from './models'
import { modelKey } from './protocol'
import { compose, type ComposeKind } from './compose'
import type { Person } from './people'
import { alertError } from '../api'
const props = defineProps<{ kind: ComposeKind; text: string; instructions?: string; label: string }>()
const emit = defineEmits<{ done: [{ text: string; draft?: Person }] }>()
const models = reactive(useModels())
const selection = ref('')
const chosen = computed(() => models.choices.find((x) => modelKey(x) === selection.value))
const busy = ref(false)
let run: AbortController | undefined
onMounted(async () => {
  await models.refresh()
  const active = models.local.find((m) => m.loaded)
  if (active) selection.value = modelKey(active)
})
function stop() {
  run?.abort()
}
onBeforeUnmount(stop)
onDeactivated(stop)
async function generate() {
  const model = chosen.value
  if (!model || busy.value || !props.text.trim()) return
  const ctrl = new AbortController()
  run = ctrl
  busy.value = true
  try {
    if (!model.provider && !models.loaded(model) && !(await models.load(model))) return
    if (ctrl.signal.aborted) return
    const result = await compose(model, props.kind, props.text, props.instructions || '', ctrl.signal)
    if (result && !ctrl.signal.aborted) emit('done', result)
  } catch (e) {
    if (!ctrl.signal.aborted) alertError(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <div class="row draft-model">
    <select v-model="selection" aria-label="起草模型" :disabled="busy">
      <option value="">选择起草模型</option>
      <option v-for="m in models.choices" :value="modelKey(m)" :key="modelKey(m)">
        {{ m.provider?.display_name || '本机' }} · {{ m.name }} {{ m.quant || '' }}
      </option>
    </select>
    <button v-if="busy" type="button" class="secondary" @click="stop">取消起草</button>
    <button v-else type="button" :disabled="!chosen || !text.trim()" class="secondary" @click="generate">
      <WandSparkles :size="14" />
      {{ label }}
    </button>
  </div>
</template>
<style scoped>
.draft-model select {
  flex: 1;
  min-width: 0;
}
</style>
