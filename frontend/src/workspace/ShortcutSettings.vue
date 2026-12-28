<script setup lang="ts">
import { computed, onDeactivated, onBeforeUnmount, ref } from 'vue'
import { Keyboard, Plus, RotateCcw, Search, X } from 'lucide-vue-next'
import { confirmAction, notify } from '../api'
import { label } from '../language'
import { browserMode } from '../web'
import {
  captureKeys,
  commands,
  displayKey,
  macKeys,
  refreshCommands,
  writeCommand,
  type Command,
} from '../shortcuts'
import { errorText, useLoad } from './common'
const search = ref(''),
  group = ref(''),
  comboSearch = ref(false),
  recording = ref(''),
  index = ref(-1)
const busy = ref(false),
  issue = ref('')
const { error, loading, reload } = useLoad(async () => {
  if (!commands.value.length) await refreshCommands()
})
const groups = computed(() => [...new Set(commands.value.map((c) => c.group))])
const filtered = computed(() =>
  commands.value.filter((c) => {
    if (group.value && group.value !== c.group) return false
    const term = search.value.trim().toLowerCase()
    if (!term) return true
    if (comboSearch.value) return c.keys.some((k) => displayKey(k).toLowerCase() === term)
    return [label(c.label), label(c.group), c.label, c.group, c.id, ...c.keys.map(displayKey)]
      .join(' ')
      .toLowerCase()
      .includes(term)
  })
)
function stop() {
  recording.value = ''
  index.value = -1
  captureKeys.value = undefined
}
function resetSearch() {
  stop()
  comboSearch.value = !comboSearch.value
  search.value = ''
}
function searchByKey() {
  if (!comboSearch.value) return
  recording.value = 'search'
  captureKeys.value = (key) => {
    if (key === 'Escape') {
      stop()
      return
    }
    if (key) search.value = displayKey(key)
  }
}
function listen(command: Command, n = -1) {
  if (busy.value) return
  issue.value = ''
  recording.value = command.id
  index.value = n
  captureKeys.value = (key, event) => {
    if (key === 'Escape' && command.id !== 'stopGeneration') {
      stop()
      return
    }
    if (event.getModifierState?.('AltGraph') && !macKeys.value) {
      issue.value = '不支持 AltGraph 组合键'
      return
    }
    if (!macKeys.value && event.metaKey) {
      issue.value = '此平台不支持系统徽标键'
      return
    }
    if (!key) return
    const target = commands.value.find((c) => c.keys.some((k, i) => k === key && (c.id !== command.id || i !== n)))
    if (target) {
      issue.value = displayKey(key) + ' 已用于「' + label(target.label) + '」，请先移除该绑定。'
      return
    }
    const next = [...command.keys]
    if (n < 0) next.push(key)
    else next[n] = key
    void update(command.id, next)
  }
}
async function update(id: string, keys?: string[]) {
  if (busy.value) return
  stop()
  if (
    !id &&
    !(await confirmAction('仅重置当前账户在此平台的快捷键，已自定义的组合将被清除。', '恢复默认快捷键？'))
  )
    return
  busy.value = true
  issue.value = ''
  try {
    await writeCommand(id, keys)
    notify(id ? '快捷键已保存' : '已恢复默认快捷键')
  } catch (e) {
    issue.value = errorText(e)
    await refreshCommands().catch(() => {})
  } finally {
    busy.value = false
  }
}
onBeforeUnmount(stop)
onDeactivated(stop)
</script>
<template>
  <div class="stack shortcuts">
    <section class="panel stack">
      <div class="between">
        <h2>键盘快捷键</h2>
        <button class="secondary" :disabled="busy" @click="update('')">
          <RotateCcw :size="14" />
          全部重置
        </button>
      </div>
      <p class="hint">
        为当前账户的 {{ macKeys ? 'macOS' : '非 macOS' }}
        {{
          browserMode ? '网页' : '桌面'
        }}端设置快捷键。点击组合键重新录制，可为每项操作添加最多四组。部分浏览器和系统会优先处理自己的快捷键。
      </p>
      <div class="tools">
        <input
          v-model="search"
          type="search"
          :readonly="comboSearch"
          :aria-label="comboSearch ? '按键查找' : '查找动作'"
          :placeholder="comboSearch ? '在此按下组合键' : '按动作或名称筛选'"
          @focus="searchByKey"
          @click="searchByKey"
          @blur="recording === 'search' && stop()"
        />
        <button class="secondary" @click="resetSearch">
          <component :is="comboSearch ? Search : Keyboard" :size="15" />
          {{ comboSearch ? '按名称查找' : '按键查找' }}
        </button>
        <select v-model="group" aria-label="快捷键类别" @change="stop">
          <option value="">所有动作</option>
          <option v-for="name in groups" :key="name" :value="name">{{ label(name) }}</option>
        </select>
      </div>
      <div v-if="recording && recording !== 'search'" class="between record">
        <span>等待按键 · {{ label(commands.find((c) => c.id === recording)?.label || '') }}</span>
        <button class="secondary" @click="stop">取消录制</button>
      </div>
      <div v-if="issue || error" role="alert" class="issue">
        {{ issue || error }}
        <button v-if="error" @click="reload">重试</button>
      </div>
      <p v-if="!loading && !filtered.length" class="hint">没有匹配的快捷键。</p>
      <div v-for="name in groups" :key="name">
        <h3 v-if="filtered.some((v) => v.group === name)">{{ label(name) }}</h3>
        <div
          v-for="command in filtered.filter((c) => c.group === name)"
          :key="command.id"
          class="binding between"
          :class="{ active: recording === command.id }"
          :data-command="command.id"
        >
          <span>{{ label(command.label) }}</span>
          <div class="tools">
            <div class="key" v-for="(combo, n) in command.keys" :key="combo">
              <button :title="'更改 ' + label(command.label)" :disabled="busy" @click="listen(command, n)">
                <kbd>{{ recording === command.id && index === n ? '等待输入…' : displayKey(combo) }}</kbd>
              </button>
              <button
                :title="'移除 ' + displayKey(combo)"
                :disabled="busy"
                @click="
                  update(
                    command.id,
                    command.keys.filter((k) => k !== combo)
                  )
                "
              >
                <X :size="12" />
              </button>
            </div>
            <button
              class="icon"
              :title="'添加快捷键 ' + label(command.label)"
              :disabled="busy || command.keys.length >= 4"
              @click="listen(command)"
            >
              <Plus :size="14" />
            </button>
            <button
              class="icon"
              :title="'重置 ' + label(command.label)"
              :disabled="busy || command.keys.join(' ') == command.defaults.join(' ')"
              @click="update(command.id)"
            >
              <RotateCcw :size="14" />
            </button>
          </div>
        </div>
      </div>
    </section>
  </div>
</template>
<style scoped>
.shortcuts {
  font-size: 13px;
}
h3 {
  color: var(--muted);
  margin: 5px 0 10px;
}
.binding {
  padding: 8px 0;
  border-top: 1px solid var(--border);
  flex-wrap: wrap;
  min-height: 45px;
  gap: 5px;
}
.key {
  display: flex;
  align-items: center;
  border-radius: 7px;
  background: var(--bg);
  border: 1px solid var(--border);
}
.key button {
  padding: 4px 6px;
}
kbd {
  font: inherit;
  font-weight: 550;
  white-space: nowrap;
}
.record,
.issue {
  position: sticky;
  padding: 10px;
  border-radius: 10px;
  z-index: 2;
}
.record,
.active {
  background: var(--tint);
  color: var(--accent);
  top: 0;
}
.issue {
  top: 58px;
  color: var(--danger);
  background: var(--surface);
  box-shadow: var(--shadow);
}
</style>
