<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref } from 'vue'
import { api, copy, external, confirmAction, notify, pick } from '../api'
import RemoteSettings from './RemoteSettings.vue'
import { browserMode, user, session, restricted, type User } from '../web'
import { useLoad, useAction, date } from './common'
import Sheet from './Sheet.vue'

type Member = { id: string; name: string; active: boolean }
const props = defineProps<{ members: Member[] }>()
type Login = { id: string; alias: string; configured: number; expiresAt: number }
type WebSettings = {
  endpoint: string
  addresses: string[]
  config: {
    listen: string
    allowHTTP?: boolean
    allowTools?: boolean
    autoStart: boolean
    cert?: string
    key?: string
    publicURL?: string
  }
}
type Session = { alias: string; agent: string; session: string; createdAt: number; expiresAt: number }
const owner = user.value?.owner !== false && !restricted.value
const changes = ref({ alias: user.value?.alias || '', current: '', password: '', confirm: '' })
const base = '/api/access/'
const { busy, perform } = useAction()
const web = ref<WebSettings>()
const logins = ref<Login[]>([]),
  sessions = ref<Session[]>([])
const selected = ref<Member>(),
  alias = ref(''),
  issued = ref<{ code: string; alias: string; expiresAt: number }>()
const accounts = computed(() => {
  const members = props.members.filter((m) => m.active)
  if (!browserMode) members.unshift({ id: 'owner', name: '工作区属主', active: true })
  return members.map((m) => ({ ...m, login: logins.value.find((l) => l.id === m.id) }))
})
const { reload, error } = useLoad(async () => {
  if (!owner) return
  const [info, status] = await Promise.all([api(base + 'web'), api(base + 'logins')])
  web.value = info
  logins.value = status.logins
  sessions.value = status.sessions
})
function change() {
  perform(async () => {
    if (changes.value.password !== changes.value.confirm) throw new Error('两次输入的新密码不一致')
    user.value = await session<User>('/password', changes.value)
    changes.value = { alias: user.value.alias, current: '', password: '', confirm: '' }
    notify('登录信息已更新，其他会话已退出')
    await reload()
  })
}
function toggle() {
  perform(async () => {
    if (!web.value) return
    const current = web.value
    if (current.endpoint) {
      if (!(await confirmAction('这会断开所有网页会话，并取消网页服务自动启动。', '停止网页服务？'))) return
      await api(base + 'web', undefined, 'DELETE')
    } else {
      if (
        current.config.allowHTTP &&
        !(await confirmAction(
          '局域网 HTTP 会以明文传输密码、会话和文件。请仅在可信、受保护的网络中使用。',
          '允许明文连接？'
        ))
      )
        return
      await api(base + 'web', current.config)
    }
    await reload()
  })
}
function setup(member: Member & { login?: Login }) {
  selected.value = member
  alias.value = member.login?.alias || (member.id === 'owner' ? 'owner' : member.name)
  issued.value = undefined
}
function generate() {
  perform(async () => {
    const id = selected.value?.id
    if (!id) return
    if (
      logins.value.some((x) => x.id === id) &&
      !(await confirmAction('将注销所有现有网页会话并立即作废旧密码和设置码。', '重置登录？'))
    )
      return
    issued.value = await api(base + 'setup', { id, alias: alias.value })
    await reload()
  })
}
function revoke(login: Login) {
  perform(async () => {
    if (!(await confirmAction('撤销登录信息和现有网页会话。此成员的密钥不受影响。', '关闭网页登录？'))) return
    await api(base + 'disable', { id: login.id })
    await reload()
  })
}
function terminate(item: Session) {
  perform(async () => {
    await api(base + 'revoke', { session: item.session })
    await reload()
  })
}
async function selectFile(key: 'cert' | 'key') {
  const path = await pick('file', key === 'cert' ? '选择证书链' : '选择 TLS 私钥')
  if (web.value && path) web.value.config[key] = path
}
</script>
<template>
  <form v-if="browserMode" class="panel stack" @submit.prevent="change">
    <div class="between">
      <h2>{{ user?.name }}</h2>
      <span class="badge">{{ owner ? '工作区属主' : '工作区成员' }}</span>
    </div>
    <label>
      登录名
      <input v-model.trim="changes.alias" required maxlength="64" autocomplete="username" />
    </label>
    <label>
      当前密码
      <input type="password" v-model="changes.current" required autocomplete="current-password" />
    </label>
    <div class="grid2">
      <label>
        新密码
        <input
          type="password"
          v-model="changes.password"
          placeholder="仅更改登录名时留空"
          autocomplete="new-password"
        />
      </label>
      <label>
        确认新密码
        <input type="password" v-model="changes.confirm" autocomplete="new-password" />
      </label>
    </div>
    <div class="row">
      <button class="primary" :disabled="busy || (!changes.password && user?.alias === changes.alias)">
        更新登录信息
      </button>
    </div>
    <p v-if="restricted" class="hint">此远程连接已暂停调用宿主工具和管理文件，可由主机启用。</p>
    <p v-else-if="!owner" class="hint">
      个人数据存放在独立工作区。可使用{{
        user?.models.length ? user.models.join('、') : '全部模型。下载和训练仅使用自己的缓存'
      }}。
    </p>
  </form>
  <p v-if="error" class="failure">{{ error }}</p>
  <section v-if="web" class="panel stack">
    <div class="between">
      <h2>网页与局域网</h2>
      <span class="badge">{{ web.endpoint ? '运行中' : '未开启' }}</span>
    </div>
    <div v-if="web.endpoint" class="row">
      <code class="fill">{{ web.endpoint }}</code>
      <button @click="copy(web.endpoint)">复制地址</button>
      <button v-if="!browserMode" @click="external(web.endpoint)">打开网页</button>
    </div>
    <template v-else-if="!browserMode">
      <label>
        监听地址与端口
        <input v-model.trim="web.config.listen" list="listen-ips" />
      </label>
      <datalist id="listen-ips">
        <option
          v-for="ip of web.addresses"
          :key="ip"
          :value="(ip.includes(':') ? '[' + ip + ']' : ip) + ':8110'"
        />
      </datalist>
      <p class="hint">
        默认仅本机可访问。绑定局域网 IP 后，请配置证书，并只向可信成员分发设置码。属主可访问服务端文件和工具。
      </p>
      <div class="row">
        <input class="fill" v-model.trim="web.config.cert" placeholder="TLS 证书链路径" />
        <button @click="selectFile('cert')">选择证书</button>
      </div>
      <div class="row">
        <input class="fill" v-model.trim="web.config.key" placeholder="TLS 私钥路径" />
        <button @click="selectFile('key')">选择私钥</button>
      </div>
      <label>
        反向代理 HTTPS 源（可选）
        <input v-model.trim="web.config.publicURL" placeholder="https://train.example.org" />
      </label>
      <label class="check">
        <input type="checkbox" v-model="web.config.autoStart" />
        桌面启动时开启网页服务
      </label>
      <label class="check">
        <input type="checkbox" v-model="web.config.allowTools" />
        允许远程属主调用工具并管理服务端文件、模型和训练
      </label>
      <label class="check">
        <input type="checkbox" v-model="web.config.allowHTTP" />
        允许局域网明文 HTTP
      </label>
    </template>
    <div class="row">
      <button v-if="!browserMode" :disabled="busy" :class="web.endpoint ? 'danger' : 'primary'" @click="toggle">
        {{ web.endpoint ? '停止网页服务' : '启用网页服务' }}
      </button>
      <button :disabled="busy" @click="reload()">刷新状态</button>
    </div>
    <div v-for="account in accounts" class="between" :key="account.id">
      <div>
        <b>{{ account.id === 'owner' && !browserMode ? translateUI(account.name) : account.name }}</b>
        <p class="hint">
          {{ account.login?.alias }}
          {{
            account.login?.configured
              ? '已设置密码'
              : (account.login?.expiresAt || 0) > Date.now()
                ? '等待激活'
                : '未启用网页登录'
          }}
        </p>
      </div>
      <div class="row">
        <button :disabled="busy" @click="setup(account)">
          {{ account.login?.configured ? '重置登录' : '签发设置码' }}
        </button>
        <button
          v-if="account.login && account.id !== 'owner' && (account.login.configured || account.login.expiresAt)"
          :disabled="busy"
          @click="revoke(account.login)"
        >
          关闭登录
        </button>
      </div>
    </div>
    <h3>在线会话 · {{ sessions.length }}</h3>
    <div class="between" v-for="item in sessions" :key="item.session">
      <div class="fill">
        <b>{{ item.alias }}</b>
        <p class="hint">{{ date(item.createdAt) }} 登录 · {{ date(item.expiresAt) }} 到期</p>
        <p class="hint">{{ item.agent }}</p>
      </div>
      <button :disabled="busy" @click="terminate(item)">注销会话</button>
    </div>
  </section>
  <RemoteSettings v-if="owner" />
  <Sheet
    v-if="selected"
    :title="'网页登录 · ' + selected.name"
    :busy="busy"
    @close="
      () => {
        selected = undefined
        issued = undefined
      }
    "
  >
    <div v-if="issued" class="stack">
      <p>
        登录名
        <b>{{ issued.alias }}</b>
      </p>
      <code>{{ issued.code }}</code>
      <p class="hint">
        此设置码仅显示一次，在 {{ date(issued.expiresAt) }} 前使用。请在登录页选择「首次登录或重置密码」。
      </p>
      <button class="secondary" @click="copy(issued.code)">复制一次性设置码</button>
    </div>
    <form v-else id="web-setup" class="stack" @submit.prevent="generate">
      <label>
        登录名
        <input v-model.trim="alias" required maxlength="64" autofocus />
      </label>
      <p class="hint">可用中英文字母、数字、点、短横线和下划线。设置码 20 分钟内有效，使用后立即失效。</p>
    </form>
    <template #footer>
      <button
        @click="
          () => {
            selected = undefined
            issued = undefined
          }
        "
      >
        {{ issued ? '完成' : '取消' }}
      </button>
      <button class="primary" v-if="!issued" :disabled="busy" form="web-setup">生成设置码</button>
    </template>
  </Sheet>
</template>
