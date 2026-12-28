<script setup lang="ts">
import { computed, ref } from 'vue'
import { ArrowDown, ArrowUp, GripVertical } from 'lucide-vue-next'
import { appearance } from '../appearance'
import { defaultSidebar, layoutPages, personalDefaults, personalTitles } from '../navigation'
import { browserMode, restricted, user } from '../web'
import { label } from '../language'

const { menu = false } = defineProps<{ menu?: boolean }>()
const choices = computed(() =>
  menu
    ? Object.entries(personalTitles)
        .filter(
          ([key]) =>
            !(key === 'logout' && !browserMode) &&
            !(key === 'diagnostics' && (restricted.value || user.value?.owner === false))
        )
        .map(([id, title]) => ({ id, title: label(title) }))
    : layoutPages
)
const selected = computed(() =>
  menu
    ? appearance.menu_custom
      ? appearance.menu
      : personalDefaults
    : appearance.sidebar_custom
      ? appearance.sidebar
      : defaultSidebar
)
const active = computed(() =>
  selected.value.flatMap((id) => {
    const entry = choices.value.find((p) => p.id === id)
    return entry ? [entry] : []
  })
)
const inactive = computed(() => choices.value.filter((x) => !selected.value.includes(x.id)))
const dragging = ref('')
function set(list: string[]) {
  if (menu) {
    appearance.menu_custom = true
    appearance.menu = list
  } else {
    appearance.sidebar_custom = true
    appearance.sidebar = list
  }
}
function move(id: string, index: number) {
  const next = active.value.map((p) => p.id).filter((item) => item !== id)
  next.splice(Math.max(0, index), 0, id)
  set(next)
}
function reset() {
  if (menu) {
    appearance.menu_custom = false
    appearance.menu = []
  } else {
    appearance.sidebar_custom = false
    appearance.sidebar = []
  }
}
</script>
<template>
  <div class="layout-list stack">
    <div class="between">
      <h3>{{ menu ? '个人菜单' : '侧栏导航' }}</h3>
      <button type="button" @click="reset">恢复默认</button>
    </div>
    <p class="hint">
      {{
        menu
          ? '选择头像旁菜单中的快捷操作，拖动或使用箭头调整顺序。'
          : '拖动或使用箭头排序。取消固定的页面会移到「更多工具」中。'
      }}
    </p>
    <div class="pinned">
      <div
        v-for="(p, i) in active"
        class="row"
        :key="p.id"
        draggable="true"
        @dragstart="
          ($event) => {
            dragging = p.id
            $event.dataTransfer?.setData('text/plain', p.id)
          }
        "
        @dragover.prevent
        @dragend="dragging = ''"
        @drop.prevent="dragging && move(dragging, i)"
      >
        <GripVertical :size="15" class="grip" />
        <label class="row fill">
          <input
            type="checkbox"
            :checked="true"
            @change="set(active.map((x) => x.id).filter((v) => v !== p.id))"
          />
          {{ p.title }}
        </label>
        <button
          type="button"
          class="icon"
          :aria-label="'上移 ' + p.title"
          :disabled="i === 0"
          @click="move(p.id, i - 1)"
        >
          <ArrowUp :size="14" />
        </button>
        <button
          type="button"
          class="icon"
          :aria-label="'下移 ' + p.title"
          :disabled="i === active.length - 1"
          @click="move(p.id, i + 1)"
        >
          <ArrowDown :size="14" />
        </button>
      </div>
    </div>
    <div class="tools" v-if="inactive.length">
      <label class="row" v-for="p in inactive" :key="p.id">
        <input type="checkbox" :checked="false" @change="move(p.id, active.length)" />
        {{ p.title }}
      </label>
    </div>
  </div>
</template>
<style scoped>
.layout-list {
  font-size: 13px;
  gap: 8px;
}
.pinned {
  border: 1px solid var(--border);
  border-radius: 10px;
  max-height: 290px;
  overflow: auto;
}
.pinned > .row {
  padding: 5px 8px;
  gap: 7px;
}
.pinned > .row + .row {
  border-top: 1px solid var(--border);
}
.grip {
  color: var(--muted);
  cursor: grab;
}
.tools .row {
  padding: 5px 7px;
  background: var(--soft);
  border-radius: 6px;
}
</style>
