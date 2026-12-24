<script setup lang="ts">
import { RefreshCw } from 'lucide-vue-next'
defineProps<{ title: string; loading: boolean; errors: Record<string, string> }>()
defineEmits<{ refresh: [] }>()
</script>
<template>
  <div class="between">
    <h2>{{ title }}</h2>
    <button class="icon" title="刷新设置" :disabled="loading" @click="$emit('refresh')">
      <RefreshCw :size="15" :class="{ spin: loading }" />
    </button>
  </div>
  <details class="failure" v-if="Object.keys(errors).length">
    <summary>部分选项不可用</summary>
    <p v-for="(error, key) in errors">{{ key }} · {{ error }}</p>
  </details>
</template>
