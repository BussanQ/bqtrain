<script setup lang="ts">
import { languages, language, checkSpelling, spelling } from '../language'
defineProps<{ simple?: boolean }>()
</script>
<template>
  <label class="language-select">
    <span>界面语言</span>
    <select v-model="language" aria-label="界面语言">
      <option value="auto">跟随系统</option>
      <option v-for="item in languages" :key="item.id" :value="item.id">{{ item.name }}</option>
    </select>
  </label>
  <div v-if="!simple" class="between">
    <label class="row">
      <input type="checkbox" v-model="checkSpelling" />
      拼写检查
    </label>
    <select v-if="checkSpelling" aria-label="拼写检查语言" v-model="spelling">
      <option value="">系统默认</option>
      <option v-for="item in languages" :key="item.id" :value="item.id">{{ item.name }}</option>
    </select>
  </div>
</template>
<style scoped>
.language-select {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.language-select span {
  flex: 1;
  min-width: 82px;
  font-weight: 550;
}
select {
  width: auto;
  min-width: 100px;
  max-width: 158px;
}
</style>
