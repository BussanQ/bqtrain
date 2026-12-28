<script setup lang="ts">
import { computed, ref, shallowRef } from 'vue'
import { api, copy, confirmAction, desktop, external } from '../api'
import { browserMode } from '../web'
import { diagnostic, label } from '../words'
import { bytes, date, useAction, useLoad } from './common'
import { appNotice, releasePath, type AppUpdate } from './appUpdates'
const { repository, local } = defineProps<{ repository: string; local: boolean }>()
const data = shallowRef<AppUpdate>()
const restart = ref(false),
  switching = ref(false),
  password = ref<HTMLInputElement>()
const { busy, perform } = useAction()
const release = computed(() => data.value?.release)
const prefs = computed(() => data.value?.preferences)
const locked = computed(() => busy.value || data.value?.checking || data.value?.running || switching.value)
const hidden = computed(
  () =>
    !!(
      release.value?.tag &&
      (prefs.value?.ignored === release.value.tag || (prefs.value?.later || 0) > Date.now())
    )
)
const phase: Record<string, string> = {
  downloading: '下载更新',
  verifying: '校验更新包',
  installing: '安装更新',
  cancelled: '已取消',
  failed: '更新失败',
  ready: '新版已就绪',
}
let sequence = 0
function set(v: AppUpdate) {
  data.value = v
  appNotice(v)
}
const { error, reload } = useLoad(async () => {
  if (!local || switching.value) return
  const seq = ++sequence
  const current = await api<AppUpdate>(releasePath)
  if (sequence === seq) set(current)
}, 2500)

function act(
  action: 'check' | 'later' | 'skip' | 'undo' | 'preferences' | 'install' | 'cancel',
  interval?: string
) {
  const selection = data.value
  const tag = selection?.release?.tag
  const pkg = selection?.package
  perform(async () => {
    if (action === 'install') {
      if (
        !pkg ||
        !(await confirmAction(
          [
            pkg.name + ' · ' + bytes(pkg.size),
            label('将从项目发行页下载并校验更新，安装到工作区的新目录。当前程序和登录启动项会保留。'),
          ].join('\n'),
          '安装新版 BQTrain？'
        ))
      )
        return
      if (data.value?.package?.sha256 !== pkg.sha256 || data.value.release?.tag !== tag)
        throw new Error('应用更新状态已改变，请刷新后重试')
    }
    ++sequence
    try {
      const result = await api<AppUpdate>(releasePath, {
        action,
        tag,
        sha256: pkg?.sha256,
        confirmed: action === 'install' || undefined,
        interval,
      })
      ++sequence
      set(result)
    } catch (e) {
      await reload()
      throw e
    }
  })
}
function handoff() {
  const tag = data.value?.ready?.tag
  if (!tag) return
  if (browserMode) {
    restart.value = true
    return
  }
  perform(async () => {
    await desktop().StartApplicationUpdate?.(tag)
  })
}
function restartService() {
  const tag = data.value?.ready?.tag
  const input = password.value
  if (!input?.value || !tag) return
  const secret = input.value
  input.value = ''
  restart.value = false
  perform(async () => {
    const result = await api(releasePath, { action: 'activate', tag, password: secret, confirmed: true })
    if (result.switching) switching.value = true
  })
}
function open(url: string) {
  perform(() => external(url))
}
function show(tag: string) {
  perform(async () => {
    await desktop().OpenApplicationUpdate?.(tag)
  })
}
</script>
<template>
  <section class="panel stack application-updates">
    <div class="between">
      <h2>应用更新</h2>
      <button v-if="local && !data?.managed_by_desktop" :disabled="locked" @click="act('check')">
        检查 BQTrain 更新
      </button>
    </div>
    <p v-if="data?.managed_by_desktop" class="hint">请从运行此工作区的桌面应用管理更新</p>
    <p v-else class="hint">从 BQTrain 的 GitHub 发行页读取稳定版本。自动检查只会获取发行信息。</p>
    <p v-if="error" class="failure">{{ error }}</p>
    <template v-if="local && data && !data.managed_by_desktop">
      <label class="between">
        定期检查应用更新
        <select
          :value="data.preferences.interval"
          :disabled="locked"
          @change="act('preferences', ($event.target as HTMLSelectElement).value)"
        >
          <option value="off">关闭</option>
          <option value="daily">每天</option>
          <option value="weekly">每周</option>
        </select>
      </label>
      <small v-if="data.preferences.checked" class="hint">上次检查 · {{ date(data.preferences.checked) }}</small>
      <p class="failure" v-if="data.error">
        {{ diagnostic(data.error) }}
        <button @click="copy(data.error)">复制诊断</button>
      </p>
      <div v-if="release?.tag" class="stack">
        <div class="between">
          <strong>{{ release.newer ? '发现新版本' : '当前版本已是最新' }} · {{ release.tag }}</strong>
          <small>{{ date(release.published) }}</small>
        </div>
        <details v-if="release.notes">
          <summary>发行说明</summary>
          <pre class="notes">{{ release.notes }}</pre>
        </details>
        <template v-if="release.newer">
          <template v-if="data.package">
            <b>{{ data.package.name }} · {{ bytes(data.package.size) }}</b>
            <code>SHA-256 · {{ data.package.sha256 }}</code>
            <div class="stack" role="status" v-if="data.running">
              <span>
                {{ label(phase[data.phase] || '正在处理') }} · {{ bytes(data.done) }} / {{ bytes(data.total) }}
              </span>
              <progress :value="data.done" :max="data.total || 1" />
              <button :disabled="busy" @click="act('cancel')">取消应用更新</button>
            </div>
            <span v-else-if="data.phase && data.phase !== 'ready'" class="hint">
              {{ label(phase[data.phase] || '') }}
            </span>
            <div class="tools" v-if="data.ready?.tag !== release.tag && !data.running">
              <button class="primary" :disabled="locked" @click="act('install')">
                {{ data.phase === 'failed' ? '重试安装' : '下载并安装新版' }}
              </button>
            </div>
          </template>
          <p v-else class="hint">没有与此平台匹配且附带校验摘要的安装包，请打开发行页查看。</p>
          <div v-if="!hidden" class="tools">
            <button @click="act('later')" :disabled="locked">明天提醒</button>
            <button @click="act('skip')" :disabled="locked">跳过此版本</button>
          </div>
          <button v-else :disabled="locked" @click="act('undo')">恢复此版本提醒</button>
        </template>
      </div>
      <p v-else-if="release">暂未找到可读取的公开发行版。</p>
      <template v-if="data.ready">
        <b>新版已就绪 · {{ data.ready.tag }}</b>
        <code>{{ data.ready.executable }}</code>
        <p class="hint">
          切换前请保存工作。当前进程会退出，登录启动项和原程序不会更改。要回退，请退出新版并打开原程序。
        </p>
        <div v-if="!switching" class="tools">
          <button v-if="!browserMode" :disabled="locked" @click="show(data.ready.tag)">打开新版目录</button>
          <button @click="copy(data.ready.executable)">复制程序路径</button>
          <button class="primary" v-if="data.switchable" :disabled="locked" @click="handoff">
            {{ browserMode ? '重启独立服务' : '退出并启动新版' }}
          </button>
        </div>
        <form v-if="restart && browserMode" class="stack" @submit.prevent="restartService">
          <p class="hint">服务将关闭所有会话和临时公网链接。请在重新启动后登录。</p>
          <label>
            输入本机属主密码确认
            <input type="password" ref="password" autocomplete="current-password" required maxlength="512" />
          </label>
          <div class="tools">
            <button type="button" @click="restart = false">取消</button>
            <button type="submit" :disabled="busy">确认切换版本</button>
          </div>
        </form>
        <p v-if="switching" class="hint">正在切换版本，请等待服务重新启动后刷新页面。</p>
      </template>
    </template>
    <div class="tools">
      <button @click="open(release?.url || repository + '/releases')">打开发行页</button>
      <button @click="open(repository)">查看源代码</button>
    </div>
  </section>
</template>
<style scoped>
.application-updates code,
.notes {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  user-select: text;
}
.application-updates .notes {
  max-height: 270px;
  overflow: auto;
  font: inherit;
}
.application-updates progress {
  width: 100%;
  accent-color: var(--accent);
  height: 8px;
}
.application-updates select {
  width: auto;
}
</style>
