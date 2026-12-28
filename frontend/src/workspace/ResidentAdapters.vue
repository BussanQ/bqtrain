<script setup lang="ts">
import { ref, watch } from 'vue'
import { api, notify } from '../api'
import { remote } from '../web'
import { useAction } from './common'
type Entry = { id: number; name: string; scale: number }
const props = defineProps<{ id: string; pid: number; version: string; items: Entry[]; locked: boolean }>()
const emit = defineEmits<{ saved: [] }>()
const entries = ref<Entry[]>([])
watch(
  () => props.version,
  () => (entries.value = props.items.map((a) => ({ ...a }))),
  { immediate: true }
)
const { busy, perform } = useAction()
function save() {
  void perform(async () => {
    try {
      if (entries.value.some((a) => !Number.isFinite(a.scale))) throw new Error('每个强度都必须为数字')
      await api(
        '/api/inference/adapters',
        {
          id: props.id,
          pid: props.pid,
          version: props.version,
          adapters: entries.value.map((a) => ({ id: a.id, scale: a.scale })),
        },
        'PUT'
      )
      notify('已更新当前进程的 LoRA 强度。')
    } finally {
      emit('saved')
    }
  })
}
</script>
<template>
  <details>
    <summary>已附加的 LoRA · {{ items.length }}</summary>
    <p class="hint">调整影响此进程接下来的所有请求。强度设为 0 可停用该适配器。重新加载时使用模型偏好中的强度。</p>
    <form @submit.prevent="save" class="stack">
      <label class="between" v-for="entry in entries" :key="entry.id">
        <span class="truncate">{{ entry.name }}</span>
        <input
          type="number"
          v-model.number="entry.scale"
          step="any"
          required
          :disabled="busy || remote || locked"
        />
      </label>
      <div class="row" v-if="!remote">
        <button type="button" :disabled="busy || locked" @click="entries.forEach((a) => (a.scale = 0))">
          全部停用
        </button>
        <button
          class="secondary"
          :disabled="busy || locked || entries.every((a, i) => items[i]?.scale === a.scale)"
        >
          应用强度
        </button>
      </div>
    </form>
  </details>
</template>
<style scoped>
details {
  margin-top: 12px;
}
summary {
  cursor: pointer;
}
form input {
  width: 90px;
  flex: none;
}
</style>
