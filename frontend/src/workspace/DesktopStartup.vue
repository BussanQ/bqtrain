<script setup lang="ts">
import { computed, ref } from 'vue'
import WorkspaceLocation from './WorkspaceLocation.vue'
import { api, desktop, engine, notify, type DesktopStatus, type DesktopOptions } from '../api'
import { browserMode } from '../web'
import { useAction, useLoad } from './common'

type Power = { enabled: boolean; active: boolean; problem: string }
const endpoint = '/api/settings/keep-awake'
const power = ref<Power>()
const state = ref<DesktopStatus>(),
  draft = ref<DesktopOptions>()
const mac = computed(() => engine.value?.platform === 'darwin')
const changed = computed(
  () =>
    state.value &&
    draft.value &&
    Object.keys(draft.value).some(
      (k) => draft.value?.[k as keyof DesktopOptions] !== state.value?.saved[k as keyof DesktopOptions]
    )
)
const { busy, perform } = useAction()
function restore(data: DesktopStatus) {
  state.value = data
  draft.value = { ...data.saved }
}
const { error, reload } = useLoad(async () => {
  if (!browserMode && desktop().DesktopSettings) restore(await desktop().DesktopSettings!())
  power.value = await api(endpoint)
})
function save() {
  perform(async () => {
    if (!draft.value || !desktop().SaveDesktopSettings) return
    const body = { ...draft.value, port: Number(draft.value.port || 0) }
    restore(await desktop().SaveDesktopSettings!(body))
    notify('桌面偏好已保存')
  })
}
function changePower(enabled: boolean) {
  perform(async () => {
    power.value = await api<Power>(endpoint, { enabled }, 'PUT')
    notify('电源设置已更新')
  })
}
</script>
<template>
  <section class="panel stack" v-if="error">
    <div class="failure">{{ error }}</div>
    <button @click="reload">重试</button>
  </section>
  <form class="panel stack startup-options" v-if="state && draft && !browserMode" @submit.prevent="save">
    <h2>桌面启动与窗口</h2>
    <label class="row">
      <input type="checkbox" v-model="draft.login" :disabled="!draft.login && !state.trayAvailable" />
      登录系统时在后台启动 BQTrain
    </label>
    <label class="row">
      <input type="checkbox" v-model="draft.closeToTray" :disabled="!draft.closeToTray && !state.trayAvailable" />
      关闭主窗口后保留后台服务
    </label>
    <p class="hint">{{ mac ? '从菜单栏或 Dock 返回，按 ⌘Q 可退出。' : '从系统托盘恢复窗口或退出应用。' }}</p>
    <template v-if="mac">
      <label class="row">
        <input type="checkbox" v-model="draft.menuBar" @change="!draft.menuBar && (draft.hideDock = false)" />
        显示菜单栏图标
      </label>
      <label class="row">
        <input type="checkbox" v-model="draft.hideDock" :disabled="!draft.menuBar" />
        隐藏窗口时同时隐藏 Dock 图标
      </label>
      <p class="hint">隐藏 Dock 图标需要启用菜单栏图标，以便重新打开工作台。</p>
    </template>
    <p v-else-if="!state.trayAvailable" class="hint">没有检测到系统托盘，启动时会保留主窗口。</p>
    <label class="between">
      桌面服务端口
      <input
        type="number"
        min="0"
        max="65515"
        step="1"
        :disabled="state.fixedPort"
        v-model.number="draft.port"
        placeholder="自动"
      />
    </label>
    <p class="hint" v-if="state.fixedPort">已由 BQTRAIN_DESKTOP_PORT 指定为 {{ state.active.port }}。</p>
    <p class="hint">
      0 为自动分配。指定端口可选 1024 至 65515，占用时顺延。当前端口 {{ state.boundPort || '—' }}，仅监听本机。
    </p>
    <label class="between" v-if="!mac">
      界面 GPU 渲染
      <select :disabled="state.fixedRendering" v-model="draft.rendering">
        <option value="auto">自动</option>
        <option value="on">开启</option>
        <option value="off">关闭</option>
      </select>
    </label>
    <p v-if="mac" class="hint">macOS 的界面渲染由系统 WebKit 管理。</p>
    <p v-else-if="state.fixedRendering" class="hint">
      渲染由 BQTRAIN_RENDERING 指定为 {{ state.active.rendering }}。
    </p>
    <p class="failure" v-if="state.warning">{{ state.warning }}</p>
    <p class="hint" v-if="state.restart">关闭行为、端口和渲染模式的更改会在下次启动桌面应用后生效。</p>
    <div class="end">
      <button type="button" v-if="changed" :disabled="busy" @click="restore(state)">撤销更改</button>
      <button type="submit" class="primary" :disabled="!changed || busy">保存桌面偏好</button>
    </div>
  </form>
  <WorkspaceLocation v-if="!browserMode" />
  <section class="panel stack" v-if="power">
    <div class="between">
      <h2>电源</h2>
      <span class="badge" :class="{ tinted: power.active }">{{ power.active ? '已保持唤醒' : '跟随系统' }}</span>
    </div>
    <label class="row">
      <input
        type="checkbox"
        :checked="power.enabled"
        :disabled="busy"
        @click.prevent="changePower(!power.enabled)"
      />
      服务运行期间阻止本机自动休眠
    </label>
    <p class="hint">显示器仍可按系统设置关闭。退出服务时释放防休眠请求。</p>
    <div class="failure" v-if="power.problem">
      {{ power.problem }}
      <button :disabled="busy" @click="changePower(true)">重新申请</button>
    </div>
  </section>
</template>
<style scoped>
.row {
  align-items: center;
  gap: 10px;
}
</style>
