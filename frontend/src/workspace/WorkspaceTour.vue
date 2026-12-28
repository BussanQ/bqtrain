<script setup lang="ts">
import { computed, ref, nextTick, onMounted, onBeforeUnmount, watch } from 'vue'
import { ArrowRight, X } from 'lucide-vue-next'
import { navigate } from '../api'
import { label } from '../words'
import { restricted } from '../web'
const emit = defineEmits<{ close: [] }>()
const entries = [
  ['models', '先选择模型', '在模型库查找本机权重或在线仓库。选择量化版本后，先比较预计内存和设备容量，再加载。'],
  ['chat', '进行一次对话', '可先写下问题，再选择模型。加号菜单可添加附件、复用提示词和选择本轮允许的工具。'],
  ['projects', '整理项目资料', '将相关对话放进同一个项目，设置共用指令，按需共享附件或授权访问目录。'],
  [
    'media',
    '生成和整理媒体',
    '在图像、视频和音频之间切换。选择本机模型或明确授权的提供商，生成记录可归档或复制到项目。',
  ],
  ['data', '检查训练数据', '先预览样本和格式。在数据配方中可清理、验证或扩充数据，再送到训练页。'],
  ['train', '训练与导出', '确认基座、数据、训练参数和设备计划后提交。训练记录里可比较指标、恢复检查点并导出。'],
  [
    'more',
    '更多工具',
    '在这里查找知识库、翻译、提示词、角色、连接器、技能和 API 监控。也可以用顶部搜索直接跳转。',
  ],
  ['settings', '调整偏好与权限', '在设置中管理账户、外观、快捷键、连接权限和备份。随时可以从这里再次打开导览。'],
].filter(([id]) => !restricted.value || ['chat', 'settings', 'more'].includes(id))
const position = ref(0)
const current = computed(() => entries[position.value])
const last = computed(() => position.value === entries.length - 1)
const dialog = ref<HTMLDialogElement>()
const card = ref<HTMLElement>()
const outline = ref<Record<string, string>>()
const placement = ref<Record<string, string>>({})
function move() {
  const target = document.querySelector<HTMLElement>('[data-nav="' + current.value[0] + '"]')
  if (!target?.offsetWidth || !card.value || window.innerWidth < 670) {
    outline.value = undefined
    placement.value = {}
    return
  }
  target.scrollIntoView({ block: 'nearest' })
  const r = target.getBoundingClientRect()
  if (r.right < 1 || r.left < 0 || r.bottom < 0 || r.top >= window.innerHeight) {
    outline.value = undefined
    placement.value = {}
    return
  }
  const height = card.value.offsetHeight
  const width = card.value.offsetWidth
  outline.value = {
    top: r.top - 3 + 'px',
    left: r.left - 3 + 'px',
    height: r.height + 6 + 'px',
    width: r.width + 6 + 'px',
  }
  placement.value = {
    top: Math.max(12, Math.min(window.innerHeight - height - 12, r.top + r.height / 2 - height / 2)) + 'px',
    left: Math.min(r.right + 24, window.innerWidth - width - 12) + 'px',
  }
}
function advance() {
  if (last.value) emit('close')
  else position.value++
}
function open() {
  emit('close')
  navigate(current.value[0])
}
function key(e: KeyboardEvent) {
  if (e.key === 'ArrowRight') advance()
  else if (e.key === 'ArrowLeft' && position.value > 0) position.value--
  else return
  e.preventDefault()
}
let resize: ResizeObserver | undefined
onMounted(() => {
  dialog.value?.showModal()
  resize = new ResizeObserver(move)
  if (card.value) resize.observe(card.value)
  window.addEventListener('resize', move)
  move()
})
watch(position, async () => {
  await nextTick()
  move()
})
onBeforeUnmount(() => {
  dialog.value?.close()
  window.removeEventListener('resize', move)
  resize?.disconnect()
})
</script>
<template>
  <Teleport to="body">
    <dialog
      ref="dialog"
      class="tour-dialog"
      aria-labelledby="tour-title"
      @cancel.prevent="emit('close')"
      @keydown="key"
    >
      <div class="tour-focus" v-if="outline" :style="outline" />
      <div v-else class="tour-dim" />
      <section class="tour-card" ref="card" :style="placement">
        <div class="between">
          <small>工作台导览 · {{ position + 1 }} / {{ entries.length }}</small>
          <button class="icon" aria-label="跳过导览" @click="emit('close')"><X :size="16" /></button>
        </div>
        <div class="tour-track"><i v-for="(_, n) in entries" :class="{ visited: n <= position }" /></div>
        <h2 id="tour-title">{{ label(current[1]) }}</h2>
        <p>{{ label(current[2]) }}</p>
        <div class="between">
          <button class="secondary" @click="open">前往此页</button>
          <div class="row">
            <button v-if="position" @click="position--">上一步</button>
            <button class="primary" @click="advance">
              {{ last ? '完成' : '下一步' }}
              <ArrowRight v-if="!last" :size="15" />
            </button>
          </div>
        </div>
      </section>
    </dialog>
  </Teleport>
</template>
<style scoped>
.tour-dialog[open] {
  margin: 0;
  width: 100vw;
  height: 100dvh;
  max-width: none;
  max-height: none;
  padding: 0;
  border: 0;
  background: transparent;
  display: grid;
  place-items: center;
  overflow: hidden;
  color: var(--text);
}
.tour-dialog::backdrop {
  background: transparent;
}
.tour-dim {
  position: fixed;
  inset: 0;
  background: #09202184;
}
.tour-focus {
  position: fixed;
  border-radius: 10px;
  box-shadow:
    0 0 0 3px var(--accent),
    0 0 0 500vmax #09202184;
  pointer-events: none;
}
.tour-card {
  position: fixed;
  display: grid;
  width: min(382px, calc(100vw - 24px));
  padding: 20px;
  gap: 14px;
  max-height: calc(100dvh - 24px);
  overflow: auto;
  background: var(--surface);
  border-radius: 16px;
  border: 1px solid var(--border);
  box-shadow: 0 20px 48px #00131726;
  font-size: 14px;
}
.tour-track {
  display: flex;
  gap: 4px;
}
.tour-track i {
  height: 4px;
  flex: 1;
  border-radius: 4px;
  background: var(--border);
}
.tour-track i.visited {
  background: var(--accent);
}
.tour-card p {
  line-height: 1.7;
  margin: 0;
  color: var(--muted);
}
.tour-card h2 {
  margin: 0;
  font-size: 19px;
}
.tour-card .between,
.tour-card .row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}
.tour-card .between {
  justify-content: space-between;
}
</style>
