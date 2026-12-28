<script setup lang="ts">
import { Plus, Trash2 } from 'lucide-vue-next'
import { label } from '../words'
import type { DraftQuestion } from './decision'
const q = defineModel<DraftQuestion>({ required: true })
defineProps<{ index: number; remove: boolean }>()
defineEmits<{ remove: [] }>()
</script>
<template>
  <div class="question ft-column">
    <div class="ft-split">
      <b>问题 {{ index + 1 }}</b>
      <button type="button" v-if="remove" @click="$emit('remove')" class="ft-link">移除问题</button>
    </div>
    <div class="ft-grid">
      <label class="ft-label">
        问题标识
        <input v-model="q.id" maxlength="128" spellcheck="false" />
      </label>
      <label class="ft-label">
        问题类型
        <select v-model="q.kind">
          <option value="choice">选择题</option>
          <option value="score">等级评分</option>
          <option value="noul">真假判断</option>
        </select>
      </label>
    </div>
    <label class="ft-label">
      问题说明
      <textarea v-model="q.instructions" rows="2" placeholder="描述希望模型判断的内容" />
    </label>
    <template v-if="q.kind === 'choice'">
      <p class="ft-note">选择一个答案，返回各选项的概率。</p>
      <div class="choice" v-for="(item, n) in q.options" :key="n">
        <input v-model="item.name" placeholder="选项名称" :aria-label="label('选项名称') + ' ' + (n + 1)" />
        <input v-model="item.description" placeholder="何时选择" :aria-label="label('选项说明') + ' ' + (n + 1)" />
        <button
          type="button"
          class="icon"
          :aria-label="label('移除选项') + ' ' + (n + 1)"
          :disabled="q.options.length <= 2"
          @click="q.options.splice(n, 1)"
        >
          <Trash2 :size="14" />
        </button>
      </div>
      <button
        type="button"
        class="ft-link"
        :disabled="q.options.length >= 64"
        @click="q.options.push({ name: '', description: '' })"
      >
        <Plus :size="14" />
        添加选项
      </button>
    </template>
    <template v-else-if="q.kind === 'score'">
      <p class="ft-note">从低到高填写 2 至 10 个等级，分值从 0 开始。</p>
      <div class="level" v-for="(_, n) in q.levels" :key="n">
        <b>{{ n }}</b>
        <input v-model="q.levels[n]" :aria-label="label('评分等级') + ' ' + n" placeholder="等级说明" />
        <button
          type="button"
          class="icon"
          :aria-label="label('移除等级') + ' ' + n"
          :disabled="q.levels.length <= 2"
          @click="q.levels.splice(n, 1)"
        >
          <Trash2 :size="14" />
        </button>
      </div>
      <button type="button" class="ft-link" :disabled="q.levels.length >= 10" @click="q.levels.push('')">
        <Plus :size="14" />
        添加等级
      </button>
    </template>
    <div class="ft-grid" v-else>
      <label class="ft-label">
        判断为真的条件（可选）
        <input v-model="q.yes" />
      </label>
      <label class="ft-label">
        判断为假的条件（可选）
        <input v-model="q.no" />
      </label>
    </div>
  </div>
</template>
<style scoped>
.question {
  border: 1px solid var(--line);
  border-radius: 12px;
  padding: 12px;
  gap: 10px;
}
.choice,
.level {
  display: grid;
  gap: 7px;
  align-items: center;
  grid-template-columns: minmax(55px, 1fr) minmax(72px, 2fr) auto;
}
.level {
  grid-template-columns: 24px minmax(0, 1fr) auto;
}
</style>
