<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import { Star, Trash2, Check, Pencil } from 'lucide-vue-next'
import { api, confirmAction, notify } from '../api'
import { useAction, useLoad } from '../workspace/common'
import { query } from './catalog'
type Profile = { id: string; name: string; settings: Record<string, unknown> }
type Registry = { profiles: Profile[]; version: string; always: string; pinned: boolean }
const props = defineProps<{
  model: string
  options: () => Record<string, unknown>
  locked: boolean
  revision: number
}>()
const emit = defineEmits<{ select: [settings: Record<string, unknown>]; change: [] }>()
const endpoint = '/api/settings/model-profiles'
const value = ref<Registry>(),
  selected = ref(''),
  name = ref(''),
  editing = ref<'save' | 'rename' | ''>('')
const pinned = ref(false)
const active = computed(() => value.value?.profiles.find((p) => p.id === selected.value))
const { busy, perform } = useAction()
const { reload, error } = useLoad(async () => {
  const result = await api<Registry>(endpoint + '?' + query({ model_id: props.model }))
  value.value = result
  selected.value = result.always
})
watch(() => props.revision, reload)
function choose() {
  editing.value = ''
  name.value = ''
  emit('select', active.value?.settings || {})
}
function edit(kind: 'save' | 'rename') {
  if (kind === 'rename' && !active.value) return
  name.value = kind === 'rename' ? active.value?.name || '' : ''
  editing.value = kind
  pinned.value = false
}
function mutate(action: 'save' | 'remove' | 'rename' | 'pin' | 'unpin' | 'overwrite') {
  void perform(async () => {
    if (!value.value || props.locked) return
    if (
      action === 'remove' &&
      !(await confirmAction('移除「' + active.value?.name + '」？已运行的模型不受影响。'))
    )
      return
    if (action === 'overwrite' && !(await confirmAction('使用当前参数覆盖「' + active.value?.name + '」？')))
      return
    const settings = ['save', 'overwrite'].includes(action) ? props.options() : undefined
    const prev = selected.value
    const result = await api<Registry>(endpoint, {
      model_id: props.model,
      version: value.value.version,
      id: action === 'save' ? undefined : selected.value,
      action: action === 'overwrite' ? 'save' : action,
      name: action === 'overwrite' ? active.value?.name : name.value.trim(),
      settings,
      always: action === 'save' && pinned.value,
    })
    value.value = result
    selected.value = action === 'save' ? result.profiles.at(-1)?.id || '' : action === 'remove' ? '' : prev
    editing.value = ''
    if (action === 'remove') choose()
    emit('change')
    notify(
      action === 'pin'
        ? '快捷加载将始终采用这组设置。'
        : action === 'unpin'
          ? '下次将使用最近成功加载的参数。'
          : '模型运行设置已更新。'
    )
  })
}
</script>
<template>
  <div v-if="error" class="error-box">
    {{ error }}
    <button class="link" @click="reload">重新读取</button>
  </div>
  <fieldset v-else-if="value" class="profiles" :disabled="locked || busy">
    <div class="wrap-row">
      <select
        v-model="selected"
        aria-label="此模型的运行设置"
        class="push"
        @change="choose"
        @keydown.f2.prevent="edit('rename')"
        @keydown.delete.prevent="active && mutate('remove')"
      >
        <option value="">当前参数</option>
        <option v-for="item of value.profiles" :key="item.id" :value="item.id">
          {{ item.name }}{{ value.always === item.id ? ' · 始终加载' : '' }}
        </option>
      </select>
      <button type="button" class="secondary" @click="edit('save')">另存设置</button>
      <template v-if="active">
        <button type="button" class="secondary" @click="mutate('overwrite')">覆盖</button>
        <button type="button" class="icon" title="重命名此设置 (F2)" @click="edit('rename')">
          <Pencil :size="15" />
        </button>
        <button type="button" class="icon" title="删除此设置 (Del)" @click="mutate('remove')">
          <Trash2 :size="15" />
        </button>
        <button
          type="button"
          class="row"
          :aria-pressed="value.always === selected"
          @click="mutate(value.always === selected ? 'unpin' : 'pin')"
        >
          <Star :size="14" :fill="value.always === selected ? 'currentColor' : 'none'" />
          {{ value.always === selected ? '取消固定' : '始终加载' }}
        </button>
      </template>
      <button type="button" v-else-if="value.pinned" @click="mutate('unpin')">取消固定偏好</button>
    </div>
    <form class="wrap-row" v-if="editing" @submit.prevent="mutate(editing || 'save')">
      <input
        v-model="name"
        class="push"
        aria-label="运行设置名称"
        placeholder="例如，长上下文"
        maxlength="72"
        required
      />
      <label v-if="editing === 'save'" class="row">
        <input type="checkbox" v-model="pinned" />
        始终使用此设置
      </label>
      <button type="button" @click="editing = ''">取消</button>
      <button class="secondary" :disabled="!name.trim()">
        <Check :size="15" />
        {{ editing === 'rename' ? '确认重命名' : '保存设置' }}
      </button>
    </form>
    <p class="hint">
      {{
        value.pinned ? '已固定加载偏好。临时调整不覆盖固定设置。' : '下次快捷加载会采用最近在此成功加载的参数。'
      }}
    </p>
  </fieldset>
</template>
<style scoped>
.profiles {
  padding: 0;
  margin: 0 0 14px;
  border: none;
  min-width: 0;
}
.profiles select {
  min-width: 135px;
  max-width: 100%;
}
.profiles form {
  margin-top: 10px;
}
.profiles p {
  margin: 6px 0;
}
</style>
