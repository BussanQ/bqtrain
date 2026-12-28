<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { availableSkills, type AvailableSkill } from './skills'
import { BookOpen } from 'lucide-vue-next'
const props = defineProps<{ text: string; project: string; caret: number }>()
const emit = defineEmits<{ select: [string, number] }>()
const list = ref<AvailableSkill[]>([]),
  index = ref(0),
  hidden = ref('')
const token = computed(() =>
  props.text
    .slice(0, props.caret)
    .match(/(?:^|\s)(@[a-z0-9-]*)$|^\s*(\/[a-z0-9-]*)$/)?.[0]
    .trim()
)
const options = computed(() =>
  !token.value || hidden.value === token.value
    ? []
    : list.value.filter((x) => x.name.startsWith(token.value!.slice(1))).slice(0, 7)
)
watch(
  () => [props.project, !!token.value] as const,
  async ([project, active], _, clean) => {
    list.value = []
    if (!active) return
    let alive = true
    clean(() => {
      alive = false
    })
    const docs = await availableSkills(project).catch(() => [])
    if (alive) list.value = docs
  },
  { immediate: true }
)
watch(token, () => {
  index.value = 0
  hidden.value = ''
})
function choose(skill: AvailableSkill) {
  if (!token.value) return
  const before = props.text.slice(0, props.caret - token.value.length) + token.value[0] + skill.name + ' '
  emit('select', before + props.text.slice(props.caret), before.length)
}
function key(e: KeyboardEvent) {
  if (!options.value.length || e.altKey || e.ctrlKey || e.metaKey || e.shiftKey) return false
  if (e.key === 'Escape') hidden.value = token.value || ''
  else if (e.key === 'ArrowDown' || e.key === 'ArrowUp')
    index.value = (index.value + (e.key === 'ArrowDown' ? 1 : -1) + options.value.length) % options.value.length
  else if (e.key === 'Tab' || e.key === 'Enter') choose(options.value[index.value]!)
  else return false
  e.preventDefault()
  return true
}
defineExpose({ key })
</script>
<template>
  <div v-if="options.length" class="skill-menu" role="listbox" aria-label="可用技能">
    <button
      v-for="(row, i) of options"
      :key="row.name"
      role="option"
      :aria-selected="index === i"
      @mouseenter="index = i"
      @mousedown.prevent
      @click.prevent="choose(row)"
    >
      <BookOpen :size="14" />
      <b>{{ token?.[0] }}{{ row.name }}</b>
      <span class="truncate">{{ row.description }}</span>
    </button>
  </div>
</template>
<style scoped>
.skill-menu {
  position: absolute;
  z-index: 8;
  bottom: calc(100% + 5px);
  left: 0;
  right: 0;
  border: 1px solid var(--border);
  border-radius: 13px;
  padding: 6px;
  background: var(--surface);
  box-shadow: 0 8px 26px #0002;
  max-height: 28vh;
  overflow: auto;
}
.skill-menu button {
  width: 100%;
  justify-content: flex-start;
  gap: 9px;
  font-size: 13px;
}
.skill-menu button[aria-selected='true'] {
  background: var(--hover);
}
.skill-menu span {
  color: var(--muted);
}
</style>
