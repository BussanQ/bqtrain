<script setup lang="ts">
import type { Component } from 'vue'
import { Inbox, Loader2 } from 'lucide-vue-next'
defineProps<{ title: string; info?: string; icon?: Component; loading?: boolean }>()
</script>
<template>
  <div class="blank">
    <div class="glyph">
      <Loader2 v-if="loading" class="spin" :size="23" />
      <component v-else :is="icon || Inbox" :size="25" />
    </div>
    <h2>{{ loading ? '正在读取…' : title }}</h2>
    <p v-if="!loading && info">{{ info }}</p>
    <div v-if="!loading && $slots.default" class="row"><slot /></div>
  </div>
</template>
<style scoped>
.blank {
  display: flex;
  flex-direction: column;
  justify-content: center;
  align-items: center;
  text-align: center;
  gap: 10px;
  padding: 60px 22px;
  min-height: 280px;
}
.glyph {
  width: 52px;
  height: 52px;
  display: grid;
  place-items: center;
  border-radius: 17px;
  color: var(--accent);
  background: var(--tint);
  margin-bottom: 7px;
}
.blank p {
  color: var(--muted);
  max-width: 420px;
  font-size: 13px;
  line-height: 1.7;
}
.row {
  margin-top: 8px;
}
</style>
