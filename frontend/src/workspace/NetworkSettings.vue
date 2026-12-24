<script setup lang="ts">
import { computed, ref } from 'vue'
import { Copy, Globe2, Network, Shield, Trash2 } from 'lucide-vue-next'
import { api, confirmAction, copy, navigate, notify } from '../api'
import { settingsBase, useSettings } from './settings'
import SettingsHead from './SettingsHead.vue'
const {
  state: s,
  errors,
  busy,
  perform,
  loading,
  reload,
  fetchSetting,
} = useSettings([
  'lan-access',
  'remote-access',
  'mcp-access',
  'sandbox',
  'preview-sharing',
  'keyless-api-access',
  'cors-origins',
  'trusted-tool-folders',
])
const shares = [
  { key: 'lan-access', icon: Network, title: '局域网访问' },
  { key: 'remote-access', icon: Globe2, title: '远程访问' },
]
const states: Record<string, string> = {
  off: '未启用',
  starting: '启动中',
  online: '在线',
  stopping: '停止中',
  error: '发生错误',
}
const mcp = computed(() => s['mcp-access']),
  sandbox = computed(() => s.sandbox),
  cors = computed(() => s['cors-origins']),
  access = computed(() => s['keyless-api-access'])
const origin = ref(''),
  folder = ref(''),
  toolSearch = ref('')
const selectedTools = computed(
  () => mcp.value?.tools?.filter((t: any) => t.name.toLowerCase().includes(toolSearch.value.toLowerCase())) || []
)
function update(key: string, op: string, body: unknown, warning = '', method = 'PUT') {
  perform(async () => {
    if (warning && !(await confirmAction(warning))) return
    await api(settingsBase + key + op, body, method)
    if (key !== 'preview-links') await fetchSetting(key)
    notify('已更新访问设置')
  })
}
const warnings = {
  lan: '开启后，所选网络中的设备可连接此 Studio。请确认已设置登录密码并检查 API 权限。',
  remote: '开启后将创建可从外网访问的 Studio 链接。请确认已设置密码，且仅向可信用户提供链接。',
}
function manage(key: string, op: string) {
  update(
    key,
    '/' + op,
    {},
    op === 'stop' ? '停止共享会断开现有连接，确定继续？' : key === 'lan-access' ? warnings.lan : warnings.remote,
    'POST'
  )
}
function changeAddresses(value: string) {
  update('lan-access', '/addresses', { addresses: value ? [value] : null }, warnings.lan)
}
function changeKeyless() {
  const scope = access.value.scope
  update(
    'keyless-api-access',
    '',
    { scope, tools: scope !== 'off' && access.value.tools },
    scope !== 'off' ? '启用后，能够访问服务的客户端可能无需密钥就能调用接口、使用本机资源。确定开启？' : ''
  )
}
async function saveFolders(add: boolean, name: string) {
  const files = s['trusted-tool-folders'].folders
  const folders = add ? [...new Set([...files, name])] : files.filter((n: string) => n !== name)
  await update(
    'trusted-tool-folders',
    '',
    { folders },
    add ? '允许工具访问 ' + name + '？请只信任必要的目录。' : ''
  )
  folder.value = ''
}
</script>
<template>
  <div class="stack">
    <SettingsHead title="网络与工具" :errors="errors" :loading="loading" @refresh="reload" />
    <template v-for="share in shares" :key="share.key">
      <section class="panel stack" v-if="s[share.key]">
        <div class="between">
          <h2 class="row">
            <component :is="share.icon" :size="17" />
            {{ share.title }}
          </h2>
          <span class="badge" :class="{ tinted: s[share.key].state === 'online' }">
            {{ states[s[share.key].state] || s[share.key].state }}
          </span>
        </div>
        <div class="callout" v-if="s[share.key].block_reason || s[share.key].error">
          {{ s[share.key].error || s[share.key].block_reason }}
        </div>
        <template v-if="share.key === 'lan-access'">
          <form
            class="tools"
            @submit.prevent="
              update(
                share.key,
                '/port',
                { port: s[share.key].configured_port || null },
                s[share.key].state === 'online' ? warnings.lan : ''
              )
            "
          >
            <h3 class="fill">监听端口</h3>
            <input
              style="max-width: 135px"
              type="number"
              min="1"
              max="65535"
              v-model.number="s[share.key].configured_port"
              placeholder="自动分配"
            />
            <button class="secondary" :disabled="busy">保存</button>
          </form>
          <div v-if="s[share.key].available_addresses?.length" class="between">
            <h3>绑定地址</h3>
            <select
              :value="s[share.key].configured_addresses?.[0] || ''"
              :disabled="busy"
              @change="changeAddresses(($event.target as HTMLSelectElement).value)"
            >
              <option value="">自动选择</option>
              <option v-for="a of s[share.key].available_addresses" :value="a.address">
                {{ a.address }} {{ a.public ? '（公共地址）' : '' }}
              </option>
            </select>
          </div>
        </template>
        <template v-else>
          <p class="hint">通过 Studio 提供的隧道服务共享。仅向你信任的人提供链接和独立账户。</p>
          <div class="tools">
            <label class="check" v-for="(label, k) in { tools: '允许远程工具调用', mcp: '允许远程 MCP' }">
              <input
                type="checkbox"
                :checked="s[share.key]['allow_' + k]"
                :disabled="busy || !s[share.key].available"
                @click.prevent="
                  update(
                    share.key,
                    '/allow',
                    { [k]: !s[share.key]['allow_' + k] },
                    !s[share.key]['allow_' + k] ? warnings.remote : ''
                  )
                "
              />
              {{ label }}
            </label>
          </div>
        </template>
        <div
          class="between subtle"
          v-for="url in s[share.key].urls || (s[share.key].url ? [s[share.key].url] : [])"
        >
          <span class="mono">{{ url }}</span>
          <button class="icon" title="复制链接" @click="copy(url)"><Copy :size="14" /></button>
        </div>
        <div class="tools">
          <label class="check">
            <input
              type="checkbox"
              :checked="s[share.key].auto_start"
              :disabled="busy || (!s[share.key].can_start && !s[share.key].can_stop && !s[share.key].auto_start)"
              @click.prevent="
                update(
                  share.key,
                  '/auto-start',
                  { enabled: !s[share.key].auto_start },
                  s[share.key].auto_start ? '' : '以后每次启动服务时都将自动共享。确认开启？'
                )
              "
            />
            启动服务时自动开启
          </label>
          <div class="fill" />
          <template v-if="s[share.key].can_stop">
            <button class="secondary" @click="manage(share.key, 'restart')" :disabled="busy">重启</button>
            <button class="secondary danger" @click="manage(share.key, 'stop')" :disabled="busy">停止共享</button>
          </template>
          <button
            v-else
            class="secondary"
            :disabled="busy || !s[share.key].can_start"
            @click="manage(share.key, 'start')"
          >
            开始共享
          </button>
        </div>
      </section>
    </template>
    <section class="panel stack" v-if="mcp">
      <div class="between">
        <h2>Studio MCP 服务</h2>
        <label class="check">
          <input
            type="checkbox"
            :checked="mcp.enabled"
            :disabled="busy || mcp.forced_by_env"
            @click.prevent="
              update(
                'mcp-access',
                '',
                { enabled: !mcp.enabled },
                !mcp.enabled ? '允许 MCP 客户端调用选中的 Studio 工具？' : ''
              )
            "
          />
          启用服务
        </label>
      </div>
      <div class="between subtle">
        <span class="mono">{{ mcp.url }}</span>
        <button class="icon" title="复制地址" @click="copy(mcp.url)"><Copy :size="14" /></button>
      </div>
      <details>
        <summary>可供客户端使用的工具 · {{ mcp.tools?.length || 0 }}</summary>
        <input type="search" placeholder="搜索工具" v-model="toolSearch" />
        <div class="toollist">
          <label class="check" v-for="t in selectedTools" :key="t.name">
            <input
              type="checkbox"
              :checked="t.enabled"
              :disabled="busy"
              @click.prevent="update('mcp-access', '', { tool_states: { [t.name]: !t.enabled } })"
            />
            <span class="mono">{{ t.name }}</span>
            <span class="hint">{{ t.area }}</span>
          </label>
        </div>
      </details>
      <div class="end"><button class="secondary" @click="navigate('connectors')">管理外部连接器</button></div>
    </section>
    <section class="panel stack" v-if="sandbox">
      <div class="between">
        <h2 class="row">
          <Shield :size="17" />
          工具沙盒
        </h2>
        <span class="badge">{{ sandbox.platform }}</span>
      </div>
      <template v-for="k in ['python', 'terminal']">
        <details v-if="sandbox[k]">
          <summary>
            {{ k === 'python' ? 'Python' : '终端' }} · {{ sandbox[k].available ? '可用' : '不可用' }} ·
            {{ sandbox[k].backend }}
          </summary>
          <p class="hint">{{ sandbox[k].reason }}</p>
          <p class="hint" v-for="t in sandbox[k].limitations">{{ t }}</p>
        </details>
      </template>
      <form
        v-if="sandbox.memory"
        class="tools"
        @submit.prevent="
          update('sandbox', '', {
            memory_limit_auto: sandbox.memory.auto,
            ...(!sandbox.memory.auto ? { memory_limit_gb: sandbox.memory.saved_gb } : {}),
          })
        "
      >
        <h3 class="fill">内存上限</h3>
        <label class="check">
          <input type="checkbox" :disabled="sandbox.memory.locked_by_environment" v-model="sandbox.memory.auto" />
          自动
        </label>
        <input
          type="number"
          style="max-width: 90px; min-width: 70px"
          required
          :min="sandbox.memory.min_gb"
          :max="sandbox.memory.max_gb"
          :disabled="sandbox.memory.locked_by_environment || sandbox.memory.auto"
          v-model.number="sandbox.memory.saved_gb"
        />
        <span class="hint">GiB</span>
        <button class="secondary" :disabled="busy || sandbox.memory.locked_by_environment">保存</button>
      </form>
      <form
        v-if="sandbox.file_size"
        class="tools"
        @submit.prevent="update('sandbox', '', { file_size_limit_mb: sandbox.file_size.saved_mb })"
      >
        <h3 class="fill">文件大小上限</h3>
        <input
          type="number"
          required
          style="max-width: 110px; min-width: 70px"
          :min="sandbox.file_size.min_mb"
          :max="sandbox.file_size.max_mb"
          :disabled="sandbox.file_size.locked_by_environment"
          v-model.number="sandbox.file_size.saved_mb"
        />
        <span class="hint">MiB</span>
        <button class="secondary" :disabled="busy || sandbox.file_size.locked_by_environment">保存</button>
      </form>
      <details v-if="s['trusted-tool-folders']">
        <summary>工具可访问的可信目录</summary>
        <div class="stack">
          <div v-for="dir in s['trusted-tool-folders'].folders" class="between">
            <span class="mono">{{ dir }}</span>
            <button class="icon danger" title="取消信任" @click="saveFolders(false, dir)">
              <Trash2 :size="14" />
            </button>
          </div>
          <form class="row" @submit.prevent="saveFolders(true, folder)">
            <input v-model.trim="folder" placeholder="运行环境中的绝对路径" required />
            <button class="secondary" :disabled="busy">添加目录</button>
          </form>
        </div>
      </details>
    </section>
    <section class="panel stack" v-if="access || cors">
      <h2>API 访问控制</h2>
      <template v-if="access">
        <div class="between">
          <h3>免密 API 访问</h3>
          <select v-model="access.scope" :disabled="access.suspended_by_accounts">
            <option value="off">关闭</option>
            <option value="inference">仅推理</option>
            <option value="full">完整权限</option>
          </select>
        </div>
        <p class="callout" v-if="access.suspended_by_accounts">多账户模式已暂停免密访问。</p>
        <div class="tools">
          <label class="check" v-if="access.scope !== 'off'">
            <input type="checkbox" v-model="access.tools" />
            允许调用工具
          </label>
          <div class="fill" />
          <button class="secondary" :disabled="busy || access.suspended_by_accounts" @click="changeKeyless">
            保存访问权限
          </button>
        </div>
      </template>
      <details v-if="cors">
        <summary>跨域请求来源</summary>
        <div class="stack">
          <p class="hint">仅添加你信任的应用来源，包含协议和端口。这里的更改会影响 Studio 的浏览器客户端。</p>
          <label class="check">
            <input
              type="checkbox"
              :checked="cors.allow_loopback"
              :disabled="busy || cors.env_allow_loopback"
              @click.prevent="
                update(
                  'cors-origins',
                  '',
                  { allow_loopback: !cors.allow_loopback },
                  !cors.allow_loopback ? '允许来自本机端口的网页跨域请求？' : '',
                  'PATCH'
                )
              "
            />
            允许本机回环地址
          </label>
          <div class="between" v-for="o in cors.origins">
            <span class="mono">{{ o }}</span>
            <button
              class="icon danger"
              @click="update('cors-origins', '', { remove: [o] }, '', 'PATCH')"
              title="移除来源"
            >
              <Trash2 :size="14" />
            </button>
          </div>
          <form
            class="row"
            @submit.prevent="
              update('cors-origins', '', { add: [origin] }, '允许来自 ' + origin + ' 的跨域请求？', 'PATCH')
            "
          >
            <input required type="url" v-model.trim="origin" placeholder="https://example.com" />
            <button class="secondary" :disabled="busy">添加</button>
          </form>
        </div>
      </details>
      <label class="check" v-if="s['preview-sharing']">
        <input
          type="checkbox"
          :disabled="busy"
          :checked="s['preview-sharing'].enabled"
          @click.prevent="update('preview-sharing', '', { enabled: !s['preview-sharing'].enabled })"
        />
        允许分享预览
      </label>
      <button
        class="secondary"
        @click="update('preview-links', '/rotate', {}, '让所有旧预览链接立即失效？', 'POST')"
      >
        撤销已有预览链接
      </button>
    </section>
  </div>
</template>
<style scoped>
.toollist {
  display: grid;
  gap: 11px;
  max-height: 270px;
  overflow: auto;
  margin-top: 15px;
}
</style>
