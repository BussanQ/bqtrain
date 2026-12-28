<script setup lang="ts">
import { computed, ref } from 'vue'
import { ChevronUp, ChevronDown, GripVertical, Plus, Trash2 } from 'lucide-vue-next'
import { initialMenu, composerMenu as menu, menuItems } from '../chat/composerMenu'
import { label } from '../language'
import { displayKey, shortcutKeys } from '../shortcuts'
import { id } from './common'
const dragged = ref(-1)
const canAdd = computed(() => menu.rows.filter((r) => 'section' in r).length < 12)
function move(index: number, target: number) {
  if (index < 0 || target < 0 || index >= menu.rows.length || target >= menu.rows.length) return
  menu.rows.splice(target, 0, ...menu.rows.splice(index, 1))
  dragged.value = -1
}
function add() {
  const n = menu.rows.findIndex((r) => 'hidden' in r && r.hidden)
  menu.rows.splice(n < 0 ? menu.rows.length : n, 0, { section: id(), title: label('新分区'), custom: true })
}
</script>
<template>
  <section class="panel stack">
    <div class="between">
      <h2>聊天加号菜单</h2>
      <button @click="Object.assign(menu, initialMenu())">重置菜单</button>
    </div>
    <label class="between">
      菜单宽度（%）
      <span>{{ menu.width }}</span>
    </label>
    <input type="range" min="40" max="100" aria-label="菜单宽度" v-model.number="menu.width" />
    <label class="row">
      <input v-model="menu.descriptions" type="checkbox" />
      显示菜单说明
    </label>
    <p class="hint">
      勾选后固定在首层，未固定的项目收在「更多」。拖动或使用上下箭头调整位置，分区可改名。仅显示当前对话可用的功能。
    </p>
    <p class="hint">
      打开 {{ shortcutKeys('openComposerMenu').map(displayKey).join(' / ') }} · ↑ ↓ 移动 · → 进入 · ← 返回 · Enter
      选择 · Esc 关闭
    </p>
    <div class="entries">
      <div
        v-for="(item, index) in menu.rows"
        :key="'id' in item ? item.id : item.section"
        class="row menu-option"
        :class="{ section: 'section' in item, dragged: index === dragged }"
        draggable="true"
        @dragstart="dragged = index"
        @dragend="dragged = -1"
        @dragover.prevent
        @drop.prevent="move(dragged, index)"
      >
        <GripVertical class="grip" :size="15" />
        <label v-if="'id' in item" class="row fill">
          <input type="checkbox" :checked="!item.hidden" @change="item.hidden = !item.hidden" />
          <component :is="menuItems[item.id].icon" :size="15" />
          {{ label(menuItems[item.id].name) }}
        </label>
        <template v-else>
          <input
            class="fill"
            :value="item.custom ? item.title : label(item.title)"
            aria-label="分区名称"
            maxlength="48"
            @change="
              ($event) => {
                item.title = ($event.target as HTMLInputElement).value.trim()
                item.custom = true
              }
            "
          />
          <button class="icon" title="删除分区" @click="menu.rows.splice(index, 1)"><Trash2 :size="14" /></button>
        </template>
        <button class="icon" title="上移" :disabled="!index" @click="move(index, index - 1)">
          <ChevronUp :size="15" />
        </button>
        <button
          class="icon"
          title="下移"
          :disabled="index === menu.rows.length - 1"
          @click="move(index, index + 1)"
        >
          <ChevronDown :size="15" />
        </button>
      </div>
    </div>
    <button class="secondary" :disabled="!canAdd" @click="add">
      <Plus :size="15" />
      添加分区
    </button>
  </section>
</template>
<style scoped>
.entries {
  max-height: min(500px, 58dvh);
  overflow: auto;
  border: 1px solid var(--border);
  border-radius: 10px;
}
.menu-option {
  padding: 4px 7px;
  gap: 6px;
  font-size: 13px;
  min-width: 0;
}
.section {
  background: var(--soft);
}
.section input {
  max-width: none;
  min-width: 50px;
}
.grip {
  cursor: grab;
  color: var(--muted);
}
.dragged {
  opacity: 0.45;
}
.fill {
  flex: 1;
  min-width: 0;
}
.menu-option:hover {
  background: var(--tint);
}
.menu-option button {
  flex: none;
}
</style>
