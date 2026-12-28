<script setup lang="ts">
import { ref, onMounted } from 'vue'
import { Folder, Plus, X } from 'lucide-vue-next'
import { api, pick, alertError, notify } from '../api'
import { restricted, user } from '../web'

const values = defineModel<{ id: string; token: string }[]>('items', { required: true })
const enabled = defineModel<boolean>('weights', { required: true })
const emit = defineEmits<{ insert: [value: string] }>()
const catalog = ref<{ id: string; display_name: string }[]>([])
const path = ref(''),
  alias = ref('')
onMounted(async () => {
  if (restricted.value || user.value?.owner === false) return
  try {
    const result = await api<{ embeddings: { id: string; display_name: string }[] }>(
      '/api/models/diffusion-embeddings'
    )
    catalog.value = result.embeddings
  } catch (e) {
    alertError(e)
  }
})
async function select() {
  try {
    path.value = (await pick('file', '选择文本嵌入权重')) || path.value
  } catch (e) {
    alertError(e)
  }
}
function add() {
  const id = path.value.trim()
  const token = '<' + alias.value.trim().replace(/^<|>$/g, '') + '>'
  if (
    !id ||
    !/^<[\p{L}\p{N}._-]{1,60}>$/u.test(token) ||
    values.value.some((row) => row.token === token) ||
    values.value.length >= 8
  ) {
    notify('请选择嵌入文件并输入唯一的触发词，最多添加 8 项。', 'error')
    return
  }
  values.value = [...values.value, { id, token }]
  emit('insert', token)
  path.value = alias.value = ''
}
</script>
<template>
  <details>
    <summary>提示词权重与文本嵌入</summary>
    <div class="stack">
      <label class="row">
        <input type="checkbox" v-model="enabled" />
        启用权重和长提示词
      </label>
      <small v-if="enabled">
        用 (光线:1.3) 或 (光线) 增强内容，[光线] 减弱。单独的 BREAK 开启下一段。加权和长提示词请逐张生成。
      </small>
      <template v-if="!restricted && user?.owner !== false">
        <label>嵌入文件</label>
        <div class="row">
          <input
            list="embedding-choices"
            aria-label="嵌入文件"
            v-model="path"
            placeholder="SafeTensors 文件路径"
          />
          <datalist id="embedding-choices">
            <option v-for="opt of catalog" :key="opt.id" :value="opt.id">{{ opt.display_name }}</option>
          </datalist>
          <button type="button" class="icon" @click="select" title="选择嵌入文件"><Folder :size="14" /></button>
        </div>
        <div class="row">
          <input
            v-model="alias"
            aria-label="触发词"
            placeholder="为这个嵌入定义触发词"
            maxlength="60"
            @keydown.enter.prevent="add"
          />
          <button type="button" class="icon" @click="add" title="插入触发词"><Plus :size="14" /></button>
        </div>
        <div v-for="(row, i) of values" :key="row.token" class="row">
          <button type="button" @click="emit('insert', row.token)">{{ row.token }}</button>
          <span class="truncate" :title="row.id">{{ row.id }}</span>
          <button type="button" class="icon" @click="values = values.filter((_, j) => j !== i)" title="移除嵌入">
            <X :size="14" />
          </button>
        </div>
      </template>
    </div>
  </details>
</template>
<style scoped>
small {
  color: var(--muted);
  line-height: 1.6;
}
input:not([type]) {
  min-width: 0;
  flex: 1;
}
</style>
