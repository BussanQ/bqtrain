<script setup lang="ts">
import { label as translateUI } from '../words'
import { onBeforeUnmount, ref } from 'vue'
import { api, copy, confirmAction, notify, external } from '../api'
import { remote, browserMode } from '../web'
import { useLoad, useAction, date } from './common'

type Link = { id: string; run: string; sample: string; chat: number; expires: number }
type Tunnel = {
  state: 'starting' | 'running' | 'off' | 'failed'
  origin: string
  error?: string
  installed: boolean
  config: { autoStart: boolean; allowTools: boolean }
}
type Peer = { id: string; name: string; origin: string }
const { busy, perform } = useAction()
const base = '/api/access/'
const sharing = ref<{ enabled: boolean; items: Link[]; origin: string }>()
const tunnel = ref<Tunnel>()
const peers = ref<Peer[]>([]),
  server = ref(''),
  label = ref('')
let timer = 0,
  alive = true
const { error, reload } = useLoad(async () => {
  clearTimeout(timer)
  sharing.value = await api(base + 'previews')
  peers.value = (await api('/api/settings/workbenches')).items
  if (remote.value) return
  const state = await api<Tunnel>(base + 'tunnel')
  tunnel.value = state
  if (state.state === 'starting' && alive) timer = window.setTimeout(reload, 1500)
})
onBeforeUnmount(() => {
  alive = false
  clearTimeout(timer)
})
function changeTunnel(start: boolean) {
  perform(async () => {
    if (
      start &&
      !(await confirmAction(
        '将通过 Cloudflare 临时公开本机工作台登录页，传输将经过第三方服务。请保管好密码和设置码。',
        '创建临时链接？'
      ))
    )
      return
    await api(base + 'tunnel', start ? tunnel.value?.config : undefined, start ? 'POST' : 'DELETE')
    await reload()
  })
}
function changeSharing() {
  perform(async () => {
    if (
      !(await confirmAction(
        sharing.value?.enabled
          ? '关闭后，之前分享的所有链接会立即失效。'
          : '持有链接的访客无需登录，即可查看你单独分享的进度或训练样张。',
        sharing.value?.enabled ? '关闭预览分享？' : '允许创建公开预览链接？'
      ))
    )
      return
    await api(base + 'previews', { enabled: !sharing.value?.enabled }, 'PUT')
    await reload()
  })
}
function revoke(id?: string) {
  perform(async () => {
    if (!id && !(await confirmAction('此前生成的全部训练预览链接都将立即失效。', '撤销全部链接？'))) return
    await api(base + 'previews', id ? { id } : { all: true }, 'DELETE')
    await reload()
    notify('已撤销预览链接')
  })
}
function savePeer(remove?: Peer) {
  perform(async () => {
    await api(
      '/api/settings/workbenches',
      remove ? { id: remove.id } : { name: label.value, origin: server.value },
      remove ? 'DELETE' : 'POST'
    )
    if (!remove) {
      label.value = ''
      server.value = ''
    }
    await reload()
  })
}
</script>
<template>
  <p v-if="error" class="failure">{{ error }}</p>
  <section v-if="tunnel" class="panel stack">
    <div class="between">
      <h2>临时远程链接</h2>
      <span class="badge">
        {{
          translateUI(
            { starting: '启动中', off: '已关闭', running: '运行中', failed: '已中断' }[tunnel.state] || ''
          )
        }}
      </span>
    </div>
    <p class="hint">
      通过 cloudflared 建立独立的 HTTPS 访问入口。请先完成网页属主激活。关闭链接会注销该入口的网页会话。
    </p>
    <p v-if="!tunnel.installed" class="hint">
      在主机安装 cloudflared 并将它加入 PATH 后可启用此功能。
      <button
        @click="
          external(
            'https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/downloads/'
          )
        "
      >
        安装说明
      </button>
    </p>
    <div v-if="tunnel.origin" class="row">
      <code class="fill">{{ tunnel.origin }}</code>
      <button @click="copy(tunnel.origin)">复制链接</button>
    </div>
    <p v-if="tunnel.error" class="failure">{{ tunnel.error }}</p>
    <div v-if="tunnel.state === 'off' || tunnel.state === 'failed'" class="stack">
      <label v-if="!browserMode" class="check">
        <input type="checkbox" v-model="tunnel.config.autoStart" />
        桌面启动时重新建立临时链接
      </label>
      <label class="check">
        <input type="checkbox" v-model="tunnel.config.allowTools" />
        允许远程属主调用工具并管理主机上的文件和训练
      </label>
      <div class="row">
        <button :disabled="busy || !tunnel.installed" class="secondary" @click="changeTunnel(true)">
          创建临时链接
        </button>
        <button @click="reload()">刷新</button>
      </div>
    </div>
    <div v-if="tunnel.state !== 'off'" class="row">
      <button class="danger" :disabled="busy" @click="changeTunnel(false)">关闭链接及自动启动</button>
    </div>
  </section>
  <section v-if="sharing" class="panel stack">
    <div class="between">
      <h2>公开训练预览</h2>
      <button :class="sharing.enabled ? 'danger' : 'secondary'" :disabled="busy" @click="changeSharing">
        {{ sharing.enabled ? '关闭分享' : '允许分享' }}
      </button>
    </div>
    <p class="hint">
      在训练记录或样张旁可签发只读链接，默认 24 小时后失效。{{
        sharing.origin ? '当前地址 ' + sharing.origin : '需要先启用网页服务或临时链接。'
      }}
    </p>
    <div v-for="item in sharing.items" class="between" :key="item.id">
      <div>
        <code>{{ item.run.slice(0, 12) }}</code>
        · {{ item.chat ? '模型试用' : item.sample ? '样张' : '指标' }}
        <p class="hint">{{ date(item.expires) }} 失效</p>
      </div>
      <button @click="revoke(item.id)">撤销</button>
    </div>
    <div class="row">
      <button @click="reload()">刷新</button>
      <button v-if="sharing.items.length" class="danger" @click="revoke()">撤销所有预览链接</button>
    </div>
  </section>
  <section class="panel stack">
    <h2>其他工作台</h2>
    <p class="hint">保存 BQTrain 服务地址，在独立浏览器窗口登录，不保存密码。</p>
    <div v-for="peer in peers" class="between" :key="peer.id">
      <div>
        <b>{{ peer.name }}</b>
        <p class="hint">{{ peer.origin }}</p>
      </div>
      <div class="row">
        <button @click="external(peer.origin)">连接</button>
        <button @click="savePeer(peer)">移除</button>
      </div>
    </div>
    <form class="row" @submit.prevent="savePeer()">
      <input v-model="label" placeholder="名称" maxlength="80" required />
      <input v-model="server" class="fill" placeholder="https://..." type="url" required />
      <button class="secondary" :disabled="busy">添加</button>
    </form>
  </section>
</template>
