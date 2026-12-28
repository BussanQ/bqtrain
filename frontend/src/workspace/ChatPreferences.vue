<script setup lang="ts">
import { ref, computed, onMounted } from 'vue'
import { api, confirmAction, navigate, route, canManageHost, notify } from '../api'
import { useLoad, useAction } from './common'
import ComposerMenuSettings from './ComposerMenuSettings.vue'
import SettingsHead from './SettingsHead.vue'
import { displayKey } from '../shortcuts'
import { label } from '../language'
import {
  chatDisplay as d,
  displayDefaults,
  chatPreferences,
  requestReplyNotifications,
  type ChatPreferences,
  type ModelSamples,
} from '../chat/conversation'
import type { Thread } from '../chat/protocol'

const { perform, busy } = useAction()
const container = ref<HTMLElement>()
onMounted(() => {
  const section = route.params.section
  if (section === 'picker' || section === 'menu')
    container.value?.querySelector('.' + section + '-options')?.scrollIntoView({ block: 'start' })
})
const account = ref(chatPreferences())
const original = ref(chatPreferences())
const samples = ref<ModelSamples>({})
function populate(data: any) {
  account.value = chatPreferences(data.settings)
  original.value = { ...account.value }
  samples.value = data.settings?.inferenceParamsByModel || {}
}
const endpoint = '/api/chat/settings'
const { loading, error, reload } = useLoad(async () => populate(await api(endpoint)))
const patch = computed(() => {
  const changed: Partial<ChatPreferences> = {}
  for (const k of Object.keys(account.value) as (keyof ChatPreferences)[])
    if (original.value[k] !== account.value[k]) Object.assign(changed, { [k]: account.value[k] })
  return changed
})
function save() {
  perform(async () => {
    populate(await api(endpoint, patch.value, 'PUT'))
    notify('设置已保存')
  })
}
function forget() {
  perform(async () => {
    if (!(await confirmAction('清除各模型保存的采样参数和系统提示词？现有对话与命名预设不受影响。'))) return
    const data = await api(
      endpoint,
      { editModelParams: Object.fromEntries(Object.keys(samples.value).map((key) => [key, null])) },
      'PUT'
    )
    samples.value = data.settings?.inferenceParamsByModel || {}
    notify('已清除按模型保存的参数')
  })
}
function resetPicker() {
  const keys = [
    'pickerWidth',
    'pickerHeight',
    'pickerScale',
    'expandQuantizations',
    'showAllQuantizations',
    'showMemoryBar',
    'fitOnly',
    'expandLoaded',
    'monochrome',
  ] as const
  for (const k of keys) Object.assign(d, { [k]: displayDefaults[k] })
}
const visibility = [
  { key: 'thinking', name: '思考过程' },
  { key: 'toolVisibility', name: '工具调用详情' },
] as const
async function toggleNotification(event: Event) {
  const box = event.target as HTMLInputElement
  const enable = box.checked
  box.checked = d.replyNotification
  await perform(async () => {
    if (enable) await requestReplyNotifications()
    d.replyNotification = enable
  })
}
function clearHistory() {
  perform(async () => {
    const { threads } = await api<{ threads: Thread[] }>('/api/chat/threads')
    if (!threads.length) {
      notify('没有可清除的对话', 'info')
      return
    }
    if (threads.some((t) => t.pending)) throw new Error('请先停止当前回复并处理队列中的消息。')
    const count = threads.filter((t) => t.modelType !== 'model2').length
    if (
      !(await confirmAction(
        label(
          '将永久删除当前账户的全部对话和消息，包括项目内和已归档的对话。项目、模型、外部来源和独立记忆会保留。此操作无法撤销。'
        ),
        label('清除所有对话') + ' (' + count + ')'
      ))
    )
      return
    await api('/api/chat/threads', { action: 'delete', ids: threads.map((t) => t.id), confirmed: true }, 'PATCH')
    const check = await api<{ threads: Thread[] }>('/api/chat/threads')
    if (check.threads.length) notify(label('仍有对话，请刷新后检查') + ' · ' + check.threads.length, 'info')
    else notify('已清除全部对话')
  })
}
</script>
<template>
  <div class="stack chat-options" ref="container">
    <SettingsHead title="对话偏好" :loading="loading" :errors="error ? { chat: error } : {}" @refresh="reload" />
    <form class="panel stack" @submit.prevent="save">
      <div class="between">
        <h2>新对话与后台任务</h2>
        <span class="badge">当前账户</span>
      </div>
      <fieldset :disabled="loading || busy || !!error" class="stack">
        <label class="row">
          <input type="checkbox" v-model="account.autoTitleNewChats" />
          根据首条消息自动生成新对话标题
        </label>
        <label class="row">
          <input type="checkbox" v-model="account.temporaryByDefault" />
          新对话默认为临时对话
        </label>
        <p class="hint">临时消息只保留在当前窗口，可主动保存到历史。项目、角色和模型对比仍保留历史。</p>
        <label class="row">
          <input type="checkbox" v-model="account.projectAttachments" />
          默认在项目内共享新附件
        </label>
        <p class="hint">在项目其他对话中可从附件菜单选择已共享的文件。只有选中的文件会随消息发送。</p>
        <label class="row">
          <input type="checkbox" v-model="account.rememberParamsPerModel" />
          按模型记住推理设置
        </label>
        <p class="hint">
          在推理参数面板应用时保存提示词、采样与压缩设置。不同连接及量化版本分别保存，已有对话优先使用自身设置。
        </p>
        <div class="between" v-if="Object.keys(samples).length">
          <small>已记住 {{ Object.keys(samples).length }} 套模型参数</small>
          <button type="button" @click="forget">清除这些参数</button>
        </div>
        <label class="row">
          <input type="checkbox" v-model="account.askUserEnabled" />
          启用工具时允许模型追问
        </label>
        <label class="row">
          <input type="checkbox" v-model="account.autoCompact" />
          自动压缩长对话
        </label>
        <label class="between" v-if="account.autoCompact">
          触发时的上下文占比（%）
          <input type="number" min="40" max="98" required v-model.number="account.compactPercent" />
        </label>
        <p class="hint">达到阈值后在下一次发送前压缩较早消息。仍可在历史中查看原文。</p>
        <label class="row">
          <input type="checkbox" v-model="account.continueOnClose" />
          关闭标签页后继续生成
        </label>
        <p class="hint">
          适用于服务仍在运行时启动的本地回复。关闭此项后保留约一分钟重连时间。临时对话、外部模型、附件和交互式操作不在后台继续。
        </p>
        <div class="end"><button class="primary" :disabled="!Object.keys(patch).length">保存对话偏好</button></div>
      </fieldset>
    </form>
    <section class="panel stack">
      <div class="between">
        <h2>回复与显示</h2>
        <span class="badge">此设备</span>
      </div>
      <label class="row">
        <input type="checkbox" v-model="d.autoScroll" />
        生成时自动滚动
      </label>
      <label class="row">
        <input type="checkbox" :disabled="busy" :checked="d.replyNotification" @change="toggleNotification" />
        窗口在后台时通知我回复已完成
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.showLinkPreviews" />
        悬停预览来源信息
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.showResponseModel" />
        显示回复模型
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.showReplyTimes" />
        显示回复完成时间
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.showGenerationDetails" />
        显示输入速度、缓存词元和草稿采纳率
      </label>
      <label class="between">
        速度与上下文统计
        <select v-model="d.realtime">
          <option :value="false">完成后更新</option>
          <option :value="true">实时更新</option>
        </select>
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.inlineEditResponse" />
        在回复下方直接显示编辑按钮
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.turnNavigation" />
        在长对话左侧显示轮次导航
      </label>
      <label class="between" v-for="v in visibility" :key="v.key">
        {{ label(v.name) }}
        <select v-model="d[v.key]">
          <option value="collapsed">默认折叠</option>
          <option value="auto">进行时展开</option>
          <option value="expanded">默认展开</option>
        </select>
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.foldTools" />
        将连续的工具活动和思考分组显示
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.collapseHtml" />
        折叠回复中的 HTML 代码
      </label>
      <p class="hint">需要确认或回答的工具始终展开。</p>
      <template v-if="canManageHost()">
        <label class="row">
          <input type="checkbox" v-model="d.previewResources" />
          运行预览前询问是否加载外部资源
        </label>
        <p class="hint">
          关闭时默认离线，可在预览中单次授权。联网后页面能请求公网脚本、样式、字体和媒体，可能向外部网站发送页面数据。
        </p>
      </template>
    </section>
    <section class="panel stack">
      <h2>输入框与粘贴</h2>
      <label class="between">
        新对话输入区位置
        <span>{{ d.composerPosition }}%</span>
      </label>
      <input type="range" min="0" max="100" aria-label="新对话输入区位置" v-model.number="d.composerPosition" />
      <label class="between">
        长文本转为附件的字符数
        <input
          type="number"
          step="1"
          min="0"
          max="500000"
          v-model.number="d.pastedTextThreshold"
          @change="d.pastedTextThreshold = Math.min(500000, Math.max(0, Math.floor(d.pastedTextThreshold || 0)))"
        />
      </label>
      <p class="hint">设为 0 时总是粘贴到输入框。按 {{ displayKey('Mod+Shift+V') }} 可临时粘贴为纯文本。</p>
      <div class="tools">
        <button class="secondary" @click="navigate('settings', { tab: 'memory' })">发送方式与记忆</button>
        <button class="secondary" v-if="canManageHost()" @click="navigate('connectors', { section: 'search' })">
          网页搜索与图片
        </button>
        <button class="secondary" v-if="canManageHost()" @click="navigate('settings', { tab: 'inference' })">
          首个令牌与工具限制
        </button>
      </div>
    </section>
    <ComposerMenuSettings class="menu-options" />
    <section class="panel stack picker-options">
      <div class="between">
        <h2>模型选择器</h2>
        <button type="button" @click="resetPicker">重置选择器</button>
      </div>
      <label class="between">
        宽度（px）
        <input
          type="number"
          min="0"
          max="1440"
          step="10"
          v-model.number="d.pickerWidth"
          @change="d.pickerWidth = d.pickerWidth ? Math.max(430, Math.min(1440, d.pickerWidth)) : 0"
        />
      </label>
      <label class="between">
        列表高度（px）
        <input
          type="number"
          min="0"
          max="1080"
          step="10"
          v-model.number="d.pickerHeight"
          @change="d.pickerHeight = d.pickerHeight ? Math.max(180, Math.min(1080, d.pickerHeight)) : 0"
        />
      </label>
      <p class="hint">尺寸为 0 时随窗口自动调整。</p>
      <label class="between">
        文字与图标大小（%）
        <input
          type="number"
          min="80"
          max="140"
          step="5"
          v-model.number="d.pickerScale"
          @change="d.pickerScale = Math.max(80, Math.min(140, d.pickerScale || 100))"
        />
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.expandLoaded" />
        加载后仍显示完整列表
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.monochrome" />
        单色模型图标
      </label>
      <label class="row">
        <input type="checkbox" v-model="d.expandQuantizations" />
        展开本机 GGUF 量化版本
      </label>
      <template v-if="canManageHost()">
        <label class="row">
          <input type="checkbox" v-model="d.showAllQuantizations" />
          在线查询未下载的量化版本
        </label>
        <p class="hint">
          打开模型选择器时，将可见的 GGUF 仓库 ID 发送给选定的模型源。不会向模型源提供本地文件路径。
        </p>
        <label class="row">
          <input type="checkbox" v-model="d.showMemoryBar" />
          显示预计内存占用
        </label>
        <p class="hint">悬停查看权重、KV 缓存、草稿和其他预留的估算值，实际用量还取决于引擎。</p>
        <label class="row">
          <input type="checkbox" v-model="d.fitOnly" />
          隐藏已知超出容量的模型
        </label>
        <p class="hint">同时适用于模型库。保留已下载和大小未知的版本。</p>
      </template>
    </section>
    <section class="panel stack">
      <h2>历史记录</h2>
      <div class="tools">
        <button class="secondary" @click="navigate('settings', { tab: 'transfer' })">导入与导出</button>
        <button type="button" class="danger" :disabled="busy" @click="clearHistory">清除所有对话</button>
      </div>
    </section>
  </div>
</template>
<style scoped>
fieldset {
  border: 0;
  margin: 0;
  padding: 0;
  min-width: 0;
}
label.row {
  cursor: pointer;
  align-items: flex-start;
  line-height: 1.5;
}
label.row input {
  flex: none;
  margin-top: 3px;
}
label.row + .hint {
  margin: -8px 0 0 26px;
}
.between {
  gap: 16px;
}
input[type='range'] {
  width: 100%;
}
</style>
