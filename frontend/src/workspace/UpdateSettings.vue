<script setup lang="ts">
import { computed, ref, watch, nextTick } from 'vue'
import { managedPath, type ManagedJob } from '../models/managed'
import { diagnostic } from '../words'
import { api, confirmAction, navigate, notify, route } from '../api'
import { label } from '../language'
import { bytes, date, useAction, useLoad } from './common'
import { showEngineUpdates, reminderEndpoint, setVisibleUpdates, type EngineReminders } from './reminders'
const options = [
  ['off', '关闭'],
  ['always', '每次启动'],
  ['daily', '每天一次'],
  ['weekly', '每周一次'],
  ['biweekly', '每两周一次'],
  ['monthly', '每月一次'],
]
const groups = [
  ['llama', '聊天和 GGUF 模型'],
  ['audio', '语音和转录'],
] as const
const data = ref<EngineReminders>(),
  settings = ref({ llama: 'off', audio: 'off' })
const { busy, perform } = useAction()
const section = ref<HTMLElement>()
const job = computed(() => data.value?.job)
const running = computed(() => job.value?.state === 'running')
watch(
  [() => route.key, section, () => !!data.value],
  async () => {
    if (route.params.section === 'updates' && route.page === 'settings' && data.value) {
      await nextTick()
      section.value?.scrollIntoView({ block: 'center' })
    }
  },
  { immediate: true }
)
const { error, reload } = useLoad(async () => {
  if (!data.value || running.value || error.value) apply(await api(reminderEndpoint))
}, 1600)
function apply(v: EngineReminders) {
  data.value = v
  setVisibleUpdates(v)
  settings.value = { llama: v.llama, audio: v.audio }
}
const changed = computed(
  () => settings.value.llama !== data.value?.llama || settings.value.audio !== data.value?.audio
)
const updates = computed(() => ({ ...data.value?.llama_updates, ...data.value?.audio_updates }))
const details = computed(() => ({ ...data.value?.llama_details, ...data.value?.audio_details }))
const ignored = (name: string) =>
  [data.value?.skipped?.[name], data.value?.hidden?.[name]].includes(updates.value[name])
const active = computed(() => Object.entries(updates.value).filter(([name]) => !ignored(name)))
const locked = computed(() => busy.value || running.value || changed.value)
function act(action: 'apply' | 'hide' | 'undo' | 'skip', name?: string) {
  const selection = name ? [[name, updates.value[name]]] : active.value
  if (!selection.length) return
  const versions = Object.fromEntries(selection)
  perform(async () => {
    if (action === 'apply') {
      const amounts = selection
        .map(([id, tag]) => id + ' ' + tag + ' · ' + bytes(details.value[id]?.size))
        .join('\n')
      if (
        !(await confirmAction(
          [
            amounts,
            versions['audio.cpp'] ? label('同时安装独立的 eSpeak NG 发音组件与语言数据。') : '',
            versions['whisper.cpp'] ? label('使用 CMake 和本机 C++ 工具链编译 whisper.cpp。') : '',
            label('按顺序下载并验证。已完成的更新会保留，重新加载模型后生效。'),
          ]
            .filter(Boolean)
            .join('\n'),
          '安装所选更新？'
        ))
      )
        return
      const next = await api<ManagedJob>(reminderEndpoint, { action, versions, confirmed: true })
      data.value = { ...data.value!, job: next }
      await reload()
    } else {
      apply(await api<EngineReminders>(reminderEndpoint, { action, versions }))
      notify(action === 'hide' ? '本次启动不再提醒' : '更新提醒已调整', 'info')
    }
  })
}
function cancel() {
  perform(async () => {
    if (job.value?.id) await api(managedPath, { action: 'cancel', id: job.value.id })
    await reload()
  })
}
function save() {
  perform(async () => {
    if (
      settings.value.llama !== 'off' &&
      data.value?.llama === 'off' &&
      !(await confirmAction(
        '按照所选频率向 GitHub 查询 llama.cpp 发行版本，只显示提醒。',
        '允许自动检查引擎更新？'
      ))
    )
      return
    apply(await api(reminderEndpoint, settings.value, 'PUT'))
    notify('更新提醒设置已保存')
  })
}
function check() {
  perform(async () => {
    const report = await api<EngineReminders>(reminderEndpoint, { action: 'check' }, 'POST')
    apply(report)
    if (!showEngineUpdates(report) && !report.check_error && !Object.keys(updates.value).length)
      notify('没有需要更新的托管引擎', 'info')
  })
}
</script>
<template>
  <section ref="section" class="panel stack update-reminders">
    <div class="between">
      <h2>更新提醒</h2>
      <button v-if="error" @click="reload()">重试</button>
      <button v-else @click="navigate('models', { tab: 'engines' })">管理推理引擎</button>
    </div>
    <p v-if="error" class="failure">{{ error }}</p>
    <template v-if="data">
      <div class="between" v-for="[k, name] in groups" :key="k">
        <div class="fill">
          <h3>{{ label(name) }}</h3>
          <p class="hint" v-if="data[k === 'llama' ? 'llama_checked' : 'audio_checked']">
            上次检查 {{ date(data[k === 'llama' ? 'llama_checked' : 'audio_checked']) }}
          </p>
        </div>
        <select :disabled="running || busy" v-model="settings[k]" :aria-label="label(name)">
          <option v-for="[key, title] in options" :key="key" :value="key">{{ label(title) }}</option>
        </select>
      </div>
      <p class="hint">
        聊天引擎通过 GitHub 查询更新。audio.cpp 和 whisper.cpp 使用当前 BQTrain 支持的版本。安装前需手动确认。
      </p>
      <p class="failure" v-if="data.check_error">未能确认 llama.cpp 的最新版本，请检查网络连接。</p>
      <article class="release-item stack" v-for="(tag, name) in updates" :key="name">
        <div class="tools">
          <b>{{ name }}</b>
          <code>{{ details[name]?.installed_tag }} → {{ tag }}</code>
          <span v-if="details[name]?.size">{{ bytes(details[name]?.size) }}</span>
          <small>{{ details[name]?.source }} {{ details[name]?.backend }}</small>
        </div>
        <details v-if="details[name]?.notes">
          <summary>查看更新内容</summary>
          <pre>{{ details[name]?.notes }}</pre>
        </details>
        <div v-if="ignored(name)" class="tools">
          <small>{{ data.skipped?.[name] === tag ? '已跳过此版本' : '本次启动已隐藏' }}</small>
          <button class="secondary" :disabled="locked" @click="act('undo', name)">撤销</button>
        </div>
        <div class="tools" v-else>
          <button class="secondary" :disabled="locked" @click="act('apply', name)">更新</button>
          <button :disabled="locked" @click="act('hide', name)">稍后提醒</button>
          <button :disabled="locked" @click="act('skip', name)">跳过此版本</button>
        </div>
      </article>
      <div class="tools" v-if="active.length > 1">
        <button class="primary" :disabled="locked" @click="act('apply')">全部更新 · {{ active.length }}</button>
        <button :disabled="locked" @click="act('hide')">本次全部隐藏</button>
        <button :disabled="locked" @click="act('skip')">跳过这些版本</button>
      </div>
      <div v-if="job" class="stack">
        <div v-if="running" class="tools">
          <span>{{ job.phase }}</span>
          <progress :value="job.total ? job.done : undefined" :max="job.total || 1" />
          <button :disabled="busy" @click="cancel">取消剩余更新</button>
        </div>
        <p v-else-if="job.error" class="failure">{{ diagnostic(job.error) }}</p>
        <span v-else>{{ job.state === 'completed' ? '所选更新已完成' : '更新已取消' }}</span>
        <details v-if="job.log?.length">
          <summary>安装日志</summary>
          <pre>{{ job.log.join('\n') }}</pre>
        </details>
      </div>
      <div class="end">
        <button :disabled="locked" @click="check">立即检查更新</button>
        <button class="primary" :disabled="busy || !changed" @click="save">保存提醒设置</button>
      </div>
    </template>
  </section>
</template>
<style scoped>
.release-item {
  border: 1px solid var(--border);
  padding: 12px;
  border-radius: 10px;
}
pre {
  max-height: 240px;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
