<script setup lang="ts">
import { label as translateUI } from '../words'
import { ref } from 'vue'
import { ArrowDown, ArrowUp, Plus, Trash2 } from 'lucide-vue-next'
import CatalogDialog from './CatalogDialog.vue'
import RecipeJson from './RecipeJson.vue'
import { clone, uniqueName, type Processor, type RecipePayload } from './recipe'
const props = defineProps<{ payload: RecipePayload }>()
const emit = defineEmits<{ close: []; save: [processors: Processor[]] }>()
const items = ref(clone(props.payload.recipe.processors))
const columns = [
  ...(props.payload.ui.seed_columns || []),
  ...props.payload.recipe.columns.filter((c) => !c.drop).map((c) => c.name),
]
const form = ref<HTMLFormElement>()
const error = ref('')
function add(type: string) {
  const name = uniqueName(type, [...columns, ...items.value.map((i) => i.name)])
  if (type === 'schema_transform') {
    const value = (index: number) => (columns[index] ? '{{ ' + columns[index] + ' }}' : '')
    items.value.push({
      name,
      processor_type: type,
      template: {
        messages: [
          { role: 'user', content: value(0) },
          { role: 'assistant', content: value(1) },
        ],
      },
    })
  } else items.value.push({ name, processor_type: type, column_names: [] })
}
function move(i: number, offset: number) {
  const [p] = items.value.splice(i, 1)
  items.value.splice(i + offset, 0, p)
}
function save() {
  if (!form.value?.reportValidity()) return
  const used = [...columns]
  for (const p of items.value) {
    if (!p.name || uniqueName(p.name, used) !== p.name) {
      error.value = '请使用独立且不重复的名称。'
      return
    }
    if (p.processor_type === 'drop_columns' && !p.column_names?.length) {
      error.value = '请选择要移除的列。'
      return
    }
    used.push(p.name)
  }
  emit('save', clone(items.value))
}
</script>
<template>
  <CatalogDialog title="数据后处理" :width="650" @close="emit('close')">
    <form ref="form" class="stack" @submit.prevent="save">
      <div class="wrap-row">
        <button type="button" class="secondary" @click="add('schema_transform')">
          <Plus :size="15" />
          转换结构
        </button>
        <button type="button" class="secondary" @click="add('drop_columns')">
          <Plus :size="15" />
          移除列
        </button>
      </div>
      <p class="hint">
        用 Jinja 模板把字段映射成新结构，例如训练所需的 messages 对话数组。每个结构转换结果单独保存，原始列可保留。
      </p>
      <div v-if="columns.length" class="wrap-row">
        <span class="pill" v-for="c in columns" :key="c">{{ c }}</span>
      </div>
      <section v-for="(p, i) in items" :key="i" class="stack">
        <div class="row">
          <b>{{ p.processor_type === 'drop_columns' ? '移除列' : '转换结构' }}</b>
          <input required v-model.trim="p.name" aria-label="处理器名称" class="push" />
          <button type="button" class="icon" title="上移" :disabled="!i" @click="move(i, -1)">
            <ArrowUp :size="15" />
          </button>
          <button type="button" class="icon" title="下移" :disabled="i === items.length - 1" @click="move(i, 1)">
            <ArrowDown :size="15" />
          </button>
          <button type="button" class="icon danger" title="移除" @click="items.splice(i, 1)">
            <Trash2 :size="15" />
          </button>
        </div>
        <RecipeJson
          v-if="p.processor_type === 'schema_transform'"
          v-model="p.template"
          label="输出模板"
          :rows="9"
        />
        <div v-else-if="p.processor_type === 'drop_columns'" class="wrap-row">
          <label v-for="c in columns" :key="c" class="check">
            <input type="checkbox" :value="c" v-model="p.column_names" />
            {{ c }}
          </label>
        </div>
        <RecipeJson v-else v-model="items[i]" />
      </section>
      <div v-if="error" class="error-box">{{ translateUI(error) }}</div>
    </form>
    <template #footer>
      <button @click="emit('close')">取消</button>
      <button class="primary" @click="save">应用后处理</button>
    </template>
  </CatalogDialog>
</template>
<style scoped>
section {
  border-top: var(--cat-line);
  padding-top: 15px;
}
</style>
