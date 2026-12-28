<script setup lang="ts">
import { pendingEngineWrites, trackEngineWrite } from '../models/engineChoice'
import { ref, onMounted, onBeforeUnmount } from 'vue'
import { api, confirmAction, notify, copy } from '../api'
import { size } from '../models/catalog'
import ResidentAdapters from './ResidentAdapters.vue'

interface Resident {
  adapterVersion?: string
  adapters?: { id: number; name: string; scale: number }[]
  id: string
  display_name: string
  api_id: string
  pid: number
  engine: string
  context_length: number
  context_estimated: boolean
  estimated_bytes: number
  active: number
  idle: number
  idleSeconds?: number
  stopping: boolean
}
interface Runtime {
  splash_auto: boolean
  splash_path?: string
  splash_source?: string
  splash: string
  splash_version?: string
  splash_reason?: string
  python: string
  idle_seconds: number
  reason?: string
  models: Resident[]
  aliases: Record<string, string>
  version?: string
  url?: string
  key?: string
}
const endpoint = '/api/settings/native-runtime'
const status = ref<Runtime>()
const splash = ref('')
const automatic = ref(true)
const python = ref('')
const idle = ref(0)
const port = ref(0)
const busy = ref(false)
const secret = ref('')
const error = ref('')
const version = ref('')
const aliasDraft = ref<Record<string, string>>({})
let seq = 0
let timer: number | undefined

async function update(body?: object, method?: string) {
  if (busy.value) return
  const current = ++seq
  busy.value = !!body || !status.value
  try {
    const poll = !body && !!status.value
    const request = api<Runtime>(endpoint + (poll ? '?residents_only=true' : ''), body, method)
    const result = await (method === 'PUT' ? trackEngineWrite(request) : request)
    if (current !== seq) return
    if (!status.value || method === 'PUT') {
      idle.value = result.idle_seconds
      splash.value = result.splash || ''
      automatic.value = result.splash_auto
      python.value = result.python
      version.value = ''
    }
    if (status.value && (poll || (method !== 'PUT' && !result.splash_version))) {
      Object.assign(
        result,
        Object.fromEntries(Object.entries(status.value).filter(([k]) => k.startsWith('splash')))
      )
    }
    if (result.version) version.value = result.version
    if (result.key) {
      secret.value = result.key
      delete result.key
    } else if (!result.url || result.url !== status.value?.url) secret.value = ''
    for (const model of result.models) {
      if (aliasDraft.value[model.api_id] === undefined || (body && 'id' in body && body.id === model.api_id))
        aliasDraft.value[model.api_id] = result.aliases?.[model.api_id] || ''
    }
    status.value = result
    if (body) error.value = ''
    if (method === 'PUT') notify('已保存本机推理设置')
  } catch (e) {
    if (seq === current) {
      if (body && 'action' in body && body.action === 'probe_splash' && status.value) {
        status.value.splash_version = undefined
        status.value.splash_reason = undefined
      }
      if (body && 'action' in body && body.action === 'probe') version.value = ''
      error.value = String(e)
    }
  } finally {
    if (seq === current) busy.value = false
  }
}
async function toggle() {
  if (status.value?.url) {
    if (await confirmAction('关闭后本次临时密钥失效，正在执行的客户端请求会中断。已保存的长期密钥将保留。'))
      await update({ action: 'disable' })
    return
  }
  if (
    await confirmAction(
      '允许本机客户端使用驻留模型？本次临时密钥可访问全部模型，长期密钥受各自的模型授权限制。',
      '开启本机 API'
    )
  ) {
    await update({ action: 'enable', authorize: true, port: port.value })
  }
}
async function unload(m: Resident) {
  if (!(await confirmAction('卸载 ' + m.display_name + '？'))) return
  try {
    await api('/api/inference/unload', { model_path: m.id, expected_pid: m.pid })
    await update()
  } catch (e) {
    error.value = String(e)
  }
}
onMounted(() => {
  void pendingEngineWrites().then(() => {
    if (seq === 0) void update()
  })
  timer = window.setInterval(() => void update(), 3000)
})
onBeforeUnmount(() => {
  ++seq
  clearInterval(timer)
  secret.value = ''
})
</script>
<template>
  <section class="panel stack">
    <div class="between">
      <h2>本机推理进程 · {{ status?.models.length ?? 0 }}</h2>
      <button class="secondary" :disabled="busy" @click="update()">刷新进程</button>
    </div>
    <p v-if="error" class="problem" role="alert">{{ error }}</p>
    <p v-if="!status?.models.length" class="hint">在模型库加载本机模型后，可在这里查看进程和请求。</p>
    <div class="between resident" v-for="m in status?.models" :key="m.pid">
      <div class="fill">
        <b>{{ m.display_name }}</b>
        <p class="hint">
          {{ m.engine }} · PID {{ m.pid }} · 上下文 {{ m.context_estimated ? '约' : '' }}{{ m.context_length }} ·
          预估 {{ size(m.estimated_bytes) }}
        </p>
        <p class="hint">
          {{ m.active ? m.active + ' 个请求进行中' : '空闲 ' + m.idle + ' 秒' }}
          <span v-if="m.idleSeconds !== undefined">
            · {{ m.idleSeconds ? m.idleSeconds + ' 秒后卸载' : '不自动卸载' }}
          </span>
        </p>
        <code>{{ m.api_id }}</code>
        <ResidentAdapters
          v-if="m.adapters?.length && m.adapterVersion"
          :id="m.api_id"
          :pid="m.pid"
          :version="m.adapterVersion"
          :items="m.adapters"
          :locked="!!m.active || m.stopping"
          @saved="update()"
        />
        <form
          class="row"
          @submit.prevent="update({ action: 'alias', id: m.api_id, alias: aliasDraft[m.api_id] || '' })"
        >
          <input
            aria-label="API 模型别名"
            v-model.trim="aliasDraft[m.api_id]"
            maxlength="96"
            placeholder="API 模型别名，留空使用原 ID"
          />
          <button
            class="secondary"
            :disabled="busy || m.stopping || aliasDraft[m.api_id] === (status?.aliases?.[m.api_id] || '')"
          >
            保存别名
          </button>
        </form>
      </div>
      <button class="secondary" :disabled="busy || !!m.active || m.stopping" @click="unload(m)">卸载</button>
    </div>
    <div v-if="Object.keys(status?.aliases || {}).length" class="stack">
      <h3>API 模型别名</h3>
      <p class="hint">客户端也能使用原模型 ID。更改别名不会改变长期密钥已授权的模型。</p>
      <div v-for="(alias, id) in status?.aliases" class="between" :key="id">
        <span class="mono">{{ alias }} · {{ id }}</span>
        <button class="secondary" :disabled="busy" @click="update({ action: 'alias', id, alias: '' })">
          移除别名
        </button>
      </div>
    </div>
    <form
      class="stack"
      @submit.prevent="
        update({ python: python.trim(), splash: splash.trim(), splash_auto: automatic, idle_seconds: idle }, 'PUT')
      "
    >
      <label>
        空闲卸载（秒，0 关闭）
        <input v-model.number="idle" type="number" min="0" max="604800" required />
      </label>
      <label>
        独立 Splash CLI（可选）
        <input
          :disabled="!status || busy"
          v-model="splash"
          @input="automatic = false"
          placeholder="/opt/homebrew/bin/splash"
          spellcheck="false"
        />
      </label>
      <label>
        <input type="checkbox" v-model="automatic" :disabled="!status || busy" />
        自动发现 Splash
      </label>
      <p class="hint">输入路径可手动指定，关闭自动发现且留空可禁用。更改后请保存。</p>
      <p class="hint" v-if="status?.splash_source">{{ status.splash_source }} {{ status.splash_path }}</p>
      <p class="hint">
        Apple M3 及更新芯片 · macOS 26.4+。通过
        <code>brew install incoai/tap/splash</code>
        安装官方 1.9.1+，仅使用可信启动器。选择 Splash 后会自动匹配 DFlash2 草稿。
      </p>
      <p class="hint" v-if="status?.splash_reason">{{ status.splash_reason }}</p>
      <div class="between">
        <button
          type="button"
          class="secondary"
          :disabled="
            busy ||
            !status ||
            automatic !== status.splash_auto ||
            (!automatic && (!splash || splash !== status.splash))
          "
          @click="update({ action: 'probe_splash' })"
        >
          检测 Splash 环境
        </button>
        <b v-if="status?.splash_version && automatic === status.splash_auto && splash === status.splash">
          Splash {{ status.splash_version }}
        </b>
      </div>
      <label>
        独立 MLX Python
        <input v-model="python" placeholder="/绝对路径/venv/bin/python" spellcheck="false" />
      </label>
      <p class="hint">
        仅在 Apple Silicon 上使用可信的 Python 环境。可在虚拟环境中安装 mlx-lm，保存后检测。GGUF 无需 Python。
      </p>
      <p class="hint" v-if="status?.reason">{{ status.reason }}</p>
      <div class="between">
        <button
          type="button"
          class="secondary"
          :disabled="busy || !status || python !== status.python"
          @click="update({ action: 'probe' })"
        >
          检测 MLX 环境
        </button>
        <b v-if="version && python === status?.python">mlx-lm {{ version }}</b>
        <button class="primary" :disabled="busy || !status">保存本机设置</button>
      </div>
    </form>
  </section>
  <section class="panel stack">
    <div class="between">
      <h2>本机 OpenAI 兼容 API</h2>
      <button class="secondary" :disabled="busy || !status" @click="toggle">
        {{ status?.url ? '关闭本机 API' : '开启本机 API' }}
      </button>
    </div>
    <p class="hint">
      仅允许 127.0.0.1 访问。提供驻留模型列表、文本对话和嵌入计算，退出后关闭。请勿将密钥放入网址或共享日志。
    </p>
    <label v-if="!status?.url">
      端口（0 自动分配）
      <input type="number" min="0" max="65535" v-model.number="port" />
    </label>
    <template v-else>
      <label>
        Base URL
        <input readonly :value="status.url" />
      </label>
      <template v-if="secret">
        <label>
          API Key · 仅本次显示，请立即保存
          <input
            readonly
            type="password"
            autocomplete="off"
            :value="secret"
            @focus="($event.target as HTMLInputElement).select()"
          />
        </label>
        <div class="between">
          <button class="secondary" @click="secret = ''">已保存，隐藏密钥</button>
          <button class="secondary" @click="copy(secret)">复制密钥</button>
        </div>
      </template>
      <p v-else class="hint">如需新密钥，请关闭后重新授权。</p>
      <p class="hint">
        在 bqAgent 选择 OpenAI 兼容接口，填写以上地址和密钥。模型 ID 见上方进程列表或 GET /v1/models。
      </p>
    </template>
  </section>
</template>
<style scoped>
.resident {
  border-bottom: 1px solid var(--border);
  padding-bottom: 12px;
  overflow-wrap: anywhere;
}
.problem {
  color: var(--danger);
  overflow-wrap: anywhere;
}
code {
  user-select: text;
  font-size: 12px;
}
</style>
