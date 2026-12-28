<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { requestNotices } from '../notices'
import { restricted } from '../web'
import { alertError, nativeOwner, route } from '../api'
import { display as d, displayDefaults } from '../display'
import { formattedDate } from '../formatting'
const panel = ref<HTMLElement>()
onMounted(() => {
  if (route.params.section === 'monitor') panel.value?.scrollIntoView({ block: 'start' })
})
const term = ref('')
const zones = Array.from(
  new Set(
    [
      'UTC',
      Intl.DateTimeFormat().resolvedOptions().timeZone,
      ...(Intl.supportedValuesOf?.('timeZone') || []),
      d.zone,
    ].filter(Boolean)
  )
)
const filtered = computed(() =>
  zones.filter(
    (zone) =>
      zone === d.zone ||
      zone.toLowerCase().replaceAll('_', ' ').includes(term.value.trim().toLowerCase().replaceAll('_', ' '))
  )
)
async function notices(e: Event) {
  const el = e.target as HTMLInputElement
  const enable = el.checked
  el.checked = d.trainingNotifications
  try {
    if (enable) await requestNotices()
    d.trainingNotifications = enable
  } catch (e) {
    alertError(e)
  }
}
function extra() {
  d.extraMinutes = Math.min(120, Math.max(0, Math.round(d.extraMinutes || 0)))
  if (![1, 5, 15].includes(d.minutes)) d.minutes = d.extraMinutes || displayDefaults.minutes
}
</script>
<template>
  <section class="panel stack display-time">
    <div class="between">
      <h2>时间与温度</h2>
      <span class="hint">{{ formattedDate(new Date()) }}</span>
    </div>
    <label class="between">
      时钟格式
      <select v-model="d.cycle">
        <option value="system">跟随系统</option>
        <option value="12">12 小时制</option>
        <option value="24">24 小时制</option>
      </select>
    </label>
    <div class="row zones">
      <label for="display-zone">显示时区</label>
      <input type="search" v-model="term" placeholder="搜索时区" />
      <select id="display-zone" v-model="d.zone">
        <option value="">跟随系统</option>
        <option v-for="zone in filtered" :key="zone" :value="zone">{{ zone }}</option>
      </select>
    </div>
    <label class="row">
      <input type="checkbox" :checked="d.trainingNotifications" @change="notices" />
      窗口在后台时通知我训练已完成或失败
    </label>
    <label class="row">
      <input type="checkbox" v-model="d.fahrenheit" />
      使用华氏温度（°F）
    </label>
  </section>
  <section class="panel stack" v-if="nativeOwner() && !restricted" ref="panel">
    <h2>悬浮监控</h2>
    <label class="row">
      <input type="checkbox" v-model="d.floating" />
      在工作台上方显示资源使用情况
    </label>
    <label class="row">
      <input type="checkbox" v-model="d.autoOpen" />
      收到推理 API 请求时自动显示监控
    </label>
    <label class="row">
      <input type="checkbox" v-model="d.detailed" />
      显示各显卡的负载、温度和功耗
    </label>
    <label class="row">
      <input type="checkbox" v-model="d.processes" />
      区分 BQTrain 与其他进程的内存占用
    </label>
    <label class="row">
      <input type="checkbox" v-model="d.models" :disabled="!d.processes" />
      单独列出每个模型进程的内存占用
    </label>
    <label class="row">
      <input type="checkbox" v-model="d.modelCard" />
      显示已加载模型和卸载按钮
    </label>
    <label class="between">
      监控刷新间隔
      <select v-model="d.refresh">
        <option v-for="n in [1, 2.5, 5, 10, 30]" :key="n" :value="n">{{ n }} 秒</option>
      </select>
    </label>
    <label class="between">
      自定义图表范围（分钟）
      <input type="number" v-model.number="d.extraMinutes" min="0" max="120" step="1" @change="extra" />
    </label>
    <p class="hint">监控页默认提供 1、5 和 15 分钟。自定义范围填 0 时关闭，上限 120 分钟。</p>
    <div class="end">
      <button
        @click="
          () => {
            d.left = -1
            d.top = -1
            d.width = 0
            d.height = 0
            d.collapsed = false
          }
        "
      >
        恢复悬浮位置
      </button>
    </div>
  </section>
</template>
<style scoped>
.zones {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
}
.zones input {
  margin-left: auto;
  max-width: 160px;
}
.zones select {
  width: auto;
  max-width: 100%;
}
</style>
