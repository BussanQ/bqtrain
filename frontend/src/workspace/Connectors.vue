<script setup lang="ts">
import { computed, ref, onBeforeUnmount, onDeactivated } from 'vue'
import {
  Bolt,
  Cable,
  Copy,
  ExternalLink,
  FolderInput,
  KeyRound,
  Loader2,
  LogOut,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
  Unplug,
  Upload,
  Wrench,
} from 'lucide-vue-next'
import SearchConfig from './SearchConfig.vue'
import { studioConnected, api, confirmAction, copy, engine, external, notify } from '../api'
import { errorText, esc, useLoad, useAction } from './common'
import Blank from './Blank.vue'
import Sheet from './Sheet.vue'
import ConnectorForm from './ConnectorForm.vue'
const native = computed(() => !studioConnected())
const base = '/api/mcp/servers'
const current = ref('mine'),
  search = ref(''),
  modal = ref(''),
  category = ref('')
const servers = ref<any[]>([]),
  apps = ref<any[]>([]),
  builtins = ref<any[]>([]),
  states = ref<any[]>([])
const chosen = ref<any>(),
  catalog = ref<any>(),
  builtin = ref<any>(),
  draft = ref<any>()
const { busy, perform } = useAction()
const { reload, error, loading } = useLoad(async () => {
  const [s, c, b, a] = await Promise.all([
    api(base + '/'),
    api(base + '/connectors'),
    api(base + '/builtins?detect=false'),
    api(base + '/auth-state').catch(() => []),
  ])
  servers.value = s
  apps.value = c
  builtins.value = b
  states.value = a
})
const match = (...words: string[]) =>
  !search.value || words.join(' ').toLowerCase().includes(search.value.toLowerCase())
const filtered = computed(() => servers.value.filter((s) => match(s.display_name, s.program, s.connector_id)))
const available = computed(() =>
  apps.value.filter(
    (x) => (!category.value || x.category === category.value) && match(x.name, x.description, x.category)
  )
)
const localApps = computed(() => builtins.value.filter((x) => match(x.display_name)))
const auth = (s: any) => states.value.find((x) => x.server_id === s.id)
const authLabel: Record<string, string> = { signed_in: '已登录', expired: '授权过期', signed_out: '未登录' }
const path = (s: any) => base + '/' + esc(s.id)
const label = (s: any) => {
  if (s.program) return s.program + ' · stdio'
  try {
    return new URL(s.url).host
  } catch {
    return 'MCP'
  }
}
function setup(s?: any, c?: any, b?: any, d?: any) {
  chosen.value = s
  catalog.value = c || apps.value.find((a) => a.id === s?.connector_id)
  builtin.value = b || builtins.value.find((a) => a.builtin_id === s?.builtin_id)
  draft.value = d
  modal.value = 'edit'
}
function close() {
  modal.value = ''
  draft.value = null
  importText.value = ''
  candidates.value = []
  pendingCode.value = ''
}
async function saved(s?: any, login = false) {
  close()
  await reload()
  current.value = 'mine'
  search.value = ''
  if (login && s) signIn(s)
}
function action(s: any, op: string) {
  perform(async () => {
    if (op === 'delete') {
      if (!(await confirmAction('移除 ' + s.display_name + ' 的连接和配置？'))) return
      await api(path(s) + '?if_updated_at=' + esc(s.updated_at), undefined, 'DELETE')
    } else if (op === 'toggle') {
      if (
        !s.is_enabled &&
        s.program &&
        !(await confirmAction('启用后，调用本地连接器会执行 ' + s.program + '。确定启用？'))
      )
        return
      await api(path(s), { is_enabled: !s.is_enabled }, 'PUT')
    } else if (op === 'clear-data' || op === 'oauth/sign-out') {
      if (
        !(await confirmAction(
          op === 'clear-data'
            ? '清除 ' + s.display_name + ' 已保存的会话数据？'
            : '退出 ' + s.display_name + ' 的登录？'
        ))
      )
        return
      await api(path(s) + '/' + op, {})
    }
    await reload()
    if (op !== 'toggle') notify('连接器已更新')
  })
}
const permissions = ref<Record<string, string>>({}),
  disabled = ref<string[]>([]),
  toolError = ref(''),
  tools = ref<any[]>([]),
  toolSearch = ref('')
function manage(s: any, refresh = false) {
  perform(async () => {
    chosen.value = s
    toolSearch.value = toolError.value = ''
    tools.value = []
    if (refresh && s.program && !(await confirmAction('刷新工具会启动 ' + s.program + '，是否继续？'))) return
    modal.value = 'tools'
    try {
      if (refresh) {
        const report = await api(path(s) + '/refresh', {})
        if (report.server) chosen.value = s = report.server
        if (!report.ok)
          throw new Error(report.error || (report.sign_in_required ? '请先登录' : '工具列表刷新失败'))
      }
      tools.value = await api(path(s) + '/tools?permissions=true')
      permissions.value = Object.fromEntries(
        tools.value.map((t) => [t.name, s.tool_permissions?.[t.name] || 'changes'])
      )
      disabled.value = [...s.disabled_tools]
    } catch (e) {
      toolError.value = errorText(e)
    }
  })
}
function saveTools() {
  perform(async () => {
    const changed = Object.fromEntries(
      Object.entries(permissions.value).filter(([k, v]) => v !== (chosen.value.tool_permissions?.[k] || 'changes'))
    )
    if (
      Object.values(changed).includes('allow') &&
      !(await confirmAction('始终允许的工具可能在未经逐次确认的情况下执行。保存这些权限？'))
    )
      return
    await api(path(chosen.value), { disabled_tools: disabled.value, tool_permissions: changed, if_updated_at: native.value ? chosen.value.updated_at : undefined }, 'PUT')
    close()
    notify('工具权限已保存')
    await reload()
  })
}
const flow = ref<any>(),
  pendingCode = ref(''),
  oauthError = ref('')
let poll = 0
const flowPath = () => base + '/oauth/flows/' + esc(flow.value.flow_id)
async function follow() {
  if (!flow.value) return
  const id = flow.value.flow_id
  try {
    const current = await api(flowPath())
    if (flow.value?.flow_id !== id) return
    flow.value = current
    if (current.status === 'connected') {
      flow.value = null
      close()
      notify('登录成功')
      await reload()
    } else if (!['failed', 'cancelled'].includes(current.status)) poll = window.setTimeout(follow, 1300)
  } catch (e) {
    oauthError.value = errorText(e)
  }
}
function signIn(s: any) {
  perform(async () => {
    chosen.value = s
    oauthError.value = pendingCode.value = ''
    flow.value = await api(path(s) + '/oauth/start', {
      callback_url: engine.value?.origin + base + '/oauth/callback',
    })
    modal.value = 'oauth'
    follow()
  })
}
function cancelLogin() {
  clearTimeout(poll)
  if (flow.value && !['connected', 'failed', 'cancelled'].includes(flow.value.status))
    api(flowPath(), undefined, 'DELETE').catch(() => {})
  flow.value = null
  close()
}
onBeforeUnmount(() => {
  if (flow.value) cancelLogin()
})
onDeactivated(() => {
  if (flow.value) cancelLogin()
})
const importText = ref(''),
  replacing = ref(false),
  candidates = ref<any[]>([]),
  failures = ref<string[]>([]),
  local = ref<any[]>([])
function startImport() {
  importText.value = ''
  candidates.value = []
  failures.value = []
  local.value = []
  replacing.value = false
  modal.value = 'import'
}
function inspect() {
  perform(async () => {
    const r = await api(base + '/parse', { text: importText.value })
    candidates.value = r.servers
    failures.value = r.errors.map((e: any) => e.message || e.error || String(e))
  })
}
function importServers() {
  perform(async () => {
    if (
      !(await confirmAction(
        '导入此 JSON 中的服务器配置？本地命令可能执行代码。' + (replacing.value ? '现有同名配置将被替换。' : '')
      ))
    )
      return
    const r = await api(base + '/import', { config: JSON.parse(importText.value), replace: replacing.value })
    await finishImport(r)
  })
}
async function finishImport(r: any) {
  failures.value = (r.errors || []).map((e: any) => e.message || e.error || String(e))
  notify('已导入 ' + r.created.length + ' 项，更新 ' + r.updated.length + ' 项，跳过 ' + r.skipped.length + ' 项')
  if (!failures.value.length) close()
  current.value = 'mine'
  await reload()
}
function scan() {
  perform(async () => {
    const r = await api(base + '/import/local/scan')
    local.value = r.servers
    failures.value = r.warnings.map((e: any) => e.message || e.error || String(e))
    if (!local.value.length) notify('未找到可导入的本地配置', 'info')
  })
}
function importLocal(s: any) {
  perform(async () => {
    if (!(await confirmAction('从 ' + s.app + ' 导入 ' + s.name + ' 的配置和认证设置？请确认来源可信。'))) return
    await finishImport(
      await api(base + '/import/local', { source: s.source, names: [s.name], revision: s.revision })
    )
  })
}
</script>
<template>
  <div class="page space">
    <div class="page-head">
      <div>
        <h1>连接器</h1>
        <p>管理模型可用的 MCP 服务、开发工具和登录授权。</p>
      </div>
      <div class="row">
        <button v-if="!native" class="secondary" @click="startImport">
          <Upload :size="15" />
          导入
        </button>
        <button class="primary" @click="setup()">
          <Plus :size="16" />
          添加服务器
        </button>
      </div>
    </div>
    <SearchConfig v-if="native" />
    <p class="hint" v-if="native">本机连接独立保存。添加后请刷新工具并检查权限。OAuth、目录导入和内置应用可在手动启动 Studio 后使用。</p>
    <div class="tabs-row" v-if="!native">
      <button
        v-for="(v, k) in { mine: '我的连接', catalog: '应用目录', tools: '本地工具' }"
        :class="{ active: current === k }"
        @click="
          () => {
            current = k
            search = ''
          }
        "
      >
        {{ v }}
        <span class="badge">
          {{ k === 'mine' ? servers.length : k === 'catalog' ? apps.length : builtins.length }}
        </span>
      </button>
    </div>
    <div class="tools">
      <input type="search" placeholder="搜索连接器" v-model.trim="search" />
      <select v-if="current === 'catalog'" v-model="category">
        <option value="">全部类型</option>
        <option v-for="c of new Set(apps.map((x) => x.category))">{{ c }}</option>
      </select>
      <button class="icon" title="刷新" @click="reload">
        <RefreshCw :size="15" :class="{ spin: loading }" />
      </button>
    </div>
    <p v-if="error" class="failure spaced">{{ error }}</p>
    <template v-if="current === 'mine'">
      <div v-if="filtered.length" class="stack spaced">
        <div v-for="s of filtered" :key="s.id" class="stack panel">
          <div class="between">
            <div class="col fill">
              <span class="row">
                <h2 class="truncate">{{ s.display_name }}</h2>
                <span class="badge tinted" v-if="s.use_oauth">{{ authLabel[auth(s)?.state] || 'OAuth' }}</span>
              </span>
              <span class="hint">
                {{ label(s) }} · {{ s.id }}
                <button title="复制 ID" @click="copy(s.id)"><Copy :size="12" /></button>
              </span>
            </div>
            <label class="check">
              <input
                type="checkbox"
                :checked="s.is_enabled"
                :disabled="busy"
                @click.prevent="action(s, 'toggle')"
              />
              启用
            </label>
            <button title="编辑" class="icon" @click="setup(s)"><Pencil :size="16" /></button>
            <button class="icon danger" title="删除" @click="action(s, 'delete')" :disabled="busy">
              <Trash2 :size="15" />
            </button>
          </div>
          <p v-if="s.probe_error" class="failure">{{ s.probe_error }}</p>
          <div class="tools">
            <button class="secondary" @click="manage(s)" :disabled="busy">
              <Wrench :size="14" />
              工具权限
            </button>
            <button @click="manage(s, true)" :disabled="busy">
              <RefreshCw :size="13" />
              刷新工具
            </button>
            <button @click="action(s, 'clear-data')" :disabled="busy">{{ native ? '清除凭据和权限' : '清除数据' }}</button>
            <div class="fill" />
            <template v-if="s.use_oauth">
              <button v-if="auth(s)?.state === 'signed_in'" @click="action(s, 'oauth/sign-out')">
                <LogOut :size="14" />
                退出登录
              </button>
              <button v-else class="primary" @click="signIn(s)">
                <KeyRound :size="14" />
                登录
              </button>
            </template>
          </div>
        </div>
      </div>
      <Blank
        :loading="loading"
        v-else
        :icon="Cable"
        :title="search ? '没有匹配的连接器' : '还没有连接器'"
        info="请添加可信的 HTTP 或 stdio 服务器。"
      >
        <button v-if="!native"
          class="secondary"
          @click="
            () => {
              search = ''
              current = 'catalog'
            }
          "
        >
          浏览应用目录
        </button>
      </Blank>
    </template>
    <template v-if="current === 'catalog'">
      <div class="grid3 spaced" v-if="available.length">
        <div class="panel card" v-for="c in available" :key="c.id">
          <div class="row">
            <div class="symbol">{{ c.name.slice(0, 1).toUpperCase() }}</div>
            <h3 class="truncate">{{ c.name }}</h3>
          </div>
          <p class="hint">{{ c.description }}</p>
          <div class="between">
            <span class="badge">
              {{ c.auth === 'oauth' ? 'OAuth' : c.auth === 'token' ? '访问令牌' : '公开' }}
            </span>
            <button class="secondary" @click="setup(undefined, c)">连接</button>
          </div>
        </div>
      </div>
      <Blank v-else :icon="Unplug" title="没有匹配的应用" />
    </template>
    <template v-if="current === 'tools'">
      <div class="panel list" v-if="localApps.length">
        <div class="between" v-for="b of localApps" :key="b.builtin_id">
          <Bolt :size="18" />
          <div class="fill">
            <h3>{{ b.display_name }}</h3>
            <p class="hint">{{ b.unavailable_reason || (b.port ? '端口 ' + b.port : '本地连接') }}</p>
          </div>
          <span v-if="b.is_enabled" class="badge tinted">已启用</span>
          <button class="secondary" @click="setup(undefined, undefined, b)">配置</button>
        </div>
      </div>
      <Blank v-else title="暂无匹配的本地工具" />
    </template>
    <ConnectorForm
      v-if="modal === 'edit'"
      :server="chosen"
      :catalog="catalog"
      :builtin="builtin"
      :draft="draft"
      @close="close"
      @saved="saved"
    />
    <Sheet
      v-if="modal === 'tools'"
      :title="chosen.display_name + ' · 工具权限'"
      :width="700"
      :busy="busy"
      @close="close"
    >
      <div class="stack">
        <div class="tools">
          <input type="search" placeholder="搜索工具" v-model="toolSearch" />
          <button :disabled="busy" @click="manage(chosen, true)">
            <RefreshCw :size="14" />
            刷新
          </button>
        </div>
        <p v-if="toolError" class="failure">{{ toolError }}</p>
        <div v-else-if="tools.length" class="list">
          <div
            class="between"
            v-for="t in tools.filter((x) => x.name.toLowerCase().includes(toolSearch.toLowerCase()))"
          >
            <input
              type="checkbox"
              title="启用工具"
              :checked="!disabled.includes(t.name)"
              @change="
                disabled = disabled.includes(t.name) ? disabled.filter((n) => n !== t.name) : [...disabled, t.name]
              "
            />
            <details class="fill">
              <summary class="mono">{{ t.name }}</summary>
              <p class="hint">{{ t.description }}</p>
              <pre class="code">{{ JSON.stringify(t.inputSchema, null, 2) }}</pre>
            </details>
            <select class="perm" v-model="permissions[t.name]" :disabled="disabled.includes(t.name)">
              <option value="changes">{{ native ? '每次询问（默认）' : '按变更询问' }}</option>
              <option value="ask">每次询问</option>
              <option value="allow">始终允许</option>
            </select>
          </div>
        </div>
        <Blank v-else title="暂无可用工具" :loading="busy" />
      </div>
      <template #footer>
        <button class="primary" :disabled="busy || !tools.length" @click="saveTools">保存权限</button>
      </template>
    </Sheet>
    <Sheet v-if="modal === 'oauth' && flow" :title="'登录 ' + chosen.display_name" @close="cancelLogin">
      <div class="stack">
        <div v-if="flow.error || oauthError" class="failure">{{ flow.error || oauthError }}</div>
        <p v-else class="row">
          <Loader2 class="spin" :size="16" />
          等待授权完成
        </p>
        <button class="secondary" v-if="flow.authorization_url" @click="external(flow.authorization_url)">
          在浏览器中登录
          <ExternalLink :size="15" />
        </button>
        <form
          class="row"
          v-if="flow.dropbox_code_required"
          @submit.prevent="api(flowPath() + '/dropbox-code', { code: pendingCode }).then(() => (pendingCode = ''))"
        >
          <input v-model="pendingCode" placeholder="授权码" type="password" required />
          <button class="primary">提交</button>
        </form>
        <div class="end"><button @click="cancelLogin">取消登录</button></div>
      </div>
    </Sheet>
    <Sheet v-if="modal === 'import'" title="导入 MCP 服务器" :width="660" :busy="busy" @close="close">
      <div class="stack">
        <p class="callout">检查配置中的命令、凭据和服务地址。仅导入可信的内容。</p>
        <textarea
          v-model="importText"
          rows="6"
          class="mono"
          @input="
            () => {
              candidates = []
              failures = []
            }
          "
          placeholder="粘贴服务器地址、启动命令或包含 mcpServers 的 JSON 配置"
          autocomplete="off"
          spellcheck="false"
        ></textarea>
        <div class="between">
          <button class="secondary" :disabled="busy || !importText.trim()" @click="inspect">解析配置</button>
          <button :disabled="busy" @click="scan">
            <FolderInput :size="15" />
            查找其他应用的本地配置
          </button>
        </div>
        <p v-for="f in failures" class="failure">{{ f }}</p>
        <div class="list" v-if="candidates.length">
          <div class="between" v-for="d in candidates">
            <div class="fill">
              <h3>{{ d.name }}</h3>
              <p class="hint">{{ d.program }} {{ d.local ? '· 本地命令' : '' }}</p>
            </div>
            <button class="secondary" @click="setup(undefined, undefined, undefined, d)">检查并添加</button>
          </div>
        </div>
        <div class="list" v-if="local.length">
          <div class="between" v-for="s in local">
            <div class="fill">
              <h3>{{ s.name }}</h3>
              <p class="hint">{{ s.app }} · {{ s.target }}</p>
            </div>
            <button class="secondary" @click="importLocal(s)" :disabled="busy">导入</button>
          </div>
        </div>
      </div>
      <template #footer v-if="candidates.length && importText.trim().startsWith('{')">
        <label class="check fill">
          <input type="checkbox" v-model="replacing" />
          替换同名配置
        </label>
        <button class="primary" @click="importServers" :disabled="busy">导入 JSON 配置</button>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
.card {
  display: flex;
  flex-direction: column;
  gap: 14px;
  padding: 17px;
}
.card p {
  flex: 1;
}
.symbol {
  width: 32px;
  height: 32px;
  border-radius: 10px;
  display: grid;
  place-items: center;
  background: var(--tint);
  color: var(--accent);
  font-weight: 600;
}
.perm {
  width: 138px;
}
</style>
